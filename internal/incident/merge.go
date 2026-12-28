package incident

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
)

// Merge joins the checks and closes the source in the same transaction as
// handing over its work. The platform tool already has a retrying transaction.
func (s *Service) Merge(ctx context.Context, by domain.Actor, source, keeper, reason string) (*domain.Incident, error) {
	return s.MergeRequested(ctx, by, source, keeper, reason, time.Time{})
}

// MergeRequested checks both openings under the merge locks. An approval
// can arrive after someone has already separated the same pair.
func (s *Service) MergeRequested(ctx context.Context, by domain.Actor, source, keeper, reason string, requestedAt time.Time) (*domain.Incident, error) {
	if source == keeper {
		return nil, domain.Conflict("An incident can't be merged into itself.")
	}
	if strings.TrimSpace(reason) == "" {
		return nil, domain.Invalid("reason", "is required")
	}
	db := s.d.Store
	var result *domain.Incident
	err := db.RetryTx(ctx, func(ctx context.Context) error {
		if err := db.LockMerge(ctx, source, keeper); err != nil {
			return err
		}
		a, err := db.Incident(ctx, source)
		if err != nil {
			return err
		}
		b, err := db.Incident(ctx, keeper)
		if err != nil {
			return err
		}
		for _, i := range []domain.Incident{a, b} {
			if err := i.CheckMerged(); err != nil {
				return err
			}
			if !requestedAt.IsZero() && requestedAt.Before(i.ActiveSince) {
				return domain.Conflict("#%d was reopened after this request.", i.Number)
			}
			if !i.Status.Open() {
				return domain.Conflict("#%d is closed. Both incidents must be open.", i.Number)
			}
		}
		practice, err := db.PracticeRuns(ctx, source, keeper)
		if err != nil {
			return err
		}
		if practice.Last(source) != practice.Last(keeper) {
			return domain.Conflict("A practice run can't be merged with a real incident.")
		}
		if a.OwnerKind == domain.OwnerUser && by.Kind != domain.ActorUser {
			u, err := db.User(ctx, a.OwnerID)
			if err != nil && !errors.Is(err, domain.ErrNotFound) {
				return err
			}
			return domain.Conflict("%s leads #%d. Ask them.", cmp.Or(u.Name, u.Email, "A person"), a.Number)
		}
		if tool, err := db.ActionUnderway(ctx, source); err != nil {
			return err
		} else if tool != "" {
			return domain.Conflict("#%d is still busy with %s. Merge them when that's done.", a.Number, tool)
		}
		// An older version reopens the source when its check fires again, and then nobody can close it.
		if same, err := db.SameVersion(ctx); err != nil {
			return err
		} else if !same {
			return domain.Conflict("Firstline is being updated. Try merging again later.")
		}
		var after func(context.Context) error
		if s.OnMerge != nil {
			if after, err = s.OnMerge(ctx, a, b, reason); err != nil {
				return err
			}
		}
		// The hand-off may itself have written timeline entries. Read the new
		// versions while still holding both rows.
		_, err = s.change(ctx, by, source, 0, func(ctx context.Context, c *change) error {
			if err := db.TransferChecks(ctx, source, keeper, false); err != nil {
				return err
			}
			result, err = s.change(ctx, by, keeper, 0, func(ctx context.Context, k *change) error {
				return s.absorb(ctx, k, a, reason)
			})
			if err != nil {
				return err
			}
			c.ResolvedAt, c.event, c.MergedInto = &c.now, core.EventIncidentMerged, new(b.Ref())
			c.move(domain.IncidentResolved, reason)
			c.entries[0].Title = fmt.Sprintf("Merged into #%d", b.Number)
			c.entries[0].data["mergedInto"] = b.Ref()
			return nil
		})
		if err != nil || after == nil {
			return err
		}
		if err := after(ctx); err != nil {
			return err
		}
		// A new page is noted on the keeper.
		k, err := db.Incident(ctx, keeper)
		result = &k
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

type floorChange struct {
	Before  *domain.Impact `json:"before"`
	Brought domain.Impact  `json:"brought"`
}

func (s *Service) absorb(ctx context.Context, k *change, a domain.Incident, reason string) error {
	byID, err := s.components(ctx)
	if err != nil {
		return err
	}
	k.checks, err = s.d.Store.Checks(ctx, store.CheckFilter{IncidentID: k.ID})
	if err != nil {
		return err
	}
	rooted := slices.ContainsFunc(k.Components, func(v domain.IncidentComponent) bool { return v.Root })
	floors := map[string]floorChange{}
	start := len(k.Components)
	for _, v := range a.Components {
		dest := k.component(v.ComponentID)
		exists := dest != nil
		if !exists {
			added := v
			added.Root, added.ManualImpact = v.Root && !rooted, nil
			k.Components = append(k.Components, added)
			dest = &k.Components[len(k.Components)-1]
		} else {
			dest.Root = dest.Root || (!rooted && v.Root)
			if v.AddedAt.Before(dest.AddedAt) {
				if err := s.d.Store.SetIncidentComponentStart(ctx, k.ID, v.ComponentID, v.AddedAt); err != nil {
					return err
				}
			}
			combineHistory(dest, v)
			if endsLater(v.RecoveredAt, dest.RecoveredAt) {
				dest.RecoveredAt = v.RecoveredAt
			}
		}
		if v.ManualImpact == nil {
			continue
		}
		floors[v.ComponentID] = floorChange{dest.ManualImpact, *v.ManualImpact}
		if dest.ManualImpact == nil || v.ManualImpact.Status().Worse(dest.ManualImpact.Status()) {
			before := *dest
			dest.ManualImpact = v.ManualImpact
			if exists {
				k.impactEntry(before, dest, byID[v.ComponentID].Name)
			}
		}
	}
	k.affected(k.Components[start:], byID)
	k.checkImpacts(byID)
	k.HoldResolve = k.HoldResolve || a.HoldResolve || !a.Automatic
	if !k.Severity.AtLeast(a.Severity) {
		k.severity(a.Severity, reason, false)
	}
	if a.OwnerKind == domain.OwnerUser && k.OwnerKind != domain.OwnerUser {
		k.record(domain.TimelineOwner, "Ownership transferred", reason, map[string]any{"from": k.OwnerKind, "to": a.OwnerKind, "ownerId": a.OwnerID})
		k.OwnerKind, k.OwnerID, k.AcknowledgedAt = a.OwnerKind, a.OwnerID, a.AcknowledgedAt
	}
	// Together they've been stable only since the later of the two.
	if a.StableSince == nil || k.StableSince != nil && a.StableSince.After(*k.StableSince) {
		k.StableSince = a.StableSince
	}
	relapsed := false
	if slices.ContainsFunc(k.checks, domain.Check.Counts) {
		k.StableSince = nil
		if k.Status == domain.IncidentMonitoring {
			relapsed = true
			k.move(domain.IncidentInvestigating, "")
		}
	}
	if a.Public && !k.Public {
		k.Public, k.PublicLocked, k.PublicTitle = true, true, ""
		k.visibilityEntry(false, reason)
		if err := s.announce(ctx, k, byID); err != nil {
			return err
		}
	} else if !k.Public && !k.PublicLocked && k.HasPublicComponent(byID) {
		// The source was explicitly internal despite its public components.
		// Keep that choice when the combined incident is refreshed.
		k.PublicLocked = true
		k.visibilityEntry(false, reason)
	}
	k.record(domain.TimelineNote, fmt.Sprintf("Merged #%d into this incident", a.Number), reason, map[string]any{"mergedFrom": a.Ref(), "floors": floors})
	if err := s.refresh(ctx, k, byID); err != nil {
		return err
	}
	if relapsed {
		return s.relapseUpdate(ctx, k)
	}
	if k.Status == domain.IncidentMonitoring && slices.ContainsFunc(a.Components, func(v domain.IncidentComponent) bool {
		return v.ManualImpact != nil && byID[v.ComponentID].Public
	}) {
		return s.stillAffected(ctx, k)
	}
	return nil
}

func (s *Service) Separate(ctx context.Context, by domain.Actor, id, reason string) (*domain.Incident, error) {
	if by.Kind != domain.ActorUser {
		return nil, domain.ErrForbidden
	}
	if strings.TrimSpace(reason) == "" {
		return nil, domain.Invalid("reason", "is required")
	}
	db := s.d.Store
	var result *domain.Incident
	err := db.RetryTx(ctx, func(ctx context.Context) error {
		parent, err := db.MergeParent(ctx, id)
		if err != nil {
			return err
		}
		if parent == "" {
			return domain.Conflict("This incident hasn't been merged.")
		}
		if err := db.LockMerge(ctx, id, parent); err != nil {
			return err
		}
		k, err := db.Incident(ctx, parent)
		if err != nil {
			return err
		}
		if !k.Status.Open() {
			return domain.Conflict("#%d is closed. Reopen or separate it first.", k.Number)
		}
		if s.OnSeparate != nil {
			a, err := db.Incident(ctx, id)
			if err != nil {
				return err
			}
			if err := s.OnSeparate(ctx, a, k); err != nil {
				return err
			}
		}
		if err := db.TransferChecks(ctx, id, parent, true); err != nil {
			return err
		}
		result, err = s.reopen(ctx, by, id, reason, &k)
		if err != nil {
			return err
		}
		_, err = s.change(ctx, by, parent, 0, func(ctx context.Context, c *change) error {
			return s.detach(ctx, c, *result, reason)
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *Service) detach(ctx context.Context, k *change, a domain.Incident, reason string) error {
	byID, err := s.components(ctx)
	if err != nil {
		return err
	}
	db := s.d.Store
	entries, err := db.MergeEntries(ctx, k.ID)
	if err != nil {
		return err
	}
	// Even a merge that didn't raise the impact can hold it up after
	// another source leaves. An explicit edit replaces all contributions.
	type floor struct {
		own    *domain.Impact
		merged map[string]domain.Impact
	}
	floors := map[string]floor{}
	for _, e := range entries {
		var v struct {
			MergedFrom, Separated domain.IncidentRef
			Floors                map[string]floorChange
			ComponentID           string
			ManualChanged         bool
		}
		if err := json.Unmarshal(e.Data, &v); err != nil {
			return err
		}
		if v.ManualChanged {
			delete(floors, v.ComponentID)
		}
		if v.Separated.ID != "" {
			for _, f := range floors {
				delete(f.merged, v.Separated.ID)
			}
		}
		for id, change := range v.Floors {
			if len(floors[id].merged) == 0 || change.Before == nil {
				floors[id] = floor{change.Before, map[string]domain.Impact{}}
			}
			floors[id].merged[v.MergedFrom.ID] = change.Brought
		}
	}
	counted, err := db.IncidentCheckComponents(ctx, k.ID)
	if err != nil {
		return err
	}
	for j, v := range slices.Backward(k.Components) {
		f := floors[v.ComponentID]
		if _, brought := f.merged[a.ID]; brought && v.ManualImpact != nil {
			delete(f.merged, a.ID)
			for _, impact := range f.merged {
				if f.own == nil || impact.Status().Worse(f.own.Status()) {
					f.own = &impact
				}
			}
			if f.own == nil || *f.own != *v.ManualImpact {
				k.Components[j].ManualImpact = f.own
				k.impactEntry(v, &k.Components[j], byID[v.ComponentID].Name)
			}
		}
		if k.Components[j].ManualImpact == nil && !slices.Contains(counted, v.ComponentID) && slices.ContainsFunc(a.Components, func(c domain.IncidentComponent) bool { return c.ComponentID == v.ComponentID }) {
			if err := db.RemoveIncidentComponent(ctx, k.ID, v.ComponentID); err != nil {
				return err
			}
			k.Components = slices.Delete(k.Components, j, j+1)
		}
	}
	k.checks, err = db.Checks(ctx, store.CheckFilter{IncidentID: k.ID})
	if err != nil {
		return err
	}
	k.checkImpacts(byID)
	if k.HoldResolve && (a.HoldResolve || !a.Automatic) {
		if k.HoldResolve, err = db.ResolveHeld(ctx, k.ID); err != nil {
			return err
		}
		if !k.HoldResolve {
			k.record(domain.TimelineSettings, "Automatic resolution resumed", reason, transition(true, false))
		}
	}
	k.record(domain.TimelineNote, fmt.Sprintf("#%d is its own incident again", a.Number), reason, map[string]any{"separated": a.Ref()})
	return nil
}
