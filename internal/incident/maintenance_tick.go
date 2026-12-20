package incident

import (
	"context"
	"math"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

func (*Maintenance) Name() string    { return "maintenance" }
func (*Maintenance) Wakes() []string { return []string{core.EventMaintenance} }

func boundary(w domain.Maintenance) time.Time {
	if w.Status == domain.MaintenanceScheduled {
		return w.StartsAt
	}
	return w.EndsAt
}

func (m *Maintenance) Tick(ctx context.Context) (time.Time, error) {
	var next time.Time
	err := m.d.Store.Tx(ctx, func(ctx context.Context) error {
		windows, err := m.d.Store.Maintenances(ctx, math.MaxInt, domain.MaintenanceScheduled, domain.MaintenanceActive)
		if err != nil {
			return err
		}
		now := m.d.Clock.Now()
		changed := false
		for _, w := range windows {
			if !boundary(w).After(now) {
				w, err = m.d.Store.MaintenanceForChange(ctx, w.ID)
				if err != nil {
					return err
				}
				if w.Status == domain.MaintenanceScheduled && !w.StartsAt.After(now) {
					changed = true
					if err := m.move(ctx, domain.System, &w, domain.MaintenanceActive, now); err != nil {
						return err
					}
				}
				if w.Status == domain.MaintenanceActive && !w.EndsAt.After(now) {
					changed = true
					if err := m.move(ctx, domain.System, &w, domain.MaintenanceCompleted, now); err != nil {
						return err
					}
				}
			}
			if w.Status != domain.MaintenanceScheduled && w.Status != domain.MaintenanceActive {
				continue
			}
			if at := boundary(w); next.IsZero() || at.Before(next) {
				next = at
			}
		}
		// Project the final state once, including all downstream components.
		if changed {
			return m.d.Projector.Recompute(ctx)
		}
		return nil
	})
	return next, err
}
