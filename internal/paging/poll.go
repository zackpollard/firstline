package paging

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/paging/channels"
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
		switch {
		case d.ChannelKind == domain.ChannelPushover:
			jobs = append(jobs, func() error { return s.askPushover(ctx, d) })
		case !looked[*d.ChannelID]:
			looked[*d.ChannelID] = true
			jobs = append(jobs, func() error { return s.askTelegram(ctx, *d.ChannelID) })
		}
	}
	return parallel(jobs)
}

func (s *Service) channel(ctx context.Context, channelID string) (channels.Channel, error) {
	ch, err := s.d.Store.Channel(ctx, channelID)
	if err != nil {
		return nil, err
	}
	return s.provider(ctx, ch, "")
}

func (s *Service) askPushover(ctx context.Context, d domain.PageDelivery) error {
	now := s.d.Clock.Now()
	if !s.polls.start(d.ID, now) {
		return nil
	}
	defer s.polls.done(d.ID)
	provider, err := s.channel(ctx, *d.ChannelID)
	if err != nil {
		return err
	}
	ack, err := provider.(channels.Pushover).Poll(ctx, d.ProviderRef)
	switch {
	case channels.Refused(err):
		s.d.Log.Warn("Pushover won't say whether a page was acknowledged. Its link still works", "delivery", d.ID, "error", err)
		return s.d.Store.ClearPageRef(ctx, d)
	case err != nil:
		s.d.Log.Warn("Could not check a Pushover receipt", "delivery", d.ID, "error", err)
		return nil
	case ack:
		if _, err = s.Ack(ctx, d.PageID, d.UserID, "Pushover"); !obsolete(err) {
			return err
		}
	case repeatsOver(d, now):
		// The phone no longer offers to acknowledge it, so that was the last look.
		return s.d.Store.ClearPageRef(ctx, d)
	}
	return nil
}

// repeatsOver reports whether Pushover has stopped repeating a page by itself.
func repeatsOver(d domain.PageDelivery, now time.Time) bool {
	return d.SentAt != nil && now.Sub(*d.SentAt) >= channels.PushoverRepeats
}

func obsolete(err error) bool {
	return errors.Is(err, domain.ErrConflict) || errors.Is(err, domain.ErrNotFound) || errors.Is(err, domain.ErrForbidden)
}

// askTelegram fetches the button presses of a channel's bot. Channels that share a
// bot share its updates, so only the first of them asks.
func (s *Service) askTelegram(ctx context.Context, channelID string) error {
	provider, err := s.channel(ctx, channelID)
	if err != nil {
		return err
	}
	bot := provider.(channels.Telegram)
	key := "telegram:" + id.Hash(bot.Token)
	if !s.polls.start(key, s.d.Clock.Now()) {
		return nil
	}
	defer s.polls.done(key)
	cursor, _, err := s.d.Store.Cursor(ctx, key)
	if err != nil {
		return err
	}
	offset := cursor.Seq
	if s.d.Clock.Now().Sub(cursor.UpdatedAt) > 24*time.Hour {
		// After a week without updates Telegram numbers the next from a random place,
		// and drops any below the offset. It keeps none for longer than a day.
		offset = 0
	}
	updates, err := bot.Updates(ctx, offset)
	if err != nil {
		s.d.Log.Warn("Could not check Telegram acknowledgements", "error", err)
		return nil
	}
	for _, u := range updates {
		if u.ID < offset {
			continue
		}
		if err = s.consumeUpdate(ctx, key, bot, u); err != nil {
			return err
		}
		offset = u.ID + 1
	}
	return nil
}

// Advance the bot's cursor in the same commit as the acknowledgement. A
// rejected press also consumes its update, without touching the page.
func (s *Service) consumeUpdate(ctx context.Context, key string, bot channels.Telegram, u channels.Update) error {
	var confirmed *channels.Telegram
	err := s.d.Store.Tx(ctx, func(ctx context.Context) error {
		if u.Callback.ID != "" && u.Callback.Data != "" {
			t, d, err := s.button(ctx, bot, u)
			if err != nil && !obsolete(err) {
				return err
			}
			if err == nil {
				if _, err = s.Ack(ctx, d.PageID, d.UserID, "Telegram"); err != nil {
					return err
				}
				confirmed = &t
			}
		}
		return s.d.Store.SetCursor(ctx, key, u.ID+1)
	})
	if obsolete(err) {
		if err = s.d.Store.SetCursor(ctx, key, u.ID+1); err != nil {
			return err
		}
		if err = bot.Answer(ctx, u, "This didn't count. The page may have ended, so check the incident room."); err != nil {
			s.d.Log.Warn("Could not answer a late Telegram button press", "error", err)
		}
		return nil
	}
	if err != nil {
		return err
	}
	if confirmed != nil {
		if err = confirmed.Confirm(ctx, u); err != nil {
			s.d.Log.Warn("Could not confirm the Telegram button press", "error", err)
		}
	}
	return nil
}

func (s *Service) button(ctx context.Context, bot channels.Telegram, u channels.Update) (channels.Telegram, domain.PageDelivery, error) {
	d, err := s.d.Store.DeliveryByAckHash(ctx, id.Hash(u.Callback.Data))
	if err != nil {
		return channels.Telegram{}, d, err
	}
	if d.ChannelID == nil || d.ChannelKind != domain.ChannelTelegram {
		return channels.Telegram{}, d, domain.ErrForbidden
	}
	ch, err := s.d.Store.Channel(ctx, *d.ChannelID)
	if err != nil {
		return channels.Telegram{}, d, err
	}
	provider, err := s.provider(ctx, ch, "")
	if err != nil {
		return channels.Telegram{}, d, err
	}
	t, ok := provider.(channels.Telegram)
	if !ok || bot.Token != t.Token || t.ChatID != strconv.FormatInt(u.Callback.Message.Chat.ID, 10) {
		return t, d, domain.ErrForbidden
	}
	return t, d, nil
}

func (s *Service) cancelRepeats(ctx context.Context) error {
	list, err := s.d.Store.PageRepeats(ctx)
	if err != nil {
		return err
	}
	var jobs []func() error
	for _, d := range list {
		jobs = append(jobs, func() error {
			switch {
			case repeatsOver(d, s.d.Clock.Now()):
			case d.ChannelID == nil:
				s.d.Log.Warn("Cannot stop Pushover repeats after channel deletion", "delivery", d.ID)
			default:
				err := s.cancelReceipt(ctx, d)
				if channels.Refused(err) {
					s.d.Log.Warn("Pushover refused to stop repeating a page. It stops by itself within the hour", "delivery", d.ID, "error", err)
				} else if err != nil {
					s.d.Log.Warn("Could not stop Pushover repeats", "delivery", d.ID, "error", err)
					return nil
				}
			}
			return s.d.Store.ClearPageRef(ctx, d)
		})
	}
	return parallel(jobs)
}

func (s *Service) cancelReceipt(ctx context.Context, d domain.PageDelivery) error {
	provider, err := s.channel(ctx, *d.ChannelID)
	if err != nil {
		return err
	}
	return provider.(channels.Pushover).Cancel(ctx, d.ProviderRef)
}
