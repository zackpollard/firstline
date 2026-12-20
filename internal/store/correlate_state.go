package store

import (
	"context"
	"slices"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

// CorrelationChecks includes quiet checks that still need recovery or a suppression lifted.
func (s *Store) CorrelationChecks(ctx context.Context) ([]domain.Check, error) {
	return all(ctx, s, scanCheck, `SELECT `+checkCols+` FROM checks
		WHERE state = 'firing' OR incident_id IS NOT NULL OR suppressed_by IS NOT NULL ORDER BY name, id`)
}

// CorrelationHistory distinguishes the last resolution (for grace) from the
// most recently active eligible incident (for reopening).
type CorrelationHistory struct {
	CheckID        string
	Cleared        bool
	LastResolvedAt *time.Time
	ReopenID       string
}

func (s *Store) CorrelationHistories(ctx context.Context, since time.Time) ([]CorrelationHistory, error) {
	return all(ctx, s, func(r scanner) (v CorrelationHistory, err error) {
		err = r.Scan(&v.CheckID, &v.Cleared, timePtrCol{&v.LastResolvedAt}, &v.ReopenID)
		return v, err
	}, `SELECT c.id, link.cleared_at IS NOT NULL, prev.resolved_at,
		COALESCE((SELECT i.id FROM incident_checks ic JOIN incidents i ON i.id = ic.incident_id
			WHERE ic.check_id = c.id AND i.status = 'resolved' AND i.resolved_at >= ?
			ORDER BY i.active_since DESC, i.number DESC LIMIT 1), '')
		FROM checks c
		LEFT JOIN incident_checks link ON link.check_id = c.id AND link.incident_id = c.incident_id
		LEFT JOIN incidents prev ON prev.id = c.last_incident_id
		WHERE c.incident_id IS NOT NULL OR c.state = 'firing'`, ms(since))
}

// CorrelationIncidents has no page limit. Bound the number of parameters in
// each component lookup even when many unrelated incidents are open.
func (s *Store) CorrelationIncidents(ctx context.Context, since time.Time) ([]domain.Incident, error) {
	list, err := all(ctx, s, scanIncident, `SELECT `+incidentCols+` FROM incidents
		WHERE status <> 'resolved' OR resolved_at >= ? ORDER BY active_since DESC, number DESC`, ms(since))
	if err != nil {
		return nil, err
	}
	for batch := range slices.Chunk(list, 500) {
		if err := s.fillIncidentComponents(ctx, batch); err != nil {
			return nil, err
		}
	}
	return list, nil
}

func (s *Store) CorrelationBlocked(ctx context.Context, incidentID string) (bool, error) {
	return one(ctx, s, func(r scanner) (blocked bool, err error) {
		err = r.Scan(&blocked)
		return blocked, err
	}, `SELECT EXISTS (SELECT 1 FROM responder_runs WHERE incident_id = ? AND ended_at IS NULL AND status = 'working')
		OR EXISTS (SELECT 1 FROM questions WHERE incident_id = ? AND status = 'open')
		OR EXISTS (SELECT 1 FROM tool_calls WHERE incident_id = ? AND status = 'pending_approval')`,
		incidentID, incidentID, incidentID)
}

// LockCorrelationChecks reads the current state under the group's transaction.
// SQLite transactions already hold the write lock.
func (s *Store) LockCorrelationChecks(ctx context.Context, ids []string) ([]domain.Check, error) {
	slices.Sort(ids)
	var checks []domain.Check
	for batch := range slices.Chunk(ids, 500) {
		marks, args := in(batch)
		query := `SELECT ` + checkCols + ` FROM checks WHERE id IN ` + marks + ` ORDER BY id`
		if s.dialect == dialectPostgres {
			query += ` FOR UPDATE`
		}
		rows, err := all(ctx, s, scanCheck, query, args...)
		if err != nil {
			return nil, err
		}
		checks = append(checks, rows...)
	}
	return checks, nil
}
