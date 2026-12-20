package store

import (
	"context"

	"github.com/zackpollard/firstline/internal/domain"
)

func (s *Store) IncidentCheckPage(ctx context.Context, incidentID string, state domain.CheckState, offset, limit int) ([]domain.IncidentCheck, error) {
	return all(ctx, s, func(r scanner) (v domain.IncidentCheck, err error) {
		err = r.Scan(&v.CheckID, timePtrCol{&v.ClearedAt})
		return
	}, `SELECT ic.check_id, ic.cleared_at FROM incident_checks ic JOIN checks c ON c.id = ic.check_id
 WHERE ic.incident_id = ? AND (? = '' OR c.state = ?)
 ORDER BY CASE WHEN c.state = 'firing' THEN 0 ELSE 1 END, ic.joined_at DESC, ic.check_id DESC LIMIT ? OFFSET ?`, incidentID, string(state), string(state), limit, offset)
}
