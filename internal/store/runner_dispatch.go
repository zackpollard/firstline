package store

import (
	"context"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

func (s *Store) QueueRunnerCall(ctx context.Context, c domain.RunnerCall) error {
	n, err := s.exec(ctx, `INSERT INTO runner_calls (id,runner_id,tool,args,status,created_at,deadline_at)
 SELECT ?,id,?,?,'queued',?,? FROM runners WHERE id=? AND revoked_at IS NULL ON CONFLICT DO NOTHING`,
		c.ID, c.Tool, string(c.Args), ms(s.clock.Now()), ms(c.DeadlineAt), c.RunnerID)
	if err != nil {
		return err
	}
	if n == 0 {
		return domain.ErrConflict
	}
	return nil
}

const runnerCallColumns = `id,runner_id,tool,args,status,claimed_by,output,is_error,truncated,created_at,deadline_at,finished_at`

func scanRunnerDispatch(r scanner) (c domain.RunnerCall, err error) {
	var args string
	err = r.Scan(&c.ID, &c.RunnerID, &c.Tool, &args, &c.Status, &c.ClaimedBy, &c.Output, &c.IsError, &c.Truncated, timeCol{&c.CreatedAt}, timeCol{&c.DeadlineAt}, timePtrCol{&c.FinishedAt})
	c.Args = []byte(args)
	return
}

func (s *Store) RunnerDispatch(ctx context.Context, callID string) (domain.RunnerCall, error) {
	return one(ctx, s, scanRunnerDispatch, `SELECT `+runnerCallColumns+` FROM runner_calls WHERE id=?`, callID)
}

// RunnersWithCalls returns the runners connected to a replica that have calls to send.
func (s *Store) RunnersWithCalls(ctx context.Context, replica string) ([]string, error) {
	return all(ctx, s, func(r scanner) (id string, err error) { err = r.Scan(&id); return }, `SELECT DISTINCT runner_id FROM runner_calls
 WHERE status='queued' AND deadline_at>? AND runner_id IN (SELECT id FROM runners WHERE replica_id=? AND revoked_at IS NULL)`, ms(s.clock.Now()), replica)
}

func (s *Store) QueuedRunnerCalls(ctx context.Context, runnerID string) ([]domain.RunnerCall, error) {
	return all(ctx, s, scanRunnerDispatch, `SELECT `+runnerCallColumns+` FROM runner_calls
 WHERE status='queued' AND runner_id=? AND deadline_at>? ORDER BY created_at,id LIMIT 128`, runnerID, ms(s.clock.Now()))
}

// WithdrawRunnerCall closes a call that no replica has sent yet, so that none can send
// it later. A call that was already sent stays as it is.
func (s *Store) WithdrawRunnerCall(ctx context.Context, callID, reason string) error {
	_, err := s.exec(ctx, `UPDATE runner_calls SET status='done',finished_at=?,is_error=TRUE,output=? WHERE id=? AND status='queued'`,
		ms(s.clock.Now()), reason, callID)
	return err
}

// ClaimRunnerCall takes a queued call to send it. One whose tool call has ended stays
// where it is: somebody may be repeating it by now.
func (s *Store) ClaimRunnerCall(ctx context.Context, callID, replica string, at time.Time) (bool, error) {
	n, err := s.exec(ctx, `UPDATE runner_calls SET status='sent',claimed_by=? WHERE id=? AND status='queued' AND deadline_at>?
 AND NOT EXISTS (SELECT 1 FROM tool_calls WHERE id=runner_calls.id AND finished_at IS NOT NULL)
 AND EXISTS (SELECT 1 FROM runners WHERE id=runner_calls.runner_id AND replica_id=? AND connected_at=? AND revoked_at IS NULL)`,
		replica, callID, ms(s.clock.Now()), replica, ms(at))
	return n > 0, err
}

// A late result may race the tools service settling a lost call. Never restore
// output after the corresponding tool call has already finished.
func (s *Store) FinishRunnerCall(ctx context.Context, c domain.RunnerCall, replica string, at time.Time) (bool, error) {
	n, err := s.exec(ctx, `UPDATE runner_calls SET status='done',finished_at=?,is_error=?,truncated=?,
 output=CASE WHEN EXISTS (SELECT 1 FROM tool_calls WHERE id=runner_calls.id AND finished_at IS NOT NULL) THEN '' ELSE ? END
 WHERE id=? AND runner_id=? AND status='sent'
 AND EXISTS (SELECT 1 FROM runners WHERE id=runner_calls.runner_id AND replica_id=? AND connected_at=? AND revoked_at IS NULL)`,
		ms(s.clock.Now()), c.IsError, c.Truncated, c.Output, c.ID, c.RunnerID, replica, ms(at))
	return n > 0, err
}
