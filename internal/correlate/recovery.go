package correlate

import (
	"context"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

func (p *pass) recover(ctx context.Context, g *group, checks []domain.Check) {
	inc := g.incident
	var attach, clear []domain.Check
	active := false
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
		active = true
		if cleared || raised(c, inc.Components) {
			attach = append(attach, c)
		}
	}
	// A deleted check leaves no link to clear. Ask the incident service
	// to re-evaluate even when the last check has disappeared.
	reevaluate := !active && inc.Automatic && inc.StableSince == nil
	if len(attach) == 0 && len(clear) == 0 && !reevaluate {
		return
	}
	err := p.d.Store.Tx(ctx, func(ctx context.Context) error {
		if err := p.confirm(ctx, checks); err != nil {
			return err
		}
		if len(attach) > 0 {
			updated, err := p.d.Incidents.AttachChecks(ctx, inc.ID, attach, "")
			if err != nil {
				return err
			}
			inc = *updated
		}
		if len(clear) > 0 || reevaluate {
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
	p.result(ctx, g, err)
}

func raised(c domain.Check, components []domain.IncidentComponent) bool {
	if c.ComponentID == nil {
		return false
	}
	for _, ic := range components {
		if ic.ComponentID == *c.ComponentID {
			return c.EffectiveImpact().Status().Worse(ic.Impact.Status())
		}
	}
	// The operator mapped an attached check to a new component.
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
		_, err = p.d.Incidents.SetStatus(ctx, domain.System, inc.ID, core.StatusChange{
			To: domain.IncidentResolved, IfVersion: inc.Version, Reason: "All checks have stayed clear.",
		})
		return err
	})
	p.result(ctx, g, err)
}
