package responder

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

// mostSuggested is how many suggested rules the responder is reminded of.
const mostSuggested = 10

// suggestedBefore lists the rules that wait for an admin, and those one declined lately, latest first.
func (s *Service) suggestedBefore(ctx context.Context) ([]string, error) {
	rules, err := s.d.Tools.Suggestions(ctx, core.SuggestionQuery{})
	if err != nil {
		return nil, err
	}
	day := func(t time.Time) string { return t.UTC().Format("2 January") }
	var list []string
	for _, v := range rules {
		line := fmt.Sprintf("- %s: %s.", short(v.Rule.Name, nameLimit), short(v.Words, 400))
		switch {
		case v.State == core.SuggestionOpen:
			line += " Waits for an admin until " + day(v.Until) + "."
		case v.State == core.SuggestionDeclined && v.DecidedAt != nil:
			line += " An admin declined it on " + day(*v.DecidedAt)
			if v.Why != "" {
				line += ": “" + short(v.Why, 300) + "”"
			}
			line += "."
		default:
			continue
		}
		if list = append(list, line); len(list) == mostSuggested {
			break
		}
	}
	return list, nil
}

// askedFor lists what the responder couldn't simply do since the incident last opened, oldest first: what
// somebody had to approve, and what was refused, and by what. mayRepeat reports whether some of it could
// become a rule, so whether a person was asked for something and didn't say no.
func (s *Service) askedFor(ctx context.Context, i domain.Incident, calls []domain.ToolCall) (list []string, mayRepeat bool, err error) {
	rules, err := s.d.Store.PolicyRules(ctx)
	if err != nil {
		return nil, false, err
	}
	runners, err := s.d.Store.Runners(ctx)
	if err != nil {
		return nil, false, err
	}
	seen := map[string]bool{}
	for _, c := range slices.Backward(calls) {
		if c.RequestedAt.Before(i.ActiveSince) {
			break
		}
		if c.Actor.Kind == domain.ActorUser || c.Tool == domain.SuggestRule || domain.IsWebTool(c.Tool) {
			continue
		}
		answer := ""
		switch {
		case c.Decision == domain.EffectAsk:
			mayRepeat = mayRepeat || c.Status != domain.CallRejected
			answer = "It had to ask. " + decidedWhy(c, rules) + " "
			switch {
			case c.Status == domain.CallRejected:
				answer += "A person said no."
			case c.DecidedBy != "":
				answer += "A person approved it."
			default:
				answer += "Nobody answered."
			}
		case c.Decision == domain.EffectDeny:
			answer = "It was refused. " + decidedWhy(c, rules)
		case c.Status == domain.CallFailed && strings.HasPrefix(c.Output, runnerproto.NotAllowed):
			answer = "The host's own file refused it: " + short(c.Output, 300)
		default:
			continue
		}
		name := c.Tool
		if n := slices.IndexFunc(runners, func(r domain.Runner) bool { return c.RunnerID != nil && r.ID == *c.RunnerID }); n >= 0 {
			name += " on " + runners[n].Name
		}
		name += " " + arguments(mattering(c), 300)
		text := name + "\n" + answer
		if seen[text] {
			continue // the latest of the same is enough
		}
		seen[text] = true
		if c.Reason != "" {
			text += "\nIt gave as its reason: " + short(c.Reason, nameLimit)
		}
		list = append(list, clockTime(c.RequestedAt)+" "+text)
	}
	slices.Reverse(list)
	return list, mayRepeat, nil
}

// decidedWhy is what Firstline said when it asked or refused. That's a rule's own reason if it has one, which
// doesn't say which rule it was.
func decidedWhy(c domain.ToolCall, rules []domain.PolicyRule) string {
	text := short(c.DecisionWhy, 300)
	n := slices.IndexFunc(rules, func(r domain.PolicyRule) bool { return r.ID == c.RuleID })
	if n < 0 {
		return text
	}
	if reason := strings.TrimSpace(rules[n].Reason); reason != "" && strings.HasPrefix(c.DecisionWhy, reason) {
		return "The rule “" + rules[n].Name + "” says: " + text
	}
	return text
}

// mattering are the arguments of a call that a rule could be about.
func mattering(c domain.ToolCall) json.RawMessage {
	switch {
	case domain.IsCommand(c.Tool):
		return without(c.Args, "expected", "seconds", "uid", "containerId", "image")
	case c.Merges():
		return without(c.Args, "title", "checks", "edits", "undo", "hash")
	}
	if strings.Contains(c.Tool, "__") || strings.HasPrefix(c.Tool, "script_") {
		return c.Args // all that's in there is the tool's own
	}
	return without(c.Args)
}

// without leaves some arguments out, and whatever Firstline added.
func without(args json.RawMessage, names ...string) json.RawMessage {
	var all map[string]json.RawMessage
	if json.Unmarshal(args, &all) != nil {
		return args
	}
	for name := range all {
		if strings.HasPrefix(name, "_") || slices.Contains(names, name) {
			delete(all, name)
		}
	}
	left, _ := json.Marshal(all)
	return left
}
