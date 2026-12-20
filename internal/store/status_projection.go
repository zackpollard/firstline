package store

import (
	"context"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

// ProjectionComponents makes projectors take turns, until the end of the
// transaction, before they read anything. So the previous status in each event is
// the one whose interval actually closed. It's one lock and not a lock on each
// component, because a transaction can project twice, and the second set of
// components could deadlock with a projector working through all of them in order.
func (s *Store) ProjectionComponents(ctx context.Context, ids []string) ([]domain.Component, error) {
	if err := s.LockProjector(ctx); err != nil {
		return nil, err
	}
	query := "SELECT " + componentCols + " FROM components"
	var args []any
	if len(ids) > 0 {
		marks, a := in(ids)
		query += " WHERE id IN " + marks
		args = a
	}
	return all(ctx, s, scanComponent, query+" ORDER BY id", args...)
}

// LockProjector makes other projections wait. An edit holds this while it changes
// components, so a transaction that refers to some and then projects them takes it before
// it writes, unless it holds something else that edits wait for.
func (s *Store) LockProjector(ctx context.Context) error {
	if !s.Replicated() {
		return nil
	}
	_, err := s.q(ctx).ExecContext(ctx, `SELECT pg_advisory_xact_lock(4602545)`)
	return err
}

func (s *Store) LastResolutions(ctx context.Context, checks []domain.Check) (map[string]time.Time, error) {
	ids := []string{}
	for _, c := range checks {
		if c.LastIncidentID != nil && c.IncidentID == nil {
			ids = append(ids, *c.LastIncidentID)
		}
	}
	out := map[string]time.Time{}
	if len(ids) == 0 {
		return out, nil
	}
	marks, args := in(ids)
	type resolution struct {
		id string
		at time.Time
	}
	rows, err := all(ctx, s, func(r scanner) (v resolution, err error) {
		err = r.Scan(&v.id, timeCol{&v.at})
		return
	}, "SELECT id, resolved_at FROM incidents WHERE resolved_at IS NOT NULL AND id IN "+marks, args...)
	for _, v := range rows {
		out[v.id] = v.at
	}
	return out, err
}

func (s *Store) ManualImpacts(ctx context.Context) ([]domain.IncidentComponent, error) {
	return all(ctx, s, func(r scanner) (v domain.IncidentComponent, err error) {
		// The projector reads live checks separately, even before correlation runs.
		v.Impact = domain.ImpactNone
		err = r.Scan(&v.ComponentID, &v.ManualImpact)
		return
	}, `SELECT component_id, manual_impact FROM incident_components c JOIN incidents i ON i.id = c.incident_id
 WHERE i.status <> 'resolved' AND c.manual_impact IS NOT NULL AND c.recovered_at IS NULL`)
}
