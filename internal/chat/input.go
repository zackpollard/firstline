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
	name := commandOf(u)
	if !role.Can(domain.RoleViewer) || !role.Can(domain.RoleResponder) && name == "" {
		if u.CallbackID != "" {
			if _, rule := s.ruleOf(ctx, from.rooms, u.MessageID); rule {
				return domain.Conflict(onlyAdmins)
			}
		}
		return domain.ErrForbidden
	}
	switch {
	case u.CallbackID != "":
		return s.button(ctx, out, from, u)
	case u.Forwarded: // somebody else's words must not count as theirs
		out.post = said(u, "I can’t pass on a forwarded message. Please write it in your own words.")
		return nil
	case u.Attachment:
		out.post = said(u, "Please send text. I can’t read photos or files.")
		return nil
	case name != "":
		var err error
		out.post, err = s.command(ctx, name, out.room)
		out.post.Reply, out.post.Thread, out.post.Answers = u.MessageID, u.Thread, u
		return err
	case strings.TrimSpace(u.Text) == "":
		return nil
	}
	return s.talk(ctx, out, from, u)
}

// commandOf is the command that a text starts with. Anything else with a slash, like a path, is
// just text.
func commandOf(u channels.Incoming) string {
	words := strings.Fields(u.Text)
	if u.CallbackID != "" || u.Forwarded || len(words) == 0 && u.Command == "" {
		return ""
	}
	name, written := u.Command, true
	if name == "" {
		name, _, _ = strings.Cut(words[0], "@")
		name, written = strings.CutPrefix(name, "/")
	}
	switch {
	case written && (name == "start" || slices.ContainsFunc(channels.Commands, func(c channels.Command) bool { return c.Name == name })):
		return name
	case u.Command != "":
		return "help"
	}
	return ""
}

// said is a short reply to a message.
func said(u channels.Incoming, text string) post {
	return post{Kind: "notice", Reply: u.MessageID, Thread: u.Thread, Answers: u, Text: redact.StoredText(text)}
}

// button carries out a press on one of our own buttons. Its value belongs to the room it was
// posted for, which in a group can be somebody else's.
func (s *Service) button(ctx context.Context, out *response, from sender, u channels.Incoming) error {
	for _, r := range from.rooms {
		incident, value, err := s.DB.TakeChatAction(ctx, r.ID, r.rev, u.Account, id.Hash(u.Token), u.MessageID)
		if errors.Is(err, domain.ErrNotFound) {
			// Editing the message removed its buttons, but a press may still arrive.
			p, err := s.DB.ChatPostOf(ctx, r.ID, r.rev, u.MessageID)
			if err != nil {
				return err
			}
			if p.Incident == "" {
				continue
			}
			incident = p.Incident
		} else if err != nil {
			return err
		}
		if to, err := s.DB.MergedInto(ctx, incident); err != nil {
			return err
		} else if to != nil {
			out.answer = s.merged(to.Number).Plain()
			return nil
		}
		if value == "" {
			continue
		}
		out.room, out.incident = r, incident
		return s.press(ctx, out, from.user, u, strings.Fields(value))
	}
	return domain.ErrNotFound
}

// acknowledge takes the button of a page. A press can come before the page is recorded as sent,
// and for a page sent by a version that had no rooms yet. The route brings its message up to
// date in both cases. Until somebody has linked a group, everybody in it answers for the person
// who was paged there, like before there was anything to link.
func (s *Service) acknowledge(ctx context.Context, out *response, from sender, u channels.Incoming) error {
	d, err := s.Paging.Pressed(ctx, u.Token)
	if err != nil {
		return err
	}
	n := slices.IndexFunc(from.rooms, func(r room) bool { return d.ChannelID != nil && *d.ChannelID == r.ID })
	if n < 0 {
		return domain.ErrForbidden
	}
	out.room = from.rooms[n]
	by := from.user
	switch unknown := from.unknown(); {
	case unknown == nil && !by.Role.Can(domain.RoleResponder) && by.ID != d.UserID, by.Disabled:
		return domain.ErrForbidden // anybody can answer their own page
	case unknown != nil && out.room.member != "" && out.room.member != u.Account:
		return domain.ErrForbidden
	case unknown != nil:
		by.ID = d.UserID
	}
	page, err := s.Paging.Ack(ctx, d.PageID, by.ID, out.room.name)
	if err != nil {
		return err
	}
	if page.AckedBy == nil {
		return domain.ErrConflict
	}
	out.answer = "Acknowledged by " + s.person(ctx, *page.AckedBy)
	return s.DB.RouteChat(ctx, d.ID, out.room.ID, out.room.rev)
}

const (
	noReader     = "This incident is over, so nobody would read that."
	responderOff = "The responder is off. Your message wasn’t sent."
)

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
	i, err := s.DB.Incident(ctx, to.Incident)
	if err != nil {
		return err
	}
	if i.MergedInto != nil {
		v := s.merged(i.MergedInto.Number)
		out.post = said(u, v.Text)
		out.post.Link = v.Link
		return nil
	}
	if !i.Status.Open() && kind != "question" && kind != "prompt" {
		list, err := s.DB.IncidentQuestions(ctx, i.ID)
		if err != nil {
			return err
		}
		list = slices.DeleteFunc(list, func(q domain.Question) bool { return !q.Quiet || q.Status != domain.QuestionOpen })
		switch {
		case len(list) == 0 || kind == "reason" || kind == "rule":
			out.post = said(u, noReader)
			return nil
		case len(list) == 1:
			kind, key = "question", list[0].ID
		default:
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
		out.post = said(u, responderOff)
		return nil
	}
	msg := domain.Message{IncidentID: to.Incident, AuthorID: from.user.ID, Body: u.Text, Kind: domain.MessageHuman}
	switch kind {
	case "question", "prompt":
		err = s.answer(ctx, r, from.user, u, key, u.Text)
	case "reason":
		msg.RefID = key // why they said no isn't a reason to ask again
		msg.Body, err = s.declined(ctx, from.user, key, u.Text)
		fallthrough
	default:
		if err == nil {
			err = s.Conversation.Send(ctx, msg)
		}
	}
	if err == nil && r.app.Features().Reactions {
		out.post = post{Kind: "reaction", Message: u.MessageID, Thread: u.Thread}
	}
	return err
}

// repliesTo finds the post a message replies to, or else the incident whose topic it's in.
func (s *Service) repliesTo(ctx context.Context, rooms []room, u channels.Incoming) (room, store.ChatPost, error) {
	for _, r := range rooms {
		if p, err := s.DB.ChatPostOf(ctx, r.ID, r.rev, u.Reply); err != nil || p.Incident != "" {
			return r, p, err
		}
	}
	for _, r := range rooms {
		if p, err := s.DB.ChatThread(ctx, r.ID, r.rev, u.Thread); err != nil || p.Incident != "" {
			return r, store.ChatPost{Incident: p.Incident}, err
		}
	}
	return room{}, store.ChatPost{}, nil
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
	if u.Thread == "" && out.room.app.Features().Under { // the card isn't in its own thread
		topics, err := s.DB.ChatTopics(ctx, out.room.ID, out.room.rev)
		if err != nil {
			return err
		}
		if thread := topics[out.incident]; thread != "" {
			out.post.Thread, out.post.Reply = thread, ""
		}
	}
	verb, about := value[0], value[1:]
	switch verb + strconv.Itoa(len(about)) {
	case "timeline0":
		return s.showTimeline(ctx, out)
	case "output0":
		return s.showOutput(ctx, out)
	case "prompt1":
		return s.prompt(ctx, out, user, u, about[0])
	case "reason1":
		return s.explain(ctx, out, user, about[0], u.Form)
	case "answer2":
		return s.choose(ctx, out, user, u, about[0], about[1])
	case "take0", "handback0", "resolve0":
		return s.askToConfirm(ctx, out, u, verb)
	case "confirm2":
		return s.confirm(ctx, out, user, u, about[0], about[1])
	case "approve2", "allow2", "deny2", "back2":
		return s.decide(ctx, out, user, u, verb, about[0], about[1])
	case approveRule + "2", addRule + "2", declineRule + "2", backToRule + "2":
		return s.decideRule(ctx, out, user, u, verb, about[0], about[1])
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
	for n >= 0 && (calls[n].Output == "" || calls[n].Class == domain.ClassPlatform || calls[n].Ran == domain.RanNo) { // those only answer the responder, or say why nothing ran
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
	if longest := out.room.app.Features().Longest; longest > 0 {
		limit = longest - 168
	}
	text := redact.StoredText(calls[n].Output)
	if channels.Characters(text) > limit && out.room.app.Features().Files {
		out.post.File = text
	} else {
		out.post.Code = text
	}
	return nil
}

// prompt asks for a text as the answer to a question, unless that came with the press.
func (s *Service) prompt(ctx context.Context, out *response, user domain.User, u channels.Incoming, question string) error {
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
	if u.Form != "" {
		out.post, out.answer = post{}, sentTo(q)
		return s.answer(ctx, out.room, user, u, q.ID, u.Form)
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
	out.answer = sentTo(q)
	return s.answer(ctx, out.room, user, u, q.ID, q.Options[n])
}

func sentTo(q domain.Question) string {
	if q.Quiet {
		return "Answer saved."
	}
	return "Answer sent."
}

// explain passes on why somebody denied an action, which came with their press.
func (s *Service) explain(ctx context.Context, out *response, user domain.User, call, reason string) error {
	out.post = post{}
	i, err := s.DB.Incident(ctx, out.incident)
	if err != nil {
		return err
	}
	switch {
	case reason == "":
		return domain.ErrForbidden
	case !i.Status.Open():
		out.answer = noReader
		return nil
	case !s.Ready(ctx):
		out.answer = responderOff
		return nil
	}
	if reason, err = s.declined(ctx, user, call, reason); err != nil {
		return err
	}
	out.answer = "Sent to the responder."
	return s.Conversation.Send(ctx, domain.Message{IncidentID: i.ID, AuthorID: user.ID, Body: reason, Kind: domain.MessageHuman,
		RefID: call}) // as in talk
}

// state is what a confirmation relies on: who has the incident, and that it's still the same outage.
func state(i domain.Incident) string {
	return hash([]any{i.OwnerKind, i.OwnerID, i.Status.Open(), i.ActiveSince.UnixMilli()})
}

// confirmation says what a button on the card would do, and asks once more.
func confirmation(verb string, i domain.Incident) post {
	w := map[string]struct{ ask, means, yes string }{
		"take":     {"Take over", "The responder then helps when you ask, and needs a yes before it changes anything. It can’t run its own scripts or connect networks until you hand it back. The incident won’t resolve by itself.", "Yes, take over"},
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
	if verb == "handback" {
		return nil
	}
	underway, err := s.DB.CommandUnderway(ctx, i.ID)
	if underway {
		out.post.Text += " An approved command hasn’t ended yet. This stops it, even halfway."
	}
	return err
}

func (s *Service) confirm(ctx context.Context, out *response, user domain.User, u channels.Incoming, verb, shown string) error {
	out.post, out.confirms = post{}, verb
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
	posted, err := s.DB.ChatPostOf(ctx, out.room.ID, out.room.rev, u.MessageID)
	if err != nil || !strings.HasPrefix(posted.Item, "confirm:") || !out.room.app.Features().Edit {
		return err
	}
	v.Message, v.Thread, v.Text, v.Buttons = u.MessageID, u.Thread, redact.StoredText(did), nil
	out.item, out.post, out.ttl = posted.Item, v, keepTime
	posted.Fingerprint = fingerprint(v)
	return s.DB.SaveChatPost(ctx, posted, "", nil, 0)
}

// refusedToo says on a confirmation why the press didn't count.
func (s *Service) refusedToo(ctx context.Context, out *response, u channels.Incoming, verb string) error {
	i, err := s.DB.Incident(ctx, out.incident)
	if err != nil {
		return err
	}
	why := "Nothing changed. " + out.answer
	if verb == "resolve" && i.Status.Open() {
		checks, err := s.DB.FiringIncidentChecks(ctx, i.ID)
		if err != nil {
			return err
		}
		var names []string
		for _, c := range checks {
			if c.Counts() {
				names = append(names, c.Name)
			}
		}
		if len(names) > 0 {
			why = "Not resolved. These checks still fail: " + strings.Join(names, ", ") + ". If they’re wrong, resolve it in the console."
			out.answer = why
		}
	}
	return s.confirmed(ctx, out, u, confirmation(verb, i), why)
}

// decide takes the four buttons of an approval. Only somebody who approves from this chat can press
// them, with their own account, and only while the call would still do what the message says.
func (s *Service) decide(ctx context.Context, out *response, user domain.User, u channels.Incoming, verb, call, digest string) error {
	out.post = post{}
	r := out.room
	_, may, err := s.deciders(ctx, r)
	if err != nil {
		return err
	}
	n := slices.IndexFunc(may, func(d decider) bool { return d.account == u.Account && d.user.ID == user.ID })
	if n < 0 {
		return domain.ErrForbidden
	}
	out.room.member = u.Account // so nobody else can confirm it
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
	preview, now, err := s.approval(ctx, r, c)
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
	if verb != "deny" && verb != "back" && c.NeedsAdmin() && user.Role != domain.RoleAdmin {
		return domain.Conflict("%s You can deny it.", domain.AdminOnly) // which leaves the button to an admin
	}
	if verb == "approve" && may[n].signs {
		return domain.Conflict(signsElsewhere) // and this one to the others
	}
	if verb == "approve" || verb == "back" {
		return s.turnOver(ctx, out, u, verb, c, preview, digest)
	}
	if _, err = s.Tools.Decide(ctx, user.ID, c.ID, core.ApprovalDecision{Approve: verb == "allow"}); err != nil {
		if _, ok := errors.AsType[*core.NeedsPasskey](err); ok {
			return domain.Conflict(signsElsewhere)
		}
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
		text := "Denied: " + words.Lower(w.Ask) + "."
		out.post = post{Kind: "prompt", Thread: u.Thread, Reply: u.MessageID}
		if r.app.Features().Forms {
			out.post.Buttons = []button{{Label: "Give a reason", Value: "reason " + c.ID, Asks: true}}
			out.ttl = keepTime
		} else {
			text += " Reply to give the responder a reason, if you like."
		}
		if len(c.OneTimeKeys()) > 0 {
			text += " It can’t ask for a denied key again in this incident, even if your reason says so. To let it, reply to the incident card."
		}
		out.post.Text = text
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
		return s.disarm(ctx, out, "") // so that a second press that's on its way can't count
	}
	out.answer = "Check the action and confirm within a minute."
	out.post.Title += " Confirm within a minute."
	out.post.Buttons = []button{action("Yes, run it", "allow "+c.ID+" "+digest), action("Back", "back "+c.ID+" "+digest)}
	return s.hold(ctx, out)
}

// hold keeps a refresh away from a message that asks for a second press, until that comes or the time
// is up.
func (s *Service) hold(ctx context.Context, out *response) error {
	return s.disarm(ctx, out, confirming(s.Clock.Now().Add(confirmTime)))
}

// disarm ends the buttons that a message still has together with the press, before it's edited.
func (s *Service) disarm(ctx context.Context, out *response, fingerprint string) error {
	v := store.ChatPost{Channel: out.room.ID, Revision: out.room.rev, Incident: out.incident, Item: out.item, Message: out.post.Message, Thread: out.post.Thread, Fingerprint: fingerprint}
	return s.DB.SaveChatPost(ctx, v, "", nil, 0)
}

func (s *Service) decision(ctx context.Context, c domain.ToolCall) string {
	verb := " approved it"
	if c.Status == domain.CallRejected {
		verb = " denied it"
	}
	return s.person(ctx, c.DecidedBy) + verb + s.ago(c.DecidedAt) + "."
}

func (s *Service) ago(at *time.Time) string {
	if at == nil {
		return ""
	}
	switch minutes := int(s.Clock.Now().Sub(*at).Minutes()); {
	case minutes < 1:
		return " just now"
	case minutes == 1:
		return " a minute ago"
	case minutes < 120:
		return fmt.Sprintf(" %d minutes ago", minutes)
	case minutes < 48*60:
		return fmt.Sprintf(" %d hours ago", minutes/60)
	default:
		return fmt.Sprintf(" %d days ago", minutes/60/24)
	}
}
