package store

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

// An action is only judged by what was seen after it. This file keeps the two apart, and has our own
// monitors look again.

// DoubtChecks takes note that an action ended at a time, to the millisecond that the call has: how the
// incident's failing checks looked before doesn't say whether it helped. The next report of each does.
func (s *Store) DoubtChecks(ctx context.Context, incidentID string, at time.Time) error {
	checks, err := s.IncidentChecksForChange(ctx, incidentID, nil)
	if err != nil {
		return err
	}
	for _, c := range checks {
		if !c.InIncident() {
			continue
		}
		if err := s.addCheckState(ctx, incidentID, c.ID, at, unseen); err != nil {
			return err
		}
	}
	return nil
}

// LookAgain has the monitors behind an incident's failing checks look at once, and then often for a
// few minutes, as they do after something first fails. A probe that's under way began before now, so
// its result won't count. It returns the checks that this is about.
func (s *Store) LookAgain(ctx context.Context, incidentID string) ([]string, error) {
	due, err := all(ctx, s, scanPair, `SELECT m.id, c.id FROM monitors m JOIN checks c ON c.id = m.check_id
		WHERE m.enabled AND m.kind <> 'heartbeat' AND m.next_run_at > ? AND EXISTS (SELECT 1 FROM checks f WHERE f.incident_id = ? AND f.state = 'firing'
			AND NOT f.muted AND f.source_id = ? AND f.external_key IN (m.id, m.id || ':certificate'))
		ORDER BY m.id`, ms(s.clock.Now()), incidentID, domain.BuiltinSourceID)
	if err != nil {
		return nil, err
	}
	var checks []string
	for _, v := range due {
		n, err := s.exec(ctx, `UPDATE monitors SET next_run_at = ?, failures = CASE WHEN failures > failures_to_fire THEN failures_to_fire ELSE failures END
			WHERE id = ? AND enabled`, ms(s.clock.Now()), v[0])
		if err != nil {
			return nil, err
		}
		if n > 0 {
			checks = append(checks, v[1])
		}
	}
	return checks, nil
}

// LastAction is the action of an incident that started last, if one ran, or nil. It's the one that a
// note about a failed action is about, as in lastBefore.
func (s *Store) LastAction(ctx context.Context, incidentID string) (*domain.ToolCall, error) {
	c, err := one(ctx, s, scanToolCall, `SELECT `+toolCallCols+` FROM tool_calls WHERE incident_id IN `+incidentFamily+` AND class IN ('operate', 'write', 'dangerous')
		AND started_at IS NOT NULL AND ran <> 'no' ORDER BY started_at DESC, requested_at DESC, id DESC LIMIT 1`, incidentID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, nil
	}
	return &c, err
}

// FileReport keeps the call with the action it reports on, even after separation. A report can have
// waited for approval, so only what ran and was merged by the time it was made counts, as in lastBefore.
// The note itself stays on the keeper's timeline.
func (s *Store) FileReport(ctx context.Context, callID, incidentID string, at time.Time) error {
	ranIn, err := one(ctx, s, scanString, `WITH RECURSIVE family(id) AS (SELECT id FROM incidents WHERE id = ?
			UNION ALL SELECT i.id FROM incidents i JOIN family f ON i.merged_into = f.id WHERE i.resolved_at <= ?)
		SELECT incident_id FROM tool_calls WHERE incident_id IN (SELECT id FROM family) AND class IN ('operate', 'write', 'dangerous')
		AND started_at <= ? AND ran <> 'no' ORDER BY started_at DESC, requested_at DESC, id DESC LIMIT 1`, incidentID, ms(at), ms(at))
	if errors.Is(err, domain.ErrNotFound) || ranIn == incidentID {
		return nil
	}
	if err != nil {
		return err
	}
	return s.execOne(ctx, `UPDATE tool_calls SET incident_id = ? WHERE id = ?`, ranIn, callID)
}

// Unsettled is the action of an incident that ended last, of those that nobody can judge yet, or nil. An
// error says enough about what returned it, and nobody knows when a merged change reaches its host.
func (s *Store) Unsettled(ctx context.Context, incidentID string) (*domain.ToolCall, error) {
	now := s.clock.Now()
	list, err := all(ctx, s, scanToolCall, `SELECT `+toolCallCols+` FROM tool_calls WHERE incident_id IN `+incidentFamily+` AND class IN ('operate', 'write', 'dangerous')
		AND finished_at > ? ORDER BY finished_at DESC, id DESC`, incidentID, ms(now.Add(-domain.SettleTime)))
	for _, c := range list {
		if from, ok := c.Settles(); ok && from.After(now) && !c.Merges() {
			return &c, err
		}
	}
	return nil, err
}

// FailureSeen reports whether anything since an action ended can show that it didn't help: a check that
// it was about still failed, the responder looked at the system itself, or a person
// wrote. A merged change reaches its host later, so what a check says may still be about the old version.
func (s *Store) FailureSeen(ctx context.Context, inc domain.Incident, action domain.ToolCall) (bool, error) {
	ended := ms(*action.FinishedAt)
	looked, err := one(ctx, s, scanBool, `SELECT EXISTS (SELECT 1 FROM tool_calls WHERE incident_id IN `+incidentFamily+` AND class = 'read' AND ran = 'yes' AND started_at >= ? AND tool NOT IN ('repo_log', 'repo_show', 'repo_read', 'repo_search', 'find_key', 'read_web_page', 'search_web'))
		OR EXISTS (SELECT 1 FROM timeline WHERE incident_id IN `+incidentFamily+` AND actor_kind = 'user' AND kind IN ('answer', 'message', 'note') AND created_at > ?)`,
		inc.ID, ended, inc.ID, ended)
	if err != nil || looked || action.Merges() {
		return looked, err
	}
	list, err := s.Attempts(ctx, inc)
	return slices.ContainsFunc(list, func(a Attempt) bool { return a.CallID == action.ID && a.stillFailed }), err
}
