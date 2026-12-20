package store

import (
	"context"

	"github.com/zackpollard/firstline/internal/domain"
)

// WaitingPagesWithDeliveries reads both lists from one snapshot so a new
// round starting between the queries can't hide the previous round's sends.
func (s *Store) WaitingPagesWithDeliveries(ctx context.Context) (pages []domain.Page, err error) {
	err = s.View(ctx, func(ctx context.Context) error {
		var err error
		pages, err = s.WaitingPages(ctx)
		if err != nil || len(pages) == 0 {
			return err
		}
		byID := make(map[string]*domain.Page, len(pages))
		for i := range pages {
			byID[pages[i].ID] = &pages[i]
		}
		deliveries, err := all(ctx, s, scanDelivery, `SELECT `+deliveryCols+` FROM page_deliveries
 WHERE (page_id,round) IN (SELECT p.id,p.round FROM pages p WHERE `+pageWaiting+`)
 ORDER BY created_at,id`)
		if err != nil {
			return err
		}
		for _, d := range deliveries {
			if p := byID[d.PageID]; p != nil {
				p.Deliveries = append(p.Deliveries, d)
			}
		}
		return nil
	})
	return pages, err
}
