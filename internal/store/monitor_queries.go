package store

import (
	"context"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

const monitorCols = `id, kind, name, check_id, config, interval_seconds, timeout_seconds, failures_to_fire, failures,
	token_hint, enabled, managed, last_ok_at, last_run_at, next_run_at, last_error, last_latency_ms, created_at, updated_at`

func scanMonitor(r scanner) (m domain.Monitor, err error) {
	err = r.Scan(&m.ID, &m.Kind, &m.Name, &m.CheckID, jsonCol{&m.Config}, &m.IntervalSeconds, &m.TimeoutSeconds, &m.FailuresToFire, &m.Failures,
		&m.TokenHint, &m.Enabled, &m.Managed, timePtrCol{&m.LastOKAt}, timePtrCol{&m.LastRunAt}, timeCol{&m.NextRunAt},
		&m.LastError, &m.LastLatencyMS, timeCol{&m.CreatedAt}, timeCol{&m.UpdatedAt})
	return
}

func (s *Store) Monitors(ctx context.Context) ([]domain.Monitor, error) {
	return all(ctx, s, scanMonitor, `SELECT `+monitorCols+` FROM monitors ORDER BY name`)
}

// ScheduledMonitors returns due monitors and the earliest future wake-up.
// A heartbeat is armed by its first ping.
func (s *Store) ScheduledMonitors(ctx context.Context, now time.Time) ([]domain.Monitor, time.Time, error) {
	const scheduled = ` FROM monitors WHERE enabled AND (kind <> 'heartbeat' OR last_run_at IS NOT NULL)`
	due, err := all(ctx, s, scanMonitor, `SELECT `+monitorCols+scheduled+` AND next_run_at <= ? ORDER BY next_run_at, id`, ms(now))
	if err != nil {
		return nil, time.Time{}, err
	}
	var next *time.Time
	err = s.q(ctx).QueryRowContext(ctx, s.rebind(`SELECT MIN(next_run_at)`+scheduled+` AND next_run_at > ?`), ms(now)).Scan(timePtrCol{&next})
	if next == nil || err != nil {
		return due, time.Time{}, err
	}
	return due, *next, nil
}

func (s *Store) Monitor(ctx context.Context, monitorID string) (domain.Monitor, error) {
	return one(ctx, s, scanMonitor, `SELECT `+monitorCols+` FROM monitors WHERE id = ?`+s.signalRowLock(), monitorID)
}

func (s *Store) HeartbeatByHash(ctx context.Context, hash string) (domain.Monitor, error) {
	return one(ctx, s, scanMonitor, `SELECT `+monitorCols+` FROM monitors WHERE token_hash = ? AND enabled AND kind = 'heartbeat'`+s.signalRowLock(), hash)
}

func (s *Store) CreateMonitor(ctx context.Context, m domain.Monitor, hash *string) error {
	_, err := s.exec(ctx, `INSERT INTO monitors (id, kind, name, check_id, config, interval_seconds, timeout_seconds, failures_to_fire,
		token_hash, token_hint, enabled, managed, next_run_at, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.ID, m.Kind, m.Name, m.CheckID, asJSON(m.Config), m.IntervalSeconds, m.TimeoutSeconds, m.FailuresToFire,
		hash, m.TokenHint, m.Enabled, m.Managed, ms(m.NextRunAt), ms(m.CreatedAt), ms(m.UpdatedAt))
	return err
}

func (s *Store) UpdateMonitor(ctx context.Context, m domain.Monitor) error {
	return s.execOne(ctx, `UPDATE monitors SET name = ?, config = ?, interval_seconds = ?, timeout_seconds = ?, failures_to_fire = ?,
		enabled = ?, failures = ?, next_run_at = ?, updated_at = ? WHERE id = ?`,
		m.Name, asJSON(m.Config), m.IntervalSeconds, m.TimeoutSeconds, m.FailuresToFire, m.Enabled, m.Failures, ms(m.NextRunAt), ms(m.UpdatedAt), m.ID)
}

func (s *Store) RenameMonitorCheck(ctx context.Context, checkID, name string) error {
	return s.execOne(ctx, `UPDATE checks SET name = ? WHERE id = ?`, name, checkID)
}

func (s *Store) RotateMonitorToken(ctx context.Context, monitorID, hash, hint string) error {
	return s.execOne(ctx, `UPDATE monitors SET token_hash = ?, token_hint = ?, updated_at = ? WHERE id = ?`, hash, hint, ms(s.clock.Now()), monitorID)
}

// ClaimMonitor advances only the schedule that the caller read.
func (s *Store) ClaimMonitor(ctx context.Context, m domain.Monitor, next time.Time) (bool, error) {
	n, err := s.exec(ctx, `UPDATE monitors SET next_run_at = ? WHERE id = ? AND enabled AND next_run_at = ? AND updated_at = ?`,
		ms(next), m.ID, ms(m.NextRunAt), ms(m.UpdatedAt))
	return n == 1, err
}

// FinishMonitor discards a result superseded by a ping, another claim or an edit.
func (s *Store) FinishMonitor(ctx context.Context, m domain.Monitor, claimed time.Time) (bool, error) {
	n, err := s.exec(ctx, `UPDATE monitors SET last_ok_at = ?, last_run_at = ?, next_run_at = ?, failures = ?, last_error = ?, last_latency_ms = ?
		WHERE id = ? AND enabled AND next_run_at = ? AND updated_at = ?`,
		msPtr(m.LastOKAt), msPtr(m.LastRunAt), ms(m.NextRunAt), m.Failures, m.LastError, m.LastLatencyMS, m.ID, ms(claimed), ms(m.UpdatedAt))
	return n == 1, err
}
