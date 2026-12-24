package monitor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

func (s *Service) Name() string    { return "monitors" }
func (s *Service) Wakes() []string { return []string{core.EventCheckChanged, core.EventRunnerChanged} }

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
	on, err := s.runners(ctx)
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
				if at, err = s.overdue(ctx, m, on, now); err != nil {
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
	end, unfinished := s.unfinished(ctx, on, now)
	errs = append(errs, unfinished...)
	if !end.IsZero() && (next.IsZero() || end.Before(next)) {
		next = end
	}
	errs = append(errs, s.watchRunners(ctx, on, now)...)
	s.launch(ctx, s.slots, due)
	// A probe that fails or outlasts its interval sets its next run when it ends, and nothing
	// announces that. Monitors that found no free slot are still due too.
	if soon := now.Add(time.Second); (len(due) > 0 || len(s.slots) > 0) && soon.Before(next) {
		next = soon
	}
	return next, errors.Join(errs...)
}

// launch probes the due monitors in as many free slots as there are. Workers claim
// just before dialing, so a lost leader leaves queued monitors due.
func (s *Service) launch(ctx context.Context, slots chan struct{}, due []domain.Monitor) {
	jobs := make(chan domain.Monitor, len(due))
	for _, m := range due {
		jobs <- m
	}
	close(jobs)
	for range min(len(due), cap(slots)) {
		select {
		case slots <- struct{}{}:
			go func() {
				defer func() { <-slots }()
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
	if m.RunnerID != nil {
		return s.askRunner(ctx, m)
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
	// Hold the claim until the result must have committed, or the next run would discard it. The
	// usual cadence returns with the result. A restart or an edit can lose that, so the claim
	// mustn't last longer, or what's looked at once a day would wait for tomorrow.
	claimed := now.Add(time.Duration(m.TimeoutSeconds)*time.Second + core.RunnerAnswerTime + commitTime)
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
	result, err := s.look(ctx, m)
	end := s.Clock.Now()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if errors.Is(err, core.ErrRunnerGone) { // whoever has the runner next can start at once
		m.NextRunAt, m.UncheckedSince = now, cmp.Or(m.UncheckedSince, &end)
		if m.UncheckedFor(end) < domain.RunnerAway {
			_, err := s.Store.FinishMonitor(ctx, m, claimed)
			return &m, err
		}
		return &m, s.notChecked(ctx, m, claimed, "The connection to its runner broke whenever this was checked")
	}
	if err != nil {
		return nil, err
	}
	if result.NotChecked != "" {
		m.UncheckedSince, m.LastError = cmp.Or(m.UncheckedSince, &end), result.NotChecked
		m.NextRunAt = nextProbe(m, now, end)
		return &m, s.notChecked(ctx, m, claimed, result.NotChecked)
	}
	m.LastRunAt, m.LastLatencyMS, m.UncheckedSince = &end, &result.LatencyMS, nil
	tally(&m, end, result.Problem)
	m.NextRunAt = nextProbe(m, now, end)
	err = s.Store.Tx(ctx, func(ctx context.Context) error {
		signals, err := s.finish(ctx, m, claimed)
		if err != nil {
			return err
		}
		took := &result.LatencyMS
		if result.Problem != "" {
			took = nil
		}
		if err := s.Store.AddProbe(ctx, m.ID, end, took); err != nil {
			return err
		}
		certificate, err := s.certificate(ctx, m, result.Certificate, end)
		if err != nil {
			return err
		}
		return s.Sink.Record(ctx, domain.BuiltinSourceID, "", append(signals, certificate...))
	})
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// nextProbe looks again sooner after the first failure and once it fires, so that an outage shows
// early and its end too. The same goes for an address that nobody could look at. That stops after
// five minutes, but what keeps somebody from looking can be put right at any time, so it never
// waits longer than that.
func nextProbe(m domain.Monitor, began, ended time.Time) time.Time {
	next, wait := began.Add(interval(m)), m.RetryAfter()
	soon := m.Failures == 1 || m.Failures >= m.FailuresToFire && m.Failures < m.FailuresToFire+int(5*time.Minute/wait)
	if m.UncheckedSince != nil {
		soon = m.UncheckedFor(ended) < longUnchecked
		if latest := ended.Add(longUnchecked); latest.Before(next) {
			next = latest
		}
	}
	if sooner := ended.Add(wait); soon && sooner.Before(next) {
		return sooner
	}
	return next
}

// tally counts a result. An empty problem is a success.
func tally(m *domain.Monitor, now time.Time, problem string) {
	m.LastError = problem
	if problem != "" {
		m.Failures++
		return
	}
	m.LastOKAt, m.Failures = &now, 0
}

// finish stores a tallied result while the claim stands, and returns what the monitor's check
// has to hear.
func (s *Service) finish(ctx context.Context, m domain.Monitor, claimed time.Time) ([]domain.Signal, error) {
	state := domain.CheckOK
	switch {
	case m.Failures >= max(m.FailuresToFire, 1):
		state = domain.CheckFiring
	case m.Failures > 0:
		// Too few failures to say it's down, but no reason to say it's up either.
		check, err := s.Store.Check(ctx, m.CheckID)
		if err != nil {
			return nil, err
		}
		state = check.State
	}
	ok, err := s.Store.FinishMonitor(ctx, m, claimed)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, domain.Conflict("This monitor was edited or checked again in the meantime, so this result doesn't count.")
	}
	// Without a time or key, every run of the same state counts as one alert.
	return []domain.Signal{{ExternalKey: m.ID, Name: m.Name, State: state, Summary: m.LastError}}, nil
}

// certificate says when the certificate runs out, unless its check says that already. An incident hears it
// each time, so that it's known after an action if the old one is still there.
func (s *Service) certificate(ctx context.Context, m domain.Monitor, cert *domain.Certificate, now time.Time) ([]domain.Signal, error) {
	if cert == nil || !m.WatchesCertificate() {
		return nil, nil
	}
	sig := domain.Signal{
		ExternalKey: m.CertificateKey(), Name: m.CertificateName(), State: domain.CheckOK, Impact: domain.ImpactDegraded,
		Summary: "Expires on " + cert.NotAfter.UTC().Format(time.DateOnly), Labels: m.CertificateLabels(),
	}
	if cert.NotAfter.Sub(now) < m.Config.Warning(*cert) {
		sig.State = domain.CheckFiring
	}
	c, err := s.Store.CheckByKey(ctx, domain.BuiltinSourceID, sig.ExternalKey)
	if errors.Is(err, domain.ErrNotFound) {
		own, err := s.Store.Check(ctx, m.CheckID)
		if err != nil {
			return nil, err
		}
		made := ownCheck(sig)
		made.Muted = own.Muted
		return []domain.Signal{sig}, s.Store.CreateCheck(ctx, &made)
	}
	if err != nil || nothingNew(c, sig) && !c.InIncident() {
		return nil, err
	}
	return []domain.Signal{sig}, nil
}

func nothingNew(c domain.Check, sig domain.Signal) bool {
	return c.State == sig.State && c.Summary == sig.Summary
}
