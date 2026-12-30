package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

// Runs ------------------------------------------------------------------------

const runCols = `id, incident_id, engine, model, mode, status, session_id, session_host, token_hash, attempt, failures, turns, actions, active_ms,
	input_tokens, output_tokens, cost_usd, error, next_at, created_at, started_at, ended_at, updated_at`

func scanRun(r scanner) (v domain.Run, err error) {
	err = r.Scan(&v.ID, &v.IncidentID, &v.Engine, &v.Model, &v.Mode, &v.Status, &v.SessionID, &v.SessionHost, &v.TokenHash, &v.Attempt, &v.Failures,
		&v.Turns, &v.Actions, &v.ActiveMS, &v.InputTokens, &v.OutputTokens, &v.CostUSD, &v.Error, timePtrCol{&v.NextAt}, timeCol{&v.CreatedAt},
		timePtrCol{&v.StartedAt}, timePtrCol{&v.EndedAt}, timeCol{&v.UpdatedAt})
	return v, err
}

// Runs returns an incident's runs, newest first.
func (s *Store) Runs(ctx context.Context, incidentID string) ([]domain.Run, error) {
	return all(ctx, s, scanRun, `SELECT `+runCols+` FROM responder_runs WHERE incident_id = ? ORDER BY created_at DESC, id DESC`, incidentID)
}

// LiveRuns returns every run that hasn't ended, oldest first.
func (s *Store) LiveRuns(ctx context.Context) ([]domain.Run, error) {
	return all(ctx, s, scanRun, `SELECT `+runCols+` FROM responder_runs WHERE ended_at IS NULL ORDER BY created_at, id`)
}

func (s *Store) Run(ctx context.Context, runID string) (domain.Run, error) {
	return one(ctx, s, scanRun, `SELECT `+runCols+` FROM responder_runs WHERE id = ?`, runID)
}

// LiveRun returns the run working an incident now, or ErrNotFound.
func (s *Store) LiveRun(ctx context.Context, incidentID string) (domain.Run, error) {
	return one(ctx, s, scanRun, `SELECT `+runCols+` FROM responder_runs WHERE incident_id = ? AND ended_at IS NULL`, incidentID)
}

func (s *Store) RunByTokenHash(ctx context.Context, hash string) (domain.Run, error) {
	return one(ctx, s, scanRun, `SELECT `+runCols+` FROM responder_runs WHERE token_hash = ? AND ended_at IS NULL`, hash)
}

// CreateRun fails with ErrConflict when the incident already has a live run. A CreatedAt
// later than now is kept.
func (s *Store) CreateRun(ctx context.Context, v *domain.Run) error {
	return s.withResponder(ctx, "", func(ctx context.Context) error {
		now := s.clock.Now()
		v.ID, v.UpdatedAt = id.New("run"), now
		if v.CreatedAt.Before(now) {
			v.CreatedAt = now
		}
		_, err := s.exec(ctx, `INSERT INTO responder_runs (id, incident_id, engine, model, mode, status, session_id, next_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, v.ID, v.IncidentID, v.Engine, v.Model, string(v.Mode), string(v.Status), v.SessionID, msPtr(v.NextAt), ms(v.CreatedAt), ms(now))
		return err
	})
}

// Messages --------------------------------------------------------------------

const messageCols = `seq, id, incident_id, run_id, direction, kind, author_id, body, ref_id, created_at, deliver_after, delivered_at, memory_ids`

func scanMessage(r scanner) (m domain.Message, err error) {
	err = r.Scan(&m.Seq, &m.ID, &m.IncidentID, &m.RunID, &m.Direction, &m.Kind, &m.AuthorID, &m.Body, &m.RefID, timeCol{&m.CreatedAt}, timeCol{&m.DeliverAfter}, timePtrCol{&m.DeliveredAt}, jsonCol{&m.MemoryIDs})
	return m, err
}

// Messages returns the conversation after a sequence number, oldest first.
func (s *Store) Messages(ctx context.Context, incidentID string, afterSeq int64, limit int) ([]domain.Message, error) {
	return all(ctx, s, scanMessage, `SELECT `+messageCols+` FROM responder_messages WHERE incident_id = ? AND seq > ? ORDER BY seq LIMIT ?`, incidentID, afterSeq, limit)
}

func (s *Store) InsertMessage(ctx context.Context, m *domain.Message) error {
	m.ID, m.CreatedAt = id.New("msg"), s.clock.Now()
	if m.DeliverAfter.IsZero() {
		m.DeliverAfter = m.CreatedAt
	}
	seq, err := one(ctx, s, scanInt64, `INSERT INTO responder_messages (id, incident_id, run_id, direction, kind, author_id, body, ref_id, created_at, deliver_after, delivered_at, memory_ids)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING seq`,
		m.ID, m.IncidentID, m.RunID, string(m.Direction), string(m.Kind), m.AuthorID, m.Body, m.RefID, ms(m.CreatedAt), ms(m.DeliverAfter), msPtr(m.DeliveredAt), asJSON(m.MemoryIDs))
	m.Seq = seq
	return translate(err)
}

// Questions -------------------------------------------------------------------

const questionCols = `id, incident_id, run_id, body, options, status, answer, answered_by, created_at, answered_at, quiet, answered_via, page_at`

func scanQuestion(r scanner) (q domain.Question, err error) {
	err = r.Scan(&q.ID, &q.IncidentID, &q.RunID, &q.Body, jsonCol{&q.Options}, &q.Status, &q.Answer, &q.AnsweredBy, timeCol{&q.CreatedAt}, timePtrCol{&q.AnsweredAt}, &q.Quiet, &q.AnsweredVia, timePtrCol{&q.PageAt})
	return q, err
}

func (s *Store) Question(ctx context.Context, questionID string) (domain.Question, error) {
	return one(ctx, s, scanQuestion, `SELECT `+questionCols+` FROM questions WHERE id = ?`, questionID)
}

func (s *Store) IncidentQuestions(ctx context.Context, incidentID string) ([]domain.Question, error) {
	return all(ctx, s, scanQuestion, `SELECT `+questionCols+` FROM questions WHERE incident_id = ? ORDER BY created_at DESC, id DESC`, incidentID)
}

func (s *Store) OpenQuestions(ctx context.Context) ([]domain.Question, error) {
	return all(ctx, s, scanQuestion, `SELECT `+questionCols+` FROM questions WHERE status = 'open' ORDER BY created_at, id`)
}

// questionWaits is a question that hasn't paged anybody yet, to see whether a fix worked. One from
// before this opening is about to be withdrawn.
const questionWaits = `status = 'open' AND NOT quiet AND page_at IS NOT NULL AND EXISTS (
	SELECT 1 FROM incidents i WHERE i.id = questions.incident_id AND i.status <> 'resolved' AND i.active_since <= questions.created_at)`

func (s *Store) WaitingQuestions(ctx context.Context, incidentID string) ([]domain.Question, error) {
	return all(ctx, s, scanQuestion, `SELECT `+questionCols+` FROM questions WHERE incident_id = ? AND `+questionWaits+` ORDER BY created_at, id`, incidentID)
}

// PageQuestionAt sets when somebody is paged for a question at the earliest. Nil ends the wait.
func (s *Store) PageQuestionAt(ctx context.Context, questionID string, at *time.Time) error {
	return s.execOne(ctx, `UPDATE questions SET page_at = ? WHERE id = ?`, msPtr(at), questionID)
}

// InsertQuestion asks a question. A CreatedAt later than now is kept.
func (s *Store) InsertQuestion(ctx context.Context, q *domain.Question) error {
	q.ID, q.Status = id.New("qst"), domain.QuestionOpen
	if now := s.clock.Now(); q.CreatedAt.Before(now) {
		q.CreatedAt = now
	}
	_, err := s.exec(ctx, `INSERT INTO questions (id, incident_id, run_id, body, options, status, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		q.ID, q.IncidentID, q.RunID, q.Body, asJSON(q.Options), string(q.Status), ms(q.CreatedAt))
	return err
}

// AnswerQuestion closes an open question. It returns ErrConflict when someone already did.
func (s *Store) AnswerQuestion(ctx context.Context, questionID, answer, userID string) error {
	err := s.execOne(ctx, `UPDATE questions SET status = 'answered', answer = ?, answered_by = ?, answered_at = ? WHERE id = ? AND status = 'open'`, answer, userID, ms(s.clock.Now()), questionID)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.Conflict("This question is no longer open.")
	}
	return err
}

// WithdrawQuestion takes back a responder's question. Older quiet notes have no run ID.
// A caller of ask_human can offer "Noted" too, but leaves a question on the timeline.
func (s *Store) WithdrawQuestion(ctx context.Context, incidentID, questionID string) (domain.Question, error) {
	return one(ctx, s, scanQuestion, `UPDATE questions SET status = 'withdrawn', answered_at = ?
		WHERE id = ? AND incident_id = ? AND status = 'open' AND (run_id IS NOT NULL OR
			(quiet AND options = ? AND NOT EXISTS (SELECT 1 FROM timeline
				WHERE incident_id = questions.incident_id AND kind = 'question' AND data LIKE ?)))
		RETURNING `+questionCols, ms(s.clock.Now()), questionID, incidentID, asJSON([]string{domain.Noted}), `%"questionId":"`+questionID+`"%`)
}

// TookBack reports whether the responder took a question back, and didn't just leave it open until
// the incident ended.
func (s *Store) TookBack(ctx context.Context, q domain.Question) (bool, error) {
	return one(ctx, s, scanBool, `SELECT EXISTS (SELECT 1 FROM timeline WHERE incident_id = ? AND kind = 'note' AND data LIKE ?)`,
		q.IncidentID, `%"questionId":"`+q.ID+`"%`)
}

// WithdrawStaleQuestions closes the open questions asked before their incident last
// resolved, whether or not it reopened since. It returns the incident of each. A quiet
// question stays, because its answer helps the next time. A note asks for nothing, and says
// how things were, so it doesn't outlive its incident.
func (s *Store) WithdrawStaleQuestions(ctx context.Context) ([]string, error) {
	return all(ctx, s, scanString, `UPDATE questions SET status = 'withdrawn', answered_at = ? WHERE status = 'open' AND (NOT quiet OR options = ?) AND EXISTS (
		SELECT 1 FROM incidents i WHERE i.id = questions.incident_id AND (i.status = 'resolved' OR i.active_since > questions.created_at)) RETURNING incident_id`,
		ms(s.clock.Now()), asJSON([]string{domain.Noted}))
}

// Tool calls ------------------------------------------------------------------

const toolCallCols = `id, incident_id, run_id, actor_kind, actor_id, tool, class, args, reason, runner_id, decision, decision_why, rule_id, grant_id,
	status, ran, output, is_error, requested_at, expires_at, decided_at, decided_by, started_at, deadline_at, finished_at, decided_via`

func scanToolCall(r scanner) (c domain.ToolCall, err error) {
	var args string
	err = r.Scan(&c.ID, &c.IncidentID, &c.RunID, &c.Actor.Kind, &c.Actor.ID, &c.Tool, &c.Class, &args, &c.Reason, &c.RunnerID, &c.Decision, &c.DecisionWhy, &c.RuleID, &c.GrantID,
		&c.Status, &c.Ran, &c.Output, &c.IsError, timeCol{&c.RequestedAt}, timePtrCol{&c.ExpiresAt}, timePtrCol{&c.DecidedAt}, &c.DecidedBy, timePtrCol{&c.StartedAt}, timePtrCol{&c.DeadlineAt}, timePtrCol{&c.FinishedAt}, &c.DecidedVia)
	c.Args = json.RawMessage(args)
	if c.Tool == domain.SuggestRule {
		c.Args, _ = domain.SplitMade(c.Args) // Suggestions reads the rest
	}
	return c, err
}

func (s *Store) ToolCall(ctx context.Context, callID string) (domain.ToolCall, error) {
	return one(ctx, s, scanToolCall, `SELECT `+toolCallCols+` FROM tool_calls WHERE id = ?`, callID)
}

// IncidentToolCalls returns an incident's calls, oldest first.
func (s *Store) IncidentToolCalls(ctx context.Context, incidentID string) ([]domain.ToolCall, error) {
	return all(ctx, s, scanToolCall, `SELECT `+toolCallCols+` FROM tool_calls WHERE incident_id = ? ORDER BY requested_at, id`, incidentID)
}

// ToolCallsByStatus returns calls in a status, oldest first.
func (s *Store) ToolCallsByStatus(ctx context.Context, status domain.ToolCallStatus) ([]domain.ToolCall, error) {
	return all(ctx, s, scanToolCall, `SELECT `+toolCallCols+` FROM tool_calls WHERE status = ? ORDER BY requested_at, id`, string(status))
}

// RecentToolCalls returns the newest calls across all incidents. The page is longer than
// limit when the last call on it shares its time with others, because the next one starts
// before that time.
func (s *Store) RecentToolCalls(ctx context.Context, before time.Time, limit int) ([]domain.ToolCall, error) {
	return all(ctx, s, scanToolCall, `SELECT `+toolCallCols+` FROM tool_calls WHERE requested_at < ? AND requested_at >= COALESCE(
			(SELECT requested_at FROM tool_calls WHERE requested_at < ? ORDER BY requested_at DESC LIMIT 1 OFFSET ?), 0)
		ORDER BY requested_at DESC, id DESC`, ms(before), ms(before), limit-1)
}

// Grants ----------------------------------------------------------------------

// Grants returns the standing approvals of an incident, without those from before it reopened.
func (s *Store) Grants(ctx context.Context, incidentID string) ([]domain.Grant, error) {
	return all(ctx, s, func(r scanner) (g domain.Grant, err error) {
		err = r.Scan(&g.ID, &g.IncidentID, &g.Tool, &g.RunnerID, jsonCol{&g.Args}, &g.CreatedBy, timeCol{&g.CreatedAt})
		return g, err
	}, `SELECT id, incident_id, tool, runner_id, args, created_by, created_at FROM grants WHERE incident_id = ?
 AND created_at >= (SELECT active_since FROM incidents WHERE id = grants.incident_id) ORDER BY created_at, id`, incidentID)
}

func (s *Store) InsertGrant(ctx context.Context, g *domain.Grant) error {
	g.ID, g.CreatedAt = id.New("grt"), s.clock.Now()
	_, err := s.exec(ctx, `INSERT INTO grants (id, incident_id, tool, runner_id, args, created_by, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		g.ID, g.IncidentID, g.Tool, g.RunnerID, asJSON(g.Args), g.CreatedBy, ms(g.CreatedAt))
	return err
}

func (s *Store) DeleteGrant(ctx context.Context, grantID string) error {
	return s.execOne(ctx, `DELETE FROM grants WHERE id = ?`, grantID)
}
