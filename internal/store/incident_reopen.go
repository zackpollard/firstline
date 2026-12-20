package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/zackpollard/firstline/internal/domain"
)

// ClearedImpacts reads only the last resolution, even when it cleared nothing.
func (s *Store) ClearedImpacts(ctx context.Context, incidentID string) (map[string]domain.Impact, error) {
	var snapshot struct {
		Manual map[string]domain.Impact `json:"clearedImpacts"`
	}
	err := s.q(ctx).QueryRowContext(ctx, s.rebind(`SELECT data FROM timeline WHERE incident_id=? AND kind='resolved' ORDER BY seq DESC LIMIT 1`), incidentID).Scan(jsonCol{&snapshot})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return snapshot.Manual, err
}
