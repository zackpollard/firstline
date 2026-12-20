package statuspage

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
)

const (
	recentFor   = 3 * 24 * time.Hour
	recentCount = 3
	// noLimit asks the store for everything, because the page must not pass over an open incident.
	noLimit = math.MaxInt32
)

// frontContent is the front page.
func (s *Service) frontContent(ctx context.Context, b base) (content, error) {
	signal, view, err := s.front(ctx, b)
	if err != nil {
		return content{}, err
	}
	return b.page(pageFront, signal.Headline, signal, view), nil
}

func (s *Service) front(ctx context.Context, b base) (signalView, frontView, error) {
	fail := func(err error) (signalView, frontView, error) { return signalView{}, frontView{}, err }

	open, err := s.Store.Incidents(ctx, store.IncidentFilter{Open: true, PublicOnly: true, Limit: noLimit})
	if err != nil {
		return fail(err)
	}
	incidents, err := s.incidentsWithUpdates(ctx, b, open)
	if err != nil {
		return fail(err)
	}
	recent, err := s.Store.Incidents(ctx, store.IncidentFilter{Resolved: true, PublicOnly: true, ResolvedSince: b.now.Add(-recentFor), Limit: recentCount})
	if err != nil {
		return fail(err)
	}
	active, err := s.Store.PublicMaintenances(ctx, domain.MaintenanceActive)
	if err != nil {
		return fail(err)
	}
	upcoming, err := s.Store.PublicMaintenances(ctx, domain.MaintenanceScheduled)
	if err != nil {
		return fail(err)
	}
	windows, err := s.maintenanceWithUpdates(ctx, b, append(append([]domain.Maintenance{}, active...), upcoming...))
	if err != nil {
		return fail(err)
	}
	groups, err := s.Store.Groups(ctx)
	if err != nil {
		return fail(err)
	}
	uptime, err := s.uptimes(ctx, b)
	if err != nil {
		return fail(err)
	}

	view := frontView{Incidents: incidents, Maintenance: windows, Groups: b.groups(groups, uptime), HasUptime: len(uptime) > 0, DaysPerBar: daysPerBar(b.settings.HistoryDays)}
	if view.Recent, err = s.incidentEntries(ctx, b, recent); err != nil {
		return fail(err)
	}
	return b.frontSignal(incidents, active), view, nil
}

// groups arranges the listed components: those without a group first, then each
// group that has any. A group with nothing public in it isn't mentioned.
func (b base) groups(all []domain.ComponentGroup, uptime map[string]*uptimeView) []groupView {
	byGroup := map[string][]domain.Component{}
	for _, c := range b.listed {
		key := ""
		if c.GroupID != nil {
			key = *c.GroupID
		}
		byGroup[key] = append(byGroup[key], c)
	}
	var out []groupView
	for _, g := range append([]domain.ComponentGroup{{}}, all...) {
		members := byGroup[g.ID]
		if len(members) == 0 {
			continue
		}
		v := groupView{Name: g.Name, Folds: g.Collapsed && g.ID != ""}
		well := 0
		for _, c := range members {
			v.Components = append(v.Components, b.component(c, uptime[c.ID]))
			if c.Status == domain.StatusOperational {
				well++
			}
		}
		v.Open = well < len(members)
		v.Summary = groupSummary(well, len(members))
		out = append(out, v)
	}
	return out
}

func groupSummary(well, all int) string {
	switch {
	case well == all && all == 1:
		return "Working"
	case well == all:
		return fmt.Sprintf("All %d working", all)
	default:
		return fmt.Sprintf("%d of %d working", well, all)
	}
}

func (b base) component(c domain.Component, uptime *uptimeView) componentView {
	return componentView{
		ID: c.ID, Name: c.Name, Description: c.Description,
		State: string(c.Status), Word: componentWords[c.Status], Since: b.moment(c.StatusSince), Uptime: uptime,
	}
}
