package responder

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/responder/engines"
	"github.com/zackpollard/firstline/internal/store"
)

const (
	// unavailableAfter is how long an incident waits for an engine to become ready
	// before people are told there's no responder.
	unavailableAfter = 2 * time.Minute
	// recordEvery is how often a turn's working time is saved, which is the most a
	// crash can hide from the time limit.
	recordEvery = 30 * time.Second

	interrupted = "Firstline restarted, or another replica took over, while the responder was working."
)

// Tick moves every run to where the incident, its messages and its limits say it
// should be. Turns run in goroutines bound to ctx.
func (s *Service) Tick(ctx context.Context) (time.Time, error) {
	set, err := s.d.Settings.Settings(ctx)
	if err != nil {
		return time.Time{}, err
	}
	runs, err := s.d.Store.LiveRuns(ctx)
	if err != nil {
		return time.Time{}, err
	}
	s.cancelStale(runs)
	sw, err := s.d.Store.ResponderSwitch(ctx)
	if err != nil {
		return time.Time{}, err
	}
	if sw.OffAt != nil {
		set.Responder.Enabled = false
	}

	w := &wake{}
	var errs []error
	step := func(what string, err error) {
		if err = moved(err); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", what, err))
		}
	}
	for _, run := range runs {
		if sw.Stopped(run.ID) {
			s.cancel(run.ID)
			step("stop "+run.ID, s.end(ctx, run, ending{to: domain.RunStopped, by: domain.System, title: "The responder was stopped", why: "It was switched off from the command line.", page: true}))
			continue
		}
		step("run "+run.ID, s.advance(ctx, set, run, w))
	}
	step("withdraw questions", s.withdrawQuestions(ctx))
	unserved, err := s.openRuns(ctx, set, w)
	step("open runs", err)
	step("start turns", s.startTurns(ctx, set, w))
	step("review incidents", s.learn(ctx, set.Responder))
	step("page for new checks", s.pageForLateChecks(ctx, set, unserved, w))
	return w.next, errors.Join(errs...)
}

// advance ends a run that has no reason to go on, and otherwise tells it what changed.
func (s *Service) advance(ctx context.Context, set domain.Settings, run domain.Run, w *wake) error {
	inc, err := s.d.Store.Incident(ctx, run.IncidentID)
	if err != nil {
		return err
	}
	var t *turn
	if run.Status == domain.RunWorking {
		t = s.current(run)
	}
	if over(run, inc) {
		return s.end(ctx, run, ending{to: domain.RunDone, by: domain.System, title: "The responder finished"})
	}
	if !set.Responder.Enabled {
		return s.end(ctx, run, ending{to: domain.RunStopped, by: domain.System, title: "The responder was stopped", why: "It was turned off in the settings."})
	}
	why, err := s.overLimit(ctx, set.Responder, &run, t, w)
	if err != nil {
		return err
	}
	if why != "" {
		s.cancel(run.ID) // at once, even if nobody can be paged until a later tick
		return s.handOver(ctx, run, why)
	}
	if run.Status == domain.RunWorking && t == nil {
		return s.retry(ctx, run, run.SessionID, interrupted, false)
	}
	if err := s.remindLimits(ctx, set.Responder, run, t, w); err != nil {
		return err
	}
	if err := s.tellNews(ctx, set, run, inc, w); err != nil {
		return err
	}
	if t == nil {
		return nil
	}
	if t.used.running(s.d.Clock.Now()) >= recordEvery {
		if err := s.record(ctx, t, engines.TurnResult{}); err != nil {
			return err
		}
	}
	return s.feed(ctx, t)
}

// over reports whether an incident has resolved since a run was put on it. If it has
// reopened too, the run belongs to the time before and the incident gets a new one.
func over(run domain.Run, inc domain.Incident) bool {
	return !inc.Status.Open() || run.CreatedAt.Before(inc.ActiveSince)
}

// overLimit says which limit a run has reached, or "".
func (s *Service) overLimit(ctx context.Context, set domain.ResponderSettings, run *domain.Run, t *turn, w *wake) (string, error) {
	actions, err := s.d.Store.CountRunActions(ctx, run.ID)
	if err != nil {
		return "", err
	}
	if actions != run.Actions {
		run.Actions = actions
		if err := s.d.Store.SetRunActions(ctx, run.ID, actions); err != nil {
			return "", err
		}
	}
	if set.MaxActions == 0 && actions == 0 {
		tried, err := s.d.Store.RunTriedAction(ctx, run.ID)
		if err != nil {
			return "", err
		}
		if tried {
			return "It needs to take an action, but the action limit is zero.", nil
		}
	}
	if actions > 0 && actions >= set.MaxActions {
		return fmt.Sprintf("It has taken %s, which is its limit.", count(actions, "action")), nil
	}
	if overCost(set, *run) {
		return fmt.Sprintf("It has cost $%.2f, and the limit is $%.2f.", run.CostUSD, set.MaxCostUSD), nil
	}
	left := time.Duration(set.MaxMinutes)*time.Minute - time.Duration(run.ActiveMS)*time.Millisecond
	if t != nil {
		now := s.d.Clock.Now()
		left -= t.used.running(now)
		w.at(now.Add(left))
	}
	if left <= 0 {
		return fmt.Sprintf("It has worked on this for %s, which is its limit.", count(int(set.MaxMinutes), "minute")), nil
	}
	return "", nil
}

func overCost(set domain.ResponderSettings, run domain.Run) bool {
	return set.MaxCostUSD > 0 && run.CostUSD >= set.MaxCostUSD
}

// withdrawQuestions closes questions from before an incident resolved.
func (s *Service) withdrawQuestions(ctx context.Context) error {
	return s.d.Store.Tx(ctx, func(ctx context.Context) error {
		incidents, err := s.d.Store.WithdrawStaleQuestions(ctx)
		if err != nil {
			return err
		}
		for _, incidentID := range incidents {
			if err := s.d.Publisher.Publish(ctx, core.EventQuestionChanged, incidentID, "", nil); err != nil {
				return err
			}
		}
		return nil
	})
}

// openRuns puts the responder on automatic incidents it isn't working yet. It returns
// the ones that should have a responder while none can take them, and tells people.
func (s *Service) openRuns(ctx context.Context, set domain.Settings, w *wake) (unserved map[string]bool, err error) {
	if !set.Responder.Enabled {
		return nil, nil
	}
	waiting, err := s.d.Store.IncidentsWithoutRun(ctx)
	if err != nil {
		return nil, err
	}
	unserved = map[string]bool{}
	var errs []error
	// Asked on every tick, so that Ready, which paging calls, has a recent answer.
	problem := s.problem(ctx, set.Responder.Engine)
	for _, inc := range waiting {
		if !inc.Severity.AtLeast(set.Responder.MinSeverity) {
			continue
		}
		if problem != "" {
			owned, err := s.hasOwner(ctx, inc)
			if err == nil && !owned {
				unserved[inc.ID] = true
				err = s.pageUnavailable(ctx, inc, problem, w)
			}
			errs = append(errs, err)
			continue
		}
		errs = append(errs, moved(s.openAutomatic(ctx, set, inc.ID)))
	}
	return unserved, errors.Join(errs...)
}

// hasOwner reports whether a person leads an incident, and still has an account to do it with.
func (s *Service) hasOwner(ctx context.Context, inc domain.Incident) (bool, error) {
	owner := ownerRef(inc)
	if owner == "" {
		return false, nil
	}
	u, err := s.d.Store.User(ctx, owner)
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	return err == nil && !u.Disabled, err
}

// openAutomatic looks at the incident again first: someone may have started and
// stopped a responder by hand since the tick read it, and that decision stands.
func (s *Service) openAutomatic(ctx context.Context, set domain.Settings, incidentID string) error {
	return s.d.Store.Tx(ctx, func(ctx context.Context) error {
		if err := s.d.Store.LockIncident(ctx, incidentID); err != nil {
			return err
		}
		inc, eligible, err := s.d.Store.AutomaticRunCandidate(ctx, incidentID, set.Responder)
		if err != nil || !eligible {
			return err
		}
		_, err = s.open(ctx, domain.System, set, inc)
		return err
	})
}

// pageUnavailable tells people once per opening that no responder can take an incident.
func (s *Service) pageUnavailable(ctx context.Context, inc domain.Incident, problem string, w *wake) error {
	if due := inc.ActiveSince.Add(unavailableAfter); s.d.Clock.Now().Before(due) {
		w.at(due)
		return nil
	}
	last, err := s.lastReason(ctx, inc.ID, domain.ReasonUnavailable)
	if err != nil || !last.Before(inc.ActiveSince) {
		return err
	}
	_, err = s.d.Pager.Page(ctx, domain.System, core.PageRequest{
		IncidentID: inc.ID, Kind: domain.ReasonUnavailable, Text: "The responder can't work on this: " + problem,
	})
	return err
}

// pageForLateChecks pages when a check joined an incident after its last run ended,
// because there's no agent left to tell.
func (s *Service) pageForLateChecks(ctx context.Context, set domain.Settings, unserved map[string]bool, w *wake) error {
	late, err := s.d.Store.LateJoiners(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, l := range late {
		if !unserved[l.IncidentID] {
			errs = append(errs, s.pageForLateCheck(ctx, set, l, w))
		}
	}
	return errors.Join(errs...)
}

func (s *Service) pageForLateCheck(ctx context.Context, set domain.Settings, l store.LateJoiner, w *wake) error {
	last, err := s.lastReason(ctx, l.IncidentID, domain.ReasonHandover)
	if err != nil {
		return err
	}
	joined := 0
	for _, at := range l.Joined {
		if at.After(last) {
			joined++
		}
	}
	if joined == 0 {
		return nil
	}
	if due := last.Add(time.Duration(set.Paging.RemindMinutes) * time.Minute); s.d.Clock.Now().Before(due) {
		w.at(due)
		return nil
	}
	_, err = s.d.Pager.Page(ctx, domain.System, core.PageRequest{
		IncidentID: l.IncidentID, Kind: domain.ReasonHandover,
		Text: fmt.Sprintf("%s joined this incident, and the responder is no longer working on it.", count(joined, "more check")),
	})
	return err
}

// lastReason is when an incident was last paged for a reason, or the zero time.
func (s *Service) lastReason(ctx context.Context, incidentID string, kind domain.PageReasonKind) (time.Time, error) {
	pages, err := s.d.Store.IncidentPages(ctx, incidentID)
	if err != nil {
		return time.Time{}, err
	}
	var last time.Time
	for _, p := range pages {
		for _, r := range p.Reasons {
			if r.Kind == kind && r.At.After(last) {
				last = r.At
			}
		}
	}
	return last, nil
}

func count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}
