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
	}, `SELECT number, opened_at FROM incidents WHERE public = TRUE ORDER BY number DESC`)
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
		WHERE public = TRUE ORDER BY latest DESC, number DESC LIMIT ?`, limit)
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
