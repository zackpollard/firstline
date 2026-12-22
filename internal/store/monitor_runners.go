package store

import (
	"context"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

// RunnerLinks returns every runner's connection, by runner.
func (s *Store) RunnerLinks(ctx context.Context) (map[string]domain.RunnerLink, error) {
	list, err := all(ctx, s, func(r scanner) (v domain.RunnerLink, err error) {
		err = r.Scan(&v.ID, &v.Name, &v.Revoked, timePtrCol{&v.LastSeenAt}, timePtrCol{&v.GapFrom}, timePtrCol{&v.GapUntil})
		return v, err
	}, `SELECT id, name, revoked_at IS NOT NULL, last_seen_at, gap_from, gap_until FROM runners`)
	out := make(map[string]domain.RunnerLink, len(list))
	for _, r := range list {
		out[r.ID] = r
	}
	return out, err
}

// MonitorRunners returns the runner that each monitor depends on, by monitor: the one that checks
// it, or for a heartbeat the one where its component runs.
func (s *Store) MonitorRunners(ctx context.Context) (map[string]string, error) {
	pairs, err := all(ctx, s, scanPair, `SELECT id, runner_id FROM monitors WHERE enabled AND runner_id IS NOT NULL
		UNION ALL SELECT m.id, p.runner_id FROM monitors m JOIN checks c ON c.id = m.check_id JOIN components p ON p.id = c.component_id
			WHERE m.enabled AND m.kind = 'heartbeat' AND p.runner_id IS NOT NULL`)
	out := make(map[string]string, len(pairs))
	for _, p := range pairs {
		out[p[0]] = p[1]
	}
	return out, err
}

// RunnerComponents returns the components that would lose their monitors with each runner, by
// runner. A monitor without a component counts as one with an empty ID. Nobody misses a muted one,
// unless they all are.
func (s *Store) RunnerComponents(ctx context.Context) (map[string][]string, error) {
	pairs, err := all(ctx, s, scanPair, `WITH needs AS (
		SELECT m.runner_id AS runner, COALESCE(c.component_id, '') AS component, c.muted FROM monitors m JOIN checks c ON c.id = m.check_id
			WHERE m.enabled AND m.runner_id IS NOT NULL
		UNION SELECT p.runner_id, p.id, c.muted FROM monitors m JOIN checks c ON c.id = m.check_id JOIN components p ON p.id = c.component_id
			WHERE m.enabled AND m.kind = 'heartbeat' AND p.runner_id IS NOT NULL)
		SELECT runner, component FROM needs n WHERE NOT muted OR NOT EXISTS (SELECT 1 FROM needs WHERE runner = n.runner AND NOT muted)`)
	out := map[string][]string{}
	for _, p := range pairs {
		out[p[0]] = append(out[p[0]], p[1])
	}
	return out, err
}

// DueOnRunners returns the monitors that these runners should check by now.
func (s *Store) DueOnRunners(ctx context.Context, runnerIDs []string, now time.Time) ([]domain.Monitor, error) {
	marks, args := in(runnerIDs)
	return all(ctx, s, scanMonitor, `SELECT `+monitorCols+` FROM monitors WHERE enabled AND runner_id IN `+marks+` AND next_run_at <= ? ORDER BY next_run_at, id`,
		append(args, ms(now))...)
}

// StrandedMonitors returns the monitors whose runner is gone, or hasn't been seen since then.
func (s *Store) StrandedMonitors(ctx context.Context, since time.Time) ([]domain.Monitor, error) {
	return all(ctx, s, scanMonitor, `SELECT `+monitorCols+` FROM monitors WHERE enabled AND runner_id IS NOT NULL
		AND runner_id NOT IN (SELECT id FROM runners WHERE revoked_at IS NULL AND last_seen_at > ?) ORDER BY id`, ms(since))
}

// UncheckedMonitors returns those that nobody has been able to look at since then, or for longer, as
// UncheckedFor counts it. A muted one is left out, because nobody wants to hear about it.
func (s *Store) UncheckedMonitors(ctx context.Context, since time.Time) ([]domain.Monitor, error) {
	return all(ctx, s, scanMonitor, `SELECT `+monitorCols+` FROM monitors WHERE enabled AND unchecked_since + away_ms <= ?
		AND check_id IN (SELECT id FROM checks WHERE NOT muted) ORDER BY name`, ms(since))
}

// RunnerChecks returns the checks for runners' connections, by external key.
func (s *Store) RunnerChecks(ctx context.Context) (map[string]domain.Check, error) {
	list, err := all(ctx, s, scanCheck, `SELECT `+checkCols+` FROM checks WHERE source_id = ? AND external_key LIKE ?`, domain.BuiltinSourceID, "%"+domain.RunnerCheckSuffix)
	out := make(map[string]domain.Check, len(list))
	for _, c := range list {
		out[c.ExternalKey] = c
	}
	return out, err
}

// lateAfter is when a probe should have begun at the latest: three intervals after it was due, or
// five minutes if that's longer.
const lateAfter = `next_run_at + 1000 * CASE WHEN interval_seconds > 100 THEN 3 * interval_seconds ELSE 300 END`

// ProbesLate reports whether a probe should have begun long ago. What a runner can't do while it's
// away isn't late, and one that has just come back has some catching up to do.
func (s *Store) ProbesLate(ctx context.Context, now time.Time) (bool, error) {
	return one(ctx, s, scanBool, `SELECT EXISTS(SELECT 1 FROM monitors WHERE enabled AND kind <> 'heartbeat' AND `+lateAfter+` < ?
		AND (runner_id IS NULL OR runner_id IN (SELECT id FROM runners WHERE revoked_at IS NULL AND last_seen_at > ? AND connected_at < ?)))`,
		ms(now), ms(now.Add(-domain.RunnerAway)), ms(now.Add(-5*time.Minute)))
}

// ProbesStopped reports whether the probes from here have been late since then, and none of them
// has ended since. Being slow isn't enough: while everything is down, every probe takes its time.
func (s *Store) ProbesStopped(ctx context.Context, since time.Time) (bool, error) {
	const here = `SELECT 1 FROM monitors WHERE kind <> 'heartbeat' AND runner_id IS NULL AND `
	return one(ctx, s, scanBool, `SELECT EXISTS(`+here+`enabled AND `+lateAfter+` < ?) AND NOT EXISTS(`+here+`last_run_at >= ?)`, ms(since), ms(since))
}
