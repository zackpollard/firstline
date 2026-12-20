package status

import (
	"context"
	"encoding/json"
	"fmt"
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
	// Decode each entry once. Every component of an incident looks through all of them.
	byIncident := map[string][]impactChange{}
	for _, e := range events {
		change := impactChange{at: e.CreatedAt, kind: e.Kind}
		if e.Kind == domain.TimelineComponent {
			if err := json.Unmarshal(e.Data, &change); err != nil {
				return nil, fmt.Errorf("read the timeline of incident %s: %w", e.IncidentID, err)
			}
		}
		byIncident[e.IncidentID] = append(byIncident[e.IncidentID], change)
	}
	out := map[string][]store.ComponentIncident{}
	for _, v := range rows {
		out[v.ComponentID] = append(out[v.ComponentID], affectedSpans(v, byIncident[v.IncidentID])...)
	}
	return out, nil
}

// impactChange is a timeline entry that can start or end an incident's effect on
// one component, or on all of them when the incident itself ended or reopened.
type impactChange struct {
	at          time.Time
	kind        domain.TimelineKind
	ComponentID string     `json:"componentId"`
	RecoveredAt *time.Time `json:"recoveredAt"`
}

// affectedSpans splits the time since v.AddedAt into the stretches when the incident
// affected the component. Resolution pauses every component. Reopening only
// restores those that hadn't already recovered independently.
func affectedSpans(v store.ComponentIncident, changes []impactChange) []store.ComponentIncident {
	var spans []store.ComponentIncident
	open, affected := true, true
	for _, e := range changes {
		if e.at.Before(v.AddedAt) {
			continue
		}
		wasActive := open && affected
		switch e.kind {
		case domain.TimelineResolved:
			open = false
		case domain.TimelineReopened:
			open = true
		default:
			if e.ComponentID != v.ComponentID {
				continue
			}
			affected = e.RecoveredAt == nil
		}
		active := open && affected
		if wasActive && !active {
			span := v
			span.EndedAt = &e.at
			spans = append(spans, span)
		} else if !wasActive && active {
			v.AddedAt = e.at
		}
	}
	if open && affected {
		spans = append(spans, v)
	}
	return spans
}
