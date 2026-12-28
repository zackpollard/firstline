package store

import (
	"context"
	"errors"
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

const heldConnection = `EXISTS (SELECT 1 FROM runners WHERE id=runner_calls.runner_id AND replica_id=? AND connected_at=? AND revoked_at IS NULL)`

// RefuseRunnerCall withdraws a queued call that this connection's runner can't take. Once the
// runner has connected again, that's for its new connection to say.
func (s *Store) RefuseRunnerCall(ctx context.Context, callID, replica string, at time.Time, reason string) error {
	_, err := s.exec(ctx, `UPDATE runner_calls SET status='done',finished_at=?,is_error=TRUE,output=? WHERE id=? AND status='queued' AND `+heldConnection,
		ms(s.clock.Now()), reason, callID, replica, ms(at))
	return err
}

// ClaimRunnerCall takes a queued call to send it. One whose tool call has ended stays
// where it is: somebody may be repeating it by now. One for a run that was switched off
// is withdrawn.
func (s *Store) ClaimRunnerCall(ctx context.Context, callID, replica string, at time.Time) (bool, error) {
	return s.checkRunnerCall(ctx, callID, replica, at, true)
}

func (s *Store) BeforeSecretRead(ctx context.Context, callID, replica string, at time.Time) (bool, error) {
	return s.checkRunnerCall(ctx, callID, replica, at, false)
}

func (s *Store) checkRunnerCall(ctx context.Context, callID, replica string, at time.Time, claim bool) (claimed bool, err error) {
	err = s.Tx(ctx, func(ctx context.Context) error {
		call, err := s.ToolCall(ctx, callID)
		var runID string
		if call.RunID != nil {
			runID = *call.RunID
		}
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			return err
		}
		if runID != "" { // the switch is for the responder, not for what a person asked for
			sw, err := s.HoldResponderSwitch(ctx)
			if err != nil {
				return err
			}
			if sw.Stopped(runID) {
				return s.WithdrawRunnerCall(ctx, callID, "It didn't run. The responder was switched off from the command line.")
			}
		}
		if domain.IsCommand(call.Tool) {
			// Recheck at the replica that actually owns the socket.
			allowed, err := s.commandAllowed(ctx, callID)
			if err != nil {
				return err
			}
			if allowed == 0 {
				return s.WithdrawRunnerCall(ctx, callID, "The approval is no longer valid. The command did not run.")
			}
		}
		if !claim {
			n, err := one(ctx, s, scanInt64, `SELECT count(*) FROM runner_calls WHERE id=? AND status='queued' AND deadline_at>? AND `+heldConnection, callID, ms(s.clock.Now()), replica, ms(at))
			claimed = n > 0
			return err
		}
		n, err := s.exec(ctx, `UPDATE runner_calls SET status='sent',claimed_by=? WHERE id=? AND status='queued' AND deadline_at>?
 AND NOT EXISTS (SELECT 1 FROM tool_calls WHERE id=runner_calls.id AND finished_at IS NOT NULL)
 AND `+heldConnection,
			replica, callID, ms(s.clock.Now()), replica, ms(at))
		claimed = n > 0
		return err
	})
	return claimed, err
}

// A late result may race the tools service settling a lost call. Never restore
// output after the corresponding tool call has already finished.
func (s *Store) FinishRunnerCall(ctx context.Context, c domain.RunnerCall, replica string, at time.Time) (bool, error) {
	n, err := s.exec(ctx, `UPDATE runner_calls SET status='done',finished_at=?,is_error=?,truncated=?,
 output=CASE WHEN EXISTS (SELECT 1 FROM tool_calls WHERE id=runner_calls.id AND finished_at IS NOT NULL) THEN '' ELSE ? END
 WHERE id=? AND runner_id=? AND status='sent'
 AND `+heldConnection,
		ms(s.clock.Now()), c.IsError, c.Truncated, c.Output, c.ID, c.RunnerID, replica, ms(at))
	return n > 0, err
}

// HoldSecretAccess serializes the final version check and claim with settings edits.
func (s *Store) HoldSecretAccess(ctx context.Context) error {
	if !s.Replicated() {
		return nil
	}
	_, err := one(ctx, s, scanString, "SELECT key FROM settings WHERE key='namedRequests' FOR SHARE")
	if errors.Is(err, domain.ErrNotFound) {
		return nil // nobody saved any yet
	}
	return err
}

// commandAllowed counts the call if it may still run. A person has approved it, or a rule allowed it.
// The hour to approve it is also the hour to start it. A script that began in time runs to its own
// limit. A person who takes over ends an approval from before that. Giving the incident to the
// responder doesn't.
func (s *Store) commandAllowed(ctx context.Context, callID string) (int64, error) {
	return one(ctx, s, scanInt64, `SELECT count(*) FROM tool_calls t JOIN incidents i ON t.incident_id=i.id
 LEFT JOIN responder_runs r ON t.run_id=r.id WHERE t.id=? AND t.status='running'
 AND (t.decision='ask' AND t.decided_by<>'' AND t.decided_at IS NOT NULL OR t.decision='allow' AND t.rule_id<>'')
 AND (t.expires_at IS NULL OR t.expires_at>t.started_at) AND i.status<>'resolved' AND i.owner_kind<>'user'
 AND NOT EXISTS (SELECT 1 FROM timeline x WHERE x.incident_id=i.id AND x.kind='owner' AND x.data LIKE '%"to":"user"%' AND x.created_at>COALESCE(t.decided_at,t.requested_at))
 AND t.requested_at>=i.active_since AND (t.run_id IS NULL OR r.status<>'stopped')`, callID)
}

func (s *Store) CommandStopped(ctx context.Context, callID, runID string) (bool, error) {
	if runID != "" {
		sw, err := s.ResponderSwitch(ctx)
		if err != nil || sw.Stopped(runID) {
			return true, err
		}
	}
	n, err := s.commandAllowed(ctx, callID)
	return n == 0, err
}
