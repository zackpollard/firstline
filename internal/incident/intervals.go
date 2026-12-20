package incident

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

// The projector has closed the old interval and applied the new mapping.
// Move the affected portions of the earlier intervals as well, leaving
// maintenance, independent incidents and worse destination statuses intact.
func (s *Service) correctHistory(ctx context.Context, m correction) error {
	db := s.d.Store
	old, err := db.Component(ctx, m.from)
	if err != nil || old.OverrideStatus != nil && affects(*old.OverrideStatus) {
		return err // what someone said about it can't be told from what the check did
	}
	dest, err := db.Component(ctx, m.to)
	if err != nil {
		return err
	}
	// A check shows on its component as soon as it's due, a moment before the tick
	// that opens the incident.
	first, err := db.StatusIntervals(ctx, m.since, m.since.Add(time.Millisecond), m.from)
	if err != nil {
		return err
	}
	if len(first) > 0 && affects(first[0].Status) {
		m.since = first[0].StartedAt
	}
	periods, err := s.impactPeriods(ctx, m)
	if err != nil {
		return err
	}
	for _, period := range periods {
		if err := s.transfer(ctx, m, period, dest.OverrideStatus == nil); err != nil {
			return err
		}
	}
	if err := db.MergeStatusIntervals(ctx, m.from, m.since); err != nil {
		return err
	}
	return db.MergeStatusIntervals(ctx, m.to, m.since)
}

func affects(status domain.ComponentStatus) bool {
	return status == domain.StatusDegraded || status == domain.StatusOutage
}

func (s *Service) transfer(ctx context.Context, m correction, period impactPeriod, moveToDest bool) error {
	db := s.d.Store
	spans, err := db.StatusIntervals(ctx, period.from, period.to, m.from)
	if err != nil {
		return err
	}
	for _, span := range spans {
		if !affects(span.Status) {
			continue
		}
		from, to := intersection(span, period.from, period.to)
		if !from.Before(to) {
			continue
		}
		moved := cmp.Or(period.moved, span.Status)
		if span.Status == moved && moved.Worse(period.remaining) {
			if err := db.ReplaceStatusSpan(ctx, span, from, to, period.remaining); err != nil {
				return err
			}
		}
		if !moveToDest {
			continue
		}
		targets, err := db.StatusIntervals(ctx, from, to, m.to)
		if err != nil {
			return err
		}
		for _, v := range targets {
			if v.Status == domain.StatusMaintenance || !moved.Worse(v.Status) {
				continue
			}
			start, end := intersection(v, from, to)
			if start.Before(end) {
				if err := db.ReplaceStatusSpan(ctx, v, start, end, moved); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func intersection(v domain.StatusInterval, from, to time.Time) (time.Time, time.Time) {
	if v.StartedAt.After(from) {
		from = v.StartedAt
	}
	if v.EndedAt != nil && v.EndedAt.Before(to) {
		to = *v.EndedAt
	}
	return from, to
}

// impactPeriod is what a moved check, and everything else, did to its old component
// for a while. No moved status means that it did whatever the component shows.
type impactPeriod struct {
	from, to         time.Time
	moved, remaining domain.ComponentStatus
}

// A single outage interval can cover several incidents, even with a gap
// in the one being corrected. Split at every change in their contributions.
// The timeline is a moment off from what the component showed, so it's only
// asked when there is another incident to tell apart.
func (s *Service) impactPeriods(ctx context.Context, m correction) ([]impactPeriod, error) {
	now := s.d.Clock.Now()
	ids, err := s.d.Store.OverlappingIncidents(ctx, m.from, m.since)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return []impactPeriod{{from: m.since, to: now, remaining: domain.StatusOperational}}, nil
	}
	events, err := s.d.Store.ImpactHistory(ctx, append(ids, m.incident))
	if err != nil {
		return nil, err
	}
	changes, err := componentChanges(events, m.from)
	if err != nil {
		return nil, err
	}
	var periods []impactPeriod
	active := map[string]domain.ComponentStatus{}
	start := m.since
	until := func(at time.Time) {
		if !at.After(start) {
			return
		}
		remaining := domain.StatusOperational
		for id, state := range active {
			if id != m.incident {
				remaining = domain.WorstStatus(remaining, state)
			}
		}
		moved, joined := active[m.incident]
		if moved.Worse(domain.StatusOperational) || !joined && remaining == domain.StatusOperational {
			periods = append(periods, impactPeriod{start, at, moved, remaining})
		}
		start = at
	}
	for _, change := range changes {
		if !change.at.After(now) {
			until(change.at)
			active[change.incident] = change.status
		}
	}
	until(now)
	return periods, nil
}

type impactChange struct {
	at       time.Time
	incident string
	status   domain.ComponentStatus
}

// Read backwards so that a second correction follows the first back to
// the component named in the original, append-only timeline.
func componentChanges(events []domain.TimelineEntry, component string) ([]impactChange, error) {
	var changes []impactChange
	names := map[string]string{}
	for _, e := range slices.Backward(events) {
		if e.Kind == domain.TimelineResolved {
			changes = append(changes, impactChange{e.CreatedAt, e.IncidentID, domain.StatusOperational})
			continue
		}
		if e.Kind != domain.TimelineComponent {
			continue
		}
		var data struct {
			ComponentID, MovedFrom, MovedTo string
			ComponentIDs                    []string
			To                              json.RawMessage
		}
		if err := json.Unmarshal(e.Data, &data); err != nil {
			return nil, err
		}
		name := names[e.IncidentID]
		if name == "" {
			name = component
		}
		switch {
		case data.MovedTo == name:
			names[e.IncidentID] = data.MovedFrom
		case data.ComponentID == name:
			var impact domain.Impact
			if err := json.Unmarshal(data.To, &impact); err != nil {
				return nil, err
			}
			changes = append(changes, impactChange{e.CreatedAt, e.IncidentID, impact.Status()})
		case slices.Contains(data.ComponentIDs, name):
			var added []domain.IncidentComponent
			if err := json.Unmarshal(data.To, &added); err != nil {
				return nil, err
			}
			for _, ic := range added {
				if ic.ComponentID == name {
					changes = append(changes, impactChange{e.CreatedAt, e.IncidentID, ic.EffectiveImpact().Status()})
				}
			}
		}
	}
	slices.Reverse(changes)
	return changes, nil
}
