package correlate

import (
	"context"
	"fmt"
	"strings"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

// A group is an incident, or one about to open, and the due checks joining it.
// New groups take part in matching before anything is written, so Open sees the
// full impact of a simultaneous outage.
type group struct {
	incident       domain.Incident
	source         string
	checks         []domain.Check
	root           string
	reopen, failed bool
}

type rule int

const (
	sameComponent rule = iota
	upstream
	downstream
	sharedUpstream
	noMatch
)

func (p *pass) match(g *group, c domain.Check) rule {
	inc := &g.incident
	recent := !inc.OpenedAt.Before(p.groupSince)
	if c.ComponentID == nil {
		if recent && len(inc.Components) == 0 && g.source == c.SourceID {
			return sameComponent
		}
		return noMatch
	}
	id := *c.ComponentID
	best := noMatch
	for _, ic := range inc.Components {
		other := ic.ComponentID
		if ic.RecoveredAt == nil || !ic.RecoveredAt.Before(p.reopenSince) {
			if id == other {
				return sameComponent
			}
			if recent || ic.EffectiveImpact() == domain.ImpactOutage {
				if p.graph.upstream(id)[other] {
					best = min(best, upstream)
				}
				if p.graph.upstream(other)[id] {
					best = min(best, downstream)
				}
			}
		}
		if recent && p.graph.related(id, other) {
			best = min(best, sharedUpstream)
		}
	}
	return best
}

func (p *pass) assign(c domain.Check) *group {
	var target *group
	best := noMatch
	for _, g := range p.groups {
		r := p.match(g, c)
		if r == noMatch {
			continue
		}
		if r < best || r == best && moreRecent(g, target) {
			target, best = g, r
		}
	}
	if target == nil {
		target = p.byID[p.history[c.ID].ReopenID]
		if target != nil && c.ComponentID == nil && len(target.incident.Components) != 0 {
			target = nil
		}
		if target == nil {
			target = &group{incident: domain.Incident{OpenedAt: p.now, ActiveSince: p.now}, source: c.SourceID}
			p.groups = append(p.groups, target)
		} else if !target.incident.Status.Open() {
			target.reopen = true
			target.incident.ActiveSince = p.now
			target.incident.Status = domain.IncidentInvestigating
			target.source = c.SourceID
			p.groups = append(p.groups, target)
		}
	}
	if best == downstream && target.root == "" {
		target.root = componentID(c)
	}
	target.add(c)
	return target
}

func moreRecent(a, b *group) bool {
	if a.incident.ActiveSince.Equal(b.incident.ActiveSince) {
		return a.incident.Number > b.incident.Number
	}
	return a.incident.ActiveSince.After(b.incident.ActiveSince)
}

func (g *group) add(c domain.Check) {
	g.checks = append(g.checks, c)
	if c.ComponentID == nil {
		return
	}
	components := g.incident.Components
	for i := range components {
		ic := &components[i]
		if ic.ComponentID == *c.ComponentID {
			ic.RecoveredAt = nil
			if c.EffectiveImpact().Status().Worse(ic.Impact.Status()) {
				ic.Impact = c.EffectiveImpact()
			}
			return
		}
	}
	g.incident.Components = append(components, domain.IncidentComponent{
		ComponentID: *c.ComponentID, Impact: c.EffectiveImpact(),
		Root: len(components) == 0, AddedAt: g.incident.ActiveSince,
	})
}

func (p *pass) apply(ctx context.Context, g *group) error {
	return p.d.Store.Tx(ctx, func(ctx context.Context) error {
		if err := p.confirm(ctx, g.incident.ID, g.checks); err != nil {
			return err
		}
		if g.incident.ID == "" {
			_, err := p.d.Incidents.Open(ctx, domain.System, p.openInput(g))
			return err
		}
		if g.reopen {
			if err := p.reopen(ctx, &g.incident); err != nil {
				return err
			}
		}
		_, err := p.d.Incidents.AttachChecks(ctx, g.incident.ID, g.checks, g.root)
		return err
	})
}

func (p *pass) reopen(ctx context.Context, inc *domain.Incident) error {
	components := make([]string, len(inc.Components))
	for i, ic := range inc.Components {
		components[i] = ic.ComponentID
	}
	if err := p.d.Store.LockReopening(ctx, inc.ID, components); err != nil {
		return err
	}
	_, err := p.d.Incidents.Reopen(ctx, domain.System, inc.ID, "A check started firing again.")
	return err
}

func (p *pass) openInput(g *group) core.OpenIncident {
	components := g.incident.Components
	ids := make([]string, len(g.checks))
	for i, c := range g.checks {
		ids[i] = c.ID
	}
	return core.OpenIncident{
		Automatic: true, Components: components, CheckIDs: ids,
		Severity: domain.SeverityFor(components, p.graph.components),
		Title:    p.title(g),
	}
}

func (p *pass) title(g *group) string {
	components := g.incident.Components
	if len(components) == 0 {
		return g.checks[0].Name
	}
	root := components[0]
	title := p.graph.components[root.ComponentID].Name
	if root.EffectiveImpact() == domain.ImpactOutage {
		title += " is down"
	} else {
		title += " is degraded"
	}
	if len(components) == 1 {
		return title
	}
	names := make([]string, 0, len(components)-1)
	for _, ic := range components[1:] {
		names = append(names, p.graph.components[ic.ComponentID].Name)
	}
	if len(names) > 3 {
		return fmt.Sprintf("%s, affecting %s and %d others", title, strings.Join(names[:2], ", "), len(names)-2)
	}
	return title + ", affecting " + domain.JoinNames(names)
}
