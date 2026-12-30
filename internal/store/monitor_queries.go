package store

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

var monitorCols = `id, kind, name, check_id, config, COALESCE(slug, ''), runner_id, interval_seconds, timeout_seconds, failures_to_fire, failures,
	token_hint, enabled, managed, compared_with, last_ok_at, last_run_at, next_run_at, cut_off_at, unchecked_since, away_ms, last_error, last_latency_ms, created_at, updated_at` + fromPlugin("monitor", "monitors")

func scanMonitor(r scanner) (m domain.Monitor, err error) {
	err = r.Scan(&m.ID, &m.Kind, &m.Name, &m.CheckID, jsonCol{&m.Config}, &m.Slug, &m.RunnerID, &m.IntervalSeconds, &m.TimeoutSeconds, &m.FailuresToFire, &m.Failures,
		&m.TokenHint, &m.Enabled, &m.Managed, jsonCol{&m.ComparedWith}, timePtrCol{&m.LastOKAt}, timePtrCol{&m.LastRunAt}, timeCol{&m.NextRunAt}, timePtrCol{&m.CutOffAt},
		timePtrCol{&m.UncheckedSince}, &m.AwayMS, &m.LastError, &m.LastLatencyMS, timeCol{&m.CreatedAt}, timeCol{&m.UpdatedAt}, &m.Plugin, &m.Paused)
	m.Comparing = m.ComparedWith != nil
	return
}

func (s *Store) Monitors(ctx context.Context) ([]domain.Monitor, error) {
	return all(ctx, s, scanMonitor, `SELECT `+monitorCols+` FROM monitors ORDER BY name`)
}

// ScheduledMonitors returns due monitors and the earliest future wake-up, without those that
// a runner checks. A heartbeat is armed by its first ping.
func (s *Store) ScheduledMonitors(ctx context.Context, now time.Time) ([]domain.Monitor, time.Time, error) {
	const scheduled = ` FROM monitors WHERE enabled AND runner_id IS NULL AND (kind <> 'heartbeat' OR last_run_at IS NOT NULL)`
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
	return one(ctx, s, scanMonitor, `SELECT `+monitorCols+` FROM monitors WHERE id = ?`, monitorID)
}

// LockMonitor holds the monitor until the transaction ends. Reports of a job and edits take turns
// that way.
func (s *Store) LockMonitor(ctx context.Context, monitorID string) (domain.Monitor, error) {
	return one(ctx, s, scanMonitor, `SELECT `+monitorCols+` FROM monitors WHERE id = ?`+s.signalRowLock(), monitorID)
}

func (s *Store) HeartbeatByHash(ctx context.Context, hash string) (domain.Monitor, error) {
	return one(ctx, s, scanMonitor, `SELECT `+monitorCols+` FROM monitors WHERE token_hash = ? AND kind = 'heartbeat'`, hash)
}

func (s *Store) HeartbeatBySlug(ctx context.Context, slug string) (domain.Monitor, error) {
	return one(ctx, s, scanMonitor, `SELECT `+monitorCols+` FROM monitors WHERE slug = ? AND kind = 'heartbeat'`, slug)
}

func (s *Store) CreateMonitor(ctx context.Context, m domain.Monitor, hash *string) error {
	var comparedWith *string
	if m.ComparedWith != nil {
		comparedWith = new(asJSON(*m.ComparedWith))
	}
	_, err := s.exec(ctx, `INSERT INTO monitors (id, kind, name, check_id, config, slug, runner_id, interval_seconds, timeout_seconds, failures_to_fire,
		token_hash, token_hint, enabled, managed, compared_with, next_run_at, created_at, updated_at) VALUES (?, ?, ?, ?, ?, NULLIF(?, ''), ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.ID, m.Kind, m.Name, m.CheckID, asJSON(m.Config), m.Slug, m.RunnerID, m.IntervalSeconds, m.TimeoutSeconds, m.FailuresToFire,
		hash, m.TokenHint, m.Enabled, m.Managed, comparedWith, ms(m.NextRunAt), ms(m.CreatedAt), ms(m.UpdatedAt))
	return err
}

// monitorMuted follows a change of a monitor's check: its certificate's and its problems' do the
// same, and one that's back is no longer compared with another tool's. A probe that's under way
// doesn't count any more, because it could still make the certificate's check as it was before.
func (s *Store) monitorMuted(ctx context.Context, monitorID string, muted bool) error {
	now := ms(s.clock.Now())
	n, err := s.exec(ctx, `UPDATE monitors SET compared_with = CASE WHEN ? THEN compared_with END, updated_at = CASE WHEN updated_at < ? THEN ? ELSE updated_at + 1 END
		WHERE id = ?`, muted, now, now, monitorID)
	if err != nil || n == 0 {
		return err
	}
	if _, err := s.exec(ctx, `UPDATE checks SET muted = ? WHERE source_id = ? AND external_key = ?`, muted, domain.BuiltinSourceID, domain.Monitor{ID: monitorID}.CertificateKey()); err != nil {
		return err
	}
	// Problem checks follow too, but unmuting reaches only those the monitor muted itself: one
	// that somebody muted by itself stays muted.
	if muted {
		if _, err := s.exec(ctx, `UPDATE app_problems SET muted_with_monitor = TRUE WHERE monitor_id = ? AND check_id IN (SELECT id FROM checks WHERE source_id = ? AND NOT muted)`,
			monitorID, domain.BuiltinSourceID); err != nil {
			return err
		}
		_, err = s.exec(ctx, `UPDATE checks SET muted = TRUE WHERE id IN (SELECT check_id FROM app_problems WHERE monitor_id = ? AND check_id IS NOT NULL)`, monitorID)
		return err
	}
	if _, err := s.exec(ctx, `UPDATE checks SET muted = FALSE WHERE id IN (SELECT check_id FROM app_problems WHERE monitor_id = ? AND muted_with_monitor AND check_id IS NOT NULL)`, monitorID); err != nil {
		return err
	}
	_, err = s.exec(ctx, `UPDATE app_problems SET muted_with_monitor = FALSE WHERE monitor_id = ?`, monitorID)
	return err
}

// UpdateMonitor saves a monitor's settings, and has its runs and checks follow them. What one runner
// couldn't check, or for how long it was away, says nothing about another.
func (s *Store) UpdateMonitor(ctx context.Context, m domain.Monitor) error {
	const stays = `CASE WHEN ? AND COALESCE(runner_id, '') = COALESCE(?, '') THEN `
	if err := s.execOne(ctx, `UPDATE monitors SET name = ?, config = ?, slug = NULLIF(?, ''), runner_id = ?, interval_seconds = ?, timeout_seconds = ?, failures_to_fire = ?,
		enabled = ?, failures = ?, next_run_at = ?, cut_off_at = CASE WHEN ? THEN cut_off_at END,
		unchecked_since = `+stays+`unchecked_since END, away_ms = `+stays+`away_ms ELSE 0 END, updated_at = ? WHERE id = ?`,
		m.Name, asJSON(m.Config), m.Slug, m.RunnerID, m.IntervalSeconds, m.TimeoutSeconds, m.FailuresToFire, m.Enabled, m.Failures, ms(m.NextRunAt), m.Enabled,
		m.Enabled, m.RunnerID, m.Enabled, m.RunnerID, ms(m.UpdatedAt), m.ID); err != nil {
		return err
	}
	checks, err := s.LockMonitorChecks(ctx, m.ID)
	if err != nil {
		return err
	}
	cert, watched := checks[m.CertificateKey()]
	if watched && cert.Labels["monitor"] != m.Name {
		if _, err := s.exec(ctx, `UPDATE checks SET name = ?, labels = ? WHERE id = ?`, m.CertificateName(), asJSON(m.CertificateLabels()), cert.ID); err != nil {
			return err
		}
	}
	if watched && !m.WatchesCertificate() {
		if err := s.DropDerivedCheck(ctx, cert, m.UpdatedAt); err != nil {
			return err
		}
		delete(checks, m.CertificateKey())
	}
	// Problem checks follow a rename, and keep the text they were made with, taken from the name
	// they have: the row's text may have moved on since.
	problems, err := s.AppProblems(ctx, m.ID)
	if err != nil {
		return err
	}
	for _, p := range problems {
		c, ok := checks[m.ProblemKey(p.Key)]
		if p.CheckID == nil || !ok || c.Labels["monitor"] == m.Name {
			continue
		}
		name := m.ProblemName(strings.TrimPrefix(c.Name, c.Labels["monitor"]+domain.NameSeparator))
		if p.Key == domain.MoreKey {
			name = m.MoreProblemsName()
		}
		if _, err := s.exec(ctx, `UPDATE checks SET name = ?, labels = ? WHERE id = ?`, name, asJSON(m.ProblemLabels()), c.ID); err != nil {
			return err
		}
	}
	if m.Enabled {
		return nil
	}
	if _, err := s.exec(ctx, `UPDATE monitor_runs SET state = 'unknown' WHERE monitor_id = ? AND state = 'running'`, m.ID); err != nil {
		return err
	}
	// Problems that never counted are forgotten; their checks turn unknown like the certificate's.
	if _, err := s.exec(ctx, `DELETE FROM app_problems WHERE monitor_id = ? AND check_id IS NULL`, m.ID); err != nil {
		return err
	}
	for _, c := range checks {
		if err := s.MarkCheckUnknown(ctx, c.ID, m.UpdatedAt); err != nil {
			return err
		}
	}
	return nil
}

// DropDerivedCheck removes a check that nothing updates any more, unless an incident's record
// needs it.
func (s *Store) DropDerivedCheck(ctx context.Context, c domain.Check, at time.Time) error {
	history, err := s.MonitorInIncidents(ctx, c.ExternalKey)
	if err != nil {
		return err
	}
	return s.DropDerivedCheckKnown(ctx, c, at, history)
}

// DropDerivedCheckKnown is DropDerivedCheck with the answer about an incident's record already
// given, so that a caller that drops several checks asks once for all of them.
func (s *Store) DropDerivedCheckKnown(ctx context.Context, c domain.Check, at time.Time, history bool) error {
	if history {
		return s.MarkCheckUnknown(ctx, c.ID, at)
	}
	return s.DeleteCheck(ctx, c.ID)
}

// DeleteMonitor removes a monitor with its checks.
func (s *Store) DeleteMonitor(ctx context.Context, m domain.Monitor) error {
	return s.Tx(ctx, func(ctx context.Context) error {
		checks, err := s.LockMonitorChecks(ctx, m.ID)
		if err != nil {
			return err
		}
		for _, c := range checks {
			if err := s.DeleteCheck(ctx, c.ID); err != nil {
				return err
			}
		}
		return nil
	})
}

// LockMonitorChecks returns the monitor's own check and the derived ones it has, its certificate's
// and its problems', by external key, and holds them in ID order like everything that changes
// several checks at once.
func (s *Store) LockMonitorChecks(ctx context.Context, monitorID string) (map[string]domain.Check, error) {
	ids, err := all(ctx, s, scanString, `SELECT id FROM checks WHERE source_id = ? AND (external_key = ? OR external_key LIKE ? ESCAPE '\') ORDER BY id`,
		domain.BuiltinSourceID, monitorID, escapeLike(monitorID)+":%")
	if err != nil {
		return nil, err
	}
	out := make(map[string]domain.Check, len(ids))
	for batch := range slices.Chunk(ids, 500) {
		marks, args := in(batch)
		checks, err := all(ctx, s, scanCheck, `SELECT `+checkCols+` FROM checks WHERE id IN `+marks+` ORDER BY id`+s.signalRowLock(), args...)
		if err != nil {
			return nil, err
		}
		for _, c := range checks {
			out[c.ExternalKey] = c
		}
	}
	return out, nil
}

// MonitorTreeInIncidents reports whether the monitor's own check or one of its derived checks is
// part of an incident's record. Deleting the monitor would take that away.
func (s *Store) MonitorTreeInIncidents(ctx context.Context, monitorID string) (bool, error) {
	return one(ctx, s, scanBool, `SELECT EXISTS(SELECT 1 FROM incident_checks i JOIN checks c ON c.id = i.check_id
		WHERE c.source_id = ? AND (c.external_key = ? OR c.external_key LIKE ? ESCAPE '\'))`,
		domain.BuiltinSourceID, monitorID, escapeLike(monitorID)+":%")
}

// MonitorCheckIDs returns the IDs of the monitor's own check and its derived ones, by their keys:
// a check that an incident's record kept outlives its row, so the rows can't be asked.
func (s *Store) MonitorCheckIDs(ctx context.Context, monitorID string) ([]string, error) {
	return all(ctx, s, scanString, `SELECT id FROM checks WHERE source_id = ? AND (external_key = ? OR external_key LIKE ? ESCAPE '\') ORDER BY id`,
		domain.BuiltinSourceID, monitorID, escapeLike(monitorID)+":%")
}

// MonitorInIncidents reports whether a check with one of these keys is part of an incident's
// record. Deleting it would take that away.
func (s *Store) MonitorInIncidents(ctx context.Context, keys ...string) (bool, error) {
	marks, args := in(keys)
	return one(ctx, s, scanBool, `SELECT EXISTS(SELECT 1 FROM incident_checks i JOIN checks c ON c.id = i.check_id WHERE c.source_id = ? AND c.external_key IN `+marks+`)`,
		append([]any{domain.BuiltinSourceID}, args...)...)
}

// MonitorChecksInIncidents returns the IDs of the monitor's own and derived checks that an
// incident's record has, so that a caller that drops several of them asks once for all.
func (s *Store) MonitorChecksInIncidents(ctx context.Context, monitorID string) (map[string]bool, error) {
	ids, err := all(ctx, s, scanString, `SELECT DISTINCT i.check_id FROM incident_checks i JOIN checks c ON c.id = i.check_id
		WHERE c.source_id = ? AND (c.external_key = ? OR c.external_key LIKE ? ESCAPE '\')`,
		domain.BuiltinSourceID, monitorID, escapeLike(monitorID)+":%")
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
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
	n, err := s.exec(ctx, `UPDATE monitors SET last_ok_at = ?, last_run_at = ?, next_run_at = ?, cut_off_at = ?, unchecked_since = ?, away_ms = CASE WHEN ? THEN away_ms ELSE 0 END,
		failures = ?, last_error = ?, last_latency_ms = ?
		WHERE id = ? AND enabled AND next_run_at = ? AND updated_at = ?`,
		msPtr(m.LastOKAt), msPtr(m.LastRunAt), ms(m.NextRunAt), msPtr(m.CutOffAt), msPtr(m.UncheckedSince), m.UncheckedSince != nil,
		m.Failures, m.LastError, m.LastLatencyMS, m.ID, ms(claimed), ms(m.UpdatedAt))
	return n == 1, err
}

// Ping key --------------------------------------------------------------------

// PingKeySetting is where the ping key is among the settings.
const PingKeySetting = "ping_key"

type pingKey struct {
	Hash      string    `json:"hash"`
	Hint      string    `json:"hint"`
	CreatedAt time.Time `json:"createdAt"`
}

// PingKey returns the key that opens every heartbeat with a slug, and its hash. Both are empty
// when there is none.
func (s *Store) PingKey(ctx context.Context) (domain.PingKey, string, error) {
	raw, managed, err := s.Setting(ctx, PingKeySetting)
	if err != nil || raw == nil {
		return domain.PingKey{}, "", err
	}
	var v pingKey
	if err := json.Unmarshal(raw, &v); err != nil {
		return domain.PingKey{}, "", err
	}
	return domain.PingKey{Hint: v.Hint, CreatedAt: &v.CreatedAt, Managed: managed}, v.Hash, nil
}

func (s *Store) PutPingKey(ctx context.Context, key string, managed bool) error {
	return s.PutSetting(ctx, PingKeySetting, pingKey{Hash: id.Hash(key), Hint: id.Hint(key), CreatedAt: s.clock.Now()}, managed)
}
