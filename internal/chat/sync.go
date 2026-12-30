package chat

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/paging"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/store"
)

// errMore means that something was posted, so the room has to be looked at again.
var errMore = errors.New("more room updates")

// syncRooms brings the rooms of one chat up to date with the database, a few posts at a time. It
// reports whether there are more to come. If time runs out, that's only so when something was posted:
// a chat that refuses everything, or doesn't answer, is left alone until the next look.
func (s *Service) syncRooms(ctx context.Context, rooms []room) (more bool, err error) {
	for n := range 6 {
		err := s.syncOne(ctx, rooms, n == 2)
		if errors.Is(err, errChanged) {
			return false, nil // the next pass has the new settings
		}
		if !errors.Is(err, errMore) {
			return n > 0 && ctx.Err() != nil, err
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
	needs    store.Needs
	incident domain.Incident
	calls    []domain.ToolCall
	posted   map[string]store.ChatPost
	// suggested are the rules that the responder suggested, the oldest first.
	suggested []core.SuggestedRule
	late      error // why something couldn't be changed or started yet that the rest needn't wait for
}

// followed is an incident that a chat shows, and the first of its rooms that does.
type followed struct {
	store.ChatIncident
	room room
}

// syncOne makes one post, or finds that there's nothing more to say. What waits for somebody goes
// first, then what somebody was paged for, and whatever needs nobody takes turns after that. It gets
// a share of the posts too, as long as nothing waits.
func (s *Service) syncOne(ctx context.Context, rooms []room, share bool) error {
	list, responds, err := s.follow(ctx, rooms)
	if err != nil {
		return err
	}
	needed, silent := list, []followed(nil)
	if n := slices.IndexFunc(list, func(f followed) bool { return f.Needs == store.NeedsNobody }); n >= 0 {
		needed, silent = list[:n], s.turns(rooms[0].key(), list[n:])
	}
	groups := [][]followed{needed, silent}
	if share && len(needed) > 0 && needed[0].Needs != store.NeedsAnswer {
		slices.Reverse(groups)
	}
	looks := map[string]*pass{}
	for _, group := range groups {
		for _, f := range group {
			p := &pass{Service: s, responds: responds, needs: f.Needs}
			if err := p.load(ctx, rooms, f); err != nil {
				return err
			}
			for _, bring := range []func(context.Context) error{p.card, p.branch, p.pin, p.topic, p.questions, p.approvals, p.confirmations, p.messages} {
				if err := bring(ctx); err != nil {
					if ctx.Err() == nil { // or it was cut off before it had its turn
						p.hadTurn()
					}
					return err
				}
			}
			looks[f.ID] = p
		}
		// There can be many pages, and nobody waits for what they say now.
		for _, f := range group {
			for _, r := range rooms {
				if err := looks[f.ID].pages(ctx, r); err != nil {
					return err
				}
			}
		}
	}
	for _, f := range list { // nobody is needed for a suggested rule, so it waits until all else is said
		if err := looks[f.ID].rules(ctx); err != nil {
			return err
		}
	}
	var working *post
	for _, f := range list {
		if working = looks[f.ID].working(ctx); working != nil {
			break
		}
	}
	s.draft(ctx, rooms[0], working)
	for _, f := range list {
		if err := looks[f.ID].late; err != nil {
			return err
		}
	}
	return nil
}

// follow lists what a chat shows, by what's needed and then the newest first. It also reports whether
// anybody there may do more than look.
func (s *Service) follow(ctx context.Context, rooms []room) (list []followed, responds bool, err error) {
	seen := map[string]bool{}
	for _, r := range rooms {
		user, err := s.DB.User(ctx, r.UserID)
		if err != nil {
			return nil, false, err
		}
		responds = responds || user.Role.Can(domain.RoleResponder)
		if err := s.DB.FollowChat(ctx, r.Channel, r.rev, r.app.Preferences().EveryIncident && user.Role.Can(domain.RoleViewer)); err != nil {
			return nil, false, err
		}
		incidents, err := s.DB.ChatIncidents(ctx, r.ID, r.rev)
		if err != nil {
			return nil, false, err
		}
		for _, i := range incidents {
			if !seen[i.ID] {
				seen[i.ID] = true
				list = append(list, followed{i, r})
			}
		}
	}
	slices.SortFunc(list, func(a, b followed) int {
		return cmp.Or(cmp.Compare(b.Needs, a.Needs), strings.Compare(b.ID, a.ID))
	})
	return list, responds, nil
}

// hadTurn notes that an incident which needs nobody had its turn, whatever came of it.
func (p *pass) hadTurn() {
	if p.needs == store.NeedsNobody {
		p.Service.served.Store(p.room.key(), p.incident.ID)
	}
}

// turns starts after the incident that had the last turn, so a few busy ones, or one that's refused
// each time, don't keep the others from being shown.
func (s *Service) turns(chat string, list []followed) []followed {
	last, ok := s.served.Load(chat)
	if !ok {
		return list
	}
	n := slices.IndexFunc(list, func(f followed) bool { return f.ID < last.(string) })
	if n < 0 {
		return list
	}
	return slices.Concat(list[n:], list[:n])
}

func (p *pass) load(ctx context.Context, rooms []room, f followed) (err error) {
	incident := f.ID
	p.room = f.room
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
	if p.incident.MergedInto == nil && slices.ContainsFunc(p.calls, isSuggestion) {
		if p.suggested, err = p.suggestions(ctx, incident); err != nil {
			return err
		}
	}
	p.posted, err = p.postsOf(ctx, p.room, incident)
	return err
}

// ask sends a question or an approval. While it's new it makes a sound for whoever deals with the
// incident, because no page tells them. That they heard it is only kept once it's there: without that
// somebody is paged after all.
func (p *pass) ask(ctx context.Context, item, ref string, v post) error {
	if p.Paging != nil && p.posted[item].Message == "" {
		channel, err := p.Paging.Attended(ctx, p.incident.ID, ref)
		if err != nil {
			return err
		}
		for _, r := range p.room.all() {
			if channel == "" || r.ID != channel {
				continue
			}
			if v.Loud = true; r.account == "" {
				v.For = r.member
			}
		}
	}
	err := p.send(ctx, item, v)
	if v.Loud && errors.Is(err, errMore) { // which can also mean that its thread was gone
		if there, err := p.DB.ChatHas(ctx, p.room.rev, p.incident.ID, item); err != nil || !there {
			return cmp.Or(err, errMore)
		}
		heard := store.ChatPost{Channel: p.room.ID, Revision: p.room.rev, Incident: p.incident.ID, Item: paging.Heard(ref), Message: item}
		if err := p.keep(ctx, heard, "", nil, 0); err != nil {
			return err
		}
	}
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
		if p.room.app.Features().Edit && p.posted[item].Message != "" && p.waits(err) {
			return nil
		}
		return p.failed(ctx, err)
	}
	return errMore
}

// waits reports whether a message that's there already can't be changed yet, or a thread can't be
// started yet, and remembers that. An app can limit either by itself, and what's asked now can't wait
// for it.
func (p *pass) waits(err error) bool {
	if !errors.Is(err, channels.StatusError(429)) {
		return false
	}
	p.late = err
	return true
}

// failed decides what a failure means for the rest of the room. One post that's refused, or one
// topic that somebody deleted, must not hold up everything after it.
func (p *pass) failed(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, channels.ErrNoThread) && p.room.app.Features().Under && p.thread() != "": // the card isn't in it
		return cmp.Or(p.DB.ForgetPosts(ctx, p.room.ID, p.room.rev, p.incident.ID, p.thread()), errMore)
	case errors.Is(err, channels.ErrNoThread), errors.Is(err, errNoCard):
		return cmp.Or(p.DB.ForgetThread(ctx, p.room.ID, p.room.rev, p.incident.ID), errMore)
	case errors.Is(err, channels.StatusError(400)):
		p.problem(ctx, p.room, err)
		p.hadTurn()
		return nil
	}
	return err
}

// thread is the incident's own, if it has one.
func (p *pass) thread() string {
	if p.room.app.Features().Under {
		return p.posted["topic"].Thread
	}
	return p.posted["card"].Thread
}

// place puts a post in the incident's topic, or under its card.
func (p *pass) place(v post) post {
	v.Thread = p.thread()
	if v.Thread == "" {
		v.Reply = p.posted["card"].Message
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
		if _, err = p.write(ctx, r, v); p.waits(err) {
			continue
		} else if err != nil && !errors.Is(err, channels.StatusError(400)) {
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
	i, thread := p.incident, p.thread()
	if i.MergedInto != nil {
		v := p.merged(i.MergedInto.Number)
		v.Kind, v.Message = "ack", a.Message
		return v, true
	}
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

// dropFolds replaces a fold that says "N more" with one line that says where the rest are, and
// drops the other folds, which the console has too.
func dropFolds(body []block) []block {
	out := make([]block, 0, len(body))
	for _, b := range body {
		if b.Kind != "fold" {
			out = append(out, b)
			continue
		}
		if n, ok := strings.CutSuffix(b.Summary, " more"); ok && n != "" {
			out = append(out, block{Text: b.Summary + " in the console"})
		}
	}
	return out
}

func (p *pass) card(ctx context.Context) error {
	v, notes, at := p.overview(ctx)
	if p.incident.MergedInto == nil {
		if err := p.after(ctx, &v); err != nil {
			return err
		}
		p.rulesOnCard(ctx, &v)
	}
	// A card that's too long drops the owner's notes first, then what's folded, which is in the
	// console too — but the notes come back when the folds are gone, if they fit then. In place
	// of a dropped "N more" stands one line that says where the rest are. What's asked stays.
	full := v
	full.Body = slices.Insert(slices.Clone(v.Body), at, notes...)
	// withoutFoldsWithNotes has the folds gone but the owner's notes back; withoutFolds has
	// neither. dropFolds works on the body the notes are already in, so their place is kept.
	withoutFoldsWithNotes := full
	withoutFoldsWithNotes.Body = dropFolds(full.Body)
	withoutFolds := v
	withoutFolds.Body = dropFolds(v.Body)
	switch {
	case p.room.fits(full.Plain()):
		v = full
	case p.room.fits(v.Plain()):
		// without the notes
	case p.room.fits(withoutFoldsWithNotes.Plain()):
		v = withoutFoldsWithNotes
	default:
		v = withoutFolds
	}
	if !p.responds {
		v.Buttons = slices.DeleteFunc(v.Buttons, func(b button) bool { return b.Value != "" })
	}
	if p.room.app.Features().Under {
		return p.send(ctx, "card", v)
	}
	v.Thread = p.posted["card"].Thread
	if v.Thread == "" {
		v.Thread = p.posted["topic"].Thread
	}
	if p.posted["card"].Message == "" && v.Thread == "" && p.room.app.Preferences().Topics && p.room.app.Features().Threads && p.incident.Status.Open() {
		thread, err := p.write(ctx, p.room, post{Kind: "topic", Title: redact.StoredText(v.Title), Idle: p.needs == store.NeedsNobody})
		if p.waits(err) {
			return nil // what's asked needn't wait for the topic, and says which incident it's about
		}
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

// branch starts the incident's thread from its card, where an app does it that way round. One that's
// refused isn't asked for again, and the rest then replies to the card.
func (p *pass) branch(ctx context.Context) error {
	f, card := p.room.app.Features(), p.posted["card"].Message
	if _, tried := p.posted["topic"]; tried || card == "" || !f.Under || !f.Threads || !p.room.app.Preferences().Topics || !p.incident.Status.Open() {
		return nil
	}
	thread, err := p.write(ctx, p.room, post{Kind: "topic", Message: card, Title: redact.StoredText(titleOf(p.incident)), Idle: p.needs == store.NeedsNobody})
	if p.waits(err) {
		return nil // what's new goes under the card until then
	}
	if err != nil {
		if !errors.Is(err, channels.StatusError(400)) && !errors.Is(err, channels.StatusError(403)) {
			return err
		}
		p.problem(ctx, p.room, err)
	}
	return p.saveTopic(ctx, thread, "")
}

func (p *pass) saveTopic(ctx context.Context, thread, fingerprint string) error {
	v := store.ChatPost{Channel: p.room.ID, Revision: p.room.rev, Incident: p.incident.ID, Item: "topic", Thread: thread, Fingerprint: fingerprint}
	p.posted["topic"] = v
	return p.keep(ctx, v, "", nil, 0)
}

// pin keeps the card of an open incident at the top of the chat, once somebody is needed.
func (p *pass) pin(ctx context.Context) error {
	card := p.posted["card"].Message
	if card == "" || !p.room.app.Features().Pins {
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
	if before == state || kind == "pin" && p.needs == store.NeedsNobody && !strings.HasPrefix(before, pinned) {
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
	if err := p.current(ctx, p.room); err != nil {
		return err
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
	if err := p.saveTopic(ctx, thread, state); err != nil || p.needs != store.NeedsNobody {
		return err
	}
	return errMore // what's needed is looked at again before the next topic
}

// confirmations takes the button off the ones that nobody pressed in time.
func (p *pass) confirmations(ctx context.Context) error {
	if !p.room.app.Features().Edit {
		return nil
	}
	for item, v := range p.posted {
		verb, ok := strings.CutPrefix(item, "confirm:")
		if !ok || !strings.HasPrefix(v.Fingerprint, "confirm:") || p.incident.MergedInto == nil && p.confirms(v.Fingerprint) {
			continue
		}
		verb, _, _ = strings.Cut(verb, ":")
		late := confirmation(verb, p.incident)
		late.Text, late.Buttons = "Nobody confirmed this within a minute, so nothing changed.", nil
		if to := p.incident.MergedInto; to != nil {
			late.Text = mergedInto(to.Number)
		}
		if err := p.send(ctx, item, late); err != nil {
			return err
		}
	}
	return nil
}

// messages passes on what the responder says. It never changes, so once is enough, even if the
// topic it was said in is gone.
func (p *pass) messages(ctx context.Context) error {
	if p.incident.MergedInto != nil || p.late != nil && p.posted["card"].Message == "" {
		return nil // nobody could tell what they're about
	}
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
	thread := p.thread()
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
