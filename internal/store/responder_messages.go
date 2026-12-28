package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

// PendingMessages returns what a run should hear next, restart notes first, then the brief and the rest
// in order. Messages derived from state, and follow-ups, belong to the run they were
// written for. What people and other services said waits for whichever run is live.
func (s *Store) PendingMessages(ctx context.Context, run domain.Run) ([]domain.Message, error) {
	return all(ctx, s, scanMessage, `SELECT `+messageCols+` FROM responder_messages
		WHERE incident_id = ? AND direction = 'in' AND delivered_at IS NULL AND deliver_after <= ?
			AND (run_id = ? OR kind NOT IN ('brief', 'alert', 'recovery', 'owner', 'followup', 'note'))
		ORDER BY CASE WHEN kind = 'note' AND ref_id = 'restart' THEN 0 WHEN kind = 'brief' THEN 1 ELSE 2 END, seq`, run.IncidentID, ms(s.clock.Now()), run.ID)
}

// NextMessageAt is when the next message scheduled for later is due, or nil.
func (s *Store) NextMessageAt(ctx context.Context, incidentID string) (*time.Time, error) {
	return one(ctx, s, func(r scanner) (at *time.Time, err error) { err = r.Scan(timePtrCol{&at}); return },
		`SELECT MIN(deliver_after) FROM responder_messages WHERE incident_id = ? AND direction = 'in' AND delivered_at IS NULL AND deliver_after > ?`, incidentID, ms(s.clock.Now()))
}

// MarkDelivered records that the agent took in messages.
func (s *Store) MarkDelivered(ctx context.Context, messageIDs []string) error {
	list, args := in(messageIDs)
	_, err := s.exec(ctx, `UPDATE responder_messages SET delivered_at = ? WHERE delivered_at IS NULL AND id IN `+list, append([]any{ms(s.clock.Now())}, args...)...)
	return err
}

// LastRunMessage returns the newest message of the given kinds written for a run,
// and false when there is none.
func (s *Store) LastRunMessage(ctx context.Context, runID string, kinds ...domain.MessageKind) (domain.Message, bool, error) {
	list, args := in(kinds)
	for i, k := range kinds {
		args[i] = string(k)
	}
	m, err := one(ctx, s, scanMessage, `SELECT `+messageCols+` FROM responder_messages WHERE run_id = ? AND kind IN `+list+` ORDER BY seq DESC LIMIT 1`, append([]any{runID}, args...)...)
	if errors.Is(err, domain.ErrNotFound) {
		return m, false, nil
	}
	return m, err == nil, err
}

// DropFollowups takes back what a run was going to be told later, by what the RefID starts with.
func (s *Store) DropFollowups(ctx context.Context, runID, mark string) error {
	_, err := s.exec(ctx, `DELETE FROM responder_messages WHERE run_id = ? AND kind = 'followup' AND delivered_at IS NULL AND ref_id LIKE ?`, runID, mark+"%")
	return err
}

// LastTurnEnd is the last delivery or interruption of this run.
func (s *Store) LastTurnEnd(ctx context.Context, run domain.Run) (*time.Time, error) {
	return one(ctx, s, func(r scanner) (at *time.Time, err error) { err = r.Scan(timePtrCol{&at}); return },
		`SELECT MAX(CASE WHEN kind = 'note' AND ref_id = 'restart' AND delivered_at IS NULL THEN created_at ELSE delivered_at END)
		 FROM responder_messages WHERE incident_id = ? AND direction = 'in' AND
		 (delivered_at >= ? OR (run_id = ? AND kind = 'note' AND ref_id = 'restart'))`, run.IncidentID, ms(run.CreatedAt), run.ID)
}

// AgentTexts returns the newest things the responder said on an incident, oldest first.
func (s *Store) AgentTexts(ctx context.Context, incidentID string, limit int) ([]domain.Message, error) {
	return all(ctx, s, scanMessage, `SELECT `+messageCols+` FROM (SELECT `+messageCols+` FROM responder_messages
		WHERE incident_id = ? AND direction = 'out' ORDER BY seq DESC LIMIT ?) newest ORDER BY seq`, incidentID, limit)
}

// What a run has been told about each check is kept in cursors, one per run and
// check, so a message about a change and the note that it was sent commit together.

func toldPrefix(runID string) string { return "responder/" + runID + "/" }

// ToldChecks returns the last mark sent to a run for each check.
func (s *Store) ToldChecks(ctx context.Context, runID string) (map[string]int64, error) {
	type row struct {
		name string
		mark int64
	}
	prefix := toldPrefix(runID)
	rows, err := all(ctx, s, func(r scanner) (v row, err error) { err = r.Scan(&v.name, &v.mark); return v, err },
		`SELECT name, seq FROM cursors WHERE name LIKE ?`, prefix+"%")
	if err != nil {
		return nil, err
	}
	told := make(map[string]int64, len(rows))
	for _, r := range rows {
		told[strings.TrimPrefix(r.name, prefix)] = r.mark
	}
	return told, nil
}

// TellCheck moves a check's mark from what was read. Zero means there was none.
// ErrConflict means something else told the run first.
func (s *Store) TellCheck(ctx context.Context, runID, checkID string, from, to int64) error {
	name, now := toldPrefix(runID)+checkID, ms(s.clock.Now())
	if from != 0 {
		return s.moveRun(ctx, `UPDATE cursors SET seq = ?, updated_at = ? WHERE name = ? AND seq = ?`, to, now, name, from)
	}
	return s.moveRun(ctx, `INSERT INTO cursors (name, seq, updated_at) VALUES (?, ?, ?) ON CONFLICT (name) DO NOTHING`, name, to, now)
}

// Transcript returns the conversation the API engine saved for a run, or "".
func (s *Store) Transcript(ctx context.Context, runID string) (string, error) {
	v, err := one(ctx, s, scanString, `SELECT messages FROM engine_transcripts WHERE run_id = ?`, runID)
	if errors.Is(err, domain.ErrNotFound) {
		return "", nil
	}
	return v, err
}

// PutTranscript saves the conversation for the attempt that holds the run's token.
// ErrConflict means the run ended or another attempt took over.
func (s *Store) PutTranscript(ctx context.Context, runID, tokenHash, messages string) error {
	return s.Tx(ctx, func(ctx context.Context) error {
		// Touching the row makes this wait for whoever is ending or claiming the run.
		if err := s.moveRun(ctx, `UPDATE responder_runs SET token_hash = token_hash WHERE id = ? AND token_hash = ?`, runID, tokenHash); err != nil {
			return err
		}
		_, err := s.exec(ctx, `INSERT INTO engine_transcripts (run_id, messages, updated_at) VALUES (?, ?, ?)
			ON CONFLICT (run_id) DO UPDATE SET messages = excluded.messages, updated_at = excluded.updated_at`, runID, messages, ms(s.clock.Now()))
		return err
	})
}

// SimilarIncidents returns resolved incidents that shared a check or a component
// with this one, those sharing most checks first, then the newest.
func (s *Store) SimilarIncidents(ctx context.Context, incidentID string, limit int) ([]domain.Incident, error) {
	list, err := all(ctx, s, scanIncident, `SELECT `+incidentCols+` FROM incidents WHERE id IN (
			SELECT id FROM (SELECT i.id AS id,
				(SELECT COUNT(*) FROM incident_checks a JOIN incident_checks b ON b.check_id = a.check_id AND b.incident_id = ? WHERE a.incident_id = i.id) AS checks,
				(SELECT COUNT(*) FROM incident_components a JOIN incident_components b ON b.component_id = a.component_id AND b.incident_id = ? WHERE a.incident_id = i.id) AS components,
				i.number AS number
				FROM incidents i WHERE i.status = 'resolved' AND i.merged_into IS NULL AND i.id <> ?) scored
			WHERE checks + components > 0 ORDER BY checks DESC, number DESC LIMIT ?
		) ORDER BY number DESC`, incidentID, incidentID, incidentID, limit)
	if err != nil {
		return nil, err
	}
	return list, s.fillIncidentComponents(ctx, list)
}

// WithdrawRunQuestions closes the questions a run left open when it ended.
func (s *Store) WithdrawRunQuestions(ctx context.Context, runID string) (int64, error) {
	return s.exec(ctx, `UPDATE questions SET status = 'withdrawn', answered_at = ? WHERE run_id = ? AND status = 'open' AND NOT quiet`, ms(s.clock.Now()), runID)
}

// Even quiet questions belong to the review that won't happen after a merge.
func (s *Store) WithdrawMergedQuestions(ctx context.Context, id string) (int64, error) {
	return s.exec(ctx, `UPDATE questions SET status='withdrawn',answered_at=?,page_at=NULL WHERE incident_id=? AND status='open'`, ms(s.clock.Now()), id)
}
