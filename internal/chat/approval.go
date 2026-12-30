package chat

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/passkey"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/words"
)

// fits reports whether an app can show that much in one message.
func (r room) fits(text string) bool {
	if longest := r.app.Features().Longest; longest > 0 {
		return utf8.RuneCountInString(text) <= longest
	}
	return channels.Characters(text) <= 3400
}

// approvals shows the calls that wait for a yes or a no, and then what came of them.
func (p *pass) approvals(ctx context.Context) error {
	came, err := p.outcomes(ctx)
	if err != nil {
		return err
	}
	for _, c := range p.calls {
		item := "call:" + c.ID
		if c.Status != domain.CallPendingApproval && p.posted[item].Message == "" {
			continue
		}
		if !p.room.app.Features().Edit && (c.Status == domain.CallApproved || c.Status == domain.CallRunning) {
			continue // each would be a new message, and what came of it follows
		}
		v, _, err := p.approval(ctx, p.room, c)
		if err != nil {
			return err
		}
		if to := p.incident.MergedInto; to != nil && c.Status == domain.CallCancelled {
			v.State.Description = mergedInto(to.Number)
		}
		if a, ok := came[c.ID]; ok {
			status, ask, _ := strings.Cut(v.Title, " · ")
			v.Title = status + " · " + words.Upper(a.Outcome) + " · " + ask
			v.State.Description = a.Reason
		}
		if err := p.ask(ctx, item, c.ID, about(p.place(v), p.incident)); err != nil {
			return err
		}
	}
	return nil
}

// outcomes is what came of the actions that somebody approved, once that's known. One can succeed
// and not help.
func (p *pass) outcomes(ctx context.Context) (map[string]store.Attempt, error) {
	if !slices.ContainsFunc(p.calls, func(c domain.ToolCall) bool {
		return c.StartedAt != nil && p.posted["call:"+c.ID].Message != ""
	}) {
		return nil, nil
	}
	list, err := p.DB.Attempts(ctx, p.incident)
	came := map[string]store.Attempt{}
	for _, a := range list {
		if !a.Undecided {
			came[a.CallID] = a
		}
	}
	return came, err
}

// decider is somebody who may approve from a chat, with their account there.
type decider struct {
	user    domain.User
	account string
	signs   bool // only with their passkey, which a chat can't ask for
}

const signsElsewhere = "You approve with your passkey. Open it in the console."

// deciders are the people who linked their account and switched approval on. In a group there can
// be several.
func (s *Service) deciders(ctx context.Context, r room) (enabled bool, list []decider, err error) {
	for _, r := range r.all() {
		if !r.app.Preferences().Approvals {
			continue
		}
		enabled = true
		if r.member == "" {
			continue
		}
		user, err := s.DB.User(ctx, r.UserID)
		if err != nil {
			return enabled, nil, err
		}
		if user.Role.Can(domain.RoleResponder) {
			signs, err := s.DB.MustSign(ctx, user.ID, passkey.At(s.URL).Domain)
			if err != nil {
				return enabled, nil, err
			}
			list = append(list, decider{user, r.member, signs})
		}
	}
	return enabled, list, nil
}

// settings are what a room's approvals rely on.
func (r room) settings() []string {
	var list []string
	for _, r := range r.all() {
		list = append(list, r.ID+" "+id.Hash(r.ConfigEnc)+" "+r.member)
	}
	slices.Sort(list)
	return list
}

// approval shows one call, with the buttons this room may offer for it. The digest is over what
// would run, for whom and through which settings. A button only counts while it's the same.
func (s *Service) approval(ctx context.Context, r room, c domain.ToolCall) (post, string, error) {
	w, runner, err := s.wordsFor(ctx, c)
	if err != nil {
		return post{}, "", err
	}
	v := post{Kind: "approval", Title: w.Ask + "?"}
	var tried []store.Attempt
	var since *time.Time
	if c.Status == domain.CallPendingApproval {
		if tried, err = s.DB.Tried(ctx, c); err != nil {
			return post{}, "", err
		}
		if since, err = s.DB.RanSince(ctx, c); err != nil {
			return post{}, "", err
		}
		if len(tried) > 0 && since != nil && tried[0].At.Equal(*since) {
			since = nil // that says it, and how it went
		}
		v.Facts = reasons(c, tried, since)
	}
	if who, reason, ok := strings.Cut(c.ApprovalClaim(), ": "); ok {
		v.Body = []block{{Kind: "quote", Credit: who, Text: redact.StoredText(reason)}}
	}
	enabled, may, err := s.deciders(ctx, r)
	if err != nil {
		return post{}, "", err
	}
	allowed, exact := len(may) > 0 && r.app.Features().Buttons, false
	// A group can have an admin in it and others. Whoever may not approve is told when they press it.
	able := func(d decider) bool { return !c.NeedsAdmin() || d.user.Role == domain.RoleAdmin }
	approvable, here := slices.ContainsFunc(may, able), slices.ContainsFunc(may, func(d decider) bool { return able(d) && !d.signs })
	if c.Tool == "propose_change" {
		private := r.account != "" && len(may) > 0 && may[0].user.Role == domain.RoleAdmin
		allowed = allowed && private
		exact, err = s.showChange(ctx, r, &v, c, private)
		if err != nil {
			return post{}, "", err
		}
	} else {
		exact = showAction(r, &v, c, runner.Name)
	}
	switch {
	case c.Status != domain.CallPendingApproval:
	case !enabled && r.app.Features().Buttons:
		v.Body = append(v.Body, block{Text: "Open it in the console to decide. You can turn on approval from this chat in the channel settings."})
	case !allowed && c.Tool != "propose_change": // which says so itself
		v.Body = append(v.Body, block{Text: "Open it in the console to decide."})
	case exact && approvable && !here && r.account != "":
		v.Body = append(v.Body, block{Text: signsElsewhere})
	case exact && approvable && !here:
		v.Body = append(v.Body, block{Text: "Approving takes a passkey here. Open it in the console."})
	case c.Tool == "propose_change":
	case !approvable:
		v.Body = append(v.Body, block{Text: domain.AdminOnly + " They can do that in the console. You can deny it here."})
	case exact:
		v.Body = append(v.Body, block{Text: "Approval lets this run once after a final check."})
	}
	if !r.fits(v.Plain()) {
		exact, v.Code, v.Body = false, "", nil
		v.Text = "This is too long to check here. Review it in the console."
	}
	// Why it's asked for was stored with the call when it was made, so it can't change. How it went
	// before can.
	digest := hash([]any{r.settings(), c.ID, c.Tool, c.Args, c.RunnerID, c.Class, c.Reason, store.TriedBefore(tried), since, v.Code, v.Text, v.Body})
	switch {
	case c.Status != domain.CallPendingApproval:
		s.showOutcome(ctx, &v, c, w)
	case allowed && exact && here:
		v.Buttons = []button{action("Approve", "approve "+c.ID+" "+digest), action("Deny", "deny "+c.ID+" "+digest)}
	case allowed:
		v.Buttons = []button{action("Deny", "deny "+c.ID+" "+digest)}
	}
	return v, digest, nil
}

// reasons are Firstline's own: why it asks, how this went before and what kind of action it is,
// all that the console shows too. What the responder claims is quoted apart from them.
func reasons(c domain.ToolCall, tried []store.Attempt, since *time.Time) []fact {
	var facts []fact
	if c.DecisionWhy != "" {
		facts = append(facts, fact{Label: "Why it asks", Value: redact.StoredText(domain.Visible(c.DecisionWhy))})
	}
	if since != nil { // why it asks can have a count in it from before that
		facts = append(facts, fact{Label: "Ran since then", At: *since})
	}
	for n, a := range tried {
		facts = append(facts, fact{Label: store.TriedLabel(n), At: a.At, After: a.Result()})
	}
	if c.Class != "" {
		facts = append(facts, fact{Label: "Risk", Value: words.Label("toolClass", string(c.Class))})
	}
	if c.ExpiresAt != nil {
		facts = append(facts, fact{Label: "Answer by", At: *c.ExpiresAt})
	}
	return facts
}

// unmasked reports whether a reader sees all of the call's arguments as they are. What Firstline
// added itself isn't among them, and neither is what a script calls its stored secrets: the action
// says that in words.
func unmasked(c domain.ToolCall) bool {
	c.ShowRequest()
	var args map[string]json.RawMessage
	if c.Tool == "run_command" && json.Unmarshal(c.Args, &args) == nil {
		for _, name := range []string{"secrets", "_secretVersion", "keys", domain.ArgOneTimeKeys} {
			delete(args, name)
		}
		c.Args, _ = json.Marshal(args)
	}
	masked, err := redact.JSON(c.Args)
	return err == nil && !strings.Contains(masked, mask)
}

const mask = "[redacted]"

// storedSecret is how a named request shows where a stored secret goes.
var storedSecret = regexp.MustCompile(`\[secret [A-Za-z0-9_.-]+\]`)

// showAction puts what would run in the post, and reports whether that's all of it.
func showAction(r room, v *post, c domain.ToolCall, runner string) bool {
	action := c.ApprovalAction(runner)
	known := action
	if strings.HasPrefix(c.Tool, "request_") { // masking would take the name of a secret for its value
		known = storedSecret.ReplaceAllString(action, mask)
	}
	for _, k := range c.OneTimeKeys() { // or for one the name of a key
		known = strings.ReplaceAll(known, domain.Quote(k.Key), mask)
	}
	if !unmasked(c) || redact.Secrets(known) != known || !r.fits(action) {
		v.Text = "The action is too long or contains masked text. Review it in the console."
		return false
	}
	v.Code = action
	return true
}

// showChange does the same for a change to a repository, whose diff only an admin sees, in private.
func (s *Service) showChange(ctx context.Context, r room, v *post, c domain.ToolCall, private bool) (bool, error) {
	change, err := s.DB.Change(ctx, c.ID)
	if err != nil {
		return false, err
	}
	var asked struct {
		Title string
		Files []string
	}
	_ = json.Unmarshal(c.Args, &asked) // they were checked against the tool's schema
	named := []fact{{Label: "Change", Value: redact.StoredText(domain.Visible(asked.Title))}, {Label: "Files", Value: redact.StoredText(domain.Visible(strings.Join(asked.Files, ", ")))}}
	v.Facts = append(named, v.Facts...)
	text := strings.TrimSpace(change.Warning + "\n" + change.Sentence)
	hidden := "Review the full change in the console. It can’t be shown safely here.\n" + text
	if !private {
		v.Text = hidden
		return false, nil
	}
	var patch domain.ChangePatch
	if err := s.Box.OpenJSON(c.ID, change.PatchEnc, &patch); err != nil {
		return false, err
	}
	if c.Status == domain.CallPendingApproval {
		const next = "\nThe repository workflow checks this change and merges it if it passes. Deployment depends on the repository."
		text += next
		hidden += next
	}
	// A title that was masked when it was stored looks complete by now, so the call says it.
	if !unmasked(c) || redact.StoredText(text) != text || !safeDiff(patch.Diff) || !r.fits(text+patch.Diff) {
		v.Text = hidden
		return false, nil
	}
	v.Text = text
	v.Body = append(files(patch.Diff), v.Body...)
	return true, nil
}

// files folds each file of a diff under its name.
func files(diff string) []block {
	var out []block
	for i, part := range strings.Split(diff, "\ndiff --git ") {
		if i > 0 {
			part = "diff --git " + part
		}
		name, _, _ := strings.Cut(part, "\n")
		if _, file, ok := strings.Cut(name, " b/"); ok {
			name = file
		}
		out = append(out, block{Kind: "diff", Summary: name, Language: "diff", Text: part})
	}
	return out
}

// shortOutput is as much as is shown at once of what went wrong.
const shortOutput = 600

// ending is how a call ended, in the console's words. They say whether it ran where its status
// doesn't, because somebody may be about to do it again.
func ending(c domain.ToolCall) string {
	switch {
	case c.Status == domain.CallRejected:
		return "Denied" // like the button
	case c.Status == domain.CallFailed && c.Ran == domain.RanUnknown:
		return words.Label("callEnding", "lost")
	case c.Status == domain.CallFailed && c.Ran == domain.RanNo:
		return words.Label("callEnding", "unsent")
	case c.Status == domain.CallCancelled && c.DecidedAt != nil:
		return words.Label("callEnding", "dropped")
	}
	return words.Label("callStatus", string(c.Status))
}

func (s *Service) showOutcome(ctx context.Context, v *post, c domain.ToolCall, w words.Call) {
	decision := "Approved"
	if c.Status == domain.CallRejected {
		decision = "Denied"
	}
	v.Title = ending(c) + " · " + w.Ask
	if c.DecidedBy != "" {
		v.Buttons = []button{{Label: decision + " by " + redact.StoredText(s.person(ctx, c.DecidedBy)), Done: true}}
	}
	if c.Output == "" || c.Merges() && strings.HasSuffix(v.Text, c.Output) {
		return
	}
	text := redact.StoredText(c.Output)
	wrong := c.Status != domain.CallSucceeded
	open := wrong && utf8.RuneCountInString(text) <= shortOutput
	output := []block{{Kind: "fold", Summary: "Output", Open: open, Children: []block{{Kind: "code", Text: text}}}}
	if wrong && !open && domain.IsCommand(c.Tool) { // the first line is Firstline's own, and says what stopped it
		first, _, _ := strings.Cut(text, "\n")
		output = append([]block{{Text: first}}, output...)
	}
	v.Body = append(output, v.Body...)
}

func safeDiff(diff string) bool {
	if diff == "" || utf8.RuneCountInString(diff) > 32768 || redact.Secrets(diff) != diff {
		return false
	}
	for line := range strings.SplitSeq(diff, "\n") {
		if redact.Secrets(strings.TrimLeft(line, " +-")) != strings.TrimLeft(line, " +-") || domain.Visible(line) != line {
			return false
		}
	}
	return true
}
