package incident

import (
	"context"
	"strings"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

func (s *Service) Open(ctx context.Context, by domain.Actor, in core.OpenIncident) (*domain.Incident, error) {
	if strings.TrimSpace(in.Title) == "" {
		return nil, domain.Invalid("title", "is required")
	}
	if in.Severity != "" && !in.Severity.Valid() {
		return nil, domain.Invalid("severity", "must be minor, major or critical")
	}
	c := &change{by: by, event: core.EventIncidentOpened, Incident: domain.Incident{
		Title: in.Title, PublicTitle: strings.TrimSpace(in.PublicTitle), Automatic: in.Automatic, Status: domain.IncidentTriggered,
		Severity: in.Severity, SeverityLocked: by.Kind == domain.ActorUser && in.Severity != "",
		PublicLocked: in.Public != nil, Components: []domain.IncidentComponent{},
	}}
	if in.Public != nil {
		c.Public = *in.Public
	}
	err := s.d.Store.Tx(ctx, func(ctx context.Context) error {
		c.now = s.d.Clock.Now()
		if err := s.d.publicText(ctx, by, "publicTitle", in.PublicTitle); err != nil {
			return err
		}
		byID, err := s.components(ctx)
		if err != nil {
			return err
		}
		c.record(domain.TimelineOpened, "Incident opened", "", nil)
		seen := map[string]bool{}
		for _, ic := range in.Components {
			if _, ok := byID[ic.ComponentID]; !ok {
				return domain.ErrNotFound
			}
			if seen[ic.ComponentID] {
				return domain.Invalid("components", "each component can appear only once")
			}
			seen[ic.ComponentID] = true
			if err := initialImpact(&ic, len(in.CheckIDs) > 0); err != nil {
				return err
			}
			// As in SetComponentImpact, no impact means it isn't part of the incident.
			if ic.EffectiveImpact() == domain.ImpactNone {
				continue
			}
			ic.AddedAt, ic.RecoveredAt = c.now, nil
			c.Components = append(c.Components, ic)
		}
		if c.checks, err = s.d.Store.IncidentChecksForChange(ctx, "", in.CheckIDs); err != nil {
			return err
		}
		if err := s.attach(ctx, c, in.CheckIDs, "", byID); err != nil {
			return err
		}
		if len(in.CheckIDs) > 0 && len(c.join) == 0 {
			return domain.Conflict("none of the checks are firing any more")
		}
		c.affected(c.Components, byID)
		c.retitle(byID)
		floor := domain.SeverityFor(c.Components, byID)
		if !c.SeverityLocked && !c.Severity.AtLeast(floor) {
			c.Severity = floor
		}
		c.visibility(byID)
		if c.Public && (c.Automatic || in.Announce) {
			c.firstUpdate(byID)
		}
		if err := s.d.Store.CreateIncident(ctx, &c.Incident); err != nil {
			return err
		}
		return s.finish(ctx, c)
	})
	if err != nil {
		return nil, err
	}
	return &c.Incident, nil
}

func initialImpact(ic *domain.IncidentComponent, hasChecks bool) error {
	if ic.Impact == "" {
		ic.Impact = domain.ImpactNone
	}
	if !ic.Impact.Valid() || ic.ManualImpact != nil && !ic.ManualImpact.Valid() {
		return domain.Invalid("impact", "must be none, degraded or outage")
	}
	// An impact supplied without checks is an explicit choice.
	if !hasChecks {
		if ic.ManualImpact == nil {
			ic.ManualImpact = new(ic.Impact)
		}
		ic.Impact = domain.ImpactNone
	}
	if ic.ManualImpact != nil && *ic.ManualImpact == domain.ImpactNone {
		ic.ManualImpact = nil
	}
	return nil
}

func (s *Service) components(ctx context.Context) (map[string]domain.Component, error) {
	list, err := s.d.Store.Components(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]domain.Component, len(list))
	for _, v := range list {
		out[v.ID] = v
	}
	return out, nil
}

// visibility makes the incident public when any of its components is, unless
// someone chose.
func (c *change) visibility(byID map[string]domain.Component) {
	if c.PublicLocked {
		return
	}
	c.Public = c.HasPublicComponent(byID)
}

// affected records components that joined the incident.
func (c *change) affected(added []domain.IncidentComponent, byID map[string]domain.Component) {
	if len(added) == 0 {
		return
	}
	names, ids := []string{}, []string{}
	for _, ic := range added {
		names = append(names, byID[ic.ComponentID].Name)
		ids = append(ids, ic.ComponentID)
	}
	verb := " are affected"
	if len(names) == 1 {
		verb = " is affected"
	}
	c.record(domain.TimelineComponent, domain.JoinNames(names)+verb, "", map[string]any{"componentIds": ids, "to": added})
}

func (c *change) component(id string) *domain.IncidentComponent {
	for i := range c.Components {
		if c.Components[i].ComponentID == id {
			return &c.Components[i]
		}
	}
	return nil
}

// refresh works the title, severity and visibility out again after the components changed.
func (s *Service) refresh(ctx context.Context, c *change, byID map[string]domain.Component) error {
	c.retitle(byID)
	floor := domain.SeverityFor(c.Components, byID)
	if !c.SeverityLocked && !c.Severity.AtLeast(floor) {
		c.severity(floor, "", false)
	}
	before := c.Public
	c.visibility(byID)
	if c.Public != before {
		c.visibilityEntry(before, "")
		if err := s.dropForbiddenTitle(ctx, c); err != nil {
			return err
		}
		return s.announce(ctx, c, byID)
	}
	return nil
}
