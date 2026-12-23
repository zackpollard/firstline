package chat

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/store"
)

// errMore means that something was posted, so the room has to be looked at again.
var errMore = errors.New("more room updates")

// syncRooms brings the rooms of one chat up to date with the database, a few posts at a time. It
// reports whether there are more to come.
func (s *Service) syncRooms(ctx context.Context, rooms []room) (more bool, err error) {
	for range 6 {
		err := s.syncOne(ctx, rooms)
		if errors.Is(err, errChanged) {
			return false, nil // the next pass has the new settings
		}
		if !errors.Is(err, errMore) {
			return false, err
		}
	}
	return true, nil
}

// pass is one look at an incident in a room, and at what was posted about it before.
type pass struct {
	*Service
	// room is the one that posts. In a group that several people share, the others only have their
	// own pages.
	room     room
	responds bool // somebody the chat belongs to may do more than look
	incident domain.Incident
	calls    []domain.ToolCall
	posted   map[string]store.ChatPost
}

func (s *Service) syncOne(ctx context.Context, rooms []room) error {
	first := map[string]room{} // by incident, the room that gets it
	responds := false
	for _, r := range rooms {
		user, err := s.DB.User(ctx, r.UserID)
		if err != nil {
			return err
		}
		if err := s.DB.FollowChat(ctx, r.ID, r.rev, r.app.Preferences().EveryIncident && user.Role.Can(domain.RoleViewer)); err != nil {
			return err
		}
		list, err := s.DB.ChatIncidents(ctx, r.ID, r.rev)
		if err != nil {
			return err
		}
		responds = responds || user.Role.Can(domain.RoleResponder)
		for _, incident := range list {
			if _, ok := first[incident]; !ok {
				first[incident] = r
			}
		}
	}
	incidents := slices.Sorted(maps.Keys(first))
	slices.Reverse(incidents) // newest first
	var passes []*pass
	var working *post
	for _, incident := range incidents {
		p := &pass{Service: s, responds: responds}
		if err := p.load(ctx, rooms, first[incident], incident); err != nil {
			return err
		}
		for _, bring := range []func(context.Context) error{p.card, p.pin, p.topic, p.questions, p.approvals, p.confirmations, p.messages} {
			if err := bring(ctx); err != nil {
				return err
			}
		}
		if working == nil {
			working = p.working(ctx)
		}
		passes = append(passes, p)
	}
	// There can be many pages, and nobody waits for what they say now.
	for _, p := range passes {
		for _, r := range rooms {
			if err := p.pages(ctx, r); err != nil {
				return err
			}
		}
	}
	s.draft(ctx, rooms[0], working)
	return nil
}

func (p *pass) load(ctx context.Context, rooms []room, first room, incident string) (err error) {
	p.room = first
	if len(rooms) > 1 {
		order, err := p.DB.ChatOrder(ctx, p.room.rev, incident)
		if err != nil {
			return err
		}
		for _, channel := range slices.Backward(order) {
			if n := slices.IndexFunc(rooms, func(r room) bool { return r.ID == channel }); n >= 0 {
				p.room = rooms[n]
			}
		}
	}
	if p.incident, err = p.DB.Incident(ctx, incident); err != nil {
		return err
	}
	if p.calls, err = p.DB.IncidentToolCalls(ctx, incident); err != nil {
		return err
	}
	p.posted, err = p.postsOf(ctx, p.room, incident)
	return err
}

func (s *Service) postsOf(ctx context.Context, r room, incident string) (map[string]store.ChatPost, error) {
	list, err := s.DB.IncidentPosts(ctx, r.ID, r.rev, incident)
	posts := map[string]store.ChatPost{}
	for _, v := range list {
		posts[v.Item] = v
	}
	return posts, err
}

// send posts an item if it isn't there yet, or says something else now.
func (p *pass) send(ctx context.Context, item string, v post) error {
	defer p.turn(p.room, item)()
	if v.Kind == "approval" {
		// A press may have come in since the pass began, and its confirmation stays for a while.
		posted, err := p.postsOf(ctx, p.room, p.incident.ID)
		if err != nil || p.confirms(posted[item].Fingerprint) && len(v.Buttons) == 2 {
			return err
		}
		p.posted = posted
	}
	if v.Kind == "confirmation" {
		posted, err := p.postsOf(ctx, p.room, p.incident.ID)
		if err != nil || !strings.HasPrefix(posted[item].Fingerprint, "confirm:") { // somebody pressed it just in time
			return err
		}
	}
	if p.posted[item].Fingerprint == fingerprint(v) {
		return nil
	}
	if err := p.publish(ctx, p.room, p.incident.ID, item, v, p.posted[item], keepTime); err != nil {
		return p.failed(ctx, err)
	}
	return errMore
}

// failed decides what a failure means for the rest of the room. One post that's refused, or one
// topic that somebody deleted, must not hold up everything after it.
func (p *pass) failed(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, channels.ErrNoThread):
		if err := p.DB.ForgetThread(ctx, p.room.ID, p.room.rev, p.incident.ID); err != nil {
			return err
		}
		return errMore
	case errors.Is(err, channels.StatusError(400)):
		p.problem(ctx, p.room, err)
		return nil
	}
	return err
}

// place puts a post in the incident's topic, or under its card.
func (p *pass) place(v post) post {
	card := p.posted["card"]
	v.Thread = card.Thread
	if card.Thread == "" {
		v.Reply = card.Message
	}
	return v
}

// pages keeps each page of a room in step: who acknowledged it, where its topic is, and whether
// it still waits for somebody.
func (p *pass) pages(ctx context.Context, r room) error {
	if !r.app.Features().Edit {
		return nil
	}
	acks, err := p.DB.ChatAcks(ctx, r.ID, r.rev, p.incident.ID)
	if err != nil || len(acks) == 0 {
		return err
	}
	posted := p.posted
	if r.ID != p.room.ID {
		if posted, err = p.postsOf(ctx, r, p.incident.ID); err != nil {
			return err
		}
	}
	for _, a := range acks {
		v, ok := p.page(ctx, r, a)
		item := "page:" + a.ID
		if !ok || posted[item].Fingerprint == fingerprint(v) {
			continue
		}
		if _, err = p.write(ctx, r, v); err != nil && !errors.Is(err, channels.StatusError(400)) {
			return err
		}
		saved := store.ChatPost{Channel: r.ID, Revision: r.rev, Incident: p.incident.ID, Item: item, Message: v.Message, Fingerprint: fingerprint(v)}
		if err = p.keep(ctx, saved, "", nil, 0); err != nil {
			return err
		}
		return errMore
	}
	return nil
}

func (p *pass) page(ctx context.Context, r room, a store.ChatAck) (post, bool) {
	i, thread := p.incident, p.posted["card"].Thread
	v := post{Kind: "ack", Message: a.Message, Title: redact.StoredText(a.Title), Text: redact.StoredText(a.Body), Since: i.ActiveSince, State: channels.State{Severity: string(i.Severity)}}
	if a.By != "" {
		v.Buttons = []button{{Label: "Acknowledged by " + redact.StoredText(p.person(ctx, a.By)), Done: true}}
	}
	switch {
	case i.ResolvedAt != nil:
		v.State.Status = string(i.Status)
		v.Text, v.Body = "", []block{{Text: "Resolved at ", Spans: []span{{At: *i.ResolvedAt, Text: "."}}}}
	case a.By != "":
	case a.Over:
		v.Text = "This no longer waits for you."
	case thread == "" || r.account == "" || p.Paging == nil:
		return post{}, false // it still has the buttons it was sent with
	default:
		v.Buttons = []button{{Label: "Acknowledge", Style: "primary", Value: p.Paging.PageButton(a.ID)}}
	}
	if p.URL != nil {
		v.Buttons = append(v.Buttons, button{Label: "Open", Thread: thread, URL: p.console(i.Number)})
	}
	return v, true
}

func (p *pass) card(ctx context.Context) error {
	v := p.overview(ctx)
	if err := p.after(ctx, &v); err != nil {
		return err
	}
	if !p.room.fits(v.Plain()) { // what's folded is in the console too, and what's asked comes last
		v.Body = slices.DeleteFunc(v.Body, func(b block) bool { return b.Kind == "fold" })
	}
	if !p.responds {
		v.Buttons = slices.DeleteFunc(v.Buttons, func(b button) bool { return b.Value != "" })
	}
	v.Thread = p.posted["card"].Thread
	if v.Thread == "" {
		v.Thread = p.posted["topic"].Thread
	}
	if p.posted["card"].Message == "" && v.Thread == "" && p.room.app.Preferences().Topics && p.room.app.Features().Threads && p.incident.Status.Open() {
		thread, err := p.write(ctx, p.room, post{Kind: "topic", Title: redact.StoredText(v.Title)})
		if err != nil {
			if !errors.Is(err, channels.StatusError(400)) && !errors.Is(err, channels.StatusError(403)) {
				return err
			}
			p.problem(ctx, p.room, err) // and the card goes in the chat itself
		}
		v.Thread = thread
	}
	if v.Thread != "" && p.posted["topic"].Thread == "" {
		if err := p.saveTopic(ctx, v.Thread, ""); err != nil {
			return err
		}
	}
	return p.send(ctx, "card", v)
}

func (p *pass) saveTopic(ctx context.Context, thread, fingerprint string) error {
	v := store.ChatPost{Channel: p.room.ID, Revision: p.room.rev, Incident: p.incident.ID, Item: "topic", Thread: thread, Fingerprint: fingerprint}
	p.posted["topic"] = v
	return p.keep(ctx, v, "", nil, 0)
}

// pin keeps the card of an open incident at the top of the chat.
func (p *pass) pin(ctx context.Context) error {
	card := p.posted["card"].Message
	if card == "" || !p.room.app.Features().Edit {
		return nil
	}
	const pinned = "open:"
	kind, state, before := "pin", pinned+card, p.posted["pin"].Fingerprint
	if !p.incident.Status.Open() {
		old, was := strings.CutPrefix(before, pinned)
		if !was {
			return nil
		}
		kind, card, state = "unpin", old, "closed:"+old
	}
	if before == state {
		return nil
	}
	_, err := p.write(ctx, p.room, post{Kind: kind, Message: card})
	switch {
	case err == nil, kind == "unpin" && channels.Refused(err): // it isn't pinned any more
	case channels.Refused(err):
		p.problem(ctx, p.room, err) // asking for it again and again won't help
	default:
		return err
	}
	return p.keep(ctx, store.ChatPost{Channel: p.room.ID, Revision: p.room.rev, Incident: p.incident.ID, Item: "pin", Fingerprint: state}, "", nil, 0)
}

// topic keeps the name and the icon of the incident's topic.
func (p *pass) topic(ctx context.Context) error {
	editor, ok := p.room.app.(channels.TopicEditor)
	thread := p.posted["topic"].Thread
	if !ok || thread == "" {
		return nil
	}
	title := redact.StoredText(titleOf(p.incident))
	state := hash([]string{title, string(p.incident.Status)})
	if p.posted["topic"].Fingerprint == state {
		return nil
	}
	if err := editor.UpdateTopic(ctx, thread, title, string(p.incident.Status)); err != nil {
		if errors.Is(err, channels.StatusError(429)) {
			return nil // the name can wait, and the rest needn't wait for it
		}
		if errors.Is(err, channels.ErrNoThread) || !errors.Is(err, channels.StatusError(400)) && !errors.Is(err, channels.StatusError(403)) {
			return p.failed(ctx, err)
		}
		p.problem(ctx, p.room, err) // the name isn't worth asking for again and again
	}
	return p.saveTopic(ctx, thread, state)
}

// confirmations takes the button off the ones that nobody pressed in time.
func (p *pass) confirmations(ctx context.Context) error {
	if !p.room.app.Features().Edit {
		return nil
	}
	for item, v := range p.posted {
		verb, ok := strings.CutPrefix(item, "confirm:")
		if !ok || !strings.HasPrefix(v.Fingerprint, "confirm:") || p.confirms(v.Fingerprint) {
			continue
		}
		verb, _, _ = strings.Cut(verb, ":")
		late := confirmation(verb, p.incident)
		late.Text, late.Buttons = "Nobody confirmed this within a minute, so nothing changed.", nil
		if err := p.send(ctx, item, late); err != nil {
			return err
		}
	}
	return nil
}

// messages passes on what the responder says. It never changes, so once is enough, even if the
// topic it was said in is gone.
func (p *pass) messages(ctx context.Context) error {
	list, err := p.DB.Messages(ctx, p.incident.ID, 0, 10000)
	if err != nil {
		return err
	}
	for _, m := range list {
		if m.Direction != domain.FromAgent || m.Kind != domain.MessageText || m.Body == "" || m.CreatedAt.Before(p.incident.ActiveSince) || p.posted["text:"+m.ID].Message != "" {
			continue
		}
		if err := p.send(ctx, "text:"+m.ID, p.place(formatted(m.Body))); err != nil {
			return err
		}
	}
	return nil
}

// working is the draft that says what the responder does right now.
func (p *pass) working(ctx context.Context) *post {
	if p.room.account == "" || !p.room.app.Features().Drafts || !p.incident.Status.Open() || !p.Ready(ctx) {
		return nil
	}
	if run, err := p.DB.LiveRun(ctx, p.incident.ID); err != nil || run.Status != domain.RunWorking {
		return nil
	}
	doing := p.activity(ctx)
	if doing == "" {
		doing = "Checking the incident"
	}
	thread := p.posted["card"].Thread
	if thread == "" { // so it has to say which incident
		doing = redact.StoredText(titleOf(p.incident)) + ": " + doing
	}
	return &post{Kind: "draft", Message: strconv.FormatInt(p.incident.Number, 10), Thread: thread, Thinking: doing + "…"}
}

// shown is a draft on show, and since when.
type shown struct {
	what string
	at   time.Time
}

// draft shows work in progress. Telegram keeps a draft for 30 seconds, or until the bot says
// something, and a pass comes at least every 18. So one that says the same is left alone for
// ten. Nothing is lost when it fails, because a draft is never the only place for something.
func (s *Service) draft(ctx context.Context, r room, v *post) {
	if v == nil {
		s.drafts.Delete(r.ID)
		return
	}
	now, what := s.Clock.Now(), hash(v)
	if before, ok := s.drafts.Load(r.ID); ok && before.(shown).what == what && now.Sub(before.(shown).at) < 10*time.Second {
		return
	}
	if _, err := s.write(ctx, r, *v); err == nil {
		s.drafts.Store(r.ID, shown{what, now})
	}
}
