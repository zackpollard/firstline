package monitor

import (
	"context"
	"errors"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

func (s *Service) Name() string    { return "monitors" }
func (s *Service) Wakes() []string { return []string{core.EventCheckChanged} }

func interval(m domain.Monitor) time.Duration { return time.Duration(m.IntervalSeconds) * time.Second }

func (s *Service) Tick(ctx context.Context) (time.Time, error) {
	started := s.started()
	now := s.Clock.Now()
	list, next, err := s.Store.ScheduledMonitors(ctx, now)
	if err != nil {
		return time.Time{}, err
	}
	var due []domain.Monitor
	for _, m := range list {
		at := m.NextRunAt
		if m.Kind == domain.MonitorHeartbeat {
			startup := started.Add(time.Duration(m.Config.HeartbeatGrace) * time.Second)
			if at.Before(startup) {
				at = startup
			}
		}
		if !at.After(now) {
			at = now.Add(interval(m))
			if m.Kind == domain.MonitorHeartbeat {
				if err := s.missed(ctx, m, now); err != nil {
					return time.Time{}, err
				}
			} else {
				due = append(due, m)
			}
		}
		if next.IsZero() || at.Before(next) {
			next = at
		}
	}
	if len(due) > 0 && !s.launch(ctx, due) {
		return now.Add(time.Second), nil
	}
	return next, nil
}

// Workers claim just before dialing, so a lost leader leaves queued checks due.
func (s *Service) launch(ctx context.Context, due []domain.Monitor) bool {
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
						s.Log.Error("Could not record monitor result", "monitor", m.ID)
					}
				}
			}()
		default:
			return i > 0
		}
	}
	return true
}

func (s *Service) RunNow(ctx context.Context, monitorID string) (*domain.Monitor, error) {
	m, err := s.Store.Monitor(ctx, monitorID)
	if err != nil {
		return nil, err
	}
	if !m.Enabled {
		return nil, domain.ErrConflict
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
	// A slow probe can outlast its interval. Reserve through the timeout and
	// restore the usual cadence when the result commits.
	claimed := now.Add(max(interval(m), time.Duration(m.TimeoutSeconds)*time.Second))
	if claimed.Equal(m.NextRunAt) {
		claimed = claimed.Add(time.Millisecond)
	}
	ok, err := s.Store.ClaimMonitor(ctx, m, claimed)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, domain.ErrConflict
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
		if m.Failures >= m.FailuresToFire {
			state = domain.CheckFiring
		} else if m.LastOKAt == nil {
			state = domain.CheckUnknown
		}
	}
	ok, err := s.Store.FinishMonitor(ctx, *m, claimed)
	if err != nil {
		return err
	}
	if !ok {
		return domain.ErrConflict
	}
	last, err := s.Store.LatestAlertIdentity(ctx, m.CheckID)
	if err != nil {
		return err
	}
	key := last.IdempotencyKey
	if last.State != state {
		key = id.Hash(m.ID + "\x00" + string(state) + "\x00" + last.ID)
	}
	sig := domain.Signal{ExternalKey: m.ID, Name: m.Name, State: state, Summary: m.LastError, OccurredAt: now, IdempotencyKey: key}
	return s.Sink.Record(ctx, domain.BuiltinSourceID, "", []domain.Signal{sig})
}
