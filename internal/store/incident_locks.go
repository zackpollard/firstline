package store

import (
	"context"

	"github.com/zackpollard/firstline/internal/domain"
)

// IncidentChecksForChange reads current check state and holds it through the
// decision to attach, clear or detach. SQLite already has the write lock.
func (s *Store) IncidentChecksForChange(ctx context.Context, incidentID string, ids []string) ([]domain.Check, error) {
	marks, args := in(ids)
	query := "SELECT " + checkCols + " FROM checks WHERE incident_id = ? OR id IN " + marks + " ORDER BY id"
	if s.Replicated() {
		query += " FOR UPDATE"
	}
	return all(ctx, s, scanCheck, query, append([]any{incidentID}, args...)...)
}

// IncidentForChange reads an incident and holds its row until the transaction ends.
func (s *Store) IncidentForChange(ctx context.Context, id string) (domain.Incident, error) {
	where := "id = ?"
	if s.Replicated() {
		where += " FOR NO KEY UPDATE"
	}
	return s.incident(ctx, where, id)
}

// MaintenanceForChange prevents a tick from completing a window on an old
// deadline after someone extended it without changing its status.
func (s *Store) MaintenanceForChange(ctx context.Context, id string) (domain.Maintenance, error) {
	if s.Replicated() {
		if _, err := one(ctx, s, scanString, "SELECT id FROM maintenances WHERE id = ? FOR UPDATE", id); err != nil {
			return domain.Maintenance{}, err
		}
	}
	return s.Maintenance(ctx, id)
}
