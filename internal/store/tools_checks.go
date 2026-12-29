package store

import (
	"context"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

// ChecksRecovered reports whether every check that an incident has had is fine now. A muted check
// may still be failing, and nobody knows about one that's no longer watched, or that was deleted
// before it recovered.
func (s *Store) ChecksRecovered(ctx context.Context, incidentID string) (bool, error) {
	return one(ctx, s, scanBool, `SELECT COUNT(*) > 0 AND COUNT(CASE WHEN c.state <> 'ok' THEN 1 END) = 0 AND NOT EXISTS (
			SELECT 1 FROM incident_check_states v WHERE v.incident_id = ? AND v.state <> 'ok' AND NOT EXISTS (SELECT 1 FROM checks WHERE id = v.check_id)
			AND v.at = (SELECT MAX(at) FROM incident_check_states WHERE incident_id = v.incident_id AND check_id = v.check_id))
		FROM incident_checks ic JOIN checks c ON c.id = ic.check_id WHERE ic.incident_id = ?`, incidentID, incidentID)
}

// LastRecovery is when the last check of an incident recovered since a time, or nil if none did. One
// that failed again or was cleared after that doesn't count. A check that moves to another incident or
// runner has its state recorded once more, so it's the first record of a recovery that says when.
func (s *Store) LastRecovery(ctx context.Context, incidentID string, since time.Time) (*time.Time, error) {
	return one(ctx, s, func(r scanner) (at *time.Time, err error) {
		err = r.Scan(timePtrCol{&at})
		return at, err
	}, `SELECT MAX(at) FROM (SELECT MIN(v.at) AS at FROM incident_check_states v WHERE v.incident_id IN `+incidentFamily+` AND v.state = 'ok' AND v.at >= ?
		AND NOT EXISTS (SELECT 1 FROM incident_check_states w WHERE w.incident_id IN `+incidentFamily+` AND w.check_id = v.check_id AND w.state <> 'ok' AND w.at > v.at)
		GROUP BY v.check_id) recovered`,
		incidentID, ms(since), incidentID)
}

// LastChange is when an action last ended or a check last recovered, in an incident that has checks.
// One that only stopped counting, because it was muted or isn't watched any more, didn't recover.
func (s *Store) LastChange(ctx context.Context, incidentID string) (*time.Time, error) {
	return one(ctx, s, func(r scanner) (at *time.Time, err error) {
		err = r.Scan(timePtrCol{&at})
		return at, err
	}, `SELECT MAX(at) FROM (
		SELECT MAX(finished_at) AS at FROM tool_calls WHERE incident_id IN `+incidentFamily+` AND ran <> 'no' AND class IN ('operate', 'write', 'dangerous')
		UNION ALL SELECT MAX(c.state_since) FROM incident_checks ic JOIN checks c ON c.id = ic.check_id WHERE ic.incident_id = ? AND c.state = 'ok') changes
		WHERE EXISTS (SELECT 1 FROM incident_checks WHERE incident_id = ?)`, incidentID, incidentID, incidentID)
}

func (s *Store) IncidentCheckPage(ctx context.Context, incidentID string, state domain.CheckState, offset, limit int) ([]domain.IncidentCheck, error) {
	return all(ctx, s, func(r scanner) (v domain.IncidentCheck, err error) {
		err = r.Scan(&v.CheckID, timePtrCol{&v.ClearedAt})
		return
	}, `SELECT ic.check_id, ic.cleared_at FROM incident_checks ic JOIN checks c ON c.id = ic.check_id
 WHERE ic.incident_id = ? AND (? = '' OR c.state = ?)
 ORDER BY CASE WHEN c.state = 'firing' THEN 0 ELSE 1 END, ic.joined_at DESC, ic.check_id DESC LIMIT ? OFFSET ?`, incidentID, string(state), string(state), limit, offset)
}
