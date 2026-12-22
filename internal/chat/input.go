package chat

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/words"
)

// handle carries out what somebody pressed, wrote or asked for, as that person.
func (s *Service) handle(ctx context.Context, out *response, from sender, u channels.Incoming) error {
	role := from.user.Role
	command := u.CallbackID == "" && strings.HasPrefix(u.Text, "/")
	if !role.Can(domain.RoleViewer) || !role.Can(domain.RoleResponder) && !command {
		return domain.ErrForbidden
	}
	switch {
	case u.CallbackID != "" && len(u.Token) == 45 && strings.HasPrefix(u.Token, "b_"):
		return s.button(ctx, out, from, u)
	case u.CallbackID != "":
		return s.acknowledge(ctx, out, from, u)
	case u.Attachment:
		out.post = said(u, "Please send text. I can’t read photos or files.")
		return nil
	case command:
		name, _, _ := strings.Cut(strings.Fields(u.Text)[0], "@")
		var err error
		out.post, err = s.command(ctx, name, out.room)
		out.post.Reply, out.post.Thread = u.MessageID, u.Thread
		return err
	case strings.TrimSpace(u.Text) == "":
		return nil
	}
	return s.talk(ctx, out, from, u)
}

// said is a short reply to a message.
func said(u channels.Incoming, text string) post {
	return post{Kind: "notice", Reply: u.MessageID, Thread: u.Thread, Text: redact.StoredText(text)}
}

// button carries out a press on one of our own buttons. Its value belongs to the room it was
// posted for, which in a group can be somebody else's.
func (s *Service) button(ctx context.Context, out *response, from sender, u channels.Incoming) error {
	for _, r := range from.rooms {
		incident, value, err := s.DB.TakeChatAction(ctx, r.ID, r.rev, u.Account, id.Hash(u.Token), u.MessageID)
		if errors.Is(err, domain.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		out.room, out.incident = r, incident
		return s.press(ctx, out, from.user, u, strings.Fields(value))
	}
	return domain.ErrNotFound
}

// acknowledge takes the button of a page. A press can come before the page is recorded as sent,
// and for a page sent by a version that had no rooms yet. The route brings its message up to
// date in both cases.
func (s *Service) acknowledge(ctx context.Context, out *response, from sender, u channels.Incoming) error {
	d, err := s.DB.DeliveryByAckHash(ctx, id.Hash(u.Token))
	if err != nil {
		return err
	}
	n := slices.IndexFunc(from.rooms, func(r room) bool { return d.ChannelID != nil && *d.ChannelID == r.ID })
	if n < 0 {
		return domain.ErrForbidden
	}
	out.room = from.rooms[n]
	page, err := s.Paging.Ack(ctx, d.PageID, from.user.ID, out.room.name)
	if err != nil {
		return err
	}
	if page.AckedBy == nil {
		return domain.ErrConflict
	}
	out.answer = "Acknowledged by " + s.person(ctx, *page.AckedBy)
	return s.DB.RouteChat(ctx, d.ID, out.room.ID, out.room.rev)
}

// talk passes a text on to the responder, or takes it as the answer to what it replies to.
func (s *Service) talk(ctx context.Context, out *response, from sender, u channels.Incoming) error {
	r, to, err := s.repliesTo(ctx, from.rooms, u)
	if err != nil {
		return err
	}
	if to.Incident == "" {
		out.post = said(u, "Reply to an incident card or a question.")
		return nil
	}
	out.room = r
	kind, key, _ := strings.Cut(to.Item, ":")
	if kind == "card" {
		list, err := s.waiting(ctx, to.Incident)
		if err != nil {
			return err
		}
		if len(list) == 1 {
			kind, key = "question", list[0].ID
		} else if len(list) > 1 {
			out.post = said(u, "Several questions wait there. Press the button of the one you mean, or answer in the console.")
			return nil
		}
	}
	ready := s.Ready(ctx)
	if kind == "question" || kind == "prompt" {
		q, err := s.DB.Question(ctx, key)
		if err != nil {
			return err
		}
		ready = ready || q.Quiet // nobody works on it anyway
	}
	if !ready {
		out.post = said(u, "The responder is off. Your message wasn’t sent.")
		return nil
	}
	switch kind {
	case "question", "prompt":
		err = s.answer(ctx, r, from.user, u, key, u.Text)
	case "reason":
		u.Text, err = s.declined(ctx, from.user, key, u.Text)
		fallthrough
	default:
		if err == nil {
			err = s.Conversation.Send(ctx, domain.Message{IncidentID: to.Incident, AuthorID: from.user.ID, Body: u.Text, Kind: domain.MessageHuman})
		}
	}
	if err == nil && r.app.Features().Reactions {
		out.post = post{Kind: "reaction", Message: u.MessageID}
	}
	return err
}

// repliesTo finds the post a message replies to, or else the incident whose topic it's in.
func (s *Service) repliesTo(ctx context.Context, rooms []room, u channels.Incoming) (room, store.ChatPost, error) {
	var in room
	var topic store.ChatPost
	for _, r := range rooms {
		posts, err := s.DB.ChatPosts(ctx, r.ID, r.rev)
		if err != nil {
			return in, topic, err
		}
		for _, p := range posts {
			if u.Reply != 0 && u.Reply == p.Message {
				return r, p, nil
			}
			if u.Thread != 0 && u.Thread == p.Thread {
				in, topic = r, store.ChatPost{Incident: p.Incident}
			}
		}
	}
	return in, topic, nil
}

// declined says which action a reason is about.
func (s *Service) declined(ctx context.Context, user domain.User, call, reason string) (string, error) {
	c, err := s.DB.ToolCall(ctx, call)
	if err != nil {
		return "", err
	}
	if c.DecidedBy != user.ID || c.Status != domain.CallRejected {
		return "", domain.ErrForbidden
	}
	w, _, err := s.wordsFor(ctx, c)
	return fmt.Sprintf("Denied: %s (%s, call %s). %s", words.Lower(w.Ask), c.Tool, c.ID, reason), err
}

func (s *Service) answer(ctx context.Context, r room, user domain.User, u channels.Incoming, q, text string) error {
	if err := s.Conversation.Answer(ctx, user.ID, q, text); err != nil {
		return err
	}
	return s.DB.ChatSource(ctx, domain.UserActor(user.ID), "answer", q, r.name, u.Account)
}

// press does what a button stands for: a verb and what it's about.
func (s *Service) press(ctx context.Context, out *response, user domain.User, u channels.Incoming, value []string) error {
	if len(value) == 0 {
		return domain.ErrForbidden
	}
	out.post = post{Kind: "detail", Thread: u.Thread, Reply: u.MessageID}
	verb, about := value[0], value[1:]
	switch verb + strconv.Itoa(len(about)) {
	case "timeline0":
		return s.showTimeline(ctx, out)
	case "output0":
		return s.showOutput(ctx, out)
	case "prompt1":
		return s.prompt(ctx, out, about[0])
	case "answer2":
		return s.choose(ctx, out, user, u, about[0], about[1])
	case "take0", "handback0", "resolve0":
		return s.askToConfirm(ctx, out, u, verb)
	case "confirm2":
		return s.confirm(ctx, out, user, u, about[0], about[1])
	case "approve2", "allow2", "deny2", "back2":
		return s.decide(ctx, out, user, u, verb, about[0], about[1])
	}
	return domain.ErrForbidden
}

func (s *Service) showTimeline(ctx context.Context, out *response) error {
	entries, err := s.DB.RecentTimeline(ctx, out.incident, 30)
	if err != nil {
		return err
	}
	calls, err := s.DB.IncidentToolCalls(ctx, out.incident)
	if err != nil {
		return err
	}
	out.answer = "Here are the latest steps."
	out.post.Title = "Timeline"
	steps := s.steps(ctx, entries, calls)
	switch {
	case len(steps) == 0:
		out.post.Text = "No steps yet."
	case len(steps) <= 8:
		out.post.Body = []block{{Kind: "list", Children: steps}}
	default:
		out.post.Body = byHour(entries, steps)
	}
	return nil
}

// byHour folds a long timeline, except for the newest hour. The reader's app shows the hour in its own time, like the steps.
func byHour(entries []domain.TimelineEntry, steps []block) []block {
	var folds []block
	for n, e := range entries {
		hour := e.CreatedAt.Truncate(time.Hour)
		if len(folds) == 0 || !folds[len(folds)-1].At.Equal(hour) {
			folds = append(folds, block{Kind: "fold", At: hour, Open: len(folds) == 0, Children: []block{{Kind: "list"}}})
		}
		list := &folds[len(folds)-1].Children[0]
		list.Children = append(list.Children, steps[n])
	}
	return folds
}

func (s *Service) showOutput(ctx context.Context, out *response) error {
	calls, err := s.DB.IncidentToolCalls(ctx, out.incident)
	if err != nil {
		return err
	}
	out.answer = "Here is the latest output."
	out.post.Title = "Last output"
	n := len(calls) - 1
	for n >= 0 && (calls[n].Output == "" || calls[n].Class == domain.ClassPlatform) { // those only answer the responder
		n--
	}
	if n < 0 {
		out.post.Text = "No output yet."
		return nil
	}
	if w, _, err := s.wordsFor(ctx, calls[n]); err == nil {
		out.post.State.Description = redact.StoredText(w.Ask)
	}
	limit := 3500
	if out.room.app.Features().Rich {
		limit = 32600
	}
	text := redact.StoredText(calls[n].Output)
	if channels.Characters(text) > limit && out.room.app.Features().Files {
		out.post.File = text
	} else {
		out.post.Code = text
	}
	return nil
}

func (s *Service) prompt(ctx context.Context, out *response, question string) error {
	q, err := s.DB.Question(ctx, question)
	if err != nil {
		return err
	}
	if q.Status != domain.QuestionOpen || q.IncidentID != out.incident {
		return domain.ErrConflict
	}
	if !q.Quiet && !s.Ready(ctx) {
		out.post = post{}
		out.answer = "The responder is off."
		return nil
	}
	out.answer = "Reply with your answer."
	out.item = "prompt:" + q.ID
	out.post.Kind = "prompt"
	if q.Quiet { // the message this replies to can have several
		out.post.Body = append(lead(q.Body, "The rest"), block{Text: out.answer})
	} else {
		out.post.Text = out.answer
	}
	return nil
}

func (s *Service) choose(ctx context.Context, out *response, user domain.User, u channels.Incoming, question, option string) error {
	out.post = post{}
	q, err := s.DB.Question(ctx, question)
	if err != nil {
		return err
	}
	n, err := strconv.Atoi(option)
	if err != nil || n < 0 || n >= len(q.Options) || q.IncidentID != out.incident {
		return domain.ErrForbidden
	}
	if !q.Quiet && !s.Ready(ctx) {
		out.answer = "The responder is off."
		return nil
	}
	out.answer = "Answer sent."
	if q.Quiet {
		out.answer = "Answer saved."
	}
	return s.answer(ctx, out.room, user, u, q.ID, q.Options[n])
}

// state is what a confirmation relies on: who has the incident, and that it's still the same outage.
func state(i domain.Incident) string {
	return hash([]any{i.OwnerKind, i.OwnerID, i.Status.Open(), i.ActiveSince.UnixMilli()})
}

// confirmation says what a button on the card would do, and asks once more.
func confirmation(verb string, i domain.Incident) post {
	w := map[string]struct{ ask, means, yes string }{
		"take":     {"Take over", "The responder then helps when you ask, and needs a yes before it changes anything. The incident won’t resolve by itself.", "Yes, take over"},
		"handback": {"Hand back", "The responder then does what your rules allow, and asks about the rest.", "Yes, hand it back"},
		"resolve":  {"Resolve", "This ends the incident for everybody, and its pages stop.", "Yes, resolve it"},
	}[verb]
	return post{Kind: "confirmation", Title: w.ask + " " + redact.StoredText(titleOf(i)) + "?", Text: w.means, Buttons: []button{action(w.yes, "confirm "+verb+" "+state(i))}}
}

func (s *Service) askToConfirm(ctx context.Context, out *response, u channels.Incoming, verb string) error {
	i, err := s.DB.Incident(ctx, out.incident)
	if err != nil {
		return err
	}
	out.answer = "Check the incident and confirm."
	out.room.member = u.Account // whoever pressed it, in a group too
	out.item = "confirm:" + verb + ":" + id.New("chat")
	thread, reply := out.post.Thread, out.post.Reply
	out.post = confirmation(verb, i)
	out.post.Thread, out.post.Reply = thread, reply
	return nil
}

func (s *Service) confirm(ctx context.Context, out *response, user domain.User, u channels.Incoming, verb, shown string) error {
	out.post = post{}
	if err := s.DB.LockIncident(ctx, out.incident); err != nil {
		return err
	}
	i, err := s.DB.Incident(ctx, out.incident)
	if err != nil {
		return err
	}
	if state(i) != shown {
		return domain.Conflict("The incident has changed since then. Check its card and press again.")
	}
	by, did := domain.UserActor(user.ID), ""
	switch verb {
	case "take":
		out.answer, did = "You have the incident.", " took it over."
		_, err = s.Incidents.SetOwner(ctx, by, i.ID, domain.OwnerUser, user.ID)
	case "handback":
		out.answer, did = "Handed back to the responder.", " handed it back."
		_, err = s.Incidents.SetOwner(ctx, by, i.ID, domain.OwnerAgent, "")
	case "resolve":
		out.answer, did = "Incident resolved.", " resolved it."
		_, err = s.Incidents.SetStatus(ctx, by, i.ID, core.StatusChange{To: domain.IncidentResolved, Reason: "Resolved through " + out.room.name})
	default:
		return domain.ErrForbidden
	}
	if err != nil {
		return err
	}
	return s.confirmed(ctx, out, u, confirmation(verb, i), s.person(ctx, user.ID)+did)
}

// confirmed takes the button off a confirmation that was used. That it was is stored with the
// press, so it can't be taken for one that nobody pressed.
func (s *Service) confirmed(ctx context.Context, out *response, u channels.Incoming, v post, did string) error {
	posts, err := s.DB.ChatPosts(ctx, out.room.ID, out.room.rev)
	if err != nil {
		return err
	}
	n := slices.IndexFunc(posts, func(p store.ChatPost) bool { return p.Message == u.MessageID && strings.HasPrefix(p.Item, "confirm:") })
	if n < 0 || !out.room.app.Features().Edit {
		return nil
	}
	v.Message, v.Thread, v.Text, v.Buttons = u.MessageID, u.Thread, redact.StoredText(did), nil
	out.item, out.post, out.ttl = posts[n].Item, v, keepTime
	posts[n].Fingerprint = fingerprint(v)
	return s.DB.SaveChatPost(ctx, posts[n], "", nil, 0)
}

// decide takes the four buttons of an approval. Only the owner's own account can press them,
// and only while the call would still do what the message says.
func (s *Service) decide(ctx context.Context, out *response, user domain.User, u channels.Incoming, verb, call, digest string) error {
	out.post = post{}
	r := out.room
	if r.member == "" || r.member != u.Account || user.ID != r.UserID {
		return domain.ErrForbidden
	}
	if err := s.DB.LockToolCalls(ctx, out.incident); err != nil {
		return err
	}
	c, err := s.DB.ToolCall(ctx, call)
	if err != nil {
		return err
	}
	if c.IncidentID == nil || *c.IncidentID != out.incident {
		return domain.ErrForbidden
	}
	if c.DecidedBy != "" {
		out.answer = s.decision(ctx, c)
		return nil
	}
	preview, now, err := s.approval(ctx, r, user, c)
	if err != nil {
		return err
	}
	if digest != now { // so this shows it as it is now, with new buttons
		err := s.turnOver(ctx, out, u, "back", c, preview, now)
		out.answer = "What you saw has changed. Check it once more."
		return err
	}
	if len(preview.Buttons) == 0 || verb != "deny" && len(preview.Buttons) != 2 {
		return domain.ErrForbidden
	}
	if verb == "approve" || verb == "back" {
		return s.turnOver(ctx, out, u, verb, c, preview, digest)
	}
	if _, err = s.Tools.Decide(ctx, user.ID, c.ID, core.ApprovalDecision{Approve: verb == "allow"}); err != nil {
		return err
	}
	out.answer = "Approved for one run."
	if verb == "deny" {
		w, _, err := s.wordsFor(ctx, c)
		if err != nil {
			return err
		}
		out.answer = "Denied."
		out.item = "reason:" + c.ID
		out.post = post{Kind: "prompt", Text: "Denied: " + words.Lower(w.Ask) + ". Reply to give the responder a reason, if you like.", Thread: u.Thread, Reply: u.MessageID}
	}
	return s.DB.ChatSource(ctx, domain.UserActor(user.ID), "approval", c.ID, r.name, u.Account)
}

// turnOver edits an approval into its confirmation, or back. That it's confirming is stored
// with the press, so a refresh that comes before the edit leaves it alone.
func (s *Service) turnOver(ctx context.Context, out *response, u channels.Incoming, verb string, c domain.ToolCall, preview post, digest string) error {
	i, err := s.DB.Incident(ctx, out.incident)
	if err != nil {
		return err
	}
	preview.Message, preview.Thread = u.MessageID, u.Thread
	out.item, out.post = "call:"+c.ID, about(preview, i)
	if verb == "back" {
		out.answer = "Approval cancelled. No action was taken."
		out.ttl = keepTime
		return nil
	}
	out.answer = "Check the action and confirm within a minute."
	out.post.Title += " Confirm within a minute."
	out.post.Buttons = []button{action("Yes, run it", "allow "+c.ID+" "+digest), action("Back", "back "+c.ID+" "+digest)}
	v := store.ChatPost{Channel: out.room.ID, Revision: out.room.rev, Incident: i.ID, Item: out.item, Message: u.MessageID, Thread: u.Thread, Fingerprint: confirming(s.Clock.Now().Add(confirmTime))}
	return s.DB.SaveChatPost(ctx, v, "", nil, 0)
}

func (s *Service) decision(ctx context.Context, c domain.ToolCall) string {
	verb := " approved it"
	if c.Status == domain.CallRejected {
		verb = " denied it"
	}
	ago := ""
	if c.DecidedAt != nil {
		minutes := int(s.Clock.Now().Sub(*c.DecidedAt).Minutes())
		switch {
		case minutes < 1:
			ago = " just now"
		case minutes == 1:
			ago = " a minute ago"
		default:
			ago = fmt.Sprintf(" %d minutes ago", minutes)
		}
	}
	return s.person(ctx, c.DecidedBy) + verb + ago + "."
}
