package monitor

import (
	"context"
	"fmt"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

const (
	// lookAgain is ample for a runner that's there to be seen again: it renews its connection every
	// 15 seconds.
	lookAgain = 30 * time.Second
	// gone is how long nobody has seen a runner that's no longer there, even if the clock of the
	// replica that sees it is behind.
	gone = 2 * time.Minute
	// longestWait still asks about a job that runs once a month.
	longestWait = 7 * 24 * time.Hour
)

// silent reports whether the runner hasn't been seen since a report was due, and that can be why
// nothing came after a job's last word. If the connection broke before that word, the job gets
// through without it. One that's there is seen again soon, however far apart the clocks of two
// replicas are, so this can't put off a decision for ever.
func silent(on *domain.RunnerLink, last, due time.Time) bool {
	return on != nil && !on.Revoked && on.LastSeenAt != nil && on.LastSeenAt.Before(due) && follows(*on.LastSeenAt, last)
}

// lost reports whether the last time that the connection was down can be why nothing came.
func lost(on *domain.RunnerLink, last time.Time) bool {
	return on != nil && !on.Revoked && on.GapFrom != nil && on.GapUntil != nil && follows(*on.GapFrom, last)
}

func follows(from, last time.Time) bool { return from.After(last.Add(-time.Minute)) }

// overdue decides what a missing report means, and returns when to look again.
func (s *Service) overdue(ctx context.Context, m domain.Monitor, runners runnersInUse, now time.Time) (time.Time, error) {
	on := runners.of(m) // the runner where the job's component runs
	switch {
	case silent(on, *m.LastRunAt, m.NextRunAt):
		runners.waitedFor[on.ID] = true
		return now.Add(lookAgain), nil
	case m.CutOffAt == nil && lost(on, *m.LastRunAt) && !on.GapUntil.Before(m.ExpectedFrom()):
		return s.putOff(ctx, m, *on, now)
	}
	return m.DueAfterMiss(now), s.missed(ctx, m, now)
}

// putOff waits for the next report instead. A job gets this once, so one that has really stopped
// is noticed when that one is missing too.
func (s *Service) putOff(ctx context.Context, m domain.Monitor, on domain.RunnerLink, now time.Time) (time.Time, error) {
	next := m.DueAfter(now)
	if latest := now.Add(longestWait); next.After(latest) {
		next = latest
	}
	return next, s.Store.Tx(ctx, func(ctx context.Context) error {
		ok, err := s.Store.ClaimMonitor(ctx, m, next)
		if err != nil || !ok {
			return err
		}
		due := m.NextRunAt
		m.NextRunAt, m.CutOffAt = next, &due
		check, err := s.Store.Check(ctx, m.CheckID)
		if err != nil {
			return err
		}
		firing := check.State == domain.CheckFiring // and that has a reason of its own
		if !firing {
			m.LastError = fmt.Sprintf("The connection to %s was down when this was due. Waiting until %s", on.Name, next.In(m.Zone()).Format(timeShown))
		}
		if _, err := s.Store.FinishMonitor(ctx, m, next); err != nil || firing {
			return err
		}
		return s.Sink.Record(ctx, domain.BuiltinSourceID, "", []domain.Signal{{ExternalKey: m.ID, Name: m.Name, State: check.State, Summary: m.LastError}})
	})
}
