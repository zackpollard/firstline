package store

import (
	"context"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

// ComponentIncident bounds the time a public incident affected one component.
type ComponentIncident struct {
	IncidentID, ComponentID string
	Number                  int64
	AddedAt                 time.Time
	EndedAt                 *time.Time
}

func (s *Store) PublicComponentIncidents(ctx context.Context, from, now time.Time, ids []string) ([]ComponentIncident, error) {
	marks, args := in(ids)
	return all(ctx, s, func(r scanner) (v ComponentIncident, err error) {
		err = r.Scan(&v.IncidentID, &v.ComponentID, &v.Number, timeCol{&v.AddedAt}, timePtrCol{&v.EndedAt})
		return
	}, `SELECT i.id, c.component_id, i.number, c.added_at, COALESCE(c.recovered_at, i.resolved_at)
  FROM incident_components c JOIN incidents i ON i.id = c.incident_id
  WHERE i.public AND c.added_at <= ? AND (i.resolved_at IS NULL OR i.resolved_at > ?)
  AND c.component_id IN `+marks+` ORDER BY i.number`, append([]any{ms(now), ms(from)}, args...)...)
}

// ImpactHistory returns only the timeline fields needed to identify gaps in
// an incident's impact. A merge ends the source's current span at its stored
// end time, but leaves no gap if the incidents are later separated.
func (s *Store) ImpactHistory(ctx context.Context, ids []string) ([]domain.TimelineEntry, error) {
	marks, args := in(ids)
	return all(ctx, s, func(r scanner) (e domain.TimelineEntry, err error) {
		var data string
		err = r.Scan(&e.IncidentID, &e.Kind, &data, timeCol{&e.CreatedAt})
		e.Data = []byte(data)
		return
	}, `SELECT incident_id, kind, data, created_at FROM timeline
  WHERE kind IN ('component', 'resolved', 'reopened') AND incident_id IN `+marks+`
  AND (kind <> 'resolved' OR data NOT LIKE '%"mergedInto":%') ORDER BY seq`, args...)
}

// IncidentPauses adds up how long each incident was resolved before someone or something
// reopened it.
func (s *Store) IncidentPauses(ctx context.Context, list []domain.Incident) (map[string]time.Duration, error) {
	var ids []string
	for _, inc := range list {
		if inc.ActiveSince.After(inc.OpenedAt) {
			ids = append(ids, inc.ID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	events, err := s.ImpactHistory(ctx, ids)
	if err != nil {
		return nil, err
	}
	resolved, paused := map[string]time.Time{}, map[string]time.Duration{}
	for _, e := range events {
		switch e.Kind {
		case domain.TimelineResolved:
			resolved[e.IncidentID] = e.CreatedAt
		case domain.TimelineReopened:
			if at, ok := resolved[e.IncidentID]; ok {
				paused[e.IncidentID] += e.CreatedAt.Sub(at)
				delete(resolved, e.IncidentID)
			}
		}
	}
	return paused, nil
}
