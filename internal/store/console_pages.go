package store

import (
	"context"

	"github.com/zackpollard/firstline/internal/domain"
)

// WaitingPages returns pages that can still be acknowledged for this opening.
func (s *Store) WaitingPages(ctx context.Context) ([]domain.Page, error) {
	return all(ctx, s, scanPage, `SELECT `+pageCols+` FROM pages p WHERE `+pageWaiting+`
		AND EXISTS (SELECT 1 FROM incidents i WHERE i.id = p.incident_id
			AND i.status <> 'resolved' AND p.created_at >= i.active_since)
		ORDER BY created_at, id`)
}
