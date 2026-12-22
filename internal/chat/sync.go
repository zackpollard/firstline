package chat

import (
	"context"
	"errors"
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

// syncRoom brings a room up to date with the database, a few posts at a time.
func (s *Service) syncRoom(ctx context.Context, r room) error {
	for range 6 {
		err := s.syncOne(ctx, r)
		if errors.Is(err, errChanged) {
			return nil // the next pass has the new settings
		}
		if !errors.Is(err, errMore) {
			return err
		}
	}
	return nil
}

// pass is one look at an incident in a room, and at what was posted about it before.
type pass struct {
	*Service
	room     room
	user     domain.User
	incident domain.Incident
	calls    []domain.ToolCall
	posted   map[string]store.ChatPost
}

func (s *Service) syncOne(ctx context.Context, r room) error {
	incidents, err := s.DB.ChatIncidents(ctx, r.ID, r.rev)
	if err != nil {
		return err
	}
	user, err := s.DB.User(ctx, r.UserID)
	if err != nil || user.Disabled {
		return err
	}
	var working *post
	for _, incident := range incidents {
		p := pass{Service: s, room: r, user: user}
		if err := p.load(ctx, incident); err != nil {
			return err
		}
		for _, bring := range []func(context.Context) error{p.pages, p.card, p.topic, p.questions, p.approvals, p.confirmations, p.messages} {
			if err := bring(ctx); err != nil {
				return err
			}
		}
		if working == nil {
			working = p.working(ctx)
		}
	}
	s.draft(ctx, r, working)
	return nil
}

func (p *pass) load(ctx context.Context, incident string) (err error) {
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
	list, err := s.DB.ChatPosts(ctx, r.ID, r.rev)
	posts := map[string]store.ChatPost{}
	for _, v := range list {
		if v.Incident == incident {
			posts[v.Item] = v
		}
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
		p.problem(ctx, p.room, err)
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
	if card.Thread == 0 {
		v.Reply = card.Message
	}
	return v
}

// pages keeps the button of each page in step: who acknowledged it, and where its topic is.
func (p *pass) pages(ctx context.Context) error {
	if !p.room.app.Features().Edit {
		return nil
	}
	acks, err := p.DB.ChatAcks(ctx, p.room.ID, p.room.rev, p.incident.ID)
	if err != nil {
		return err
	}
	for _, a := range acks {
		v, ok := p.page(ctx, a)
		item := "page:" + a.ID
		if !ok || p.posted[item].Fingerprint == fingerprint(v) {
			continue
		}
		if _, err = p.write(ctx, p.room, v); err != nil && !errors.Is(err, channels.StatusError(400)) {
			return err
		}
		saved := store.ChatPost{Channel: p.room.ID, Revision: p.room.rev, Incident: p.incident.ID, Item: item, Message: v.Message, Fingerprint: fingerprint(v)}
		if err = p.DB.SaveChatPost(ctx, saved, "", nil, 0); err != nil {
			return err
		}
	}
	return nil
}

func (p *pass) page(ctx context.Context, a store.ChatAck) (post, bool) {
	i, thread := p.incident, p.posted["card"].Thread
	message, err := strconv.ParseInt(a.Message, 10, 64)
	if err != nil || message == 0 {
		return post{}, false
	}
	v := post{Kind: "ack", Message: message, Title: redact.StoredText(a.Title), Text: redact.StoredText(a.Body), Since: i.ActiveSince, State: channels.State{Severity: string(i.Severity), Status: string(i.Status)}}
	if a.By != "" {
		v.Buttons = []button{{Label: "Acknowledged by " + redact.StoredText(p.person(ctx, a.By)), Done: true}}
	} else if a.Status == "active" || a.Status == "exhausted" {
		if thread == 0 || p.room.account == "" || p.Paging == nil {
			return post{}, false // it still has the buttons it was sent with
		}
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
	if !p.user.Role.Can(domain.RoleResponder) {
		v.Buttons = slices.DeleteFunc(v.Buttons, func(b button) bool { return b.Value != "" })
	}
	v.Thread = p.posted["card"].Thread
	if v.Thread == 0 {
		v.Thread = p.posted["topic"].Thread
	}
	topics, _ := p.room.app.Preferences()
	if p.posted["card"].Message == 0 && v.Thread == 0 && topics && p.room.app.Features().Threads && p.incident.Status.Open() {
		thread, err := p.write(ctx, p.room, post{Kind: "topic", Title: redact.StoredText(v.Title)})
		if err != nil {
			if !errors.Is(err, channels.StatusError(400)) && !errors.Is(err, channels.StatusError(403)) {
				return err
			}
			p.problem(ctx, p.room, err) // and the card goes in the chat itself
		}
		v.Thread = thread
	}
	if v.Thread != 0 && p.posted["topic"].Thread == 0 {
		if err := p.saveTopic(ctx, v.Thread, ""); err != nil {
			return err
		}
	}
	return p.send(ctx, "card", v)
}

func (p *pass) saveTopic(ctx context.Context, thread int64, fingerprint string) error {
	v := store.ChatPost{Channel: p.room.ID, Revision: p.room.rev, Incident: p.incident.ID, Item: "topic", Thread: thread, Fingerprint: fingerprint}
	p.posted["topic"] = v
	return p.DB.SaveChatPost(ctx, v, "", nil, 0)
}

// topic keeps the name and the icon of the incident's topic.
func (p *pass) topic(ctx context.Context) error {
	editor, ok := p.room.app.(channels.TopicEditor)
	thread := p.posted["topic"].Thread
	if !ok || thread == 0 {
		return nil
	}
	title := redact.StoredText(titleOf(p.incident))
	state := hash([]string{title, string(p.incident.Status)})
	if p.posted["topic"].Fingerprint == state {
		return nil
	}
	if err := editor.UpdateTopic(ctx, thread, title, string(p.incident.Status)); err != nil {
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
		if m.Direction != domain.FromAgent || m.Kind != domain.MessageText || m.Body == "" || m.CreatedAt.Before(p.incident.ActiveSince) || p.posted["text:"+m.ID].Message != 0 {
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
	if thread == 0 { // so it has to say which incident
		doing = titleOf(p.incident) + ": " + doing
	}
	return &post{Kind: "draft", Message: p.incident.Number, Thread: thread, Thinking: doing + "…"}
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
