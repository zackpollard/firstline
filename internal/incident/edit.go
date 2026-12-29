package incident

import (
	"context"
	"fmt"
	"strings"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

func (s *Service) Edit(ctx context.Context, by domain.Actor, id string, e core.IncidentEdit) (*domain.Incident, error) {
	return s.change(ctx, by, id, 0, func(ctx context.Context, c *change) error {
		if e.Title != nil && strings.TrimSpace(*e.Title) == "" {
			return domain.Invalid("title", "is required")
		}
		publicTitle := e.PublicTitle
		if publicTitle != nil {
			// Only an empty title gets a rendered one. Spaces would show as a blank heading.
			publicTitle = new(strings.TrimSpace(*publicTitle))
			if err := s.d.publicText(ctx, by, "publicTitle", *publicTitle); err != nil {
				return err
			}
		}
		if e.Title != nil && c.Automatic && !c.TitleLocked {
			if *e.Title == c.Title {
				c.record(domain.TimelineSettings, "Title locked", e.Reason, nil)
			}
			c.TitleLocked = true
		}
		for _, field := range []struct {
			label       string
			value, dest *string
		}{
			{"Title", e.Title, &c.Title}, {"Public title", publicTitle, &c.PublicTitle}, {"Summary", e.Summary, &c.Summary},
		} {
			if field.value != nil && *field.value != *field.dest {
				c.record(domain.TimelineSettings, field.label+" changed", e.Reason, transition(*field.dest, *field.value))
				*field.dest = *field.value
			}
		}
		if e.HoldResolve != nil && *e.HoldResolve != c.HoldResolve {
			title := "Automatic resolution resumed"
			if *e.HoldResolve {
				title = "Automatic resolution paused"
			}
			c.record(domain.TimelineSettings, title, e.Reason, transition(c.HoldResolve, *e.HoldResolve))
			c.HoldResolve = *e.HoldResolve
		}
		if e.Severity == nil && e.Public == nil {
			return nil
		}
		byID, err := s.components(ctx)
		if err != nil {
			return err
		}
		if e.Severity != nil {
			if c.SeverityLocked && by.Kind != domain.ActorUser {
				name, err := s.d.Store.SeverityLocker(ctx, id)
				if err != nil {
					return err
				}
				return domain.Conflict("%s locked the severity. Ask them to change it.", name)
			}
			if !e.Severity.Valid() {
				return domain.Invalid("severity", "must be minor, major or critical")
			}
			if floor := domain.SeverityFor(c.Components, byID); by.Kind != domain.ActorUser && !e.Severity.AtLeast(floor) {
				return domain.Invalid("severity", "must be at least %s for the affected components", floor)
			}
			c.severity(*e.Severity, e.Reason, by.Kind == domain.ActorUser)
		}
		if e.Public != nil && (!c.PublicLocked || *e.Public != c.Public) {
			if *e.Public && !c.Public && publicTitle == nil {
				if err := s.d.publicText(ctx, by, "publicTitle", c.PublicTitle); err != nil {
					return err
				}
			}
			old := c.Public
			c.Public, c.PublicLocked = *e.Public, true
			c.visibilityEntry(old, e.Reason)
			return s.announce(ctx, c, byID)
		}
		return nil
	})
}

func (c *change) severity(to domain.Severity, reason string, lock bool) {
	if c.Severity == to && (!lock || c.SeverityLocked) {
		return
	}
	title := "Severity locked at " + string(to)
	if c.Severity != to {
		verb := "raised"
		if c.Severity.AtLeast(to) {
			verb = "lowered"
		}
		title = fmt.Sprintf("Severity %s from %s to %s", verb, c.Severity, to)
	}
	data := transition(c.Severity, to)
	c.Severity, c.SeverityLocked = to, c.SeverityLocked || lock
	data["locked"] = c.SeverityLocked
	c.record(domain.TimelineSeverity, title, reason, data)
}

func (c *change) visibilityEntry(old bool, reason string) {
	if !c.Public && c.PostmortemPublic {
		c.PostmortemPublic = false
		c.record(domain.TimelinePostmortem, "Postmortem made internal", "", transition(true, false))
	}
	label := "internal"
	if c.Public {
		label = "public"
	}
	title := "Incident made " + label
	if old == c.Public {
		title = "Visibility locked as " + label
	}
	data := transition(old, c.Public)
	data["locked"] = c.PublicLocked
	c.record(domain.TimelineSettings, title, reason, data)
}

func (s *Service) SetComponentImpact(ctx context.Context, by domain.Actor, id, componentID string, impact domain.Impact) (*domain.Incident, error) {
	if !impact.Valid() {
		return nil, domain.Invalid("impact", "must be none, degraded or outage")
	}
	return s.change(ctx, by, id, 0, func(ctx context.Context, c *change) error {
		if !c.Status.Open() {
			return domain.Conflict("the incident is resolved; reopen it before changing what it affects")
		}
		byID, err := s.components(ctx)
		if err != nil {
			return err
		}
		component, ok := byID[componentID]
		if !ok {
			return domain.ErrNotFound
		}
		ic := c.component(componentID)
		if ic == nil {
			if impact == domain.ImpactNone {
				return nil
			}
			added := domain.IncidentComponent{ComponentID: componentID, Impact: domain.ImpactNone, ManualImpact: &impact, AddedAt: c.now}
			c.Components = append(c.Components, added)
			c.affected([]domain.IncidentComponent{added}, byID)
		} else {
			if ic.ManualImpact == nil && impact == domain.ImpactNone || ic.ManualImpact != nil && *ic.ManualImpact == impact {
				return nil
			}
			before := *ic
			ic.ManualImpact = &impact
			if impact == domain.ImpactNone {
				ic.ManualImpact = nil
			}
			c.impactEntry(before, ic, component.Name)
			if len(c.MergedFrom) > 0 {
				c.entries[len(c.entries)-1].data["manualChanged"] = true // separating leaves this alone
			}
		}
		return s.refresh(ctx, c, byID)
	})
}

func (c *change) impactEntry(before domain.IncidentComponent, after *domain.IncidentComponent, name string) {
	from, to := before.EffectiveImpact(), after.EffectiveImpact()
	after.RecoveredAt = nil
	title := fmt.Sprintf("%s impact changed from %s to %s", name, from, to)
	switch {
	case to == domain.ImpactNone:
		after.RecoveredAt = &c.now
		title = name + " recovered"
		if c.unproven(after.ComponentID) {
			title = name + " is no longer affected"
		}
	case before.RecoveredAt != nil:
		title = name + " is affected again"
	case from == to && before.Impact != after.Impact:
		title = fmt.Sprintf("Check impact on %s changed from %s to %s", name, before.Impact, after.Impact)
	case from == to && after.ManualImpact == nil:
		title = "Hand-set impact cleared for " + name
	case from == to:
		title = fmt.Sprintf("%s impact set to %s by hand", name, *after.ManualImpact)
	}
	c.record(domain.TimelineComponent, title, "", map[string]any{
		"componentId": after.ComponentID, "from": from, "to": to, "checkImpact": after.Impact,
		"manualImpact": after.ManualImpact, "recoveredAt": after.RecoveredAt,
	})
}

func (s *Service) SetOwner(ctx context.Context, by domain.Actor, id string, kind domain.OwnerKind, ownerID string) (*domain.Incident, error) {
	var title string
	switch kind {
	case domain.OwnerNone:
		title, ownerID = "Ownership released", ""
	case domain.OwnerAgent:
		title, ownerID = "Ownership given to the responder", ""
	case domain.OwnerUser:
		if ownerID == "" {
			return nil, domain.Invalid("ownerId", "is required for a user")
		}
		title = "A person took ownership"
	default:
		return nil, domain.Invalid("owner", "must be none, agent or user")
	}
	return s.change(ctx, by, id, 0, func(_ context.Context, c *change) error {
		if c.OwnerKind == kind && c.OwnerID == ownerID {
			return nil
		}
		if kind == domain.OwnerUser && c.AcknowledgedAt == nil {
			c.AcknowledgedAt = &c.now
		}
		c.record(domain.TimelineOwner, title, "", map[string]any{"from": c.OwnerKind, "fromId": c.OwnerID, "to": kind, "ownerId": ownerID})
		c.OwnerKind, c.OwnerID = kind, ownerID
		return nil
	})
}

func (s *Service) SetPostmortem(ctx context.Context, by domain.Actor, id, body string, public bool) (*domain.Incident, error) {
	return s.change(ctx, by, id, 0, func(ctx context.Context, c *change) error {
		if by.Kind != domain.ActorUser && (public || c.PostmortemPublic) {
			return domain.ErrForbidden
		}
		if public && !c.Public {
			return domain.Conflict("Make the incident public before publishing its postmortem.")
		}
		if c.Postmortem == body && c.PostmortemPublic == public {
			return nil
		}
		if public {
			if err := s.d.publicText(ctx, by, "postmortem", body); err != nil {
				return err
			}
		}
		title := "Postmortem edited"
		if public && !c.PostmortemPublic {
			title = "Postmortem published"
		}
		if !public && c.PostmortemPublic {
			title = "Postmortem made internal"
		}
		c.record(domain.TimelinePostmortem, title, "", transition(c.PostmortemPublic, public))
		c.Postmortem, c.PostmortemPublic = body, public
		return nil
	})
}
