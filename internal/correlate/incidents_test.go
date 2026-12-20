package correlate

import (
	"context"
	"errors"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
)

// Only the five methods used by correlation are supported. As in the service,
// mutations use the caller's transaction. Faults happen after the writes.
type incidents struct {
	core.Incidents
	afterOpen func()
	db        *store.Store
	clock     *clock.Fake
	opens     []core.OpenIncident
	calls     []string
	fail      func(method, id string) error
}

var _ core.Incidents = (*incidents)(nil)

func (f *incidents) finish(method string, inc *domain.Incident, err error) (*domain.Incident, error) {
	f.calls = append(f.calls, method)
	if err == nil && f.fail != nil {
		err = f.fail(method, inc.ID)
	}
	return inc, err
}

func (f *incidents) link(ctx context.Context, incID, checkID string) error {
	if err := f.db.LinkCheck(ctx, checkID, incID); err != nil {
		return err
	}
	return f.db.JoinIncidentCheck(ctx, incID, checkID)
}

func (f *incidents) Open(ctx context.Context, by domain.Actor, in core.OpenIncident) (*domain.Incident, error) {
	if by != domain.System {
		return nil, domain.ErrForbidden
	}
	f.opens = append(f.opens, in)
	inc := domain.Incident{Title: in.Title, Severity: in.Severity, Automatic: in.Automatic,
		Components: in.Components, Status: domain.IncidentTriggered}
	components, err := f.db.Components(ctx)
	if err != nil {
		return nil, err
	}
	inc.Public = len(domain.PublicNames(inc, newGraph(components).components)) > 0
	if err := f.db.CreateIncident(ctx, &inc); err != nil {
		return nil, err
	}
	for _, checkID := range in.CheckIDs {
		if err := f.link(ctx, inc.ID, checkID); err != nil {
			return nil, err
		}
	}
	if f.afterOpen != nil {
		f.db.AfterCommit(ctx, f.afterOpen)
	}
	return f.finish("open", &inc, nil)
}

func (f *incidents) AttachChecks(ctx context.Context, id string, checks []domain.Check, root string) (*domain.Incident, error) {
	inc, err := f.db.Incident(ctx, id)
	if err != nil {
		return nil, err
	}
	if !inc.Status.Open() {
		return nil, domain.ErrConflict
	}
	inc.StableSince = nil
	if inc.Status == domain.IncidentMonitoring {
		inc.Status = domain.IncidentInvestigating
	}
	for _, c := range checks {
		if err := f.link(ctx, id, c.ID); err != nil {
			return nil, err
		}
		if c.ComponentID == nil {
			continue
		}
		var found bool
		for i := range inc.Components {
			part := &inc.Components[i]
			if part.ComponentID == *c.ComponentID {
				part.RecoveredAt = nil
				if c.EffectiveImpact().Status().Worse(part.Impact.Status()) {
					part.Impact = c.EffectiveImpact()
				}
				found = true
			}
		}
		if !found {
			inc.Components = append(inc.Components, domain.IncidentComponent{
				ComponentID: *c.ComponentID, Impact: c.EffectiveImpact(), AddedAt: f.clock.Now(),
			})
		}
	}
	if root != "" {
		for i := range inc.Components {
			inc.Components[i].Root = inc.Components[i].ComponentID == root
		}
	}
	components, err := f.db.Components(ctx)
	if err != nil {
		return nil, err
	}
	byID := newGraph(components).components
	if !inc.PublicLocked && len(domain.PublicNames(inc, byID)) > 0 {
		inc.Public = true
	}
	if s := domain.SeverityFor(inc.Components, byID); !inc.SeverityLocked && s.AtLeast(inc.Severity) {
		inc.Severity = s
	}
	return f.finish("attach", &inc, f.db.UpdateIncident(ctx, &inc))
}

func (f *incidents) ClearChecks(ctx context.Context, id string, checks []domain.Check) (*domain.Incident, error) {
	inc, err := f.db.Incident(ctx, id)
	if err != nil {
		return nil, err
	}
	for _, c := range checks {
		if err := f.db.ClearIncidentCheck(ctx, id, c.ID); err != nil {
			return nil, err
		}
	}
	links, err := f.db.IncidentChecks(ctx, id)
	if err != nil {
		return nil, err
	}
	live := make(map[string]bool)
	for _, link := range links {
		if link.ClearedAt != nil {
			continue
		}
		c, err := f.db.Check(ctx, link.CheckID)
		if err != nil {
			return nil, err
		}
		live[componentID(c)] = true
	}
	now := f.clock.Now()
	for i := range inc.Components {
		part := &inc.Components[i]
		if !live[part.ComponentID] && part.RecoveredAt == nil && !part.Manual {
			part.RecoveredAt = &now
		}
	}
	if len(live) == 0 && inc.Automatic && inc.StableSince == nil {
		inc.StableSince, inc.Status = &now, domain.IncidentMonitoring
	}
	return f.finish("clear", &inc, f.db.UpdateIncident(ctx, &inc))
}

func (f *incidents) Reopen(ctx context.Context, by domain.Actor, id, reason string) (*domain.Incident, error) {
	inc, err := f.db.Incident(ctx, id)
	if err != nil {
		return nil, err
	}
	if by != domain.System || reason == "" || inc.Status.Open() {
		return nil, domain.ErrConflict
	}
	inc.ResolvedAt, inc.StableSince = nil, nil
	inc.Status, inc.ActiveSince = domain.IncidentInvestigating, f.clock.Now()
	return f.finish("reopen", &inc, f.db.UpdateIncident(ctx, &inc))
}

func (f *incidents) SetStatus(ctx context.Context, by domain.Actor, id string, change core.StatusChange) (*domain.Incident, error) {
	inc, err := f.db.Incident(ctx, id)
	if err != nil {
		return nil, err
	}
	if change.To != domain.IncidentResolved || by != domain.System || change.ClearFiring || change.IfVersion == 0 {
		return nil, errors.New("invalid automatic resolution")
	}
	if change.IfVersion != inc.Version {
		return nil, domain.ErrConflict
	}
	checks, err := f.db.Checks(ctx, store.CheckFilter{IncidentID: id})
	if err != nil {
		return nil, err
	}
	for _, c := range checks {
		if c.Counts() {
			return nil, domain.ErrConflict
		}
	}
	if err := f.db.UnlinkChecks(ctx, id); err != nil {
		return nil, err
	}
	now := f.clock.Now()
	inc.Status, inc.ResolvedAt = change.To, &now
	return f.finish("resolve", &inc, f.db.UpdateIncident(ctx, &inc))
}
