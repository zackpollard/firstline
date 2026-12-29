package incident

import (
	"cmp"
	"context"
	"slices"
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
		if err := s.attach(ctx, c, checkIDs(checks), root, byID); err != nil {
			return err
		}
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

// attach adds the checks that count to the incident and updates the impact on their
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
	}
	if len(ids) > 0 {
		if c.ID != "" {
			if err := s.correctAssignments(ctx, c, byID); err != nil {
				return err
			}
		}
		c.checkImpacts(byID)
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

// retitle keeps an incident's own title true as it grows, until someone names it.
func (c *change) retitle(byID map[string]domain.Component) {
	if title := domain.AutomaticTitle(c.Components, byID); c.Automatic && !c.TitleLocked && title != "" {
		c.Title = title
	}
}

func (c *change) checkImpacts(byID map[string]domain.Component) {
	impacts := domain.CheckImpacts(c.checks)
	for j, ic := range c.Components {
		impact := cmp.Or(impacts[ic.ComponentID], domain.ImpactNone)
		delete(impacts, ic.ComponentID)
		if ic.Impact == impact {
			continue
		}
		c.Components[j].Impact = impact
		c.impactEntry(ic, &c.Components[j], byID[ic.ComponentID].Name)
	}
	// Keep the order of the checks when several components join together.
	before := len(c.Components)
	for _, v := range c.checks {
		if v.ComponentID == nil {
			continue
		}
		id := *v.ComponentID
		if impact, ok := impacts[id]; ok {
			c.Components = append(c.Components, domain.IncidentComponent{ComponentID: id, Impact: impact, AddedAt: c.now})
			delete(impacts, id)
		}
	}
	if c.ID != "" {
		c.affected(c.Components[before:], byID)
	}
}

func (s *Service) ClearChecks(ctx context.Context, id string, checks []domain.Check) (*domain.Incident, error) {
	return s.clearChecks(ctx, id, checkIDs(checks), func(*change) error { return nil })
}

// ForgetCheck clears one check that still counts, because its source can't say itself that it's over.
// What follows is what a recovery brings. Only its own entry has the name of whoever cleared it.
func (s *Service) ForgetCheck(ctx context.Context, by domain.Actor, id, checkID, evidence string) (*domain.Incident, error) {
	if strings.TrimSpace(evidence) == "" {
		return nil, domain.Invalid("evidence", "is required")
	}
	return s.clearChecks(ctx, id, nil, func(c *change) error {
		i := slices.IndexFunc(c.checks, func(v domain.Check) bool { return v.ID == checkID })
		if i < 0 {
			return domain.ErrNotFound
		}
		v := &c.checks[i]
		if !v.Counts() {
			return domain.Conflict("check %s doesn't count any more", v.Name)
		}
		c.dismiss(*v, "The responder cleared the check “"+v.Name+"”", evidence)
		c.entries[len(c.entries)-1].Actor = by
		c.clear = append(c.clear, checkID)
		v.State = domain.CheckUnknown // which the rest goes by
		return nil
	})
}

// clearChecks clears those of the given checks that don't count any more, after whatever first clears.
func (s *Service) clearChecks(ctx context.Context, id string, checks []string, first func(*change) error) (*domain.Incident, error) {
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
		if err := first(c); err != nil {
			return err
		}
		clear := map[string]bool{}
		for _, link := range links {
			clear[link.CheckID] = link.ClearedAt != nil || slices.Contains(c.clear, link.CheckID)
		}
		remaining := false
		for _, v := range c.checks {
			if slices.Contains(checks, v.ID) && !clear[v.ID] && !v.Counts() {
				c.clear = append(c.clear, v.ID)
				clear[v.ID] = true
				title := "Check “" + v.Name + "” recovered"
				if v.State != domain.CheckOK {
					title = "Check “" + v.Name + "” no longer counts"
				}
				c.record(domain.TimelineRecovery, title, "", map[string]any{"checkId": v.ID, "componentId": v.ComponentID})
			}
			if !clear[v.ID] || v.Counts() {
				remaining = true
			}
		}
		if err := s.correctAssignments(ctx, c, byID); err != nil {
			return err
		}
		c.checkImpacts(byID)
		if err := s.refresh(ctx, c, byID); err != nil {
			return err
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

// dismiss forgets what a check's source said last, on somebody's word. That isn't a recovery, and
// domain.TimelineEntry.Dismissed tells the two apart.
func (c *change) dismiss(v domain.Check, title, body string) {
	c.forget = append(c.forget, v.ID)
	c.record(domain.TimelineRecovery, title, body, map[string]any{"checkId": v.ID, "from": v.State, "to": domain.CheckUnknown})
}

// unproven reports whether a check of the incident, or of one of its components, stopped counting
// though its source never said that it's fine: somebody cleared or muted it, or nobody watches it any
// more. Then nothing may be said to have recovered.
func (c *change) unproven(componentID string) bool {
	return slices.ContainsFunc(c.checks, func(v domain.Check) bool {
		return !v.Counts() && v.State != domain.CheckOK && (componentID == "" || v.ComponentID != nil && *v.ComponentID == componentID)
	})
}

// resolve refuses while attached checks count, unless a user overrides them.
func (c *change) resolve(clearChecks []string) error {
	reviewed := make(map[string]bool, len(clearChecks))
	if c.by.Kind == domain.ActorUser {
		for _, id := range clearChecks {
			reviewed[id] = true
		}
	}
	var firing []string
	for _, v := range c.checks {
		if !v.Counts() {
			continue
		}
		if !reviewed[v.ID] {
			firing = append(firing, v.Name)
			continue
		}
		c.dismiss(v, "Check “"+v.Name+"” was marked as incorrect", "")
	}
	if len(firing) > 0 {
		return domain.Conflict("it can't be resolved while checks are firing: %s", strings.Join(firing, ", "))
	}
	if c.by.Kind == domain.ActorSystem && c.HasManualImpact() {
		return domain.Conflict("Clear the hand-set impact before resolving automatically.")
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
	if len(c.join) > 0 {
		if err := db.RememberAssignments(ctx, c.ID); err != nil {
			return err
		}
	}
	for _, m := range c.corrections {
		if err := db.RemoveIncidentComponent(ctx, c.ID, m.from); err != nil {
			return err
		}
		if err := db.SetIncidentComponentStart(ctx, c.ID, m.to, c.component(m.to).AddedAt); err != nil {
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

// RefreshComponents runs inside the edit so the public page sees the incident
// and the component statuses change together.
func (s *Service) RefreshComponents(ctx context.Context, ids []string) error {
	if ids == nil {
		var err error
		ids, err = s.d.Store.OpenIncidentIDs(ctx, "")
		if err != nil {
			return err
		}
	}
	if len(ids) == 0 {
		return nil
	}
	byID, err := s.components(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		_, err := s.changeWithChecks(ctx, domain.System, id, 0, nil, func(ctx context.Context, c *change) error {
			if !c.Status.Open() {
				return nil
			}
			if err := s.releaseMissingOwner(ctx, c); err != nil {
				return err
			}
			if err := s.correctAssignments(ctx, c, byID); err != nil {
				return err
			}
			c.checkImpacts(byID)
			return s.refresh(ctx, c, byID)
		})
		if err != nil {
			return err
		}
	}
	return nil
}
