package store

import "context"

func (s *Store) OpenIncidentsOwnedBy(ctx context.Context, userID string) ([]string, error) {
	return all(ctx, s, scanString, `SELECT id FROM incidents WHERE status <> 'resolved' AND owner_kind='user' AND owner_id=? ORDER BY id`, userID)
}
