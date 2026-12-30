package store

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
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
	now := s.clock.Now()
	// A problem's key starts with its monitor's id, which id.New writes without % or _.
	due, err := all(ctx, s, scanMonitor, `SELECT `+monitorCols+` FROM monitors WHERE monitors.enabled AND monitors.kind <> 'heartbeat' AND monitors.next_run_at > ? AND EXISTS (SELECT 1 FROM checks f WHERE f.incident_id = ? AND f.state = 'firing'
			AND NOT f.muted AND f.source_id = ? AND (f.external_key IN (monitors.id, monitors.id || ':certificate') OR f.external_key LIKE monitors.id || ':problem:%'))
		ORDER BY monitors.id`, ms(now), incidentID, domain.BuiltinSourceID)
	if err != nil {
		return nil, err
	}
	var checks []string
	for _, m := range due {
		if m.Kind == domain.MonitorApp {
			// An app report keeps its pace: the look moves to now, but never to less than 15 minutes
			// after the last one ran, never later than it already was, and failures stay as they are.
			next := now
			if m.LastRunAt != nil && m.LastRunAt.Add(15*time.Minute).After(next) {
				next = m.LastRunAt.Add(15 * time.Minute)
			}
			if !next.Before(m.NextRunAt) {
				// The look may not come any sooner, but a probe that's under way began before the
				// action, so its result mustn't count: invalidate its claim without moving the
				// schedule, as a mute does.
				if _, err := s.exec(ctx, `UPDATE monitors SET updated_at = CASE WHEN updated_at < ? THEN ? ELSE updated_at + 1 END WHERE id = ? AND enabled`, ms(now), ms(now), m.ID); err != nil {
					return nil, err
				}
				continue
			}
			n, err := s.exec(ctx, `UPDATE monitors SET next_run_at = ? WHERE id = ? AND enabled AND next_run_at = ?`, ms(next), m.ID, ms(m.NextRunAt))
			if err != nil {
				return nil, err
			}
			if n > 0 {
				checks = append(checks, m.CheckID)
			}
			continue
		}
		n, err := s.exec(ctx, `UPDATE monitors SET next_run_at = ?, failures = CASE WHEN failures > failures_to_fire THEN failures_to_fire ELSE failures END
			WHERE id = ? AND enabled`, ms(now), m.ID)
		if err != nil {
			return nil, err
		}
		if n > 0 {
			checks = append(checks, m.CheckID)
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

// notNow are the reads that say nothing about how a system is at the moment.
const notNow = `'repo_log', 'repo_show', 'repo_read', 'repo_search', 'find_key', 'search_web'`

// FailureSeen reports whether anything since an action ended can show that it didn't help: a check that
// it was about still failed, the responder looked at the system itself, or a person
// wrote. A merged change reaches its host later, so what a check says may still be about the old version.
func (s *Store) FailureSeen(ctx context.Context, inc domain.Incident, action domain.ToolCall) (bool, error) {
	ended := ms(*action.FinishedAt)
	looked, err := one(ctx, s, scanBool, `SELECT EXISTS (SELECT 1 FROM tool_calls WHERE incident_id IN `+incidentFamily+` AND class = 'read' AND ran = 'yes' AND started_at >= ? AND tool NOT IN (`+notNow+`, 'read_web_page'))
		OR EXISTS (SELECT 1 FROM timeline WHERE incident_id IN `+incidentFamily+` AND actor_kind = 'user' AND kind IN ('answer', 'message', 'note') AND created_at > ?)`,
		inc.ID, ended, inc.ID, ended)
	if err != nil || looked || action.Merges() {
		return looked, err
	}
	list, err := s.Attempts(ctx, inc)
	return slices.ContainsFunc(list, func(a Attempt) bool { return a.CallID == action.ID && a.stillFailed }), err
}

// ResponderLooked reports whether the responder looked at something outside Firstline and saw it, after
// one time and by another. A command counts, because many of them only look. So does a web page, which
// can be the source's own, but none of ours: they only repeat what Firstline believes already.
func (s *Store) ResponderLooked(ctx context.Context, incidentID string, after, by time.Time, ours ...*url.URL) (bool, error) {
	query, args := `SELECT EXISTS (SELECT 1 FROM tool_calls WHERE incident_id IN `+incidentFamily+` AND actor_kind = 'agent' AND status = 'succeeded'
		AND (class = 'read' OR tool IN ('run_command', 'shell')) AND tool NOT IN (`+notNow+`) AND finished_at > ? AND finished_at <= ?`, []any{incidentID, ms(after), ms(by)}
	for _, u := range ours {
		query += ` AND NOT (tool = 'read_web_page' AND args LIKE ? ESCAPE '\')`
		args = append(args, "%://"+escapeLike(strings.ToLower(u.Host)+u.EscapedPath())+"%")
	}
	return one(ctx, s, scanBool, query+`)`, args...)
}

// LastFiring is when we last heard from its source that a firing check fires. What a message says can
// be older than the message itself. Pruning keeps the alert that this needs.
func (s *Store) LastFiring(ctx context.Context, c domain.Check) (time.Time, error) {
	received, err := one(ctx, s, func(r scanner) (at time.Time, err error) {
		err = r.Scan(timeCol{&at})
		return at, err
	}, `SELECT COALESCE(MAX(received_at), 0) FROM alerts WHERE check_id = ? AND state = 'firing'`, c.ID)
	return latest(c.LastSeenAt, received), err
}

// ResponderCleared is when the responder last cleared a check since an incident began, or nil if it
// hasn't. That can also have been in an incident that was merged into this one, or in one that this was
// part of until a person separated them.
func (s *Store) ResponderCleared(ctx context.Context, incidentID, checkID string) (*time.Time, error) {
	return one(ctx, s, func(r scanner) (at *time.Time, err error) {
		err = r.Scan(timePtrCol{&at})
		return at, err
	}, `SELECT MAX(created_at) FROM timeline WHERE (incident_id IN `+incidentFamily+` OR seq > (SELECT MIN(seq) FROM timeline WHERE incident_id = ?))
		AND kind = 'recovery' AND actor_kind = 'agent' AND data LIKE ? ESCAPE '\'`,
		incidentID, incidentID, `%"checkId":`+escapeLike(asJSON(checkID))+`%`)
}
