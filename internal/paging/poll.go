package paging

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/store"
)

const (
	// Pushover allows one look at a receipt every 5 seconds. Events wake the tick far
	// more often than that during an incident.
	pollAtMost  = 5 * time.Second
	pollAtLeast = 10 * time.Second
)

// pace spaces out requests about each receipt and bot, and keeps overlapping ticks
// from asking about the same one. One that hangs doesn't hold up the rest.
type pace struct {
	mu    sync.Mutex
	asked map[string]time.Time
	busy  map[string]bool
}

// start reports whether to ask now. The caller then calls done when it has.
func (p *pace) start(key string, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.busy[key] || now.Sub(p.asked[key]) < pollAtMost {
		return false
	}
	if p.asked == nil {
		p.asked, p.busy = map[string]time.Time{}, map[string]bool{}
	}
	p.asked[key], p.busy[key] = now, true
	return true
}

func (p *pace) done(key string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.busy, key)
}

// next is when to look again if anything is still waiting for an answer.
func (p *pace) next(now time.Time) time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	next := now.Add(pollAtLeast)
	for key, at := range p.asked {
		if due := at.Add(pollAtLeast); due.After(now) {
			next = earlier(next, due)
		} else {
			delete(p.asked, key)
		}
	}
	return next
}

func (s *Service) poll(ctx context.Context, list []domain.PageDelivery) error {
	var jobs []func() error
	looked := map[string]bool{}
	for _, d := range list {
		e, ok := channels.Providers.Lookup(string(d.ChannelKind))
		if !ok || d.ChannelID == nil {
			continue
		}
		switch {
		case e.Has("receipt"):
			jobs = append(jobs, func() error { return s.pollReceipt(ctx, d) })
		case e.Has("updates") && (!s.d.ChatReader || !e.Has("chat")) && !looked[*d.ChannelID]:
			looked[*d.ChannelID] = true
			jobs = append(jobs, func() error { return s.pollInbox(ctx, *d.ChannelID) })
		}
	}
	return parallel(jobs)
}

func (s *Service) channel(ctx context.Context, channelID string) (adapter, error) {
	ch, err := s.d.Store.Channel(ctx, channelID)
	if err != nil {
		return adapter{}, err
	}
	return s.provider(ctx, ch, "")
}

func (s *Service) pollReceipt(ctx context.Context, d domain.PageDelivery) error {
	now := s.d.Clock.Now()
	if !s.polls.start(d.ID, now) {
		return nil
	}
	defer s.polls.done(d.ID)
	provider, err := s.channel(ctx, *d.ChannelID)
	if err != nil {
		return err
	}
	receipt, ok := provider.Channel.(channels.Receipt)
	if !ok {
		return errors.New("channel has no receipts")
	}
	ack, err := receipt.Poll(ctx, d.ProviderRef)
	err = provider.safe(err)
	switch {
	case channels.Refused(err):
		s.d.Log.Warn("The provider won't say whether a page was acknowledged. Its link still works", "delivery", d.ID, "error", err)
		return s.d.Store.ClearPageRef(ctx, d)
	case err != nil:
		s.d.Log.Warn("Could not check a delivery receipt", "delivery", d.ID, "error", err)
		return nil
	case ack:
		if _, err = s.Ack(ctx, d.PageID, d.UserID, channelName(d.ChannelKind)); !obsolete(err) {
			return err
		}
	case repeatsOver(d, now):
		// The phone no longer offers to acknowledge it, so that was the last look.
		return s.d.Store.ClearPageRef(ctx, d)
	}
	return nil
}

// repeatsOver reports whether the provider has stopped repeating a page by itself.
func repeatsOver(d domain.PageDelivery, now time.Time) bool {
	e, ok := channels.Providers.Lookup(string(d.ChannelKind))
	return ok && e.Provider.Repeat > 0 && d.SentAt != nil && now.Sub(*d.SentAt) >= e.Provider.Repeat
}

func obsolete(err error) bool {
	return errors.Is(err, domain.ErrConflict) || errors.Is(err, domain.ErrNotFound) || errors.Is(err, domain.ErrForbidden)
}

// mailbox is an adapter whose account collects answers. Channels with the same account share
// a cursor.
type mailbox struct {
	channels.Inbox
	adapter
	cursor string
}

func (a adapter) inbox() (mailbox, error) {
	box, ok := a.Channel.(channels.Inbox)
	if !ok {
		return mailbox{}, errors.New("channel has no inbox")
	}
	return mailbox{box, a, a.kind + ":" + id.Hash(box.Account())}, nil
}

// pollInbox fetches the button presses of a channel's bot. Channels that share a
// bot share its updates, so only the first of them asks.
func (s *Service) pollInbox(ctx context.Context, channelID string) error {
	provider, err := s.channel(ctx, channelID)
	if err != nil {
		return err
	}
	bot, err := provider.inbox()
	if err != nil {
		return err
	}
	key := bot.cursor
	if !s.polls.start(key, s.d.Clock.Now()) {
		return nil
	}
	defer s.polls.done(key)
	cursor, _, err := s.d.Store.Cursor(ctx, key)
	if err != nil {
		return err
	}
	offset := cursor.Seq
	if ttl := bot.CursorLifetime(); ttl > 0 && s.d.Clock.Now().Sub(cursor.UpdatedAt) > ttl {
		offset = 0
	}
	updates, err := bot.Updates(ctx, offset)
	if err != nil {
		s.d.Log.Warn("Could not check acknowledgements", "error", bot.safe(err))
		return nil
	}
	for _, u := range updates {
		if u.ID < offset {
			continue
		}
		if err = s.consumeUpdate(ctx, bot, u); err != nil {
			return err
		}
		offset = u.ID + 1
	}
	return nil
}

// Advance the bot's cursor in the same commit as the acknowledgement. A
// rejected press also consumes its update, without touching the page.
func (s *Service) consumeUpdate(ctx context.Context, bot mailbox, u channels.Update) error {
	var confirmed *mailbox
	err := s.d.Store.Tx(ctx, func(ctx context.Context) error {
		if u.CallbackID != "" && u.Token != "" {
			t, d, err := s.button(ctx, bot, u)
			if err != nil && !obsolete(err) {
				return err
			}
			if err == nil {
				if _, err = s.Ack(ctx, d.PageID, d.UserID, channelName(d.ChannelKind)); err != nil {
					return err
				}
				confirmed = &t
			}
		}
		return s.d.Store.SetCursor(ctx, bot.cursor, u.ID+1)
	})
	if obsolete(err) {
		text := "This didn't count. The page may have ended, so check the incident room."
		if moved, ok := errors.AsType[movedError](err); ok {
			text = moved.Error()
		}
		if err = s.d.Store.SetCursor(ctx, bot.cursor, u.ID+1); err != nil {
			return err
		}
		if err = bot.Answer(ctx, u, text); err != nil {
			s.d.Log.Warn("Could not answer a late button press", "error", bot.safe(err))
		}
		return nil
	}
	if err != nil {
		return err
	}
	if confirmed != nil {
		if err = confirmed.Confirm(ctx, u); err != nil {
			s.d.Log.Warn("Could not confirm the button press", "error", confirmed.safe(err))
		}
	}
	return nil
}

func (s *Service) button(ctx context.Context, bot mailbox, u channels.Update) (mailbox, domain.PageDelivery, error) {
	var none mailbox
	d, err := s.Pressed(ctx, u.Token)
	if err != nil {
		return none, d, err
	}
	if e, _ := channels.Providers.Lookup(string(d.ChannelKind)); d.ChannelID == nil || !e.Has("updates") {
		return none, d, domain.ErrForbidden
	}
	ch, err := s.d.Store.Channel(ctx, *d.ChannelID)
	if err != nil {
		return none, d, err
	}
	provider, err := s.provider(ctx, ch, "")
	if err != nil {
		return none, d, err
	}
	t, err := provider.inbox()
	if err != nil || bot.cursor != t.cursor || !t.Matches(u) {
		return none, d, domain.ErrForbidden
	}
	return t, d, nil
}

func (s *Service) cancelRepeats(ctx context.Context) error {
	list, err := s.d.Store.PageRepeats(ctx, pagingKinds())
	if err != nil {
		return err
	}
	var jobs []func() error
	for _, d := range list {
		jobs = append(jobs, func() error {
			if !repeatsOver(d, s.d.Clock.Now()) {
				err := s.cancelReceipt(ctx, d)
				if channels.Refused(err) {
					s.d.Log.Warn("The provider refused to stop repeating a page", "delivery", d.ID, "error", err)
				} else if err != nil {
					s.d.Log.Warn("Could not stop repeats", "delivery", d.ID, "error", err)
					return nil
				}
			}
			return s.d.Store.ClearPageRef(ctx, d)
		})
	}
	return parallel(jobs)
}

func (s *Service) cancelReceipt(ctx context.Context, d domain.PageDelivery) error {
	e, ok := channels.Providers.Lookup(string(d.ChannelKind))
	if !ok || e.Provider.Cancel == nil {
		return newUnsupported(d.ChannelKind)
	}
	token, err := s.d.Box.Open("cancel/"+d.ID, d.CancelTokenEnc)
	if err != nil {
		return err
	}
	shared, err := s.channelClient(ctx, d.UserID)
	if err != nil {
		return err
	}
	client := integration.NewRuntime(shared, s.d.Clock, s.d.Log).HTTP()
	return integration.Conceal(e.Provider.Cancel(ctx, client, token, d.ProviderRef), token)
}

func pagingKinds() store.PagingKinds {
	kinds := &channels.Providers
	out := store.PagingKinds{Receipt: kinds.With("receipt"), Inbox: kinds.With("updates"), Repeat: kinds.With("repeat")}
	for _, e := range kinds.List() {
		out.All = append(out.All, e.Kind)
	}
	return out
}

func channelName(kind domain.ChannelKind) string {
	e, _ := channels.Providers.Lookup(string(kind))
	return e.Name
}
