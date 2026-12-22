package chat

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/words"
)

// fits reports whether an app can show that much in one message.
func (r room) fits(text string) bool {
	if r.app.Features().Rich {
		return utf8.RuneCountInString(text) <= 32768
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
		if c.Status != domain.CallPendingApproval && p.posted[item].Message == 0 {
			continue
		}
		v, _, err := p.approval(ctx, p.room, p.user, c)
		if err != nil {
			return err
		}
		if a, ok := came[c.ID]; ok {
			status, ask, _ := strings.Cut(v.Title, " · ")
			v.Title = status + " · " + words.Upper(a.Outcome) + " · " + ask
			v.State.Description = a.Reason
		}
		if err := p.send(ctx, item, about(p.place(v), p.incident)); err != nil {
			return err
		}
	}
	return nil
}

// outcomes is what came of the actions that somebody approved, once that's known. One can succeed
// and not help.
func (p *pass) outcomes(ctx context.Context) (map[string]store.Attempt, error) {
	if !slices.ContainsFunc(p.calls, func(c domain.ToolCall) bool {
		return c.StartedAt != nil && p.posted["call:"+c.ID].Message != 0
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

// approval shows one call, with the buttons this room may offer for it. The digest is over what
// would run, for whom and through which settings. A button only counts while it's the same.
func (s *Service) approval(ctx context.Context, r room, user domain.User, c domain.ToolCall) (post, string, error) {
	w, runner, err := s.wordsFor(ctx, c)
	if err != nil {
		return post{}, "", err
	}
	v := post{Kind: "approval", Title: w.Ask + "?"}
	var tried []store.Attempt
	if c.Status == domain.CallPendingApproval {
		if tried, err = s.DB.Tried(ctx, c); err != nil {
			return post{}, "", err
		}
		v.Facts = reasons(c, tried)
	}
	if who, reason, ok := strings.Cut(c.ApprovalClaim(), ": "); ok {
		v.Body = []block{{Kind: "quote", Credit: who, Text: redact.StoredText(reason)}}
	}
	_, enabled := r.app.Preferences()
	allowed := enabled && r.member != "" && user.Role.Can(domain.RoleResponder)
	exact := false
	if c.Tool == "propose_change" {
		private := r.account != "" && user.Role == domain.RoleAdmin
		allowed = allowed && private
		exact, err = s.showChange(ctx, r, &v, c, private && enabled)
		if err != nil {
			return post{}, "", err
		}
	} else {
		exact = showAction(r, &v, c, runner.Name)
	}
	switch {
	case c.Status != domain.CallPendingApproval:
	case !enabled:
		v.Body = append(v.Body, block{Text: "Open it in the console to decide. You can turn on approval from this chat in the channel settings."})
	case c.Tool != "propose_change":
		v.Body = append(v.Body, block{Text: "Approval lets this run once after a final check."})
	}
	if !r.fits(v.Plain()) {
		exact, v.Code, v.Body = false, "", nil
		v.Text = "This is too long to check here. Review it in the console."
	}
	// Why it's asked for was stored with the call when it was made, so it can't change. How it went
	// before can.
	digest := hash([]any{id.Hash(r.ConfigEnc), r.member, c.ID, c.Tool, c.Args, c.RunnerID, c.Class, c.Reason, store.TriedBefore(tried), v.Code, v.Text, v.Body})
	switch {
	case c.Status != domain.CallPendingApproval:
		s.showOutcome(ctx, &v, c, w)
	case allowed && exact:
		v.Buttons = []button{action("Approve", "approve "+c.ID+" "+digest), action("Deny", "deny "+c.ID+" "+digest)}
	case allowed:
		v.Buttons = []button{action("Deny", "deny "+c.ID+" "+digest)}
	}
	return v, digest, nil
}

// reasons are Firstline's own: why it asks, how this went before and what kind of action it is,
// all that the console shows too. What the responder claims is quoted apart from them.
func reasons(c domain.ToolCall, tried []store.Attempt) []fact {
	var facts []fact
	if c.DecisionWhy != "" {
		facts = append(facts, fact{Label: "Why it asks", Value: redact.StoredText(domain.Visible(c.DecisionWhy))})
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

// unmasked reports whether a reader sees all of the call's arguments as they are.
func unmasked(c domain.ToolCall) bool {
	masked, err := redact.JSON(c.Args)
	return err == nil && !strings.Contains(masked, "[redacted]")
}

// showAction puts what would run in the post, and reports whether that's all of it.
func showAction(r room, v *post, c domain.ToolCall, runner string) bool {
	action := c.ApprovalAction(runner)
	if !unmasked(c) || redact.Secrets(action) != action || !r.fits(action) {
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

func (s *Service) showOutcome(ctx context.Context, v *post, c domain.ToolCall, w words.Call) {
	outcome, decision := words.Label("callStatus", string(c.Status)), "Approved"
	if c.Status == domain.CallRejected {
		outcome, decision = "Denied", "Denied" // like the button
	}
	v.Title = outcome + " · " + w.Ask
	if c.DecidedBy != "" {
		v.Buttons = []button{{Label: decision + " by " + redact.StoredText(s.person(ctx, c.DecidedBy)), Done: true}}
	}
	if c.Output == "" {
		return
	}
	text := redact.StoredText(c.Output)
	open := c.Status != domain.CallSucceeded && utf8.RuneCountInString(text) <= shortOutput
	v.Body = append([]block{{Kind: "fold", Summary: "Output", Open: open, Children: []block{{Kind: "code", Text: text}}}}, v.Body...)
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
