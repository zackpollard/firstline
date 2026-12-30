package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
)

// What a check said before an action says nothing about how the action went. This file sees to it that
// somebody looks again, tells the responder what hasn't, and refuses a verdict that came too early.

const waitingShown = 10 // checks that a result names

// lookAgain has our own monitors look at once when an action ends, instead of when they're next due.
// A merged change isn't on any host yet.
func (s *Service) lookAgain(ctx context.Context, call domain.ToolCall, res result) error {
	if !call.Class.Acts() || call.IncidentID == nil || res.ran == domain.RanNo || call.Merges() {
		return nil
	}
	checks, err := s.Store.LookAgain(ctx, *call.IncidentID)
	if err != nil {
		return err
	}
	for _, id := range checks {
		if err := s.Publisher.Publish(ctx, core.EventCheckChanged, *call.IncidentID, id, nil); err != nil {
			return err
		}
	}
	return nil
}

// outlook tells a machine what hasn't looked since its action ended, and when that can be judged. What
// a merged change says itself is more to the point.
func (s *Service) outlook(ctx context.Context, call domain.ToolCall) (string, error) {
	from, ok := call.Settles()
	if !ok || call.IncidentID == nil || call.Merges() || call.Actor.Kind == domain.ActorUser {
		return "", nil
	}
	ended, at := *call.FinishedAt, clockTime(from)
	checks, err := s.Store.FiringIncidentChecks(ctx, *call.IncidentID)
	if err != nil {
		return "", err
	}
	text := "What was seen before " + clockTime(ended) + " doesn't say whether this helped."
	var waiting []string
	failing, appReport, appBlocked := false, false, false
	for _, c := range checks {
		if !c.Counts() {
			continue
		}
		failing = true
		if mon, err := s.Store.AppMonitorOfCheck(ctx, c); err != nil {
			return "", err
		} else if mon != nil {
			// The sentence about looking once is only true while the monitor is on and somebody
			// can look at it, and it stands only if every app report here can be looked at.
			if mon.Enabled && mon.UncheckedSince == nil {
				appReport = true
			} else {
				appBlocked = true
			}
		}
		if c.LastSeenAt.After(ended) {
			continue
		}
		next, err := s.nextLook(ctx, c)
		if err != nil {
			return "", err
		}
		waiting = append(waiting, "- "+domain.Visible(short(c.Name, 200))+": "+next)
	}
	if !failing {
		return text + " No check is failing here, so look for yourself.", nil
	}
	if len(waiting) > 0 {
		text += " These checks haven't looked since:\n" + checkLines(waiting) + "\n"
	} else {
		text += " "
	}
	text += "Judge it at " + at + " at the earliest, by a check that has reported since, which get_checks shows, or by looking yourself. " +
		"Until then don't call it failed and don't try another fix. If it's one step of a fix, go on with the next one."
	if appReport && !appBlocked {
		// Rule 2 of the design: an app report is looked at once after an action, so the responder
		// doesn't wait for its next scheduled look or ask anyone to check it.
		text += " An app report is looked at by itself after an action, so don't ask anyone to check it."
	}
	if call.RunID != nil {
		text += " If there's nothing to do but wait, end your turn: you'll hear when a check recovers, and at " + at + " you'll be asked to look again if one still fails."
	}
	return text, nil
}

// checkLines lists checks as data, because outsiders name them.
func checkLines(lines []string) string {
	if more := len(lines) - waitingShown; more > 0 {
		lines = append(lines[:waitingShown], fmt.Sprintf("- and %d more", more))
	}
	return redact.Untrusted("checks", strings.Join(lines, "\n"))
}

// nextLook says when a check can report next. Most tools only report what changes.
func (s *Service) nextLook(ctx context.Context, c domain.Check) (string, error) {
	const onChange = "it may only report again once something changes"
	if c.SourceID != domain.BuiltinSourceID {
		return onChange, nil
	}
	// A derived check's key starts with its monitor's id, so a problem's check is looked at by
	// its monitor too.
	monitorID, _, _ := strings.Cut(c.ExternalKey, ":")
	m, err := s.Store.Monitor(ctx, monitorID)
	switch {
	case errors.Is(err, domain.ErrNotFound): // a runner's connection, or what can't be checked
		return "Firstline looks every minute", nil
	case err != nil:
		return "", err
	case !m.Enabled:
		return "nothing looks at it, because its monitor is switched off", nil
	case m.UncheckedSince != nil:
		return "nobody can look at it at the moment", nil
	case m.NextRunAt.After(s.Clock.Now()):
		if m.Kind == domain.MonitorHeartbeat {
			return "its job has to report by " + clockTime(m.NextRunAt), nil
		}
		return "Firstline looks at " + clockTime(m.NextRunAt), nil
	case m.Kind == domain.MonitorHeartbeat:
		return "its job's report is overdue, and the next one says more", nil
	default:
		return "Firstline is looking now", nil
	}
}

func clockTime(t time.Time) string { return t.UTC().Format(time.TimeOnly) + " UTC" }

// tooEarly refuses to record that the last action failed while nothing after it shows that. An error
// that it returned does, and so does a person who says so.
func (s *Service) tooEarly(ctx context.Context, c platformCall) error {
	if c.call.Actor.Kind == domain.ActorUser {
		return nil
	}
	last, err := s.Store.LastAction(ctx, c.incident.ID)
	if err != nil || last == nil {
		return err
	}
	const instead = " Without action_failed, this is saved as an ordinary note."
	if last.FinishedAt == nil {
		return domain.Invalid("action_failed", "The last action is still running, so wait for its result."+instead)
	}
	from, ok := last.Settles()
	if !ok {
		return nil
	}
	ended := *last.FinishedAt
	if s.Clock.Now().Before(from) {
		return domain.Invalid("action_failed", "The last action only ended at %s, so nothing shows yet that it didn't help. Look again from %s."+instead, clockTime(ended), clockTime(from))
	}
	if c.call.Actor.Kind != domain.ActorAgent {
		return nil // it can look in ways that aren't recorded here
	}
	seen, err := s.Store.FailureSeen(ctx, *c.incident, *last)
	if err != nil || seen {
		return err
	}
	const look = " Do that with a tool that reads, and then say how it went." + instead
	if last.Merges() {
		return domain.Invalid("action_failed", "The change was merged at %s. What a check says since can still be about the old version, and you haven't looked yourself. See first if the new one is running."+look, clockTime(ended))
	}
	return domain.Invalid("action_failed", "No check that this was about has reported that it still fails since the last action ended at %s, and you haven't looked yourself."+look, clockTime(ended))
}
