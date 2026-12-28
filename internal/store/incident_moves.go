package store

import (
	"context"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

// Keep the last assignment independently of checks, which edits have already
// rewritten by the time they ask incidents to refresh.
func (s *Store) RememberAssignments(ctx context.Context, incidentID string) error {
	_, err := s.exec(ctx, `UPDATE incident_checks SET counted_component =
 (SELECT c.component_id FROM checks c WHERE c.id=incident_checks.check_id)
 WHERE incident_id=? AND EXISTS (SELECT 1 FROM checks c WHERE c.id=incident_checks.check_id
 AND c.incident_id=incident_checks.incident_id AND COALESCE(c.component_id,'')<>COALESCE(incident_checks.counted_component,''))`, incidentID)
	return err
}

type CheckMove struct{ CheckID, From, To string }

func (s *Store) CheckMoves(ctx context.Context, incidentID string) ([]CheckMove, error) {
	return all(ctx, s, func(r scanner) (v CheckMove, err error) {
		err = r.Scan(&v.CheckID, &v.From, &v.To)
		return
	}, `SELECT c.id,COALESCE(ic.counted_component,''),COALESCE(c.component_id,'')
 FROM incident_checks ic JOIN checks c ON c.id=ic.check_id AND c.incident_id=ic.incident_id
 WHERE ic.incident_id=? AND COALESCE(ic.counted_component,'')<>COALESCE(c.component_id,'') ORDER BY c.id`, incidentID)
}

// IncidentCheckComponents returns the components of every check that has counted in an
// incident, in this opening or before.
func (s *Store) IncidentCheckComponents(ctx context.Context, incidentID string) ([]string, error) {
	return all(ctx, s, scanString, `SELECT DISTINCT component_id FROM checks WHERE component_id IS NOT NULL
 AND id IN (SELECT check_id FROM incident_checks WHERE incident_id=?)`, incidentID)
}

// CorrectedComponents returns those that left an incident because their check belongs to
// another component, including corrections before a merge.
func (s *Store) CorrectedComponents(ctx context.Context, incidentID string) ([]string, error) {
	return all(ctx, s, func(r scanner) (string, error) {
		var data struct {
			MovedFrom string `json:"movedFrom"`
		}
		err := r.Scan(jsonCol{&data})
		return data.MovedFrom, err
	}, `SELECT data FROM timeline WHERE incident_id IN `+incidentFamily+` AND kind='component' AND data LIKE '%"movedFrom"%' ORDER BY seq`, incidentID)
}

func (s *Store) RemoveIncidentComponent(ctx context.Context, incidentID, componentID string) error {
	return s.execOne(ctx, `DELETE FROM incident_components WHERE incident_id=? AND component_id=?`, incidentID, componentID)
}

func (s *Store) SetIncidentComponentStart(ctx context.Context, incidentID, componentID string, at time.Time) error {
	return s.execOne(ctx, `UPDATE incident_components SET added_at=? WHERE incident_id=? AND component_id=? AND added_at>=?`, ms(at), incidentID, componentID, ms(at))
}

// ReplaceStatusSpan splits an existing interval around a correction. Preserve
// the open interval and its status when the correction ends before it does.
func (s *Store) ReplaceStatusSpan(ctx context.Context, v domain.StatusInterval, from, to time.Time, status domain.ComponentStatus) error {
	if v.StartedAt.Before(from) {
		if err := s.execOne(ctx, `UPDATE status_intervals SET ended_at=? WHERE id=?`, ms(from), v.ID); err != nil {
			return err
		}
	} else if err := s.execOne(ctx, `DELETE FROM status_intervals WHERE id=?`, v.ID); err != nil {
		return err
	}
	insert := func(start time.Time, end *time.Time, state domain.ComponentStatus) error {
		_, err := s.exec(ctx, `INSERT INTO status_intervals (id,component_id,status,started_at,ended_at) VALUES (?,?,?,?,?)`, id.New("siv"), v.ComponentID, state, ms(start), msPtr(end))
		return err
	}
	if err := insert(from, &to, status); err != nil {
		return err
	}
	if v.EndedAt == nil || v.EndedAt.After(to) {
		return insert(to, v.EndedAt, v.Status)
	}
	return nil
}

func (s *Store) OverlappingIncidents(ctx context.Context, componentID string, since time.Time) ([]string, error) {
	return all(ctx, s, scanString, `SELECT incident_id FROM incident_components WHERE component_id=?
 AND (recovered_at IS NULL OR recovered_at>?)`, componentID, ms(since))
}

// Merge adjoining intervals after a correction, including the interval just
// before it and the open one. The console reads status_since directly.
func (s *Store) MergeStatusIntervals(ctx context.Context, componentID string, since time.Time) error {
	spans, err := s.StatusIntervals(ctx, since.Add(-time.Millisecond), s.clock.Now().Add(time.Millisecond), componentID)
	if err != nil {
		return err
	}
	var last *domain.StatusInterval
	for _, span := range spans {
		if span.EndedAt != nil && span.StartedAt.Equal(*span.EndedAt) {
			continue
		}
		if last != nil && last.Status == span.Status && last.EndedAt != nil && last.EndedAt.Equal(span.StartedAt) {
			if err := s.execOne(ctx, `DELETE FROM status_intervals WHERE id=?`, last.ID); err != nil {
				return err
			}
			span.StartedAt = last.StartedAt
			if err := s.execOne(ctx, `UPDATE status_intervals SET started_at=? WHERE id=?`, ms(span.StartedAt), span.ID); err != nil {
				return err
			}
		}
		last = &span
	}
	if last != nil && last.EndedAt == nil {
		return s.execOne(ctx, `UPDATE components SET status_since=? WHERE id=?`, ms(last.StartedAt), componentID)
	}
	return nil
}
