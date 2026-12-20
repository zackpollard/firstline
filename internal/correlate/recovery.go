package correlate

import (
	"context"
	"slices"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

func (p *pass) recover(ctx context.Context, g *group, checks []domain.Check) {
	inc := g.incident
	var attach, clear []domain.Check
	firing := false
	for _, c := range checks {
		if c.ComponentID == nil && len(inc.Components) == 0 {
			g.source = c.SourceID
		}
		cleared := p.history[c.ID].Cleared
		if !c.Counts() {
			if !cleared {
				clear = append(clear, c)
			}
			continue
		}
		firing = true
		if cleared || understated(c, inc.Components) {
			attach = append(attach, c)
		}
	}
	reevaluate := len(clear) > 0 || !firing && inc.Automatic && inc.StableSince == nil || p.componentsChanged(inc, checks)
	if len(attach) == 0 && !reevaluate {
		return
	}
	err := p.d.Store.Tx(ctx, func(ctx context.Context) error {
		if err := p.confirm(ctx, inc.ID, checks); err != nil {
			return err
		}
		if len(attach) > 0 {
			updated, err := p.d.Incidents.AttachChecks(ctx, inc.ID, attach, "")
			if err != nil {
				return err
			}
			inc = *updated
		}
		if reevaluate {
			updated, err := p.d.Incidents.ClearChecks(ctx, inc.ID, clear)
			if err != nil {
				return err
			}
			inc = *updated
		}
		return nil
	})
	if err == nil {
		g.incident = inc
	}
	p.result(ctx, g, "update the checks of", err)
}

// A check can move or disappear without leaving a check to clear.
func (p *pass) componentsChanged(inc domain.Incident, checks []domain.Check) bool {
	byID := p.graph.components
	if !inc.PublicLocked && inc.Public != inc.HasPublicComponent(byID) {
		return true
	}
	if !inc.SeverityLocked && !inc.Severity.AtLeast(domain.SeverityFor(inc.Components, byID)) {
		return true
	}
	impacts := domain.CheckImpacts(checks)
	return slices.ContainsFunc(inc.Components, func(ic domain.IncidentComponent) bool {
		return ic.Impact.Status().Worse(impacts[ic.ComponentID].Status())
	})
}

// understated reports whether an incident shows less than what one of its
// checks does to its component now.
func understated(c domain.Check, components []domain.IncidentComponent) bool {
	if c.ComponentID == nil {
		return false
	}
	for _, ic := range components {
		if ic.ComponentID == *c.ComponentID {
			return ic.RecoveredAt != nil || c.EffectiveImpact().Status().Worse(ic.Impact.Status())
		}
	}
	// Someone gave the check another component since it was attached.
	return true
}

func (p *pass) resolve(ctx context.Context, g *group) {
	inc := g.incident
	if !inc.Automatic || inc.StableSince == nil {
		return
	}
	at := inc.StableSince.Add(time.Duration(p.settings.ResolveSeconds) * time.Second)
	if at.After(p.now) {
		p.schedule(at)
		return
	}
	if inc.OwnerKind == domain.OwnerUser || inc.HoldResolve {
		return
	}
	err := p.d.Store.Tx(ctx, func(ctx context.Context) error {
		blocked, err := p.d.Store.CorrelationBlocked(ctx, inc.ID)
		if err != nil || blocked {
			return err
		}
		if inc.HasManualImpact() {
			return p.noteManualImpact(ctx, inc)
		}
		_, err = p.d.Incidents.SetStatus(ctx, domain.System, inc.ID, core.StatusChange{
			To: domain.IncidentResolved, IfVersion: inc.Version, Reason: "All checks have stayed clear.",
		})
		return err
	})
	p.result(ctx, g, "resolve", err)
}

func (p *pass) noteManualImpact(ctx context.Context, inc domain.Incident) error {
	const title = "A hand-set impact is keeping the incident open"
	db := p.d.Store
	checks, err := db.IncidentChecksForChange(ctx, inc.ID, nil)
	if err != nil {
		return err
	}
	for _, c := range checks {
		if c.Counts() {
			return nil
		}
	}
	current, err := db.IncidentForChange(ctx, inc.ID)
	if err != nil || current.Version != inc.Version {
		return err
	}
	noted, err := db.RecoveryNoted(ctx, inc.ID, title, *inc.StableSince)
	if err != nil || noted {
		return err
	}
	_, err = p.d.Incidents.Note(ctx, domain.System, inc.ID, core.TimelineNote{
		Kind: domain.TimelineRecovery, Title: title,
		Body: "All checks have stayed clear. Clear the hand-set impact or resolve the incident when service is back.",
	})
	return err
}
