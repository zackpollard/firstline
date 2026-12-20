package store

import (
	"context"
	"errors"

	"github.com/zackpollard/firstline/internal/domain"
)

// AutomaticRunCandidate checks the current opening, including any decision to stop
// a run. Paging and the orchestrator both ask under the incident lock.
func (s *Store) AutomaticRunCandidate(ctx context.Context, id string, cfg domain.ResponderSettings) (domain.Incident, bool, error) {
	inc, err := s.IncidentWithoutRun(ctx, id)
	if errors.Is(err, domain.ErrNotFound) {
		return inc, false, nil
	}
	return inc, err == nil && qualifiesForRun(inc, cfg), err
}

func qualifiesForRun(inc domain.Incident, cfg domain.ResponderSettings) bool {
	return cfg.Enabled && inc.Automatic && inc.Status.Open() && inc.Severity.AtLeast(cfg.MinSeverity)
}

func (s *Store) ResponderCovers(ctx context.Context, inc domain.Incident, cfg domain.ResponderSettings, ready bool) (bool, error) {
	live, err := s.LiveRun(ctx, inc.ID)
	if err == nil {
		// The orchestrator closes a previous opening's run before it looks
		// for candidates in the same tick.
		return !live.CreatedAt.Before(inc.ActiveSince) || ready && qualifiesForRun(inc, cfg), nil
	}
	if !errors.Is(err, domain.ErrNotFound) {
		return false, err
	}
	if !ready {
		return false, nil
	}
	_, eligible, err := s.AutomaticRunCandidate(ctx, inc.ID, cfg)
	return eligible, err
}

// RunWaitingForReply includes scheduled follow-ups for this run only.
func (s *Store) RunWaitingForReply(ctx context.Context, run domain.Run) (bool, error) {
	return one(ctx, s, scanBool, `SELECT EXISTS (SELECT 1 FROM questions WHERE incident_id = ? AND status = 'open')
 OR EXISTS (SELECT 1 FROM tool_calls WHERE incident_id = ? AND status = 'pending_approval')
 OR EXISTS (SELECT 1 FROM responder_messages WHERE run_id = ? AND kind = 'followup' AND delivered_at IS NULL)`, run.IncidentID, run.IncidentID, run.ID)
}

// RunProgress counts what a run did that a person would notice: actions it took or asked
// for, calls for help, different public updates, and conversation with people. What it says
// at the end of every turn isn't progress, and neither are its own notes.
func (s *Store) RunProgress(ctx context.Context, run domain.Run) (int64, error) {
	return one(ctx, s, scanInt64, `SELECT
 (SELECT COUNT(*) FROM tool_calls WHERE run_id = ? AND (class NOT IN ('platform', 'read') AND status <> 'denied' OR tool IN ('ask_human', 'page_human') AND status = 'succeeded'))
 + (SELECT COUNT(DISTINCT body) FROM updates WHERE incident_id = ? AND actor_kind = 'agent' AND actor_id = ?)
 + (SELECT COUNT(*) FROM responder_messages WHERE incident_id = ? AND kind IN ('human', 'answer') AND delivered_at IS NOT NULL)`,
		run.ID, run.IncidentID, run.ID, run.IncidentID)
}

func (s *Store) FiringIncidentChecks(ctx context.Context, incidentID string) ([]domain.Check, error) {
	return all(ctx, s, scanCheck, `SELECT `+checkCols+` FROM checks WHERE state='firing'
 AND id IN (SELECT check_id FROM incident_checks WHERE incident_id=? AND cleared_at IS NULL)`, incidentID)
}
