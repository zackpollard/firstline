package store

import (
	"context"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

// ProjectionComponents serializes projectors before they read the inputs, so the
// previous status in each event is the one whose interval actually closed.
func (s *Store) ProjectionComponents(ctx context.Context, ids []string) ([]domain.Component, error) {
	query := "SELECT " + componentCols + " FROM components"
	var args []any
	if len(ids) > 0 {
		marks, a := in(ids)
		query += " WHERE id IN " + marks
		args = a
	}
	query += " ORDER BY id"
	if s.Replicated() {
		query += " FOR NO KEY UPDATE"
	}
	return all(ctx, s, scanComponent, query, args...)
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
		err = r.Scan(&v.ComponentID, &v.Impact)
		return
	}, `SELECT component_id, impact FROM incident_components c JOIN incidents i ON i.id = c.incident_id
 WHERE i.status <> 'resolved' AND c.manual AND c.recovered_at IS NULL`)
}
