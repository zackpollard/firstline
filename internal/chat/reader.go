package chat

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/store"
)

// reader is the one long poll of a bot.
type reader struct {
	version string
	stop    context.CancelFunc
	done    chan struct{}
}

func (r reader) close() {
	r.stop()
	<-r.done
}

// Readers polls every bot in use once, for this leadership term. The bus says when a channel
// changed or a link was asked for. The slow pass is for an event that was missed.
func (s *Service) Readers(ctx context.Context) {
	active := map[string]reader{}
	defer s.replies.Wait()
	defer func() {
		for _, r := range active {
			r.close()
		}
	}()
	var changes <-chan domain.Event
	cancel := func() {}
	defer func() { cancel() }()
	for ctx.Err() == nil {
		if changes == nil {
			changes, cancel = s.Bus.Subscribe(core.EventSettingsChanged)
		}
		wait := time.Minute
		if err := s.arrange(ctx, active); err != nil {
			wait = 5 * time.Second
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		case _, open := <-changes:
			if !open {
				changes = nil // fell behind; subscribe again
			}
		}
	}
}

// arrange stops the readers whose rooms changed, and starts the ones that are missing.
func (s *Service) arrange(ctx context.Context, active map[string]reader) error {
	bots, err := s.rooms(ctx)
	if err != nil {
		return err
	}
	for bot, r := range active {
		if r.version != roomVersion(bots[bot]) {
			r.close()
			delete(active, bot)
		}
	}
	for bot, rooms := range bots {
		if _, ok := active[bot]; ok {
			continue
		}
		ctx, stop := context.WithCancel(ctx)
		r := reader{roomVersion(rooms), stop, make(chan struct{})}
		active[bot] = r
		go func() {
			defer close(r.done)
			s.listen(ctx, bot, rooms)
		}()
	}
	return nil
}

func roomVersion(rooms []room) string {
	var v []string
	for _, r := range rooms {
		v = append(v, r.ID, r.ConfigEnc, r.member, r.UserID)
	}
	return hash(v)
}

func (s *Service) listen(ctx context.Context, bot string, rooms []room) {
	for ctx.Err() == nil {
		wait := 2 * time.Second // also after a panic
		s.guard(func() {
			n, err := s.poll(ctx, bot, rooms)
			switch {
			case err != nil:
				wait = max(wait, channels.RetryAfter(err, s.Clock.Now()))
			case n > 0:
				wait = 0
			default:
				wait = 50 * time.Millisecond
			}
		})
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
	}
}

// poll waits for the next updates and carries them out in order.
func (s *Service) poll(ctx context.Context, bot string, rooms []room) (int, error) {
	// Only this request may take a minute. What has to be said goes through rooms[0].app.
	app, err := s.Paging.ChatClient(ctx, rooms[0].Channel, true)
	if err != nil {
		return 0, err
	}
	updates, err := s.read(ctx, bot, app)
	if err != nil {
		for _, r := range rooms {
			if ctx.Err() == nil {
				s.fails(ctx, r, "read", err)
			}
		}
		return 0, err
	}
	for _, r := range rooms {
		s.works(ctx, r, "read")
	}
	for _, u := range updates {
		if err := s.consume(ctx, bot, rooms, u); err != nil {
			return 0, err
		}
	}
	return len(updates), nil
}

func (s *Service) read(ctx context.Context, bot string, app channels.Chat) ([]channels.Incoming, error) {
	cursor, _, err := s.DB.Cursor(ctx, bot)
	if err != nil {
		return nil, err
	}
	if ttl := app.CursorLifetime(); ttl > 0 && s.Clock.Now().Sub(cursor.UpdatedAt) >= ttl {
		cursor.Seq = 0
	}
	return app.Read(ctx, cursor.Seq)
}

// response is what an update is answered with, once its effects are stored.
type response struct {
	room   room
	answer string // to a press, shown for a moment
	post   channels.ChatPost
	// A post about an incident is kept as item, and its buttons work for ttl.
	incident, item string
	ttl            time.Duration
	confirms       string // what a second press was for, in case it's refused
}

// consume carries out one update. Its effects are in the database when this returns, together
// with the place in the queue. What it has to say is sent beside the reader, so a slow chat
// doesn't hold up the next press.
func (s *Service) consume(ctx context.Context, bot string, rooms []room, u channels.Incoming) error {
	out, err := s.carryOut(ctx, bot, rooms, u)
	if err != nil {
		return err
	}
	s.replies.Go(func() {
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		s.guard(func() { s.respond(ctx, rooms[0].app, u, out) })
	})
	return nil
}

func (s *Service) carryOut(ctx context.Context, bot string, rooms []room, u channels.Incoming) (response, error) {
	var out response
	err := s.DB.Tx(ctx, func(ctx context.Context) error {
		ok, err := s.DB.ClaimChatUpdate(ctx, bot, u.ID+1)
		if err != nil || !ok {
			return err
		}
		if code, start := strings.CutPrefix(u.Text, "/start "); start && !u.Forwarded && u.Account != "" && u.Account == u.Recipient && u.CallbackID == "" {
			linked, err := s.DB.FinishLink(ctx, bot, id.Hash(code), u.Account)
			if linked {
				out.room = rooms[0]
				out.post = post{Kind: "notice", PrivateTo: u.Account, Text: "Linked. Save the channel in Firstline to finish."}
			}
			return err
		}
		if ok, err := s.meant(ctx, rooms, u); err != nil || !ok {
			return err
		}
		from, err := s.identify(ctx, rooms, u)
		if err != nil {
			return err
		}
		if len(from.rooms) > 0 {
			out.room = from.rooms[0]
		}
		unknown := from.unknown()
		if u.CallbackID != "" && !ours(u.Token) {
			err := s.acknowledge(ctx, &out, from, u)
			if unknown == nil || !errors.Is(err, domain.ErrForbidden) {
				return err
			}
		}
		if errors.Is(unknown, domain.ErrForbidden) {
			return s.stranger(ctx, &out, bot, rooms[0], from, u)
		}
		if unknown != nil {
			return unknown
		}
		return s.handle(ctx, &out, from, u)
	})
	if errors.Is(err, domain.ErrForbidden) || errors.Is(err, domain.ErrConflict) || errors.Is(err, domain.ErrNotFound) || invalid(err) {
		refused := s.refuse(ctx, out.room, u, err)
		err = s.DB.Tx(ctx, func(ctx context.Context) error {
			if _, err := s.DB.ClaimChatUpdate(ctx, bot, u.ID+1); err != nil || out.confirms == "" {
				return err
			}
			// The confirmation can't stay as it is, or a minute later it would say that nobody pressed it.
			refused.incident = out.incident
			return s.refusedToo(ctx, &refused, u, out.confirms)
		})
		out = refused
	}
	return out, err
}

// ours reports whether a button is one that arm made. The others are those of a page.
func ours(token string) bool { return len(token) == 45 && strings.HasPrefix(token, "b_") }

// meant reports whether an update is for Firstline. In a group, people also talk to each other.
func (s *Service) meant(ctx context.Context, rooms []room, u channels.Incoming) (bool, error) {
	if u.CallbackID != "" || u.ToBot || u.Account == u.Recipient || commandOf(u) != "" {
		return true, nil
	}
	var here []room
	for _, r := range rooms {
		if r.address == u.Recipient {
			if r.account != "" {
				return true, nil
			}
			here = append(here, r)
		}
	}
	_, to, err := s.repliesTo(ctx, here, u)
	return to.Incident != "", err
}

func invalid(err error) bool { _, ok := errors.AsType[*domain.InvalidError](err); return ok }

// sender is who an update is from, and the rooms of the chat it was sent in. A group has a
// room for each person who gets pages there. The sender's own comes first.
type sender struct {
	user  domain.User
	rooms []room
	twice bool // another user has linked the same account
}

// unknown is why nothing can be done as this sender, except for acknowledging a page.
func (f sender) unknown() error {
	if len(f.rooms) == 0 || f.user.ID == "" || f.user.Disabled {
		return domain.ErrForbidden
	}
	if f.twice {
		return domain.Conflict("Two Firstline accounts use this chat account. Switch the channel off for one of them.")
	}
	return nil
}

func (s *Service) identify(ctx context.Context, rooms []room, u channels.Incoming) (sender, error) {
	var from sender
	for _, r := range rooms {
		own := r.member != "" && r.member == u.Account
		here := r.address == u.Recipient && (r.account == "" || r.account == u.Account)
		if r.address == "" || !own && !here {
			continue
		}
		ch, err := s.DB.Channel(ctx, r.ID)
		if errors.Is(err, domain.ErrNotFound) {
			continue
		}
		if err != nil {
			return from, err
		}
		if !ch.Enabled || ch.ConfigEnc != r.ConfigEnc {
			continue
		}
		if own {
			from.twice = from.twice || from.user.ID != "" && from.user.ID != ch.UserID
			if from.user, err = s.DB.User(ctx, ch.UserID); err != nil {
				return from, err
			}
		}
		if here && own {
			from.rooms = slices.Insert(from.rooms, 0, r)
		} else if here {
			from.rooms = append(from.rooms, r)
		}
	}
	return from, nil
}

// stranger answers somebody who isn't linked, in private. From a group that's once a day.
func (s *Service) stranger(ctx context.Context, out *response, bot string, r room, from sender, u channels.Incoming) error {
	out.answer = "You aren’t linked to this chat."
	if len(from.rooms) > 0 && !slices.ContainsFunc(from.rooms, func(r room) bool { return r.member != "" }) {
		out.answer = "Nobody is linked to this group yet, so only Acknowledge works. Link it on the channel’s page."
	}
	if u.Account == "" {
		return nil
	}
	first, err := s.DB.ClaimChatUpdate(ctx, "unlinked:"+id.Hash(bot+":"+u.Account), 1)
	if first {
		s.Log.Info("Unlinked chat account", "app", r.name, "account", id.Hash(u.Account))
	}
	if u.CallbackID == "" && (first || u.Account == u.Recipient) {
		out.room = r
		out.post = post{Kind: "notice", PrivateTo: u.Account, Text: out.answer}
	}
	return err
}

// refuse says why an update didn't count.
func (s *Service) refuse(ctx context.Context, r room, u channels.Incoming, err error) response {
	out := response{room: r, answer: "This button has expired or was already used. Check the latest message."}
	switch {
	case errors.Is(err, domain.ErrNotFound):
		if decision := s.decidedBefore(ctx, r, u); decision != "" {
			out.answer = decision
		}
	case errors.Is(err, domain.ErrForbidden):
		out.answer = "Your account cannot do that here."
	case errors.Is(err, domain.ErrConflict):
		out.answer = "The incident has changed. Check the latest message."
	}
	if conflict, ok := errors.AsType[*domain.ConflictError](err); ok {
		out.answer = conflict.Message
	}
	if u.CallbackID == "" && r.ID != "" {
		out.post = post{Kind: "notice", Reply: u.MessageID, Thread: u.Thread, Text: redact.StoredText(out.answer)}
	}
	return out
}

// decidedBefore tells the owner of a used approval button who was first.
func (s *Service) decidedBefore(ctx context.Context, r room, u channels.Incoming) string {
	if u.CallbackID == "" || r.ID == "" || r.member != u.Account {
		return ""
	}
	for _, r := range r.all() {
		p, _ := s.DB.ChatPostOf(ctx, r.ID, r.rev, u.MessageID)
		call, ok := strings.CutPrefix(p.Item, "call:")
		if !ok {
			continue
		}
		if c, err := s.DB.ToolCall(ctx, call); err == nil && c.DecidedBy != "" {
			return s.decision(ctx, c)
		}
	}
	return ""
}

// respond says what came of an update. A press is answered first, because its button waits.
func (s *Service) respond(ctx context.Context, app channels.Chat, u channels.Incoming, out response) {
	if u.CallbackID != "" && out.answer != "" {
		_ = app.Answer(ctx, u.Update, redact.StoredText(out.answer))
	}
	if out.post.Kind == "" {
		return
	}
	if err := s.reply(ctx, out); err != nil && out.post.PrivateTo == "" {
		s.problem(ctx, out.room, err)
	}
}

func (s *Service) reply(ctx context.Context, out response) error {
	if out.incident == "" {
		_, err := s.write(ctx, out.room, out.post)
		return err
	}
	if out.item == "" {
		out.item = "reply:" + id.New("chat")
	}
	if out.ttl == 0 {
		out.ttl = confirmTime
	}
	defer s.turn(out.room, out.item)()
	err := s.publish(ctx, out.room, out.incident, out.item, out.post, store.ChatPost{}, out.ttl)
	if err != nil && strings.HasPrefix(out.item, "call:") {
		// The confirmation isn't there, so the next refresh may bring back the approval.
		v := store.ChatPost{Channel: out.room.ID, Revision: out.room.rev, Incident: out.incident, Item: out.item, Message: out.post.Message, Thread: out.post.Thread}
		err = errors.Join(err, s.keep(ctx, v, "", nil, 0))
	}
	return err
}
