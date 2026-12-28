package responder

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
)

const (
	historyOpening = 5
	historyNewest  = 1000     // more than fit in historyBudget
	historyBudget  = 24 << 10 // bytes
	entryLimit     = 600
)

// recap stands in for a conversation the engine no longer has.
func (s *Service) recap(ctx context.Context, inc domain.Incident) (string, error) {
	history, err := s.history(ctx, inc.ID)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("You've already been working on incident #%d, but your earlier conversation isn't available any more. "+
		"This is what the incident's log says happened, what you did included. Carry on from here.\n", inc.Number) +
		redact.Untrusted("incident history", history), nil
}

// history tells an incident from its timeline and what the responder said, oldest
// first. When it's too long the middle goes: how it started and what's newest matter most.
func (s *Service) history(ctx context.Context, incidentID string) (string, error) {
	entries, err := s.d.Store.Timeline(ctx, incidentID, 0, historyOpening)
	if err != nil {
		return "", err
	}
	newest, err := s.d.Store.TimelineTail(ctx, incidentID, historyNewest)
	if err != nil {
		return "", err
	}
	for _, e := range newest {
		if len(entries) == 0 || e.Seq > entries[len(entries)-1].Seq {
			entries = append(entries, e)
		}
	}
	texts, err := s.d.Store.AgentTexts(ctx, incidentID, 100)
	if err != nil {
		return "", err
	}
	type line struct {
		at   time.Time
		text string
	}
	lines := make([]line, 0, len(entries)+len(texts))
	for _, e := range entries {
		text := e.Title
		if e.Body != "" {
			text += ": " + e.Body
		}
		lines = append(lines, line{e.CreatedAt, fmt.Sprintf("%s (%s) %s", stamp(e.CreatedAt), e.Actor.Kind, short(text, entryLimit))})
	}
	for _, m := range texts {
		lines = append(lines, line{m.CreatedAt, fmt.Sprintf("%s (agent) said: %s", stamp(m.CreatedAt), short(m.Body, entryLimit))})
	}
	slices.SortStableFunc(lines, func(a, b line) int { return a.at.Compare(b.at) })

	var head, tail []string
	for _, l := range lines[:min(historyOpening, len(lines))] {
		head = append(head, l.text)
	}
	rest, size := lines[len(head):], 0
	for i := len(rest) - 1; i >= 0; i-- {
		if size += len(rest[i].text) + 1; size > historyBudget {
			tail = append(tail, "[older entries left out]")
			break
		}
		tail = append(tail, rest[i].text)
	}
	slices.Reverse(tail)
	return strings.Join(append(head, tail...), "\n"), nil
}

// restartNote opens the first turn after a failure. It lists the tool calls made
// in the interrupted turn, because the agent may not remember them.
func (s *Service) restartNote(ctx context.Context, run domain.Run) (domain.Message, error) {
	var since time.Time
	last, err := s.d.Store.LastTurnEnd(ctx, run)
	if err != nil {
		return domain.Message{}, err
	}
	if last != nil {
		since = *last
	}
	calls, err := s.d.Store.RunToolCallsSince(ctx, run.ID, since)
	if err != nil {
		return domain.Message{}, err
	}
	body := "Your last turn was cut short, so some of the messages after this one may be repeats. Each has an ID to tell you."
	if len(calls) == 0 {
		body += " You hadn't called any tools in it."
	} else {
		runners, err := s.d.Store.Runners(ctx)
		if err != nil {
			return domain.Message{}, err
		}
		var lines []string
		for _, c := range calls {
			// A clipped memory can lose its author and confirmation label.
			if c.Tool == "recall" || c.Tool == "remember" || c.Tool == "update_memory" {
				lines = append(lines, fmt.Sprintf("- %s: %s %s. Use recall to check the current memory.", stamp(c.RequestedAt), c.Tool, c.Status))
				continue
			}
			c.ShowRequest()
			if c.Tool == domain.SuggestRule { // its sentences are long, and would leave no room for the rule
				c.Args = without(c.Args, "needed", "also", "why")
			}
			line := fmt.Sprintf("- %s: %s %s", stamp(c.RequestedAt), c.Tool, arguments(c.Args, 300))
			if c.RunnerID != nil {
				if i := slices.IndexFunc(runners, func(r domain.Runner) bool { return r.ID == *c.RunnerID }); i >= 0 {
					line += " on " + runners[i].Name
				}
			}
			lines = append(lines, line+" -> "+outcome(c))
		}
		body += " These are the tool calls you made in it. Check what they did before you repeat any that changes something.\n" +
			redact.Untrusted("your earlier tool calls", strings.Join(lines, "\n"))
	}
	return domain.Message{IncidentID: run.IncidentID, RunID: &run.ID, Kind: domain.MessageNote, RefID: "restart", Body: body}, nil
}

func outcome(c domain.ToolCall) string {
	if c.CommandLost() {
		return "nobody knows how it ended. " + c.Ran.FailureNotice() + " " + short(c.Output, 300)
	}
	switch c.Status {
	case domain.CallPendingApproval:
		return "waiting for approval"
	case domain.CallApproved:
		return "approved, about to run"
	case domain.CallRunning:
		return "still running, or lost"
	case domain.CallFailed:
		return "failed: " + c.Ran.FailureNotice() + " " + short(c.Output, 300)
	case domain.CallSucceeded:
		return string(c.Status) + ": " + short(c.Output, 300)
	default:
		return string(c.Status)
	}
}
