// Package status projects the current state of components and reports their uptime.
package status

import (
	"context"
	"log/slog"
	"math"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
)

type Deps struct {
	Store     *store.Store
	Publisher core.Publisher
	Settings  core.SettingsReader
	Clock     clock.Clock
	Log       *slog.Logger
}

type Service struct{ d Deps }

func New(d Deps) *Service { return &Service{d: d} }

var (
	_ core.Projector = (*Service)(nil)
	_ core.Ticker    = (*Service)(nil)
)

func (*Service) Name() string { return "status" }
func (*Service) Wakes() []string {
	return []string{core.EventCheckChanged, core.EventIncidentOpened, core.EventIncidentUpdated,
		core.EventIncidentResolved, core.EventIncidentMerged, core.EventIncidentReopened, core.EventMaintenance, core.EventComponentsChanged, core.EventSettingsChanged}
}
func (s *Service) Tick(ctx context.Context) (time.Time, error) { return s.project(ctx, nil) }
func (s *Service) Recompute(ctx context.Context, ids ...string) error {
	_, err := s.project(ctx, ids)
	return err
}

type projection struct {
	now, next   time.Time
	impacts     map[string]domain.ComponentStatus
	maintenance map[string]bool
	deps        map[string][]string
}

func (p *projection) wakeAt(at time.Time) {
	if at.After(p.now) && (p.next.IsZero() || at.Before(p.next)) {
		p.next = at
	}
}

func (p *projection) status(c domain.Component) domain.ComponentStatus {
	if c.OverrideStatus != nil {
		return *c.OverrideStatus
	}
	if p.maintenance[c.ID] {
		return domain.StatusMaintenance
	}
	if len(p.maintenance) > 0 {
		for _, up := range domain.Upstream(p.deps, c.ID) {
			if p.maintenance[up] {
				return domain.StatusMaintenance
			}
		}
	}
	return domain.WorstStatus(p.impacts[c.ID])
}

func (s *Service) project(ctx context.Context, ids []string) (time.Time, error) {
	var p projection
	err := s.d.Store.Tx(ctx, func(ctx context.Context) error {
		components, err := s.d.Store.ProjectionComponents(ctx, ids)
		if err != nil {
			return err
		}
		p.now = s.d.Clock.Now()
		if err := s.readImpacts(ctx, &p, ids); err != nil {
			return err
		}
		if err := s.readMaintenance(ctx, &p); err != nil {
			return err
		}
		for _, c := range components {
			to := p.status(c)
			if c.Status == to {
				continue
			}
			changed, err := s.d.Store.SetComponentStatus(ctx, c.ID, to, p.now)
			if err != nil {
				return err
			}
			if changed {
				data := map[string]domain.ComponentStatus{"from": c.Status, "to": to}
				if err := s.d.Publisher.Publish(ctx, core.EventComponentStatus, "", c.ID, data); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return p.next, err
}

func (s *Service) readImpacts(ctx context.Context, p *projection, ids []string) error {
	settings, err := s.d.Settings.Settings(ctx)
	if err != nil {
		return err
	}
	filter := store.CheckFilter{State: domain.CheckFiring}
	if len(ids) > 0 {
		filter.ComponentIDs = ids
	}
	checks, err := s.d.Store.Checks(ctx, filter)
	if err != nil {
		return err
	}
	resolved, err := s.d.Store.LastResolutions(ctx, checks)
	if err != nil {
		return err
	}
	p.impacts = map[string]domain.ComponentStatus{}
	for _, c := range checks {
		var last *time.Time
		if c.LastIncidentID != nil {
			if at, ok := resolved[*c.LastIncidentID]; ok {
				last = &at
			}
		}
		due, ok := c.DueAt(settings.Correlation, last)
		if !ok {
			continue
		}
		if due.After(p.now) {
			p.wakeAt(due)
			continue
		}
		if c.ComponentID != nil {
			id := *c.ComponentID
			p.impacts[id] = domain.WorstStatus(p.impacts[id], c.EffectiveImpact().Status())
		}
	}
	manual, err := s.d.Store.ManualImpacts(ctx)
	if err != nil {
		return err
	}
	for _, c := range manual {
		p.impacts[c.ComponentID] = domain.WorstStatus(p.impacts[c.ComponentID], c.EffectiveImpact().Status())
	}
	return nil
}

func (s *Service) readMaintenance(ctx context.Context, p *projection) error {
	windows, err := s.d.Store.Maintenances(ctx, math.MaxInt, domain.MaintenanceScheduled, domain.MaintenanceActive)
	if err != nil {
		return err
	}
	p.maintenance = map[string]bool{}
	for _, m := range windows {
		if m.Status == domain.MaintenanceScheduled {
			p.wakeAt(m.StartsAt)
		}
		p.wakeAt(m.EndsAt)
		if m.Status == domain.MaintenanceActive && m.EndsAt.After(p.now) {
			for _, id := range m.ComponentIDs {
				p.maintenance[id] = true
			}
		}
	}
	if len(p.maintenance) > 0 {
		p.deps, err = s.d.Store.Dependencies(ctx)
	}
	return err
}
