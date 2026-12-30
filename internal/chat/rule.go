package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/policy"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/words"
)

// The buttons on a suggested rule have verbs of their own, because those of an approval are for a call
// that waits.
const (
	approveRule = "approve-rule"
	addRule     = "add-rule"
	declineRule = "decline-rule"
	backToRule  = "back-rule"

	onlyAdmins = "Only an admin can add rules."
	// rulesPage is where the console has what can be changed about a suggestion before it's added.
	rulesPage = "/responder/policy"
	// longestOnCard is how much a card says of a rule, in characters.
	longestOnCard = 300
	// longestExample is how much there's of a command that somebody was asked for before.
	longestExample = 200
)

func ruleItem(call string) string { return "rule:" + call }

func isSuggestion(c domain.ToolCall) bool {
	return c.Tool == domain.SuggestRule && c.Status == domain.CallSucceeded
}

// suggestions are the rules that were suggested in an incident, the oldest first.
func (s *Service) suggestions(ctx context.Context, incident string) ([]core.SuggestedRule, error) {
	list, err := s.Tools.Suggestions(ctx, core.SuggestionQuery{IncidentID: incident})
	slices.Reverse(list)
	return list, err
}

// rules shows the rules that the responder suggested, and then what came of them. That can also wait
// for the incident's thread.
func (p *pass) rules(ctx context.Context) error {
	if p.late != nil && p.thread() == "" {
		return nil
	}
	for _, v := range p.suggested {
		item := ruleItem(v.ID)
		_, known := p.posted[item]
		switch f := p.room.app.Features(); {
		case v.State != core.SuggestionOpen && !known, known && !f.Edit:
			continue
		case f.Rings: // the card has it, and this is how the chat goes on following the incident
			if known || !f.Edit {
				continue
			}
			if err := p.keep(ctx, store.ChatPost{Channel: p.room.ID, Revision: p.room.rev, Incident: p.incident.ID, Item: item}, "", nil, 0); err != nil {
				return err
			}
			continue
		}
		w, _, err := p.suggestedRule(ctx, p.room, v)
		if err != nil {
			return err
		}
		if err := p.send(ctx, item, about(p.place(w), p.incident)); err != nil {
			return err
		}
	}
	return nil
}

// rulesOnCard is for a chat where every new message makes a sound. A change of the card makes none.
func (p *pass) rulesOnCard(ctx context.Context, v *post) {
	if f := p.room.app.Features(); !f.Rings || !f.Edit {
		return
	}
	open := false
	for _, r := range p.suggested {
		if _, known := p.posted[ruleItem(r.ID)]; !known && r.State != core.SuggestionOpen {
			continue
		}
		v.Body = append(v.Body, block{Kind: "heading", Text: "Suggested rule"}, block{Text: channels.Clip(redact.StoredText(r.Words), longestOnCard)})
		by, more := p.cameOf(ctx, r)
		if r.State == core.SuggestionOpen {
			open, more = true, "This can wait. An admin can answer it in the console."
		}
		for _, text := range []string{by, more} {
			if text != "" {
				v.Body = append(v.Body, block{Text: text})
			}
		}
	}
	if open && p.URL != nil {
		b := button{Label: "Review the rule", URL: p.URL.JoinPath("app").String() + rulesPage, Row: 1}
		if !p.incident.Status.Open() {
			b.Row = lastRow
		}
		v.Buttons = append(v.Buttons, b)
	}
}

// cameOf says who answered a suggestion, and what else there is to say about its end.
func (s *Service) cameOf(ctx context.Context, v core.SuggestedRule) (by, more string) {
	switch v.State {
	case core.SuggestionApproved:
		if v.Edited {
			more = "It was changed before it was added."
		}
		return "Added by " + redact.StoredText(s.person(ctx, v.DecidedBy)), more
	case core.SuggestionDeclined:
		return "Declined by " + redact.StoredText(s.person(ctx, v.DecidedBy)), ""
	case core.SuggestionExpired:
		return "", "Nobody answered this in two weeks, so it ended. Nothing changed."
	}
	return "", ""
}

// suggestedRule shows a rule with the buttons that this room may offer for it. As with an approval, the
// digest is over all that's shown and the settings it goes through. It starts with the suggestion's
// version, so a press can be told that the rules changed.
func (s *Service) suggestedRule(ctx context.Context, r room, v core.SuggestedRule) (post, string, error) {
	enabled, may, err := s.deciders(ctx, r)
	if err != nil {
		return post{}, "", err
	}
	admin := func(d decider) bool { return d.user.Role == domain.RoleAdmin }
	allowed := r.app.Features().Buttons && slices.ContainsFunc(may, admin)
	here := slices.ContainsFunc(may, func(d decider) bool { return admin(d) && !d.signs })
	open := v.State == core.SuggestionOpen
	exact := true
	// Everything goes through this, so that nothing masked can be approved here.
	show := func(text string) string {
		text = domain.Visible(channels.OneLine(text))
		clean := redact.StoredText(text)
		exact = exact && clean == text && !strings.Contains(text, mask)
		return clean
	}
	w := post{Kind: "approval", Title: "Suggested rule", State: channels.State{Description: show(v.Words)}}
	name := fact{Label: "Name", Value: show(v.Rule.Name)}
	w.Facts = append([]fact{name}, exactTools(v.Rule, show)...)
	who := "the responder"
	if v.Client != "" {
		who = "“" + show(v.Client) + "”"
		w.Facts = append(w.Facts, fact{Label: "Suggested by", Value: "The connected agent " + who})
	}
	w.Code = redact.StoredText(patterns(v.Rule))
	exact = exact && w.Code == patterns(v.Rule) && !strings.Contains(w.Code, mask)
	for _, b := range v.Blanks {
		w.Facts = append(w.Facts, fact{Label: b.Name, Value: b.Words})
	}
	if inside, given := v.Rule.Args["container"]; given && inside == "" && slices.Contains(v.Rule.Tools, "run_command") {
		w.Facts = append(w.Facts, fact{Label: "Runs", Value: "As the runner, not inside a container"})
	}
	for n, c := range v.Asked.Needed {
		label := "Needed this time"
		if n > 0 {
			label = "Before that"
		}
		did, err := s.exactly(ctx, c)
		if err != nil {
			return post{}, "", err
		}
		w.Facts = append(w.Facts, fact{Label: label, At: c.At, After: ": " + show(did) + ". " + show(s.whoAnswered(ctx, c))})
	}
	if text := askedBefore(v.Asked); text != "" {
		w.Facts = append(w.Facts, fact{Label: "In the last 30 days", Value: text})
	}
	problem := ""
	if v.Place != nil {
		problem = show(v.Place.Problem)
		if problem == "" {
			w.Facts = append(w.Facts, fact{Label: "Where it goes", Value: show(whereItGoes(*v.Place))})
		}
	}
	if open {
		w.Facts = append(w.Facts, fact{Label: "Answer by", At: v.Until})
	}
	for _, text := range v.Warnings {
		w.Body = append(w.Body, block{Text: show(text)})
	}
	for _, claim := range []struct{ about, text string }{{"Needed this time", v.Claims.Needed}, {"Would also allow", v.Claims.Also}, {"Why it helps", v.Claims.Why}} {
		if claim.text != "" {
			w.Body = append(w.Body, block{Kind: "quote", Credit: claim.about + ", " + who + " says", Text: show(claim.text)})
		}
	}
	by, more := s.cameOf(ctx, v)
	approvable := allowed && exact && !v.Managed && problem == ""
	switch {
	case !open:
		w.Text = more
	case v.Managed:
		w.Text = "Your rules come from files, so it has to be added there. Review it in the console."
	case problem != "":
		w.Text = problem + " So it can’t be approved now."
	case !exact:
		w.Text = "Some of this is masked here. Review it in the console."
	case !enabled && r.app.Features().Buttons:
		w.Text = "Open it in the console to decide. You can turn on approval from this chat in the channel settings."
	case !allowed:
		w.Text = "An admin can answer it in the console."
	case !here && r.account != "":
		w.Text = signsElsewhere
	case !here:
		w.Text = "Adding a rule takes a passkey here. Open it in the console."
	default:
		w.Text = "Nothing changes until an admin approves it."
	}
	if !r.fits(w.Plain()) {
		approvable = false
		w.State.Description, w.Code, w.Body, w.Facts = "", "", nil, []fact{name}
		w.Text = strings.TrimSpace("This is too long to show here. Review it in the console. " + more)
	}
	digest := version(v) + "." + hash([]any{r.settings(), v.ID, core.ShownVersion(v.Version), w.State.Description, w.Code, w.Facts, w.Text, w.Body})
	switch {
	case by != "":
		w.Buttons = []button{{Label: by, Done: true}}
	case !open:
	case approvable && here:
		w.Buttons = []button{action("Approve", approveRule+" "+v.ID+" "+digest), action("Decline", declineRule+" "+v.ID+" "+digest)}
	case allowed:
		w.Buttons = []button{action("Decline", declineRule+" "+v.ID+" "+digest)}
	}
	return w, digest, nil
}

// version is over the rule, its place and the rules around it.
func version(v core.SuggestedRule) string { return id.Hash(core.ShownVersion(v.Version))[:16] }

// exactTools names the tools as the rule does, because the words can be the same for two of them. A rule
// with classes only counts while the tool has one of those.
func exactTools(rule domain.PolicyRule, show func(string) string) []fact {
	label := "Tool"
	if len(rule.Tools) > 1 {
		label = "Tools"
	}
	facts := []fact{{Label: label, Value: show(strings.Join(rule.Tools, ", "))}}
	var classes []string
	for _, c := range rule.Classes {
		classes = append(classes, words.Upper(string(c)))
	}
	if len(classes) > 0 {
		facts = append(facts, fact{Label: "Only while marked", Value: strings.Join(classes, " or ")})
	}
	return facts
}

// patterns is all that the arguments may be: texts with their blanks, or a person's own expressions. The
// words say which ones have to be left out.
func patterns(rule domain.PolicyRule) string {
	var lines []string
	for _, name := range slices.Sorted(maps.Keys(rule.Args)) {
		pattern := rule.Args[name]
		if pattern == "" {
			continue
		}
		values, ok := policy.Templates(pattern)
		label := name + ": "
		if !ok {
			values, label = []string{pattern}, name+" matches: "
		} else if name == "command" && rule.Args["container"] == "" {
			label = "" // it's what everybody looks for, and nothing else is there
		}
		for _, value := range values {
			lines = append(lines, domain.Visible(label+value))
		}
	}
	return strings.Join(lines, "\n")
}

// exactly is what a call would have done. The words for a command and for a change don't say that.
func (s *Service) exactly(ctx context.Context, c core.AskedCall) (string, error) {
	call, err := s.DB.ToolCall(ctx, c.CallID)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return "", err
	}
	var args struct {
		Command string
		Files   []string
	}
	_ = json.Unmarshal(call.Args, &args) // a tool of somebody else's can have others of that name
	did := ""
	switch call.Tool {
	case "run_command":
		did = args.Command
	case "propose_change":
		did = strings.Join(args.Files, ", ")
	}
	if did == "" {
		return c.Words, nil
	}
	return c.Words + ", “" + channels.Clip(did, longestExample) + "”", nil
}

func (s *Service) whoAnswered(ctx context.Context, c core.AskedCall) string {
	switch c.Answer {
	case "approved", "declined":
		return s.person(ctx, c.By) + " " + c.Answer + " it."
	case "waiting":
		return "Nobody had answered yet."
	}
	return "Nobody answered."
}

func askedBefore(a core.AskedBefore) string {
	if a.Times == 0 {
		return ""
	}
	times := fmt.Sprintf("%d times", a.Times)
	if a.Times == 1 {
		times = "once"
	}
	var answers []string
	for _, n := range []struct {
		count int
		what  string
	}{{a.Approved, "approved"}, {a.Declined, "declined"}, {a.Unanswered, "without an answer"}, {a.Times - a.Approved - a.Declined - a.Unanswered, "still waiting then"}} {
		if n.count > 0 {
			answers = append(answers, fmt.Sprintf("%d %s", n.count, n.what))
		}
	}
	return "It had to ask for this " + times + ": " + strings.Join(answers, ", ") + "."
}

// whereItGoes names every rule whose answer changes, and those that go on deciding first.
func whereItGoes(p core.RulePlace) string {
	names := func(list []core.RuleRef) string {
		var quoted []string
		for _, r := range list {
			quoted = append(quoted, "“"+r.Name+"”")
		}
		if n := len(quoted); n > 1 {
			quoted = []string{strings.Join(quoted[:n-1], ", ") + " and " + quoted[n-1]}
		}
		return strings.Join(quoted, "")
	}
	text := "At the end of the list."
	if len(p.Above) > 0 {
		text = "Directly above " + names(p.Above[:1]) + "."
	}
	if len(p.Above) > 1 {
		text += " For what it allows, it also comes before " + names(p.Above[1:]) + "."
	}
	switch len(p.StaysAbove) {
	case 0:
		return text
	case 1:
		return text + " " + names(p.StaysAbove) + " still decides first."
	}
	return text + " " + names(p.StaysAbove) + " still decide first."
}

// Answering --------------------------------------------------------------------

// editsRules reports whether a press can change the list of rules. That takes the lock for edits, which
// comes before every other lock, so it has to be known before the press is carried out.
func (s *Service) editsRules(ctx context.Context, u channels.Incoming) (bool, error) {
	if u.CallbackID == "" || !ours(u.Token) {
		return false, nil
	}
	value, err := s.DB.ChatAction(ctx, id.Hash(u.Token))
	verb, _, _ := strings.Cut(value, " ")
	return verb == addRule || verb == declineRule, err
}

// decideRule takes the four buttons of a suggested rule. Only an admin who approves from this chat can
// press them, with their own account, and only for what the message says.
func (s *Service) decideRule(ctx context.Context, out *response, user domain.User, u channels.Incoming, verb, call, digest string) error {
	out.post = post{}
	r := out.room
	if user.Role != domain.RoleAdmin {
		return domain.Conflict(onlyAdmins) // which leaves the button to an admin
	}
	_, may, err := s.deciders(ctx, r)
	if err != nil {
		return err
	}
	n := slices.IndexFunc(may, func(d decider) bool { return d.account == u.Account && d.user.ID == user.ID })
	if n < 0 {
		return domain.ErrForbidden
	}
	signs := may[n].signs
	if (verb == addRule || verb == declineRule) && !out.edits {
		return domain.ErrNotFound // the button wasn't there yet when the locks were taken
	}
	list, err := s.suggestions(ctx, out.incident)
	if err != nil {
		return err
	}
	n = slices.IndexFunc(list, func(v core.SuggestedRule) bool { return v.ID == call })
	if n < 0 {
		return domain.ErrForbidden
	}
	v := list[n]
	if v.State != core.SuggestionOpen {
		out.answer = s.ruleDecision(ctx, v)
		return nil
	}
	out.room.member = u.Account // so nobody else can confirm it
	preview, now, err := s.suggestedRule(ctx, r, v)
	if err != nil {
		return err
	}
	if digest != now {
		out.answer = "What you saw has changed. Check it once more."
		if !strings.HasPrefix(digest, version(v)+".") {
			out.answer = "The rules changed since this was shown. Check it once more."
		}
		preview.Text = out.answer + "\n" + preview.Text // not every app shows the answer to a press too
		return s.turnRule(ctx, out, u, v, preview)
	}
	if len(preview.Buttons) == 0 || verb != declineRule && len(preview.Buttons) != 2 {
		return domain.ErrForbidden
	}
	if verb == approveRule && signs {
		return domain.Conflict(signsElsewhere) // which leaves the button to the others
	}
	switch verb {
	case approveRule:
		preview.Title = "Add this rule? Confirm within a minute."
		preview.Buttons = []button{action("Yes, add the rule", addRule+" "+call+" "+digest), action("Back", backToRule+" "+call+" "+digest)}
		out.answer = "Check the rule and confirm within a minute."
		return s.turnRule(ctx, out, u, v, preview)
	case backToRule:
		out.answer, out.ttl = "Cancelled. The rule wasn’t added.", keepTime
		return s.turnRule(ctx, out, u, v, preview)
	}
	if _, err := s.Tools.AnswerSuggestion(ctx, user.ID, call, core.SuggestionAnswer{Approve: verb == addRule, Version: v.Version, Via: r.name}); err != nil {
		if _, ok := errors.AsType[*core.NeedsPasskey](err); ok {
			return domain.Conflict(signsElsewhere)
		}
		return err
	}
	out.answer = "Rule added. It counts from now on."
	if verb == declineRule {
		out.answer = "Declined. Nothing changes."
	}
	return s.DB.ChatSource(ctx, domain.UserActor(user.ID), "rule", call, r.name, u.Account)
}

// turnRule edits the message of a suggested rule for whoever pressed. Unless it goes back to what it
// was, that lasts a minute, and a refresh leaves it alone until then.
func (s *Service) turnRule(ctx context.Context, out *response, u channels.Incoming, v core.SuggestedRule, preview post) error {
	i, err := s.DB.Incident(ctx, out.incident)
	if err != nil {
		return err
	}
	preview.Message, preview.Thread = u.MessageID, u.Thread
	out.item, out.post = ruleItem(v.ID), about(preview, i)
	if out.ttl == keepTime {
		return s.disarm(ctx, out, "") // or what was cancelled could still be confirmed
	}
	return s.hold(ctx, out)
}

// ruleDecision tells whoever pressed too late what came of it.
func (s *Service) ruleDecision(ctx context.Context, v core.SuggestedRule) string {
	switch v.State {
	case core.SuggestionApproved:
		return s.person(ctx, v.DecidedBy) + " added it" + s.ago(v.DecidedAt) + "."
	case core.SuggestionDeclined:
		return s.person(ctx, v.DecidedBy) + " declined it" + s.ago(v.DecidedAt) + "."
	}
	return "Nobody answered this in two weeks, so it ended."
}

// ruleOf is the suggestion that a message is about, if there's one.
func (s *Service) ruleOf(ctx context.Context, rooms []room, message string) (core.SuggestedRule, bool) {
	for _, r := range rooms {
		p, _ := s.DB.ChatPostOf(ctx, r.ID, r.rev, message)
		call, ok := strings.CutPrefix(p.Item, "rule:")
		if !ok {
			continue
		}
		list, _ := s.suggestions(ctx, p.Incident)
		if n := slices.IndexFunc(list, func(v core.SuggestedRule) bool { return v.ID == call }); n >= 0 {
			return list[n], true
		}
	}
	return core.SuggestedRule{}, false
}
