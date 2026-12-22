package monitor

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
)

// headStart is how long an overdue heartbeat waits once this replica leads. Pings may have
// been lost while nobody could take them, so leave time for the next one, within reason.
func headStart(m domain.Monitor) time.Duration {
	wait := 5 * time.Minute
	if every := interval(m); every > 0 { // a schedule has none
		wait = min(wait, every)
	}
	return wait + time.Duration(m.Config.HeartbeatGrace)*time.Second
}

const timeShown = "2006-01-02 15:04 MST"

func noPing(m domain.Monitor) string {
	if m.LastOKAt == nil {
		return "the job has never reported success"
	}
	return "the job hasn't reported success since " + m.LastOKAt.In(m.Zone()).Format(timeShown)
}

// report is what a job said. Its state is that of the run, or logged for a note.
type report struct {
	rid      string
	state    domain.JobState
	exitCode *int
	output   string
}

func (r report) problem() string {
	switch {
	case r.state != domain.JobFailed:
		return ""
	case r.exitCode != nil:
		return fmt.Sprintf("the job ended with exit code %d", *r.exitCode)
	}
	return "job reported a failure"
}

// report takes in what a job said about itself. The caller holds the monitor.
func (s *Service) report(ctx context.Context, m domain.Monitor, r report) error {
	now := s.Clock.Now()
	before := m.NextRunAt
	if r.state == domain.JobRunning {
		if err := s.Store.AddMonitorRun(ctx, m.ID, domain.MonitorRun{RID: r.rid, State: r.state, StartedAt: &now, Output: lastOutput("", r.output)}); err != nil {
			return err
		}
		// The first start arms the deadline. Later ones leave it alone: a job that
		// starts every time and never finishes has to be missed.
		if m.LastRunAt != nil {
			return nil
		}
		m.LastRunAt, m.NextRunAt = &now, m.DueAfter(now)
		_, err := s.Store.FinishMonitor(ctx, m, before)
		return err
	}
	run, err := s.Store.OpenMonitorRun(ctx, m.ID, r.rid)
	open := err == nil
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return err
	}
	run.Output = lastOutput(run.Output, r.output)
	if r.state != domain.JobLogged || !open {
		run.State, run.EndedAt, run.ExitCode = r.state, &now, r.exitCode
	}
	if open {
		err = s.Store.SaveMonitorRun(ctx, run)
	} else {
		run.RID = r.rid
		err = s.Store.AddMonitorRun(ctx, m.ID, run)
	}
	if err != nil || r.state == domain.JobLogged {
		return err
	}
	m.LastRunAt, m.NextRunAt, m.CutOffAt = &now, m.DueAfter(now), nil
	tally(&m, now, r.problem())
	return s.settle(ctx, m, before)
}

func (s *Service) settle(ctx context.Context, m domain.Monitor, claimed time.Time) error {
	signals, err := s.finish(ctx, m, claimed)
	if err != nil {
		return err
	}
	return s.Sink.Record(ctx, domain.BuiltinSourceID, "", signals)
}

const outputKept = 10_000

// lastOutput joins what a run said, and keeps the end: that's where a job says what went wrong.
func lastOutput(before, more string) string {
	text := strings.Trim(before+"\n"+more, "\n")
	if len(text) <= outputKept {
		return text
	}
	text = text[len(text)-outputKept:]
	for !utf8.RuneStart(text[0]) {
		text = text[1:]
	}
	return text
}

// A missed ping has no external effect. Claim and observation commit together.
func (s *Service) missed(ctx context.Context, m domain.Monitor, now time.Time) error {
	return s.Store.Tx(ctx, func(ctx context.Context) error {
		next := m.DueAfterMiss(now)
		ok, err := s.Store.ClaimMonitor(ctx, m, next)
		if err != nil || !ok {
			return err
		}
		problem, err := s.whyMissed(ctx, m)
		if err != nil {
			return err
		}
		m.NextRunAt = next
		tally(&m, now, problem)
		return s.settle(ctx, m, next)
	})
}

// whyMissed blames the run that should have reported if that's still going. It fails here, so that
// it doesn't count again when its time is up.
func (s *Service) whyMissed(ctx context.Context, m domain.Monitor) (string, error) {
	run, err := s.Store.LastStartedRun(ctx, m.ID)
	switch {
	case errors.Is(err, domain.ErrNotFound):
	case err != nil:
		return "", err
	case m.CountsUnfinished() && run.State == domain.JobRunning && !run.StartedAt.Before(m.ExpectedFrom()):
		_, err := s.Store.GiveUpMonitorRun(ctx, run.ID, domain.JobUnfinished)
		return unfinishedSince(m, *run.StartedAt), err
	}
	return noPing(m), nil
}

func unfinishedSince(m domain.Monitor, started time.Time) string {
	return fmt.Sprintf("Started %s and hasn't finished", started.In(m.Zone()).Format(timeShown))
}

// unfinished fails the runs whose time is up, and says when the next one's will be.
func (s *Service) unfinished(ctx context.Context, on runnersInUse, now time.Time) (next time.Time, errs []error) {
	runs, monitors, err := s.Store.GoingMonitorRuns(ctx)
	if err != nil {
		return next, []error{err}
	}
	for _, run := range runs {
		m, ok := monitors[run.MonitorID]
		if !ok || !m.CountsUnfinished() {
			continue
		}
		at := run.StartedAt.Add(m.RunLimit())
		if earliest := s.leadingSince.Add(headStart(m)); at.Before(earliest) {
			at = earliest
		}
		link, as := on.of(m), domain.JobUnfinished
		switch away := silent(link, run.StartedAt, at); {
		case at.After(now):
		case away && now.Sub(*link.LastSeenAt) < gone: // too soon to say
			at = now.Add(lookAgain)
		case away || lost(link, run.StartedAt):
			as = domain.JobUnknown
		}
		if at.After(now) {
			if next.IsZero() || at.Before(next) {
				next = at
			}
			continue
		}
		if err := s.giveUp(ctx, run, as, now); err != nil {
			errs = append(errs, fmt.Errorf("heartbeat %s: %w", m.ID, err))
		}
	}
	return next, errs
}

// giveUp leaves the last report alone, because the job didn't report. The deadline that waited for
// this run gives way to the next one, so that the run counts once and hides no other. If the
// connection to its runner was down since it began, it may have ended without us knowing.
func (s *Service) giveUp(ctx context.Context, run store.GoingRun, as domain.JobState, now time.Time) error {
	return s.Store.RetryTx(ctx, func(ctx context.Context) error {
		m, err := s.Store.LockMonitor(ctx, run.MonitorID)
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		// An edit or the job itself may have been faster.
		if !m.Enabled || !m.CountsUnfinished() || run.StartedAt.Add(m.RunLimit()).After(now) {
			return nil
		}
		ok, err := s.Store.GiveUpMonitorRun(ctx, run.ID, as)
		if err != nil || !ok || as == domain.JobUnknown {
			return err
		}
		before := m.NextRunAt
		if !run.StartedAt.Before(m.ExpectedFrom()) {
			m.NextRunAt = m.DueAfterMiss(before)
		}
		tally(&m, now, unfinishedSince(m, run.StartedAt))
		return s.settle(ctx, m, before)
	})
}
