package status

import (
	"context"
	"encoding/json"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
)

func (s *Service) incidentHistory(ctx context.Context, from, now time.Time, ids []string) (map[string][]store.ComponentIncident, error) {
	rows, err := s.d.Store.PublicComponentIncidents(ctx, from, now, ids)
	if err != nil {
		return nil, err
	}
	var incidentIDs []string
	for _, v := range rows {
		if len(incidentIDs) == 0 || incidentIDs[len(incidentIDs)-1] != v.IncidentID {
			incidentIDs = append(incidentIDs, v.IncidentID)
		}
	}
	events, err := s.d.Store.ImpactHistory(ctx, incidentIDs)
	if err != nil {
		return nil, err
	}
	byIncident := map[string][]domain.TimelineEntry{}
	for _, e := range events {
		byIncident[e.IncidentID] = append(byIncident[e.IncidentID], e)
	}
	out := map[string][]store.ComponentIncident{}
	for _, v := range rows {
		spans, err := affectedSpans(v, byIncident[v.IncidentID])
		if err != nil {
			return nil, err
		}
		out[v.ComponentID] = append(out[v.ComponentID], spans...)
	}
	return out, nil
}

// Resolution pauses every component. Reopening only restores those that
// hadn't already recovered independently.
func affectedSpans(v store.ComponentIncident, events []domain.TimelineEntry) ([]store.ComponentIncident, error) {
	var spans []store.ComponentIncident
	open, affected := true, true
	for _, e := range events {
		if e.CreatedAt.Before(v.AddedAt) {
			continue
		}
		wasActive := open && affected
		switch e.Kind {
		case domain.TimelineResolved:
			open = false
		case domain.TimelineReopened:
			open = true
		case domain.TimelineComponent:
			var data struct {
				ComponentID string     `json:"componentId"`
				RecoveredAt *time.Time `json:"recoveredAt"`
			}
			if err := json.Unmarshal(e.Data, &data); err != nil {
				return nil, err
			}
			if data.ComponentID != v.ComponentID {
				continue
			}
			affected = data.RecoveredAt == nil
		}
		active := open && affected
		if wasActive && !active {
			span := v
			span.EndedAt = &e.CreatedAt
			spans = append(spans, span)
		} else if !wasActive && active {
			v.AddedAt = e.CreatedAt
		}
	}
	if open && affected {
		spans = append(spans, v)
	}
	return spans, nil
}
