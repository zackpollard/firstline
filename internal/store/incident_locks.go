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

// LockOpenings lets one transaction at a time open or reopen incidents, which also gives
// them their numbers in order. An edit holds it too, so that no incident opens that the
// edit didn't take. It comes before any incident.
func (s *Store) LockOpenings(ctx context.Context) error {
	if !s.Replicated() {
		return nil
	}
	_, err := s.q(ctx).ExecContext(ctx, `SELECT pg_advisory_xact_lock(4602543)`)
	return err
}

// LockForEdit holds everything an edit of checks, rules or components can reach, in the
// order everyone takes it: monitors, sources, checks, openings, open incidents, the
// projector. An edit writes its own rows before it refreshes incidents, so without this it
// can deadlock with someone working on one, and Postgres may pick them to fail.
func (s *Store) LockForEdit(ctx context.Context) error {
	if !s.Replicated() {
		return nil
	}
	for _, rows := range []string{
		"monitors ORDER BY id FOR UPDATE",
		"sources ORDER BY id" + s.signalRowLock(),
		"checks ORDER BY id FOR UPDATE",
	} {
		if _, err := s.exec(ctx, "SELECT id FROM "+rows); err != nil {
			return err
		}
	}
	if err := s.LockOpenings(ctx); err != nil {
		return err
	}
	if _, err := s.exec(ctx, "SELECT id FROM incidents WHERE status <> 'resolved' ORDER BY id FOR NO KEY UPDATE"); err != nil {
		return err
	}
	return s.LockProjector(ctx)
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
