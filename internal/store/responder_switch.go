package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

const switchKey = "responder_command"

// ResponderSwitch is what was last said on the command line. Stopping keeps the runs and reviews
// that were stopped, because what they left behind stays stopped when it's switched on again.
type ResponderSwitch struct {
	OffAt    *time.Time
	Stopping map[string]bool
}

// Stopped reports whether nothing more may happen on behalf of a run.
func (v ResponderSwitch) Stopped(runID string) bool { return v.OffAt != nil || v.Stopping[runID] }

func (s *Store) ResponderSwitch(ctx context.Context) (ResponderSwitch, error) {
	var v ResponderSwitch
	raw, _, err := s.Setting(ctx, switchKey)
	if err == nil && raw != nil {
		err = json.Unmarshal(raw, &v)
	}
	return v, err
}

// HoldResponderSwitch reads the switch and keeps it as it is until the transaction ends, so
// that nothing the responder asked for is committed after it was switched off. Holders don't
// wait for each other, so it can come before or after any other lock.
func (s *Store) HoldResponderSwitch(ctx context.Context) (ResponderSwitch, error) {
	return s.lockSwitch(ctx, "pg_advisory_xact_lock_shared")
}

func (s *Store) lockSwitch(ctx context.Context, lock string) (ResponderSwitch, error) {
	if s.dialect == dialectPostgres { // SQLite's immediate transactions already take turns
		if _, err := s.q(ctx).ExecContext(ctx, `SELECT `+lock+`(4602547)`); err != nil {
			return ResponderSwitch{}, err
		}
	}
	return s.ResponderSwitch(ctx)
}

func (s *Store) SwitchResponder(ctx context.Context, off bool) error {
	return s.Tx(ctx, func(ctx context.Context) error {
		v, err := s.lockSwitch(ctx, "pg_advisory_xact_lock")
		if err != nil {
			return err
		}
		action := "responder.on"
		if off {
			action = "responder.off"
			now := s.clock.Now().UTC()
			if v.OffAt == nil {
				v.OffAt = &now
			}
			// A run that has ended can still have calls that wait for a person or a runner.
			runs, err := all(ctx, s, scanString, `SELECT id FROM responder_runs WHERE ended_at IS NULL
				UNION SELECT run_id FROM tool_calls WHERE run_id IS NOT NULL AND status IN ('pending_approval', 'approved', 'running')
				UNION SELECT claim FROM lessons WHERE claimed_until IS NOT NULL`)
			if err != nil {
				return err
			}
			v.Stopping = map[string]bool{}
			for _, id := range runs {
				v.Stopping[id] = true
			}
		} else {
			v.OffAt = nil
		}
		if err := s.PutSetting(ctx, switchKey, v, false); err != nil {
			return err
		}
		return s.AppendAudit(ctx, domain.System, action, "responder", "", "Command line", v)
	})
}

func (s *Store) withResponder(ctx context.Context, id string, fn func(context.Context) error) error {
	return s.Tx(ctx, func(ctx context.Context) error {
		v, err := s.HoldResponderSwitch(ctx)
		if err != nil {
			return err
		}
		if v.Stopped(id) {
			return domain.Conflict("The responder was switched off from the command line.")
		}
		return fn(ctx)
	})
}
