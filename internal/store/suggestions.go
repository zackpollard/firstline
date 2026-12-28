package store

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

// Suggestion is a call that suggested a policy rule, with what an admin said to it. The call itself is
// over: it wrote the suggestion down.
type Suggestion struct {
	ID         string
	IncidentID string
	Number     int64 // of the incident
	By         domain.Actor
	Made       json.RawMessage
	At, Until  time.Time
	Args       json.RawMessage // the responder's own
	Answer     json.RawMessage // empty while nobody answered
	DecidedBy  string
	DecidedAt  *time.Time
	DecidedVia string
}

// Open reports whether an admin can still answer.
func (v Suggestion) Open(now time.Time) bool { return len(v.Answer) == 0 && now.Before(v.Until) }

// LockSuggestions makes the rest of the transaction the only one that suggests a rule. It comes after
// the responder's switch, where the lock for tool calls comes before it.
func (s *Store) LockSuggestions(ctx context.Context) error {
	if s.dialect != dialectPostgres {
		return nil // SQLite's immediate transactions already take turns
	}
	_, err := s.q(ctx).ExecContext(ctx, `SELECT pg_advisory_xact_lock(4602548)`)
	return err
}

// OpenSuggestion completes the arguments of a call that's suggesting a rule, and says until when it can
// be answered. The call becomes a suggestion once it succeeded.
func (s *Store) OpenSuggestion(ctx context.Context, callID string, args json.RawMessage, until time.Time) error {
	return s.moveToolCall(ctx, `UPDATE tool_calls SET args = ?, expires_at = ? WHERE id = ? AND tool = ? AND status = 'running'`,
		string(args), ms(until), callID, domain.SuggestRule)
}

const suggestionQuery = `SELECT c.id, c.incident_id, i.number, c.actor_kind, c.actor_id, c.args, c.outcome, c.requested_at, c.expires_at, c.decided_by, c.decided_at, c.decided_via
	FROM tool_calls c JOIN incidents i ON i.id = c.incident_id WHERE c.tool = ? AND c.status = 'succeeded' AND c.expires_at > ?`

func scanSuggestion(r scanner) (v Suggestion, err error) {
	var args, answer string
	err = r.Scan(&v.ID, &v.IncidentID, &v.Number, &v.By.Kind, &v.By.ID, &args, &answer, timeCol{&v.At}, timeCol{&v.Until}, &v.DecidedBy, timePtrCol{&v.DecidedAt}, &v.DecidedVia)
	v.Args, v.Made = domain.SplitMade(json.RawMessage(args))
	v.Answer = json.RawMessage(answer)
	return v, err
}

func (s *Store) Suggestion(ctx context.Context, callID string) (Suggestion, error) {
	return one(ctx, s, scanSuggestion, suggestionQuery+` AND c.id = ?`, domain.SuggestRule, 0, callID)
}

// SuggestionFilter picks suggestions. Without anything it's all of them.
type SuggestionFilter struct {
	IncidentID string
	Open       bool
}

// Suggestions returns suggested rules, latest first.
func (s *Store) Suggestions(ctx context.Context, f SuggestionFilter) ([]Suggestion, error) {
	query, after := suggestionQuery, int64(0)
	if f.Open {
		query, after = query+` AND c.outcome = ''`, ms(s.clock.Now())
	}
	args := []any{domain.SuggestRule, after}
	if f.IncidentID != "" {
		query, args = query+` AND c.incident_id = ?`, append(args, f.IncidentID)
	}
	return all(ctx, s, scanSuggestion, query+` ORDER BY c.requested_at DESC, c.id DESC`, args...)
}

// AnswerSuggestion records what an admin said. ErrConflict means that somebody was faster, or that the
// time is up.
func (s *Store) AnswerSuggestion(ctx context.Context, callID string, answer any, userID, via string) error {
	now := ms(s.clock.Now())
	return s.moveToolCall(ctx, `UPDATE tool_calls SET outcome = ?, decided_by = ?, decided_at = ?, decided_via = ?
		WHERE id = ? AND tool = ? AND status = 'succeeded' AND outcome = '' AND expires_at > ?`, asJSON(answer), userID, now, via, callID, domain.SuggestRule, now)
}

// AskedCall is a call that needed a person.
type AskedCall struct {
	domain.ToolCall
	Number int64 // of its incident
}

// AskedCalls returns the calls of some tools that a person was asked about since a moment, and those of
// one incident whenever that was. They come latest first and without their output.
func (s *Store) AskedCalls(ctx context.Context, tools []string, since time.Time, incidentID string) ([]AskedCall, error) {
	args := []any{}
	for _, name := range tools {
		args = append(args, name)
	}
	args = append(args, ms(since), incidentID)
	return all(ctx, s, func(r scanner) (v AskedCall, err error) {
		var args string
		err = r.Scan(&v.ID, &v.IncidentID, &v.Number, &v.Tool, &v.Class, &args, &v.RunnerID, &v.Status, &v.DecidedBy, timeCol{&v.RequestedAt})
		v.Args = json.RawMessage(args)
		return v, err
	}, `SELECT c.id, c.incident_id, i.number, c.tool, c.class, c.args, c.runner_id, c.status, c.decided_by, c.requested_at
		FROM tool_calls c JOIN incidents i ON i.id = c.incident_id
		WHERE c.decision = 'ask' AND c.tool IN (?`+strings.Repeat(", ?", len(tools)-1)+`) AND (c.requested_at >= ? OR c.incident_id = ?)
		ORDER BY c.requested_at DESC, c.id DESC`, args...)
}
