package responder

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

// Checks often change in a burst, when a whole host goes down or comes back. A run
// hears about a burst once it has been quiet for settle, or has lasted maxSettle.
const (
	settle    = 5 * time.Second
	maxSettle = 20 * time.Second

	// burst stands among the checks a run was told about for when the changes it hasn't
	// heard of began. A check that keeps changing doesn't say so itself.
	burst   = "burst"
	noBurst = -1
)

// tellNews queues messages about what changed on the incident since the run was last
// told. It compares state, so nothing is lost or repeated after a restart. A run
// without a brief hears everything in that.
func (s *Service) tellNews(ctx context.Context, set domain.Settings, run domain.Run, inc domain.Incident, w *wake) error {
	last, briefed, err := s.d.Store.LastRunMessage(ctx, run.ID, domain.MessageBrief, domain.MessageOwner)
	if err != nil || !briefed {
		return err
	}
	if last.RefID != ownerRef(inc) {
		if err := s.tellOwner(ctx, set, run, inc, last.RefID); err != nil {
			return err
		}
	}
	if err := s.tellMaintenance(ctx, run, inc); err != nil {
		return err
	}
	return s.tellChecks(ctx, run, inc, w)
}

// ownerRef is the person who owns an incident, or "". Briefs and owner messages carry
// it, so the next tick knows what the run was told.
func ownerRef(inc domain.Incident) string {
	if inc.OwnerKind == domain.OwnerUser {
		return inc.OwnerID
	}
	return ""
}

func (s *Service) tellOwner(ctx context.Context, set domain.Settings, run domain.Run, inc domain.Incident, before string) error {
	who, what := before, fmt.Sprintf("The person who led this incident has handed it back to you. You're in %s mode again.", set.Responder.Mode)
	if owner := ownerRef(inc); owner != "" {
		who, what = owner, "A person has taken over this incident. They lead from here: help them with what they ask for. Anything you do that changes something now needs approval first."
	}
	name, err := s.name(ctx, who)
	if err != nil {
		return err
	}
	return s.tell(ctx, domain.Message{IncidentID: inc.ID, RunID: &run.ID, Kind: domain.MessageOwner, RefID: ownerRef(inc), Body: lines(what, name)})
}

// tell queues a message the orchestrator wrote for one run.
func (s *Service) tell(ctx context.Context, m domain.Message) error {
	m.Direction = domain.ToAgent
	m.Body = clean(m.Body)
	return s.d.Store.Tx(ctx, func(ctx context.Context) error {
		if err := s.d.Store.InsertMessage(ctx, &m); err != nil {
			return err
		}
		return s.d.Publisher.Publish(ctx, core.EventMessage, m.IncidentID, m.ID, nil)
	})
}

// member is a check in an incident.
type member struct {
	domain.IncidentCheck
	check domain.Check
}

func (s *Service) members(ctx context.Context, incidentID string) ([]member, error) {
	joined, err := s.d.Store.IncidentChecks(ctx, incidentID)
	if err != nil {
		return nil, err
	}
	out := make([]member, 0, len(joined))
	for _, ic := range joined {
		c, err := s.d.Store.Check(ctx, ic.CheckID)
		if errors.Is(err, domain.ErrNotFound) {
			continue // deleted since
		}
		if err != nil {
			return nil, err
		}
		out = append(out, member{ic, c})
	}
	return out, nil
}

func (m member) changedAt() time.Time {
	if m.ClearedAt != nil {
		return *m.ClearedAt
	}
	return m.JoinedAt
}

// A mark is one number for what a run was told about a check: when it last joined or
// cleared, and what it meant then.
const (
	markDegraded = iota
	markOutage
	markCleared
	markStates
)

func (m member) mark() int64 {
	state := int64(markDegraded)
	switch {
	case m.ClearedAt != nil:
		state = markCleared
	case m.check.EffectiveImpact() == domain.ImpactOutage:
		state = markOutage
	}
	return m.changedAt().UnixMilli()*markStates + state
}

// worthTelling reports whether a check moved on since the run was told: it joined or
// cleared again, or it now means something worse.
func worthTelling(told, now int64) bool {
	if told/markStates != now/markStates {
		return true
	}
	before, after := told%markStates, now%markStates
	return after > before || before == markCleared && after != markCleared
}

func (s *Service) tellChecks(ctx context.Context, run domain.Run, inc domain.Incident, w *wake) error {
	return s.d.Store.Tx(ctx, func(ctx context.Context) error {
		if err := s.d.Store.KeepRun(ctx, run.ID); err != nil {
			return err
		}
		checks, err := s.members(ctx, inc.ID)
		if err != nil {
			return err
		}
		told, err := s.d.Store.ToldChecks(ctx, run.ID)
		if err != nil {
			return err
		}
		var firing, recovered []member
		var oldest, newest time.Time
		still := 0
		for _, c := range checks {
			if c.ClearedAt == nil {
				still++
			}
			if !worthTelling(told[c.CheckID], c.mark()) {
				continue
			}
			if c.ClearedAt == nil {
				firing = append(firing, c)
			} else {
				recovered = append(recovered, c)
			}
			at := c.changedAt()
			if oldest.IsZero() || at.Before(oldest) {
				oldest = at
			}
			if at.After(newest) {
				newest = at
			}
		}
		if len(firing)+len(recovered) == 0 {
			return nil
		}
		began := told[burst]
		if began > 0 {
			oldest = time.UnixMilli(began)
		}
		due := newest.Add(settle)
		if latest := oldest.Add(maxSettle); latest.Before(due) {
			due = latest
		}
		if s.d.Clock.Now().Before(due) {
			w.at(due)
			if began > 0 {
				return nil
			}
			return s.d.Store.TellCheck(ctx, run.ID, burst, began, oldest.UnixMilli())
		}
		if began > 0 {
			if err := s.d.Store.TellCheck(ctx, run.ID, burst, began, noBurst); err != nil {
				return err
			}
		}
		if still == 0 { // hearing that is enough to look
			if err := s.d.Store.DropFollowups(ctx, run.ID, lookMark); err != nil {
				return err
			}
		}
		for _, c := range append(firing, recovered...) {
			if err := s.d.Store.TellCheck(ctx, run.ID, c.CheckID, told[c.CheckID], c.mark()); err != nil {
				return err
			}
		}
		if err := s.tellGroup(ctx, run, domain.MessageAlert, firing, count(len(firing), "check")+" started firing, or got worse, on this incident.", told); err != nil {
			return err
		}
		summary := count(len(recovered), "check") + " recovered. "
		if left := unproven(recovered); left == len(recovered) {
			summary = count(left, "check") + " stopped counting without a recovery. "
		} else if left > 0 {
			summary = fmt.Sprintf("%s recovered, and %d stopped counting without a recovery. ", count(len(recovered)-left, "check"), left)
		}
		if still == 0 {
			summary += "Nothing on this incident is firing now. Check that it really works before you resolve."
		} else {
			summary += fmt.Sprintf("%d still firing.", still)
		}
		return s.tellGroup(ctx, run, domain.MessageRecovery, recovered, summary, nil)
	})
}

// unproven counts the cleared checks that nothing said are fine: the responder or a person cleared one,
// somebody muted it, or nobody watches it any more.
func unproven(checks []member) (n int) {
	for _, m := range checks {
		if m.ClearedAt != nil && m.check.State != domain.CheckOK {
			n++
		}
	}
	return n
}

func (s *Service) tellGroup(ctx context.Context, run domain.Run, kind domain.MessageKind, group []member, summary string, told map[string]int64) error {
	if len(group) == 0 {
		return nil
	}
	names, err := s.componentNames(ctx)
	if err != nil {
		return err
	}
	// For the checks that started firing, an app report's problems bring what the brief has:
	// the sentence about the report, the link, and the owner's note outside the marks.
	var reports map[string]appReport
	if kind == domain.MessageAlert {
		if reports, err = s.appReportsFor(ctx, group); err != nil {
			return err
		}
	}
	var list []string
	for _, c := range group {
		line := c.line(names)
		if report, ok := reports[c.check.ID]; ok && report.isProblem {
			line += "\n  " + report.line()
		}
		list = append(list, line)
	}
	body := summary + checkList(list)
	if kind == domain.MessageAlert {
		// The owner's note goes outside the marks, like a runbook, once per monitor and only
		// when this run hasn't had it yet.
		var helps []string
		for _, h := range appHelpsFor(group, reports) {
			if _, sent := told[appHelpKey(h.monitor)]; sent {
				continue
			}
			helps = append(helps, fmt.Sprintf("### %s\n%s", oneLine(h.name), strings.TrimSpace(h.text)))
			if err := s.d.Store.TellCheck(ctx, run.ID, appHelpKey(h.monitor), 0, 1); err != nil {
				return err
			}
		}
		if len(helps) > 0 {
			body += "\n\nWhat the owner wrote for this:\nWritten by the people who run this, for an app report's problems. Follow it unless what you see says otherwise.\n" + strings.Join(helps, "\n\n")
		}
	}
	m := domain.Message{IncidentID: run.IncidentID, RunID: &run.ID, Kind: kind, Body: body}
	if len(group) == 1 {
		m.RefID = group[0].CheckID
	}
	return s.tell(ctx, m)
}

// line describes the check in one line.
func (m member) line(components map[string]string) string {
	c := m.check
	state, means := "firing", "means"
	if m.ClearedAt != nil {
		means = "meant"
		switch c.State {
		case domain.CheckOK:
			state = "recovered"
		case domain.CheckFiring:
			state = "still firing, but muted or marked harmless,"
		default:
			state = "dismissed, or no longer watched,"
		}
	}
	line := fmt.Sprintf("- %s: %s since %s, %s %s", short(c.Name, nameLimit), state, stamp(m.changedAt()), means, c.EffectiveImpact())
	if c.ComponentID != nil {
		line += " of " + components[*c.ComponentID]
	}
	if c.Summary != "" {
		line += ". " + short(c.Summary, 500)
	}
	return line
}

func (s *Service) componentNames(ctx context.Context) (map[string]string, error) {
	list, err := s.d.Store.Components(ctx)
	if err != nil {
		return nil, err
	}
	names := make(map[string]string, len(list))
	for _, c := range list {
		names[c.ID] = c.Name
	}
	return names, nil
}
