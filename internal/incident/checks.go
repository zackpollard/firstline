package incident

import (
	"context"
	"strings"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

func checkIDs(checks []domain.Check) []string {
	ids := make([]string, len(checks))
	for i, c := range checks {
		ids[i] = c.ID
	}
	return ids
}

func (s *Service) AttachChecks(ctx context.Context, id string, checks []domain.Check, root string) (*domain.Incident, error) {
	return s.changeWithChecks(ctx, domain.System, id, 0, checkIDs(checks), func(ctx context.Context, c *change) error {
		if !c.Status.Open() {
			return domain.Conflict("the incident is resolved")
		}
		byID, err := s.components(ctx)
		if err != nil {
			return err
		}
		before := len(c.Components)
		if err := s.attach(ctx, c, checkIDs(checks), root, byID); err != nil {
			return err
		}
		c.affected(c.Components[before:], byID)
		if len(c.entries) == 0 {
			return nil
		}
		c.StableSince = nil
		relapsed := c.Status == domain.IncidentMonitoring
		if relapsed {
			c.move(domain.IncidentInvestigating, "")
		}
		if err := s.refresh(ctx, c, byID); err != nil || !relapsed {
			return err
		}
		return s.relapseUpdate(ctx, c)
	})
}

// attach adds the checks that count to the incident and raises the impact on their
// components. root, when set, becomes the likely cause.
func (s *Service) attach(ctx context.Context, c *change, ids []string, root string, byID map[string]domain.Component) error {
	current := map[string]domain.Check{}
	for _, v := range c.checks {
		current[v.ID] = v
	}
	active := map[string]bool{}
	if c.ID != "" {
		links, err := s.d.Store.IncidentChecks(ctx, c.ID)
		if err != nil {
			return err
		}
		for _, link := range links {
			active[link.CheckID] = link.ClearedAt == nil
		}
	}
	for _, id := range ids {
		v, ok := current[id]
		if !ok {
			return domain.ErrNotFound
		}
		if !v.Counts() || v.SuppressedBy != nil {
			continue
		}
		if v.IncidentID != nil && *v.IncidentID != c.ID {
			return domain.Conflict("check %s already belongs to another incident", v.Name)
		}
		if !active[id] {
			active[id] = true
			c.join = append(c.join, id)
			c.record(domain.TimelineAlert, "Check “"+v.Name+"” is firing", "", map[string]any{"checkId": id, "componentId": v.ComponentID, "impact": v.EffectiveImpact()})
		}
		if v.ComponentID == nil {
			continue
		}
		componentID := *v.ComponentID
		ic := c.component(componentID)
		impact := v.EffectiveImpact()
		if ic == nil {
			c.Components = append(c.Components, domain.IncidentComponent{ComponentID: componentID, Impact: impact, AddedAt: c.now})
			continue
		}
		if ic.RecoveredAt == nil && !impact.Status().Worse(ic.Impact.Status()) {
			continue
		}
		// From here on the impact is the check's, even where a person had set another,
		// so it has to go away when the check recovers.
		before := *ic
		ic.Impact, ic.Manual, ic.RecoveredAt = impact, false, nil
		c.impactEntry(before, *ic, byID[componentID].Name)
	}
	if root != "" {
		if c.component(root) == nil {
			return domain.Invalid("root", "must be an affected component")
		}
		var old string
		for i, ic := range c.Components {
			if ic.Root {
				old = ic.ComponentID
			}
			c.Components[i].Root = ic.ComponentID == root
		}
		if old != root {
			c.record(domain.TimelineComponent, byID[root].Name+" is the likely cause", "", transition(old, root))
		}
	}
	return nil
}

func (s *Service) ClearChecks(ctx context.Context, id string, checks []domain.Check) (*domain.Incident, error) {
	return s.changeWithChecks(ctx, domain.System, id, 0, nil, func(ctx context.Context, c *change) error {
		if !c.Status.Open() {
			return domain.Conflict("the incident is resolved")
		}
		byID, err := s.components(ctx)
		if err != nil {
			return err
		}
		links, err := s.d.Store.IncidentChecks(ctx, id)
		if err != nil {
			return err
		}
		clear := map[string]bool{}
		for _, link := range links {
			clear[link.CheckID] = link.ClearedAt != nil
		}
		requested := map[string]bool{}
		for _, v := range checks {
			requested[v.ID] = true
		}
		remaining := false
		affected := map[string]bool{}
		for _, v := range c.checks {
			if requested[v.ID] && !clear[v.ID] && !v.Counts() {
				c.clear = append(c.clear, v.ID)
				clear[v.ID] = true
				c.record(domain.TimelineRecovery, "Check “"+v.Name+"” recovered", "", map[string]any{"checkId": v.ID, "componentId": v.ComponentID})
			}
			if !clear[v.ID] || v.Counts() {
				remaining = true
				if v.ComponentID != nil {
					affected[*v.ComponentID] = true
				}
			}
		}
		for j, ic := range c.Components {
			if ic.Manual || ic.RecoveredAt != nil || affected[ic.ComponentID] {
				continue
			}
			c.Components[j].RecoveredAt = &c.now
			c.impactEntry(ic, c.Components[j], byID[ic.ComponentID].Name)
		}
		if remaining || !c.Automatic || c.StableSince != nil {
			return nil
		}
		c.StableSince = &c.now
		if c.Status == domain.IncidentMonitoring {
			c.record(domain.TimelineRecovery, "All checks are clear", "", map[string]any{"stableSince": c.now})
			return nil
		}
		c.move(domain.IncidentMonitoring, "")
		return s.automaticUpdate(ctx, c)
	})
}

// resolve refuses while attached checks count, unless a user overrides them.
func (c *change) resolve(override bool) error {
	var firing []string
	for _, v := range c.checks {
		if !v.Counts() {
			continue
		}
		firing = append(firing, v.Name)
		if override && c.by.Kind == domain.ActorUser {
			c.forget = append(c.forget, v.ID)
			c.record(domain.TimelineRecovery, "Check “"+v.Name+"” was marked as incorrect", "", map[string]any{"checkId": v.ID, "from": v.State, "to": domain.CheckUnknown})
		}
	}
	if len(firing) > 0 && len(c.forget) == 0 {
		return domain.Conflict("it can't be resolved while checks are firing: %s", strings.Join(firing, ", "))
	}
	c.ResolvedAt = &c.now
	c.event = core.EventIncidentResolved
	return nil
}

func (s *Service) saveChecks(ctx context.Context, c *change) error {
	db := s.d.Store
	for _, id := range c.join {
		if err := db.LinkCheck(ctx, id, c.ID); err != nil {
			return err
		}
		if err := db.JoinIncidentCheck(ctx, c.ID, id); err != nil {
			return err
		}
	}
	for _, id := range c.clear {
		if err := db.ClearIncidentCheck(ctx, c.ID, id); err != nil {
			return err
		}
	}
	for _, id := range c.forget {
		if err := db.MarkCheckUnknown(ctx, id, c.now); err != nil {
			return err
		}
		if err := s.d.Publisher.Publish(ctx, core.EventCheckChanged, c.ID, id, nil); err != nil {
			return err
		}
	}
	if c.event == core.EventIncidentResolved {
		return db.UnlinkChecks(ctx, c.ID)
	}
	return nil
}
