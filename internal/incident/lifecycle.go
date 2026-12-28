package incident

import (
	"cmp"
	"context"
	"fmt"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
)

func (c *change) move(to domain.IncidentStatus, reason string) {
	kind := domain.TimelineStatus
	title := fmt.Sprintf("Status changed from %s to %s", c.Status, to)
	data := transition(c.Status, to)
	if to == domain.IncidentResolved {
		kind, title = domain.TimelineResolved, "Incident resolved"
		cleared := map[string]domain.Impact{}
		for j := range c.Components {
			ic := &c.Components[j]
			if ic.ManualImpact != nil {
				cleared[ic.ComponentID] = *ic.ManualImpact
			}
			ic.Impact, ic.ManualImpact = domain.ImpactNone, nil
			if ic.RecoveredAt == nil {
				ic.RecoveredAt = &c.now
			}
		}
		if len(cleared) > 0 {
			data["clearedImpacts"] = cleared
		}
	}
	c.record(kind, title, reason, data)
	c.Status = to
}

func (s *Service) SetStatus(ctx context.Context, by domain.Actor, id string, in core.StatusChange) (*domain.Incident, error) {
	if !in.To.Valid() {
		return nil, domain.Invalid("status", "isn't an incident status")
	}
	prepare := func(ctx context.Context, c *change) error {
		if !c.Status.Open() && c.Status != in.To {
			return domain.Conflict("the incident is resolved; reopen it to change its status")
		}
		moved := c.Status != in.To
		if moved {
			if in.To == domain.IncidentResolved {
				if err := c.resolve(in.ClearChecks); err != nil {
					return err
				}
			}
			c.move(in.To, in.Reason)
		}
		if in.PublicBody != "" {
			if !c.Public {
				c.record(domain.TimelineNote, "Internal note", in.PublicBody, nil)
				return nil
			}
			return s.post(ctx, c, in.PublicBody)
		}
		if moved && by.Kind == domain.ActorSystem {
			return s.automaticUpdate(ctx, c)
		}
		return nil
	}
	if in.To == domain.IncidentResolved {
		return s.changeWithChecks(ctx, by, id, in.IfVersion, nil, prepare)
	}
	return s.change(ctx, by, id, in.IfVersion, prepare)
}

func (s *Service) Reopen(ctx context.Context, by domain.Actor, id, reason string) (i *domain.Incident, err error) {
	err = s.d.Store.Tx(ctx, func(ctx context.Context) error {
		if err := s.d.Store.LockOpenings(ctx); err != nil {
			return err
		}
		i, err = s.reopen(ctx, by, id, reason, nil)
		return err
	})
	if err != nil {
		return nil, err
	}
	return i, nil
}

// reopen also separates an incident from the keeper it was merged into, if there's one.
func (s *Service) reopen(ctx context.Context, by domain.Actor, id, reason string, keeper *domain.Incident) (*domain.Incident, error) {
	return s.change(ctx, by, id, 0, func(ctx context.Context, c *change) error {
		if c.Status.Open() {
			return domain.Conflict("the incident is already open")
		}
		c.record(domain.TimelineReopened, "Incident reopened", reason, transition(c.Status, domain.IncidentInvestigating))
		closed := c.ResolvedAt
		c.Status, c.ActiveSince, c.ResolvedAt, c.StableSince = domain.IncidentInvestigating, c.now, nil, nil
		c.event = core.EventIncidentReopened
		if err := s.releaseMissingOwner(ctx, c); err != nil {
			return err
		}
		if by.Kind != domain.ActorSystem {
			if err := s.restoreImpacts(ctx, c); err != nil {
				return err
			}
		}
		if keeper != nil {
			c.entries[0].Title = fmt.Sprintf("Separated from #%d", keeper.Number)
			var err error
			c.checks, err = s.d.Store.Checks(ctx, store.CheckFilter{IncidentID: id})
			if err != nil {
				return err
			}
			byID, err := s.components(ctx)
			if err != nil {
				return err
			}
			if err := s.correctAssignments(ctx, c, byID); err != nil {
				return err
			}
			c.checkImpacts(byID)
			if err := s.recoveredSince(ctx, c, *keeper, *closed); err != nil {
				return err
			}
			if err := s.refresh(ctx, c, byID); err != nil {
				return err
			}
			practice, err := s.d.Store.PracticeRuns(ctx, id)
			if err != nil {
				return err
			}
			if practice.Last(id) {
				c.record(domain.TimelineNote, "This is still a practice run", "", map[string]any{"practice": true})
			}
			if c.Public {
				c.message(domain.System, "We're now looking into this separately.")
			}
			return nil
		}
		if !c.Public || c.update != nil { // it may have just become public, with its first update
			return nil
		}
		if !c.Automatic {
			updates, err := s.d.Store.IncidentUpdates(ctx, id)
			if err != nil || len(updates) == 0 {
				return err
			}
		}
		c.message(domain.System, "This has come back and we're looking into it again.")
		return nil
	})
}

// recoveredSince corrects when components recovered and when their outages ended. A merge closed them,
// but their checks may have gone on failing after that.
func (s *Service) recoveredSince(ctx context.Context, c *change, keeper domain.Incident, merged time.Time) error {
	links, err := s.d.Store.IncidentChecks(ctx, c.ID)
	if err != nil {
		return err
	}
	cleared := make(map[string]*time.Time, len(links))
	for _, link := range links {
		cleared[link.CheckID] = link.ClearedAt
	}
	for _, v := range c.checks {
		if v.ComponentID == nil {
			continue
		}
		at := cleared[v.ID]
		if at == nil {
			at = &c.now // the correlator hasn't seen the recovery yet
		}
		if ic := c.component(*v.ComponentID); ic != nil && ic.RecoveredAt != nil && at.After(*ic.RecoveredAt) {
			ic.RecoveredAt = at
		}
	}
	for j := range c.Components {
		ic := &c.Components[j]
		if ic.OutageEndedAt == nil || ic.OutageEndedAt.Before(merged) {
			continue
		}
		// It can have been degraded for a while before it recovered. The keeper had the same checks.
		ic.OutageEndedAt = cmp.Or(ic.RecoveredAt, &c.now)
		for _, v := range keeper.Components {
			if v.ComponentID == ic.ComponentID && v.OutageEndedAt != nil && v.OutageEndedAt.Before(*ic.OutageEndedAt) {
				ic.OutageEndedAt = v.OutageEndedAt
			}
		}
	}
	return nil
}

func (s *Service) restoreImpacts(ctx context.Context, c *change) error {
	saved, err := s.d.Store.ClearedImpacts(ctx, c.ID)
	if err != nil || len(saved) == 0 {
		return err
	}
	byID, err := s.components(ctx)
	if err != nil {
		return err
	}
	for j, before := range c.Components {
		if impact, ok := saved[before.ComponentID]; ok {
			ic := &c.Components[j]
			ic.ManualImpact = &impact
			c.impactEntry(before, ic, byID[ic.ComponentID].Name)
		}
	}
	return s.refresh(ctx, c, byID)
}
