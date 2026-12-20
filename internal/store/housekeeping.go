package store

import (
	"context"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

// ClearToolOutput forgets the output of old calls, keeping the calls themselves.
func (s *Store) ClearToolOutput(ctx context.Context, before time.Time) (int64, error) {
	return s.exec(ctx, `UPDATE tool_calls SET output = '' WHERE finished_at < ? AND output <> ''`, ms(before))
}

// PruneRunnerCalls removes finished deliveries to runners; the tool call has the result.
func (s *Store) PruneRunnerCalls(ctx context.Context, before time.Time) (int64, error) {
	return s.exec(ctx, `DELETE FROM runner_calls WHERE created_at < ?`, ms(before))
}

// PruneReplicas forgets replicas that haven't been seen for a while.
func (s *Store) PruneReplicas(ctx context.Context, before time.Time) (int64, error) {
	return s.exec(ctx, `DELETE FROM replicas WHERE last_seen_at < ?`, ms(before))
}

// Counts are the numbers behind /metrics.
type Counts struct {
	OpenIncidents map[domain.Severity]int64
	Components    map[domain.ComponentStatus]int64
	Checks        map[domain.CheckState]int64
	Runs          map[domain.RunStatus]int64
	Pages         map[domain.PageStatus]int64
	Approvals     int64
}

func (s *Store) Counts(ctx context.Context) (Counts, error) {
	c := Counts{
		OpenIncidents: map[domain.Severity]int64{}, Components: map[domain.ComponentStatus]int64{}, Checks: map[domain.CheckState]int64{},
		Runs: map[domain.RunStatus]int64{}, Pages: map[domain.PageStatus]int64{},
	}
	type row struct {
		key string
		n   int64
	}
	group := func(query string, put func(key string, n int64)) error {
		rows, err := all(ctx, s, func(r scanner) (v row, err error) { err = r.Scan(&v.key, &v.n); return v, err }, query)
		for _, v := range rows {
			put(v.key, v.n)
		}
		return err
	}
	for _, q := range []struct {
		query string
		put   func(string, int64)
	}{
		{`SELECT severity, COUNT(*) FROM incidents WHERE status <> 'resolved' GROUP BY severity`, func(k string, n int64) { c.OpenIncidents[domain.Severity(k)] = n }},
		{`SELECT status, COUNT(*) FROM components GROUP BY status`, func(k string, n int64) { c.Components[domain.ComponentStatus(k)] = n }},
		{`SELECT state, COUNT(*) FROM checks GROUP BY state`, func(k string, n int64) { c.Checks[domain.CheckState(k)] = n }},
		{`SELECT status, COUNT(*) FROM responder_runs WHERE ended_at IS NULL GROUP BY status`, func(k string, n int64) { c.Runs[domain.RunStatus(k)] = n }},
		{`SELECT status, COUNT(*) FROM pages WHERE ended_at IS NULL GROUP BY status`, func(k string, n int64) { c.Pages[domain.PageStatus(k)] = n }},
		{`SELECT 'n', COUNT(*) FROM tool_calls WHERE status = 'pending_approval'`, func(_ string, n int64) { c.Approvals = n }},
	} {
		if err := group(q.query, q.put); err != nil {
			return c, err
		}
	}
	return c, nil
}
