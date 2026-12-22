package monitor

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

// remoteSlots is how many checks a runner makes at once.
const remoteSlots = 8

// Remote starts the checks of runners. Every replica has one, for the runners connected to it.
type Remote struct {
	*Service
	slots map[string]chan struct{}
}

var _ core.Ticker = (*Remote)(nil)

func NewRemote(s *Service) *Remote { return &Remote{Service: s, slots: map[string]chan struct{}{}} }

func (*Remote) Name() string    { return "checks from runners" }
func (*Remote) Wakes() []string { return nil }

func (r *Remote) Tick(ctx context.Context) (time.Time, error) {
	now := r.Clock.Now()
	next := now.Add(time.Second)
	connected := r.Runners.Connected()
	maps.DeleteFunc(r.slots, func(id string, _ chan struct{}) bool { return !slices.Contains(connected, id) })
	if len(connected) == 0 {
		return next, nil
	}
	list, err := r.Store.DueOnRunners(ctx, connected, now)
	if err != nil {
		return next, err
	}
	due := map[string][]domain.Monitor{}
	for _, m := range list {
		due[*m.RunnerID] = append(due[*m.RunnerID], m)
	}
	for id, monitors := range due {
		if r.slots[id] == nil {
			r.slots[id] = make(chan struct{}, remoteSlots)
		}
		r.launch(ctx, r.slots[id], monitors)
	}
	return next, nil
}

// runnersInUse are the runners' connections, and the one that each monitor depends on.
type runnersInUse struct {
	links    map[string]domain.RunnerLink
	monitors map[string]string
}

func (r runnersInUse) of(m domain.Monitor) *domain.RunnerLink {
	if link, ok := r.links[r.monitors[m.ID]]; ok {
		return &link
	}
	return nil
}

func (s *Service) runners(ctx context.Context) (r runnersInUse, err error) {
	if r.links, err = s.Store.RunnerLinks(ctx); err == nil {
		r.monitors, err = s.Store.MonitorRunners(ctx)
	}
	return r, err
}

// unreachable is why this runner can't check anything, or empty.
func (r runnersInUse) unreachable(runnerID string, now time.Time) string {
	link, known := r.links[runnerID]
	switch {
	case !known:
		return "The runner that checked this was removed"
	case link.Revoked:
		return fmt.Sprintf("The access of %s was revoked, so nothing checks this", link.Name)
	case link.Away(now):
		return fmt.Sprintf("%s isn't connected, so nothing checks this", link.Name)
	}
	return ""
}

// askRunner makes a monitor due now. The replica that has its runner takes it within a second.
func (s *Service) askRunner(ctx context.Context, m domain.Monitor) (*domain.Monitor, error) {
	now := s.Clock.Now()
	on, err := s.runners(ctx)
	if err != nil {
		return nil, err
	}
	if why := on.unreachable(*m.RunnerID, now); why != "" {
		return nil, domain.Conflict("%s.", why)
	}
	ok, err := s.Store.ClaimMonitor(ctx, m, now)
	if err == nil && !ok {
		err = domain.Conflict("This monitor is already being checked.")
	}
	if err != nil {
		return nil, err
	}
	m.NextRunAt = now
	return &m, nil
}

// notChecked stores why nobody looked at an address. What's down stays down: unknown would clear
// the check, and announce a recovery that nobody saw.
func (s *Service) notChecked(ctx context.Context, m domain.Monitor, claimed time.Time, why string) error {
	m.LastError = why
	return s.Store.Tx(ctx, func(ctx context.Context) error {
		ok, err := s.Store.FinishMonitor(ctx, m, claimed)
		if err != nil || !ok {
			return err
		}
		check, err := s.Store.Check(ctx, m.CheckID)
		if err != nil || check.State == domain.CheckFiring {
			return err
		}
		return s.Sink.Record(ctx, domain.BuiltinSourceID, "", []domain.Signal{{ExternalKey: m.ID, Name: m.Name, State: domain.CheckUnknown, Summary: why}})
	})
}

// settleTime is how long a new leader waits before it calls a runner away.
const settleTime = 2 * time.Minute

// watchRunners says which monitors aren't checked, and keeps a check for each runner in use.
func (s *Service) watchRunners(ctx context.Context, on runnersInUse, now time.Time) []error {
	settled := now.Sub(s.leadingSince) >= settleTime
	stranded, err := s.Store.StrandedMonitors(ctx, now.Add(-domain.RunnerAway))
	errs := []error{err}
	for _, m := range stranded {
		why := on.unreachable(*m.RunnerID, now)
		link, known := on.links[*m.RunnerID]
		if why == "" || why == m.LastError || known && !link.Revoked && !settled {
			continue
		}
		// It stays due, for when the runner is back.
		if err := s.notChecked(ctx, m, m.NextRunAt, why); err != nil {
			errs = append(errs, fmt.Errorf("monitor %s: %w", m.ID, err))
		}
	}
	return append(errs, s.connections(ctx, on, settled, now))
}

// connections reports the runners in use that are away. The check for one is made once it's been
// seen connected, so that one that's long gone doesn't alert.
func (s *Service) connections(ctx context.Context, on runnersInUse, settled bool, now time.Time) error {
	checks, err := s.Store.RunnerChecks(ctx)
	if err != nil {
		return err
	}
	var signals []domain.Signal
	var made []domain.Check
	for _, runnerID := range slices.Compact(slices.Sorted(maps.Values(on.monitors))) {
		link, known := on.links[runnerID]
		if !known || link.Revoked {
			continue
		}
		check, exists := checks[link.CheckKey()]
		delete(checks, link.CheckKey())
		away := link.Away(now)
		if away && (!exists || !settled) {
			continue
		}
		sig := domain.Signal{
			ExternalKey: link.CheckKey(), Name: "Connection to " + link.Name, State: domain.CheckOK, Impact: domain.ImpactDegraded,
			Summary: "Connected", Labels: map[string]string{"runner": link.Name},
		}
		if away {
			sig.State, sig.Summary = domain.CheckFiring, fmt.Sprintf("%s hasn't been connected since %s", link.Name, link.LastSeenAt.UTC().Format(timeShown))
		}
		if !exists {
			made = append(made, ownCheck(sig))
		} else if check.State == sig.State && check.Summary == sig.Summary {
			continue
		}
		signals = append(signals, sig)
	}
	var errs []error
	if len(signals) > 0 {
		errs = append(errs, s.Store.RetryTx(ctx, func(ctx context.Context) error {
			for _, c := range made {
				if err := s.Store.CreateCheck(ctx, &c); err != nil {
					return err
				}
			}
			return s.Sink.Record(ctx, domain.BuiltinSourceID, "", signals)
		}))
	}
	// Nothing uses the runners of the rest any more.
	for _, c := range checks {
		if c.State == domain.CheckUnknown {
			continue
		}
		errs = append(errs, s.Store.Tx(ctx, func(ctx context.Context) error {
			if err := s.Store.DropDerivedCheck(ctx, c, now); err != nil {
				return err
			}
			return s.Publisher.Publish(ctx, core.EventCheckChanged, "", c.ID, nil)
		}))
	}
	return errors.Join(errs...)
}

// ownCheck is one that Firstline makes beside a monitor's. Without being configured, a rule for
// all checks would put it on the status page.
func ownCheck(sig domain.Signal) domain.Check {
	return domain.Check{
		SourceID: domain.BuiltinSourceID, ExternalKey: sig.ExternalKey, Name: sig.Name, Labels: sig.Labels,
		ReportedImpact: sig.Impact, Configured: true,
	}
}
