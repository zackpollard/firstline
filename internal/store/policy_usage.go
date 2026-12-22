package store

import (
	"context"
	"encoding/json"

	"github.com/zackpollard/firstline/internal/domain"
)

// RanToolArgs returns the arguments of an incident's calls to a tool on a runner
// that ran or are running, except one call. An empty runner ID means the tool has no runner.
func (s *Store) RanToolArgs(ctx context.Context, incidentID, tool, runnerID, except string) ([]json.RawMessage, error) {
	return all(ctx, s, func(r scanner) (json.RawMessage, error) {
		var args string
		err := r.Scan(&args)
		return json.RawMessage(args), err
	}, `SELECT args FROM tool_calls WHERE incident_id = ? AND tool = ? AND COALESCE(runner_id, '') = ?
		AND id <> ? AND status IN (?, ?, ?) ORDER BY requested_at, id`, incidentID, tool, runnerID, except,
		string(domain.CallRunning), string(domain.CallSucceeded), string(domain.CallFailed))
}

// ClaimOnce reports true to the first caller ever to use a key, and false to
// everyone after. Inside a transaction the claim lasts only if it commits.
func (s *Store) ClaimOnce(ctx context.Context, key string) (first bool, err error) {
	n, err := s.exec(ctx, `INSERT INTO settings (key, value, managed, updated_at) VALUES (?, 'true', FALSE, ?) ON CONFLICT (key) DO NOTHING`,
		key, ms(s.clock.Now()))
	return n == 1, err
}
