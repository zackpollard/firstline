package store

import (
	"context"
	"errors"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

// LockToolCalls makes the rest of the transaction the only one deciding on an
// incident's tool calls, so two calls can't both take the last place under a limit.
func (s *Store) LockToolCalls(ctx context.Context, incidentID string) error {
	if s.dialect != dialectPostgres {
		return nil // SQLite's immediate transactions already take turns
	}
	_, err := s.q(ctx).ExecContext(ctx, `SELECT pg_advisory_xact_lock(4602544, hashtext($1))`, incidentID)
	return err
}

// InsertToolCall records a call. It fills in the ID and the time.
func (s *Store) InsertToolCall(ctx context.Context, c *domain.ToolCall) error {
	c.ID, c.RequestedAt = id.New("tcl"), s.clock.Now()
	switch c.Status {
	case domain.CallSucceeded:
		c.Ran = domain.RanYes
	case domain.CallRunning:
		c.Ran = domain.RanUnknown
	case domain.CallFailed:
		if c.Ran == "" {
			c.Ran = domain.RanUnknown
		}
	default:
		c.Ran = domain.RanNo
	}
	_, err := s.exec(ctx, `INSERT INTO tool_calls (`+toolCallCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.IncidentID, c.RunID, string(c.Actor.Kind), c.Actor.ID, c.Tool, string(c.Class), string(c.Args), c.Reason, c.RunnerID, string(c.Decision), c.DecisionWhy, c.RuleID, c.GrantID,
		string(c.Status), c.Ran, c.Output, c.IsError, ms(c.RequestedAt), msPtr(c.ExpiresAt), msPtr(c.DecidedAt), c.DecidedBy, msPtr(c.StartedAt), msPtr(c.DeadlineAt), msPtr(c.FinishedAt), c.DecidedVia)
	return err
}

// PendingToolCall finds a call still waiting for approval with the same tool,
// runner and arguments, or returns ErrNotFound.
func (s *Store) PendingToolCall(ctx context.Context, incidentID, tool, runnerID, args string) (domain.ToolCall, error) {
	return one(ctx, s, scanToolCall, `SELECT `+toolCallCols+` FROM tool_calls
		WHERE incident_id = ? AND tool = ? AND COALESCE(runner_id, '') = ? AND args = ? AND status = 'pending_approval'
		ORDER BY requested_at, id LIMIT 1`, incidentID, tool, runnerID, args)
}

// PendingApprovalsForChange holds the calls before resolution takes the checks and incident.
// LockToolCalls keeps new requests out until the decision commits.
func (s *Store) PendingApprovalsForChange(ctx context.Context, incidentID string) ([]domain.ToolCall, error) {
	if err := s.LockToolCalls(ctx, incidentID); err != nil {
		return nil, err
	}
	query := `SELECT ` + toolCallCols + ` FROM tool_calls WHERE incident_id = ? AND status = 'pending_approval' ORDER BY id`
	if s.Replicated() {
		query += " FOR UPDATE"
	}
	return all(ctx, s, scanToolCall, query, incidentID)
}

// The functions below move a call from one status to the next. Each returns
// ErrConflict when the call is no longer in the status it moves from.

// ExpireToolCallAt starts the clock on a pending call that has none yet.
func (s *Store) ExpireToolCallAt(ctx context.Context, callID string, at time.Time) error {
	return s.moveToolCall(ctx, `UPDATE tool_calls SET expires_at = ? WHERE id = ? AND status = 'pending_approval' AND expires_at IS NULL`, ms(at), callID)
}

// ApproveToolCall records a person's yes. The call still has to be started.
func (s *Store) ApproveToolCall(ctx context.Context, callID, userID string) error {
	return s.moveToolCall(ctx, `UPDATE tool_calls SET status = 'approved', decided_by = ?, decided_at = ? WHERE id = ? AND status = 'pending_approval'`,
		userID, ms(s.clock.Now()), callID)
}

func (s *Store) RejectToolCall(ctx context.Context, callID, userID string) error {
	now := ms(s.clock.Now())
	return s.moveToolCall(ctx, `UPDATE tool_calls SET status = 'rejected', decided_by = ?, decided_at = ?, finished_at = ? WHERE id = ? AND status = 'pending_approval'`,
		userID, now, now, callID)
}

// DropToolCall ends a pending call nobody will decide, as expired or cancelled.
func (s *Store) DropToolCall(ctx context.Context, callID string, status domain.ToolCallStatus, why string) error {
	return s.moveToolCall(ctx, `UPDATE tool_calls SET status = ?, output = ?, finished_at = ? WHERE id = ? AND status = 'pending_approval'`,
		string(status), why, ms(s.clock.Now()), callID)
}

// StartToolCall claims an approved call for running.
func (s *Store) StartToolCall(ctx context.Context, callID string, at, deadline time.Time) error {
	return s.moveToolCall(ctx, `UPDATE tool_calls SET status = 'running', ran = 'unknown', started_at = ?, deadline_at = ? WHERE id = ? AND status = 'approved'`,
		ms(at), ms(deadline), callID)
}

// HoldRunningCall keeps a call running until the transaction ends. ErrConflict means it's over.
func (s *Store) HoldRunningCall(ctx context.Context, callID string) error {
	return s.moveToolCall(ctx, `UPDATE tool_calls SET status = status WHERE id = ? AND status = 'running'`, callID)
}

// FinishToolCall records the result of a running call. When an action ends, its incident's checks are
// in doubt from that moment on.
func (s *Store) FinishToolCall(ctx context.Context, callID string, status domain.ToolCallStatus, ran domain.ToolRan, output string, isError bool) error {
	now := s.clock.Now()
	err := s.moveToolCall(ctx, `UPDATE tool_calls SET status = ?, ran = ?, output = ?, is_error = ?, finished_at = ? WHERE id = ? AND status = 'running'`,
		string(status), ran, output, isError, ms(now), callID)
	if err != nil || ran == domain.RanNo {
		return err
	}
	incidentID, err := one(ctx, s, scanString, `SELECT incident_id FROM tool_calls WHERE id = ? AND incident_id IS NOT NULL AND class IN ('operate', 'write', 'dangerous')`, callID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	} else if err != nil {
		return err
	}
	return s.DoubtChecks(ctx, incidentID, now)
}

func (s *Store) moveToolCall(ctx context.Context, query string, args ...any) error {
	err := s.execOne(ctx, query, args...)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.ErrConflict
	}
	return err
}

// ToolCallRunnerResult returns what a runner sent back for a tool call, and false when
// it hasn't. Inside a transaction it also holds the row, so a result that arrives at the
// same moment is either seen here or written after the transaction, never overwritten by it.
func (s *Store) ToolCallRunnerResult(ctx context.Context, callID string) (output string, isError, done bool, err error) {
	if _, err := s.exec(ctx, `UPDATE runner_calls SET status = status WHERE id = ?`, callID); err != nil {
		return "", false, false, err
	}
	type result struct {
		output  string
		isError bool
	}
	r, err := one(ctx, s, func(r scanner) (v result, err error) { err = r.Scan(&v.output, &v.isError); return v, err },
		`SELECT output, is_error FROM runner_calls WHERE id = ? AND status = 'done'`, callID)
	if errors.Is(err, domain.ErrNotFound) {
		return "", false, false, nil
	}
	return r.output, r.isError, err == nil, err
}

// DropToolCallRunnerOutput clears the copy of a result that the tool call now holds.
func (s *Store) DropToolCallRunnerOutput(ctx context.Context, callID string) error {
	_, err := s.exec(ctx, `UPDATE runner_calls SET output = '' WHERE id = ?`, callID)
	return err
}

// SweepRunnerOutput clears results that arrived after their tool call had been settled
// without them, and finished rows without a tool call whose deadline passed more than a
// minute ago: an answer that comes after its ask gave up has nobody left to read it.
func (s *Store) SweepRunnerOutput(ctx context.Context) error {
	_, err := s.exec(ctx, `UPDATE runner_calls SET output = '' WHERE status = 'done' AND output <> '' AND (
		EXISTS (SELECT 1 FROM tool_calls c WHERE c.id = runner_calls.id AND c.status <> 'running')
		OR (NOT EXISTS (SELECT 1 FROM tool_calls c WHERE c.id = runner_calls.id) AND deadline_at < ?))`,
		ms(s.clock.Now().Add(-time.Minute)))
	return err
}

type ActionResult struct {
	Args   string
	At     time.Time
	Status string
}

// RecentActions includes failed attempts only when dispatch was confirmed.
func (s *Store) RecentActions(ctx context.Context, tool, runner string) ([]ActionResult, error) {
	return all(ctx, s, func(r scanner) (v ActionResult, err error) {
		err = r.Scan(&v.Args, timeCol{&v.At}, &v.Status)
		return
	}, `SELECT args,started_at,status FROM tool_calls
WHERE tool=? AND COALESCE(runner_id,'')=? AND ran='yes' AND started_at>=?
ORDER BY started_at DESC,id DESC`, tool, runner, ms(s.clock.Now().Add(-24*time.Hour)))
}

// PendingReads counts the requests of an incident to read something that wait for a person.
func (s *Store) PendingReads(ctx context.Context, incidentID string) (int64, error) {
	return one(ctx, s, scanInt64, `SELECT count(*) FROM tool_calls WHERE incident_id=? AND class='read' AND status='pending_approval'`, incidentID)
}

// Searching is checked under LockToolCalls so two searches can't spend the same budget.
func (s *Store) Searching(ctx context.Context, runID, except string) (bool, error) {
	return one(ctx, s, scanBool, `SELECT EXISTS (SELECT 1 FROM tool_calls WHERE run_id=? AND tool='search_web' AND status IN ('approved','running') AND id<>?)`, runID, except)
}

// CommandOutstanding is checked under LockToolCalls, after looking for an identical proposal.
func (s *Store) CommandOutstanding(ctx context.Context, incidentID string) (bool, error) {
	n, err := one(ctx, s, scanInt64, `SELECT count(*) FROM tool_calls
 WHERE incident_id=? AND tool IN ('run_command','docker_network_connect')
 AND status IN ('pending_approval','approved','running')`, incidentID)
	return n > 0, err
}
