package store

import (
	"context"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

// Runs ------------------------------------------------------------------------

const monitorRunsKept = 50

const monitorRunCols = `id, rid, state, started_at, ended_at, exit_code, output`

func scanMonitorRun(r scanner) (v domain.MonitorRun, err error) {
	err = r.Scan(&v.ID, &v.RID, &v.State, timePtrCol{&v.StartedAt}, timePtrCol{&v.EndedAt}, &v.ExitCode, &v.Output)
	return v, err
}

// MonitorRuns returns the newest runs first.
func (s *Store) MonitorRuns(ctx context.Context, monitorID string, limit int) ([]domain.MonitorRun, error) {
	return all(ctx, s, scanMonitorRun, `SELECT `+monitorRunCols+` FROM monitor_runs WHERE monitor_id = ? ORDER BY id DESC LIMIT ?`, monitorID, limit)
}

// OpenMonitorRun is the run that a report is about: the last one with that ID, also when its time is up,
// as long as it hasn't ended. For a report without an ID, any run that's going will do.
func (s *Store) OpenMonitorRun(ctx context.Context, monitorID, rid string) (domain.MonitorRun, error) {
	return one(ctx, s, scanMonitorRun, `SELECT `+monitorRunCols+` FROM monitor_runs WHERE monitor_id = ? AND started_at IS NOT NULL AND ended_at IS NULL
		AND (id = (SELECT MAX(id) FROM monitor_runs WHERE monitor_id = ? AND rid = ? AND started_at IS NOT NULL) OR ? = '' AND state = 'running')
		ORDER BY CASE WHEN rid = ? THEN 0 ELSE 1 END, id DESC LIMIT 1`, monitorID, monitorID, rid, rid, rid)
}

// LastStartedRun is the newest run that said when it began.
func (s *Store) LastStartedRun(ctx context.Context, monitorID string) (domain.MonitorRun, error) {
	return one(ctx, s, scanMonitorRun, `SELECT `+monitorRunCols+` FROM monitor_runs WHERE monitor_id = ? AND started_at IS NOT NULL ORDER BY id DESC LIMIT 1`, monitorID)
}

// AddMonitorRun notes a new run, and forgets the oldest. One with the same ID that's still going won't
// report again.
func (s *Store) AddMonitorRun(ctx context.Context, monitorID string, v domain.MonitorRun) error {
	if v.State == domain.JobRunning {
		if _, err := s.exec(ctx, `UPDATE monitor_runs SET state = 'unfinished' WHERE monitor_id = ? AND rid = ? AND state = 'running'`, monitorID, v.RID); err != nil {
			return err
		}
	}
	if _, err := s.exec(ctx, `INSERT INTO monitor_runs (monitor_id, rid, state, started_at, ended_at, exit_code, output) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		monitorID, v.RID, string(v.State), msPtr(v.StartedAt), msPtr(v.EndedAt), v.ExitCode, v.Output); err != nil {
		return err
	}
	_, err := s.exec(ctx, `DELETE FROM monitor_runs WHERE monitor_id = ? AND id <= (SELECT id FROM monitor_runs WHERE monitor_id = ? ORDER BY id DESC LIMIT 1 OFFSET ?)`,
		monitorID, monitorID, monitorRunsKept)
	return err
}

func (s *Store) SaveMonitorRun(ctx context.Context, v domain.MonitorRun) error {
	return s.execOne(ctx, `UPDATE monitor_runs SET state = ?, ended_at = ?, exit_code = ?, output = ? WHERE id = ?`,
		string(v.State), msPtr(v.EndedAt), v.ExitCode, v.Output, v.ID)
}

// GoingRun is a run whose end is awaited.
type GoingRun struct {
	ID        int64
	MonitorID string
	StartedAt time.Time
}

// GoingMonitorRuns returns the runs that are going, and their heartbeats by ID.
func (s *Store) GoingMonitorRuns(ctx context.Context) ([]GoingRun, map[string]domain.Monitor, error) {
	runs, err := all(ctx, s, func(r scanner) (v GoingRun, err error) {
		err = r.Scan(&v.ID, &v.MonitorID, timeCol{&v.StartedAt})
		return v, err
	}, `SELECT id, monitor_id, started_at FROM monitor_runs WHERE state = 'running' ORDER BY started_at, id`)
	if err != nil || len(runs) == 0 {
		return nil, nil, err
	}
	list, err := all(ctx, s, scanMonitor, `SELECT `+monitorCols+` FROM monitors WHERE enabled AND id IN (SELECT monitor_id FROM monitor_runs WHERE state = 'running')`)
	byID := make(map[string]domain.Monitor, len(list))
	for _, m := range list {
		byID[m.ID] = m
	}
	return runs, byID, err
}

// GiveUpMonitorRun reports whether the run was still going.
func (s *Store) GiveUpMonitorRun(ctx context.Context, runID int64, as domain.JobState) (bool, error) {
	n, err := s.exec(ctx, `UPDATE monitor_runs SET state = ? WHERE id = ? AND state = 'running'`, string(as), runID)
	return n == 1, err
}

// Probes ----------------------------------------------------------------------

// AddProbe counts a probe in its hour. Only one that worked has a time.
func (s *Store) AddProbe(ctx context.Context, monitorID string, at time.Time, latencyMS *int64) error {
	failures, total := 1, int64(0)
	if latencyMS != nil {
		failures, total = 0, *latencyMS
	}
	_, err := s.exec(ctx, `INSERT INTO monitor_hours (monitor_id, hour, runs, failures, low_ms, high_ms, total_ms) VALUES (?, ?, 1, ?, ?, ?, ?)
		ON CONFLICT (monitor_id, hour) DO UPDATE SET runs = monitor_hours.runs + 1, failures = monitor_hours.failures + excluded.failures,
		low_ms = CASE WHEN excluded.low_ms IS NULL OR excluded.low_ms > monitor_hours.low_ms THEN monitor_hours.low_ms ELSE excluded.low_ms END,
		high_ms = CASE WHEN excluded.high_ms IS NULL OR excluded.high_ms < monitor_hours.high_ms THEN monitor_hours.high_ms ELSE excluded.high_ms END,
		total_ms = monitor_hours.total_ms + excluded.total_ms`,
		monitorID, ms(at.UTC().Truncate(time.Hour)), failures, latencyMS, latencyMS, total)
	return err
}

// MonitorHours returns the hours since then that had probes, oldest first.
func (s *Store) MonitorHours(ctx context.Context, monitorID string, since time.Time) ([]domain.MonitorHour, error) {
	return all(ctx, s, func(r scanner) (v domain.MonitorHour, err error) {
		var total int64
		if err := r.Scan(timeCol{&v.Hour}, &v.Runs, &v.Failures, &v.LowMS, &v.HighMS, &total); err != nil {
			return v, err
		}
		if worked := v.Runs - v.Failures; worked > 0 {
			v.AverageMS = new(total / worked)
		}
		return v, nil
	}, `SELECT hour, runs, failures, low_ms, high_ms, total_ms FROM monitor_hours WHERE monitor_id = ? AND hour >= ? ORDER BY hour`,
		monitorID, ms(since.UTC().Truncate(time.Hour)))
}

func (s *Store) PruneMonitorHours(ctx context.Context, before time.Time) (int64, error) {
	// With the monitors named, the key finds the old rows.
	return s.exec(ctx, `DELETE FROM monitor_hours WHERE monitor_id IN (SELECT id FROM monitors) AND hour < ?`, ms(before))
}

// Uptime ----------------------------------------------------------------------

// MonitorUptime works out from what its check logged how long a monitor was fine.
func (s *Store) MonitorUptime(ctx context.Context, m domain.Monitor) (domain.MonitorUptime, error) {
	c, err := s.Check(ctx, m.CheckID)
	if err != nil {
		return domain.MonitorUptime{}, err
	}
	now := s.clock.Now()
	changes, err := all(ctx, s, func(r scanner) (v domain.CheckChange, err error) {
		err = r.Scan(&v.State, timeCol{&v.At})
		return v, err
	}, `SELECT state, occurred_at FROM alerts WHERE check_id = ? AND occurred_at >= COALESCE((SELECT MAX(occurred_at) FROM alerts WHERE check_id = ? AND occurred_at <= ?), 0)
		ORDER BY occurred_at, id`, c.ID, c.ID, ms(now.AddDate(-1, 0, 0)))
	if err != nil {
		return domain.MonitorUptime{}, err
	}
	// Older versions didn't log everything that changed a check, and forgot what it logged long ago.
	// What was down when nobody could look any more is an exception: it's still down, and that's over.
	if n := len(changes); n == 0 || changes[n-1].State != c.State && c.StateSince.After(changes[n-1].At) {
		changes = append(changes, domain.CheckChange{State: c.State, At: c.StateSince})
	}
	return domain.UptimeFrom(changes, now), nil
}
