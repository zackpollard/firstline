package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

// Looking for keys in a connected store, and asking for one of them.

// KeySearches counts how often an incident had a store searched since a time, without one of them.
func (s *Store) KeySearches(ctx context.Context, incidentID string, since time.Time, but string) (int64, error) {
	return one(ctx, s, scanInt64, `SELECT count(*) FROM tool_calls
		WHERE incident_id = ? AND tool = 'find_key' AND status <> 'denied' AND requested_at >= ? AND id <> ?`, incidentID, ms(since), but)
}

// FoundKeys returns what the searches of an incident showed from a store the way it's set up now,
// newest first.
func (s *Store) FoundKeys(ctx context.Context, incidentID, version string) ([]string, error) {
	return all(ctx, s, scanString, `SELECT output FROM tool_calls
		WHERE incident_id = ? AND tool = 'find_key' AND status = 'succeeded' AND server_version = ? ORDER BY requested_at DESC, id DESC`, incidentID, version)
}

// RejectedKeys returns the keys for one run that people said no to in an incident since a time.
// Those that a signed-in person wrote something after aren't among them. Why they said no doesn't
// count, whichever call that was about: chat sends it as a message that names the call.
func (s *Store) RejectedKeys(ctx context.Context, incidentID string, since time.Time) ([]domain.OneTimeKey, error) {
	calls, err := all(ctx, s, func(r scanner) (c domain.ToolCall, err error) {
		var args string
		err = r.Scan(&args)
		return domain.ToolCall{Tool: "run_command", Args: json.RawMessage(args)}, err
	}, `SELECT args FROM tool_calls c
		WHERE incident_id = ? AND tool = 'run_command' AND status = 'rejected' AND requested_at >= ?
		AND NOT EXISTS (SELECT 1 FROM responder_messages m WHERE m.incident_id = c.incident_id AND (m.kind = 'answer' OR m.kind = 'human' AND m.ref_id = '')
			AND m.author_id LIKE 'usr\_%' ESCAPE '\' AND m.created_at > c.decided_at)`, incidentID, ms(since))
	var keys []domain.OneTimeKey
	for _, c := range calls {
		keys = append(keys, c.OneTimeKeys()...)
	}
	return keys, err
}
