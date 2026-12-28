// Package correlate reconciles check state with incidents on the leader.
package correlate

import (
	"context"
	"errors"
	"fmt"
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
	Incidents core.Incidents
	Projector core.Projector
	Settings  core.SettingsReader
	Publisher core.Publisher
	Clock     clock.Clock
	Log       *slog.Logger
}

type Engine struct{ d Deps }

var _ core.Ticker = (*Engine)(nil)

func New(d Deps) *Engine { return &Engine{d: d} }

func (*Engine) Name() string { return "correlate" }

func (*Engine) Wakes() []string {
	return []string{
		core.EventCheckChanged, core.EventIncidentOpened, core.EventIncidentUpdated,
		core.EventIncidentResolved, core.EventIncidentMerged, core.EventIncidentReopened, core.EventMaintenance,
		core.EventComponentsChanged, core.EventSettingsChanged, core.EventRunChanged,
		core.EventQuestionChanged, core.EventToolCallChanged,
	}
}

type pass struct {
	d                       Deps
	now, next               time.Time
	settings                domain.CorrelationSettings
	groupSince, reopenSince time.Time
	graph                   graph
	behind                  map[string][]string // the components with monitors that need each runner
	history                 map[string]store.CorrelationHistory
	groups                  []*group
	byID                    map[string]*group
	errs                    []error
}

func (e *Engine) Tick(ctx context.Context) (time.Time, error) {
	settings, err := e.d.Settings.Settings(ctx)
	if err != nil {
		return time.Time{}, err
	}
	now := e.d.Clock.Now()
	s := settings.Correlation
	p := pass{
		d: e.d, now: now, settings: s,
		groupSince:  now.Add(-time.Duration(s.GroupSeconds) * time.Second),
		reopenSince: now.Add(-time.Duration(s.ReopenSeconds) * time.Second),
		history:     make(map[string]store.CorrelationHistory), byID: make(map[string]*group),
	}
	if err := p.run(ctx); err != nil {
		return p.next, err
	}
	// Grace can expire without a signal. Recompute even after a failed group
	// or a restart between an incident change and its projection.
	p.errs = append(p.errs, e.d.Projector.Recompute(ctx))
	return p.next, errors.Join(p.errs...)
}

func (p *pass) run(ctx context.Context) error {
	db := p.d.Store
	components, err := db.Components(ctx)
	if err != nil {
		return err
	}
	p.graph = newGraph(components)
	windows, err := db.Maintenances(ctx, math.MaxInt, domain.MaintenanceActive)
	if err != nil {
		return err
	}
	if len(windows) > 0 {
		if p.behind, err = db.RunnerComponents(ctx); err != nil {
			return err
		}
	}
	checks, err := db.CorrelationChecks(ctx)
	if err != nil {
		return err
	}
	histories, err := db.CorrelationHistories(ctx, p.reopenSince)
	if err != nil {
		return err
	}
	for _, h := range histories {
		p.history[h.CheckID] = h
	}
	incidents, err := db.CorrelationIncidents(ctx, p.reopenSince)
	if err != nil {
		return err
	}
	attached := make(map[string][]domain.Check)
	for _, c := range checks {
		if c.IncidentID != nil {
			attached[*c.IncidentID] = append(attached[*c.IncidentID], c)
		}
	}
	for _, inc := range incidents {
		g := &group{incident: inc}
		p.byID[inc.ID] = g
		if !inc.Status.Open() {
			continue
		}
		p.groups = append(p.groups, g)
		p.recover(ctx, g, attached[inc.ID])
	}

	due := p.dueChecks(ctx, checks, windows)
	var pending []*group
	for _, c := range p.graph.order(due) {
		g := p.assign(c)
		if len(g.checks) == 1 && !g.failed {
			pending = append(pending, g)
		}
	}
	for _, g := range pending {
		action := "open an incident"
		switch {
		case g.reopen:
			action = "reopen"
		case g.incident.ID != "":
			action = "attach checks to"
		}
		p.result(ctx, g, action, p.apply(ctx, g))
	}
	for _, g := range p.groups {
		if !g.failed && len(g.checks) == 0 {
			p.resolve(ctx, g)
		}
	}
	return nil
}

func (p *pass) schedule(at time.Time) {
	if at.After(p.now) && (p.next.IsZero() || at.Before(p.next)) {
		p.next = at
	}
}

// result keeps one group's failure from stopping the others.
func (p *pass) result(ctx context.Context, g *group, action string, err error) {
	if err == nil {
		return
	}
	g.failed = true
	if g.incident.ID == "" {
		err = fmt.Errorf("%s for check %s: %w", action, g.checks[0].ID, err)
	} else {
		err = fmt.Errorf("%s incident #%d: %w", action, g.incident.Number, err)
	}
	if errors.Is(err, domain.ErrConflict) {
		p.d.Log.DebugContext(ctx, "Something changed during correlation, trying again on the next tick", "error", err)
		return
	}
	p.errs = append(p.errs, err)
}
