package monitor

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

func (s *Service) Name() string    { return "monitors" }
func (s *Service) Wakes() []string { return []string{core.EventCheckChanged} }

// commitTime is ample for storing a result once its probe ended. SQLite waits up to
// 10 seconds for another writer.
const commitTime = 15 * time.Second

func interval(m domain.Monitor) time.Duration { return time.Duration(m.IntervalSeconds) * time.Second }

func (s *Service) Tick(ctx context.Context) (time.Time, error) {
	now := s.Clock.Now()
	if term := ctx.Done(); s.leadingSince.IsZero() || s.term != term {
		s.term, s.leadingSince = term, now
	}
	list, next, err := s.Store.ScheduledMonitors(ctx, now)
	if err != nil {
		return time.Time{}, err
	}
	var due []domain.Monitor
	var errs []error
	for _, m := range list {
		at := m.NextRunAt
		if m.Kind == domain.MonitorHeartbeat {
			if earliest := s.leadingSince.Add(headStart(m)); at.Before(earliest) {
				at = earliest
			}
		}
		if !at.After(now) {
			at = now.Add(interval(m))
			if m.Kind == domain.MonitorHeartbeat {
				if err := s.missed(ctx, m, now); err != nil {
					errs = append(errs, fmt.Errorf("heartbeat %s: %w", m.ID, err))
				}
			} else {
				due = append(due, m)
			}
		}
		if next.IsZero() || at.Before(next) {
			next = at
		}
	}
	s.launch(ctx, due)
	// A probe that outlasts its interval sets its next run when it ends, and nothing
	// announces that. Monitors that found no free slot are still due too.
	if soon := now.Add(time.Second); len(s.slots) > 0 && soon.Before(next) {
		next = soon
	}
	return next, errors.Join(errs...)
}

// launch probes the due monitors in as many free slots as there are. Workers claim
// just before dialing, so a lost leader leaves queued monitors due.
func (s *Service) launch(ctx context.Context, due []domain.Monitor) {
	jobs := make(chan domain.Monitor, len(due))
	for _, m := range due {
		jobs <- m
	}
	close(jobs)
	for i := 0; i < min(len(due), cap(s.slots)); i++ {
		select {
		case s.slots <- struct{}{}:
			go func() {
				defer func() { <-s.slots }()
				for m := range jobs {
					if ctx.Err() != nil {
						return
					}
					if _, err := s.run(ctx, m); err != nil && ctx.Err() == nil && !errors.Is(err, domain.ErrConflict) {
						s.Log.Error("Could not record monitor result", "monitor", m.ID, "error", err)
					}
				}
			}()
		default:
			return
		}
	}
}

func (s *Service) RunNow(ctx context.Context, monitorID string) (*domain.Monitor, error) {
	m, err := s.Store.Monitor(ctx, monitorID)
	if err != nil {
		return nil, err
	}
	if !m.Enabled {
		return nil, domain.Invalid("enabled", "this monitor is switched off")
	}
	if m.Kind == domain.MonitorHeartbeat {
		return nil, domain.Invalid("kind", "a heartbeat waits for a ping")
	}
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return s.run(ctx, m)
}

func (s *Service) run(ctx context.Context, m domain.Monitor) (*domain.Monitor, error) {
	now := s.Clock.Now()
	// A slow probe can outlast its interval. Hold the claim until its result must have
	// committed, or the next run would discard it. The usual cadence returns with the result.
	claimed := now.Add(max(interval(m), time.Duration(m.TimeoutSeconds)*time.Second+commitTime))
	if claimed.Equal(m.NextRunAt) {
		claimed = claimed.Add(time.Millisecond)
	}
	ok, err := s.Store.ClaimMonitor(ctx, m, claimed)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, domain.Conflict("This monitor is already being checked.")
	}
	start := s.Clock.Now()
	problem := s.probe(ctx, m)
	end := s.Clock.Now()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	m.LastLatencyMS = new(end.Sub(start).Milliseconds())
	m.NextRunAt = now.Add(interval(m))
	err = s.Store.Tx(ctx, func(ctx context.Context) error {
		return s.finish(ctx, &m, claimed, end, problem)
	})
	if err != nil {
		return nil, err
	}
	return &m, nil
}

func (s *Service) finish(ctx context.Context, m *domain.Monitor, claimed, now time.Time, problem error) error {
	m.LastRunAt = &now
	state := domain.CheckOK
	if problem == nil {
		m.LastOKAt = &now
		m.LastError = ""
		m.Failures = 0
	} else {
		m.LastError = problem.Error()
		m.Failures++
		state = domain.CheckFiring
		if m.Failures < m.FailuresToFire {
			// Too few failures to say it's down, but no reason to say it's up either.
			check, err := s.Store.Check(ctx, m.CheckID)
			if err != nil {
				return err
			}
			state = check.State
		}
	}
	ok, err := s.Store.FinishMonitor(ctx, *m, claimed)
	if err != nil {
		return err
	}
	if !ok {
		return domain.Conflict("This monitor was edited or checked again in the meantime, so this result doesn't count.")
	}
	// Without a time or key, every run of the same state counts as one alert.
	sig := domain.Signal{ExternalKey: m.ID, Name: m.Name, State: state, Summary: m.LastError}
	return s.Sink.Record(ctx, domain.BuiltinSourceID, "", []domain.Signal{sig})
}
