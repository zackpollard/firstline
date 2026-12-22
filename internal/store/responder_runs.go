package store

import (
	"context"
	"errors"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

// TurnUsage is what one turn of a run cost.
type TurnUsage struct {
	Active                    time.Duration
	InputTokens, OutputTokens int64
	CostUSD                   float64
}

// A run is moved only from the state it was read in: the same status, attempt and
// number of turns. Attempts alone don't tell two turns apart when neither failed.

// moveRun runs an update that does nothing when someone else moved the run first.
func (s *Store) moveRun(ctx context.Context, query string, args ...any) error {
	err := s.execOne(ctx, query, args...)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.ErrConflict
	}
	return err
}

// ClaimRun moves a queued or waiting run to working with a new token. ErrConflict
// means it changed since it was read.
func (s *Store) ClaimRun(ctx context.Context, run domain.Run, tokenHash string) error {
	return s.withResponder(ctx, run.ID, func(ctx context.Context) error {
		now := ms(s.clock.Now())
		return s.moveRun(ctx, `UPDATE responder_runs SET status = 'working', token_hash = ?, next_at = NULL, started_at = COALESCE(started_at, ?), updated_at = ?
		WHERE id = ? AND status = ? AND attempt = ? AND turns = ? AND status IN ('queued', 'waiting')`, tokenHash, now, now, run.ID, string(run.Status), run.Attempt, run.Turns)
	})
}

// QueueRun marks a waiting run as ready for its next turn.
func (s *Store) QueueRun(ctx context.Context, runID string) error {
	return s.moveRun(ctx, `UPDATE responder_runs SET status = 'queued', updated_at = ? WHERE id = ? AND status = 'waiting'`, ms(s.clock.Now()), runID)
}

// ParkRun marks a queued run as having nothing to do.
func (s *Store) ParkRun(ctx context.Context, runID string) error {
	return s.moveRun(ctx, `UPDATE responder_runs SET status = 'waiting', updated_at = ? WHERE id = ? AND status = 'queued'`, ms(s.clock.Now()), runID)
}

// HoldRun checks that a turn still owns its run, and keeps it so until the
// transaction ends.
func (s *Store) HoldRun(ctx context.Context, run domain.Run) error {
	return s.moveRun(ctx, `UPDATE responder_runs SET token_hash = token_hash WHERE id = ? AND status = 'working' AND attempt = ? AND turns = ?`, run.ID, run.Attempt, run.Turns)
}

// KeepRun makes whoever ends a run wait for this transaction. It comes before anything that
// belongs to the run, because ending it clears those rows last. ErrConflict means it ended.
func (s *Store) KeepRun(ctx context.Context, runID string) error {
	query := `SELECT id FROM responder_runs WHERE id = ? AND ended_at IS NULL`
	if s.dialect == dialectPostgres {
		query += ` FOR NO KEY UPDATE`
	}
	_, err := one(ctx, s, scanString, query, runID)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.ErrConflict
	}
	return err
}

// LockIncident makes other transactions that lock the incident wait for this one.
// SQLite's transactions already take turns.
func (s *Store) LockIncident(ctx context.Context, incidentID string) error {
	query := `SELECT id FROM incidents WHERE id = ?`
	if s.dialect == dialectPostgres {
		query += ` FOR NO KEY UPDATE`
	}
	_, err := one(ctx, s, scanString, query, incidentID)
	return err
}

// FinishTurn records a successful turn and clears earlier failures. ErrConflict
// means the run ended, or another attempt took over, while the turn ran.
func (s *Store) FinishTurn(ctx context.Context, run domain.Run, sessionID, sessionHost string) error {
	return s.moveRun(ctx, `UPDATE responder_runs SET status = 'waiting', token_hash = NULL, failures = 0, error = '', turns = turns + 1,
			session_id = ?, session_host = ?, updated_at = ?
		WHERE id = ? AND status = 'working' AND attempt = ? AND turns = ?`, sessionID, sessionHost, ms(s.clock.Now()), run.ID, run.Attempt, run.Turns)
}

// RetryTurn puts a run back in the queue after a failed or interrupted turn. The
// old token stops working.
func (s *Store) RetryTurn(ctx context.Context, run domain.Run, sessionID, problem string, at time.Time) error {
	return s.moveRun(ctx, `UPDATE responder_runs SET status = 'queued', token_hash = NULL, failures = failures + 1, attempt = attempt + 1,
			session_id = ?, error = ?, next_at = ?, updated_at = ?
		WHERE id = ? AND status = 'working' AND attempt = ? AND turns = ?`, sessionID, problem, ms(at), ms(s.clock.Now()), run.ID, run.Attempt, run.Turns)
}

// EndRun ends a live run still in the state it was read in, and forgets what only
// a live run needs.
func (s *Store) EndRun(ctx context.Context, run domain.Run, to domain.RunStatus, problem string) error {
	return s.Tx(ctx, func(ctx context.Context) error {
		now := ms(s.clock.Now())
		if err := s.moveRun(ctx, `UPDATE responder_runs SET status = ?, token_hash = NULL, next_at = NULL, error = ?, ended_at = ?, updated_at = ?
			WHERE id = ? AND ended_at IS NULL AND status = ? AND attempt = ? AND turns = ?`, string(to), problem, now, now, run.ID, string(run.Status), run.Attempt, run.Turns); err != nil {
			return err
		}
		if _, err := s.exec(ctx, `DELETE FROM engine_transcripts WHERE run_id = ?`, run.ID); err != nil {
			return err
		}
		_, err := s.exec(ctx, `DELETE FROM cursors WHERE name LIKE ?`, toldPrefix(run.ID)+"%")
		return err
	})
}

// AddRunUsage counts what a turn used, however it ended.
func (s *Store) AddRunUsage(ctx context.Context, runID string, u TurnUsage) error {
	return s.execOne(ctx, `UPDATE responder_runs SET active_ms = active_ms + ?, input_tokens = input_tokens + ?, output_tokens = output_tokens + ?, cost_usd = cost_usd + ? WHERE id = ?`,
		u.Active.Milliseconds(), u.InputTokens, u.OutputTokens, u.CostUSD, runID)
}

// SetRunActions saves how many actions a run has taken.
func (s *Store) SetRunActions(ctx context.Context, runID string, actions int) error {
	return s.execOne(ctx, `UPDATE responder_runs SET actions = ? WHERE id = ?`, actions, runID)
}

// CountRunActions is the number of actions that finished, successfully or otherwise.
func (s *Store) CountRunActions(ctx context.Context, runID string) (int, error) {
	n, err := one(ctx, s, scanInt64, `SELECT COUNT(*) FROM tool_calls WHERE run_id = ? AND class NOT IN ('platform', 'read') AND status IN ('succeeded', 'failed')`, runID)
	return int(n), err
}

// ReservedRunActions also counts calls committed to run. Only finished calls
// trigger handover, so the responder gets to hear how its last action went.
func (s *Store) ReservedRunActions(ctx context.Context, runID string) (int, error) {
	n, err := one(ctx, s, scanInt64, `SELECT COUNT(*) FROM tool_calls WHERE run_id = ? AND class NOT IN ('platform', 'read') AND status IN ('approved', 'running', 'succeeded', 'failed')`, runID)
	return int(n), err
}

// RunToolCallsSince returns the calls a run has requested since a time, oldest first.
func (s *Store) RunToolCallsSince(ctx context.Context, runID string, since time.Time) ([]domain.ToolCall, error) {
	return all(ctx, s, scanToolCall, `SELECT `+toolCallCols+` FROM tool_calls WHERE run_id = ? AND requested_at >= ? ORDER BY requested_at, id`, runID, ms(since))
}

// An open automatic incident that no responder has worked since it opened or last
// reopened. A run ends as done only because its incident resolved, so if the incident
// is open, that run was before the reopening.
const withoutRun = `status <> 'resolved' AND automatic = TRUE AND NOT EXISTS (
	SELECT 1 FROM responder_runs r WHERE r.incident_id = incidents.id AND (r.ended_at IS NULL OR (r.status <> 'done' AND r.ended_at >= incidents.active_since)))`

// IncidentsWithoutRun returns the incidents that should get a responder, oldest first.
func (s *Store) IncidentsWithoutRun(ctx context.Context) ([]domain.Incident, error) {
	list, err := all(ctx, s, scanIncident, `SELECT `+incidentCols+` FROM incidents WHERE `+withoutRun+` ORDER BY number`)
	if err != nil {
		return nil, err
	}
	return list, s.fillIncidentComponents(ctx, list)
}

// IncidentWithoutRun is the same for one incident. It returns ErrNotFound when it has,
// or had, its responder.
func (s *Store) IncidentWithoutRun(ctx context.Context, incidentID string) (domain.Incident, error) {
	return s.incident(ctx, withoutRun+` AND id = ?`, incidentID)
}

// LateJoiner is an open incident that gained checks after its last run ended.
type LateJoiner struct {
	IncidentID string
	EndedAt    time.Time
	// Joined are the times its uncleared checks joined, newest first.
	Joined []time.Time
}

// LateJoiners finds open incidents with no live run where a check that's still
// firing joined after the last run ended.
func (s *Store) LateJoiners(ctx context.Context) ([]LateJoiner, error) {
	type row struct {
		incidentID    string
		ended, joined time.Time
	}
	rows, err := all(ctx, s, func(r scanner) (v row, err error) {
		err = r.Scan(&v.incidentID, timeCol{&v.ended}, timeCol{&v.joined})
		return v, err
	}, `SELECT i.id, r.ended_at, c.joined_at FROM incidents i
		JOIN (SELECT incident_id, MAX(ended_at) AS ended_at FROM responder_runs GROUP BY incident_id HAVING COUNT(*) = COUNT(ended_at)) r ON r.incident_id = i.id
		JOIN incident_checks c ON c.incident_id = i.id AND c.cleared_at IS NULL AND c.joined_at > r.ended_at
		WHERE i.status <> 'resolved' ORDER BY i.number, c.joined_at DESC`)
	if err != nil {
		return nil, err
	}
	out := []LateJoiner{}
	for _, r := range rows {
		if len(out) == 0 || out[len(out)-1].IncidentID != r.incidentID {
			out = append(out, LateJoiner{IncidentID: r.incidentID, EndedAt: r.ended})
		}
		last := &out[len(out)-1]
		last.Joined = append(last.Joined, r.joined)
	}
	return out, nil
}

// RunTriedAction lets a run with a zero limit investigate until it needs to act.
func (s *Store) RunTriedAction(ctx context.Context, runID string) (bool, error) {
	n, err := one(ctx, s, scanInt64, `SELECT COUNT(*) FROM tool_calls WHERE run_id = ? AND class NOT IN ('platform', 'read')`, runID)
	return n > 0, err
}

// MarkLimitsReminded claims the run's single reminder in the transaction that queues it.
func (s *Store) MarkLimitsReminded(ctx context.Context, runID string) (bool, error) {
	n, err := s.exec(ctx, `UPDATE responder_runs SET limits_reminded = TRUE WHERE id = ? AND ended_at IS NULL AND NOT limits_reminded`, runID)
	return n > 0, err
}
