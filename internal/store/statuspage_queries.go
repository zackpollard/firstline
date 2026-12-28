package store

import (
	"context"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

// PublicIncidentRef says which incidents outsiders may know about, and when they began.
type PublicIncidentRef struct {
	Number   int64
	OpenedAt time.Time
}

// PublicIncidentIndex lists every public incident, newest first.
func (s *Store) PublicIncidentIndex(ctx context.Context) ([]PublicIncidentRef, error) {
	return all(ctx, s, func(r scanner) (v PublicIncidentRef, err error) {
		err = r.Scan(&v.Number, timeCol{&v.OpenedAt})
		return v, err
	}, `SELECT number, opened_at FROM incidents WHERE public = TRUE AND merged_into IS NULL ORDER BY number DESC`)
}

// PublicMergedNumbers are old public addresses, kept only for redirects.
func (s *Store) PublicMergedNumbers(ctx context.Context) ([]int64, error) {
	return all(ctx, s, scanInt64, `SELECT number FROM incidents WHERE public AND merged_into IS NOT NULL ORDER BY number`)
}

// LatestPublicIncidents returns the public incidents that something public happened to
// most recently: an update, an opening or reopening, or a resolution.
func (s *Store) LatestPublicIncidents(ctx context.Context, limit int) ([]domain.Incident, error) {
	list, err := all(ctx, s, scanIncident, `SELECT `+incidentCols+` FROM incidents JOIN (
			SELECT event_of, MAX(event_at) AS latest FROM (
				SELECT incident_id AS event_of, created_at AS event_at FROM updates WHERE incident_id IS NOT NULL
				UNION ALL SELECT id, active_since FROM incidents
				UNION ALL SELECT id, resolved_at FROM incidents WHERE resolved_at IS NOT NULL
			) AS events GROUP BY event_of
		) AS activity ON event_of = id
		WHERE public = TRUE AND merged_into IS NULL ORDER BY latest DESC, number DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	return list, s.fillIncidentComponents(ctx, list)
}

// PublicMaintenances returns public windows with any of the given statuses, or all
// of them, earliest start first.
func (s *Store) PublicMaintenances(ctx context.Context, statuses ...domain.MaintenanceStatus) ([]domain.Maintenance, error) {
	query, args := `SELECT `+maintenanceCols+` FROM maintenances WHERE public = TRUE`, []any{}
	if len(statuses) > 0 {
		list, a := in(statusNames(statuses))
		query, args = query+` AND status IN `+list, a
	}
	found, err := all(ctx, s, scanMaintenance, query+` ORDER BY starts_at, id`, args...)
	if err != nil {
		return nil, err
	}
	return found, s.fillMaintenanceComponents(ctx, found)
}

func statusNames(statuses []domain.MaintenanceStatus) []string {
	names := make([]string, len(statuses))
	for i, st := range statuses {
		names[i] = string(st)
	}
	return names
}

type PageStamp struct {
	Path   string
	Digest string
	At     time.Time
}

func (s *Store) PageStamps(ctx context.Context) (map[string]PageStamp, error) {
	rows, err := all(ctx, s, func(r scanner) (v PageStamp, err error) {
		err = r.Scan(&v.Path, &v.Digest, timeCol{&v.At})
		return v, err
	}, `SELECT path,digest,stamped_at FROM static_page_stamps`)
	if err != nil {
		return nil, err
	}
	stamps := make(map[string]PageStamp, len(rows))
	for _, v := range rows {
		stamps[v.Path] = v
	}
	return stamps, nil
}

func (s *Store) SavePageStamps(ctx context.Context, changed []PageStamp) error {
	if len(changed) == 0 {
		return nil
	}
	return s.Tx(ctx, func(ctx context.Context) error {
		for _, v := range changed {
			if _, err := s.exec(ctx, `INSERT INTO static_page_stamps(path,digest,stamped_at) VALUES(?,?,?)
    ON CONFLICT(path) DO UPDATE SET digest=excluded.digest,stamped_at=excluded.stamped_at
    WHERE static_page_stamps.stamped_at <= excluded.stamped_at AND static_page_stamps.digest <> excluded.digest`, v.Path, v.Digest, ms(v.At)); err != nil {
				return err
			}
		}
		return nil
	})
}
