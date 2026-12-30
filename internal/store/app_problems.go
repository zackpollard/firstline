package store

import (
	"context"
	"errors"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
)

// KeepMuted makes a problem's mute its own, so that unmuting its monitor leaves it. It's for one that is
// muted already: ConfigureCheck does the same when the mute changes.
func (s *Store) KeepMuted(ctx context.Context, checkID string) error {
	_, err := s.exec(ctx, `UPDATE app_problems SET muted_with_monitor = FALSE WHERE check_id = ?`, checkID)
	return err
}

const appProblemCols = `key, check_id, text, link, first_seen_at, last_seen_at, over_since, seen, muted_with_monitor`

func scanAppProblem(r scanner) (p domain.AppProblem, err error) {
	err = r.Scan(&p.Key, &p.CheckID, &p.Text, &p.Link, timeCol{&p.FirstSeenAt}, timeCol{&p.LastSeenAt}, timePtrCol{&p.OverSince}, &p.Seen, &p.MutedWithMonitor)
	return
}

// AppProblems returns a monitor's problems for the console: those that aren't over first, then the latest.
func (s *Store) AppProblems(ctx context.Context, monitorID string) ([]domain.AppProblem, error) {
	return all(ctx, s, scanAppProblem, `SELECT `+appProblemCols+` FROM app_problems WHERE monitor_id = ? ORDER BY over_since IS NOT NULL, last_seen_at DESC, key`, monitorID)
}

// PutAppProblem stores what an answer said about a problem, making its row or updating it.
func (s *Store) PutAppProblem(ctx context.Context, monitorID string, p domain.AppProblem) error {
	_, err := s.exec(ctx, `INSERT INTO app_problems (monitor_id, `+appProblemCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (monitor_id, key) DO UPDATE SET check_id = excluded.check_id, text = excluded.text, link = excluded.link,
		first_seen_at = excluded.first_seen_at, last_seen_at = excluded.last_seen_at, over_since = excluded.over_since,
		seen = excluded.seen, muted_with_monitor = excluded.muted_with_monitor`,
		monitorID, p.Key, p.CheckID, p.Text, p.Link, ms(p.FirstSeenAt), ms(p.LastSeenAt), msPtr(p.OverSince), p.Seen, p.MutedWithMonitor)
	return err
}

// DeleteAppProblem forgets a problem, such as one that never counted or whose check was dropped.
func (s *Store) DeleteAppProblem(ctx context.Context, monitorID, key string) error {
	_, err := s.exec(ctx, `DELETE FROM app_problems WHERE monitor_id = ? AND key = ?`, monitorID, key)
	return err
}

// AppMonitorOfCheck is the app monitor behind a check of its own or of one of its problems, or
// nil when the check isn't one, is a derived check of another kind, or its monitor is gone.
func (s *Store) AppMonitorOfCheck(ctx context.Context, c domain.Check) (*domain.Monitor, error) {
	if c.SourceID != domain.BuiltinSourceID {
		return nil, nil
	}
	monitorID := c.ExternalKey
	if id, ok := c.ProblemMonitorID(); ok {
		monitorID = id
	} else if strings.Contains(c.ExternalKey, ":") {
		return nil, nil // a derived check of another kind: a certificate's, a runner's connection
	}
	m, err := s.Monitor(ctx, monitorID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, nil // the monitor is gone: no help, and nothing fails
	}
	if err != nil {
		return nil, err
	}
	if m.Kind != domain.MonitorApp {
		return nil, nil
	}
	return &m, nil
}

// AppReportOfCheck is what an app report says about one of its checks: the monitor behind it
// and, for a problem's check, the problem's row. Both are nil when the check isn't an app
// report's own or problem's, when it's a derived check of another kind, or when the monitor is
// gone; a problem whose row is gone keeps its monitor, because a check an incident's record
// kept outlives its row.
func (s *Store) AppReportOfCheck(ctx context.Context, c domain.Check) (*domain.Monitor, *domain.AppProblem, error) {
	m, err := s.AppMonitorOfCheck(ctx, c)
	if err != nil || m == nil {
		return nil, nil, err
	}
	id, ok := c.ProblemMonitorID()
	if !ok {
		return m, nil, nil // the monitor's own check
	}
	problemKey := strings.TrimPrefix(c.ExternalKey, id+domain.ProblemSuffix)
	rows, err := s.AppProblems(ctx, m.ID)
	if err != nil {
		return nil, nil, err
	}
	for i := range rows {
		if rows[i].Key == problemKey {
			return m, &rows[i], nil
		}
	}
	return m, nil, nil
}
