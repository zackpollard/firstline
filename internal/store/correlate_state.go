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

// LockReopening holds an incident and all the components it will affect. Reopening
// projects the old components and attaching projects the new ones too, which would
// otherwise lock components out of ID order and deadlock with another projection.
func (s *Store) LockReopening(ctx context.Context, incidentID string, componentIDs []string) error {
	if s.dialect != dialectPostgres || len(componentIDs) == 0 {
		return nil
	}
	if err := s.LockOpenings(ctx); err != nil {
		return err
	}
	if _, err := one(ctx, s, scanString, `SELECT id FROM incidents WHERE id = ? FOR NO KEY UPDATE`, incidentID); err != nil {
		return err
	}
	_, err := s.ProjectionComponents(ctx, componentIDs)
	return err
}

// commandUnderway is a command that somebody approved and that hasn't ended. Resolving the incident
// would stop it halfway.
const commandUnderway = `status IN ('approved','running') AND tool IN ('run_command','docker_network_connect')`

func (s *Store) CommandUnderway(ctx context.Context, incidentID string) (bool, error) {
	n, err := one(ctx, s, scanInt64, `SELECT COUNT(*) FROM tool_calls WHERE incident_id = ? AND `+commandUnderway, incidentID)
	return n > 0, err
}

func (s *Store) CorrelationBlocked(ctx context.Context, incidentID string) (bool, error) {
	return one(ctx, s, func(r scanner) (blocked bool, err error) {
		err = r.Scan(&blocked)
		return blocked, err
	}, `SELECT EXISTS (SELECT 1 FROM responder_runs WHERE incident_id = ? AND ended_at IS NULL AND status = 'working')
		OR EXISTS (SELECT 1 FROM questions WHERE incident_id = ? AND status = 'open' AND NOT quiet)
		OR EXISTS (SELECT 1 FROM tool_calls WHERE incident_id = ? AND (status = 'pending_approval' OR `+commandUnderway+`))`,
		incidentID, incidentID, incidentID)
}

func (s *Store) RecoveryNoted(ctx context.Context, id, title string, since time.Time) (bool, error) {
	n, err := one(ctx, s, scanInt64, `SELECT COUNT(*) FROM timeline
		WHERE incident_id = ? AND kind = 'recovery' AND actor_kind = 'system' AND title = ? AND created_at >= ?`,
		id, title, ms(since))
	return n > 0, err
}
