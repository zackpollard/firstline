package store

import (
	"context"
	"errors"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

// AddPluginRun notes a run and forgets all but the newest of its plugin's. One of an installation that's gone is
// forgotten too, because another plugin can have its ID by now.
func (s *Store) AddPluginRun(ctx context.Context, v domain.PluginRun, newest int) error {
	return s.Tx(ctx, func(ctx context.Context) error {
		// Held until the end, so that two replicas don't each miss what the other one adds.
		installed := `SELECT sha256, created_at FROM plugins WHERE id = ?`
		if s.Replicated() {
			installed += ` FOR NO KEY UPDATE`
		}
		now, err := one(ctx, s, func(r scanner) (p domain.InstalledPlugin, err error) {
			return p, r.Scan(&p.SHA256, timeCol{&p.CreatedAt})
		}, installed, v.PluginID)
		if errors.Is(err, domain.ErrNotFound) || err == nil && now.Revision() != v.Revision {
			return nil
		} else if err != nil {
			return err
		}
		if _, err := s.exec(ctx, `INSERT INTO plugin_runs (plugin_id, version, sha256, kind, function, crashed, text_enc, at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			v.PluginID, v.Version, v.SHA256, v.Kind, v.Function, v.Crashed, v.TextEnc, ms(v.At)); err != nil {
			return err
		}
		_, err = s.exec(ctx, `DELETE FROM plugin_runs WHERE plugin_id = ? AND id NOT IN (SELECT id FROM plugin_runs WHERE plugin_id = ? ORDER BY id DESC LIMIT ?)`,
			v.PluginID, v.PluginID, newest)
		return err
	})
}

// PluginRuns lists what's noted of a plugin's runs, with the newest first.
func (s *Store) PluginRuns(ctx context.Context, pluginID string) ([]domain.PluginRun, error) {
	return all(ctx, s, func(r scanner) (v domain.PluginRun, err error) {
		err = r.Scan(&v.ID, &v.PluginID, &v.Version, &v.SHA256, &v.Kind, &v.Function, &v.Crashed, &v.TextEnc, timeCol{&v.At})
		return v, err
	}, `SELECT id, plugin_id, version, sha256, kind, function, crashed, text_enc, at FROM plugin_runs WHERE plugin_id = ? ORDER BY id DESC`, pluginID)
}

// PluginCrashes says when each plugin's code last stopped with a mistake, in the file that's installed.
func (s *Store) PluginCrashes(ctx context.Context) (map[string]time.Time, error) {
	type row struct {
		id string
		at time.Time
	}
	rows, err := all(ctx, s, func(r scanner) (v row, err error) { err = r.Scan(&v.id, timeCol{&v.at}); return v, err },
		`SELECT r.plugin_id, MAX(r.at) FROM plugin_runs r JOIN plugins p ON p.id = r.plugin_id AND p.sha256 = r.sha256 WHERE r.crashed GROUP BY r.plugin_id`)
	last := map[string]time.Time{}
	for _, v := range rows {
		last[v.id] = v.at
	}
	return last, err
}

func (s *Store) PutRemovedPlugin(ctx context.Context, v domain.RemovedPlugin) error {
	_, err := s.exec(ctx, `INSERT INTO plugins_removed (plugin_id, sha256, version, grant_enc, removed_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (plugin_id, sha256) DO UPDATE SET version = excluded.version, grant_enc = excluded.grant_enc, removed_at = excluded.removed_at`,
		v.PluginID, v.SHA256, v.Version, v.GrantEnc, ms(v.RemovedAt))
	return err
}

// RemovedPlugins lists the files with this ID that were removed while something still used them, with the last
// one first.
func (s *Store) RemovedPlugins(ctx context.Context, pluginID string) ([]domain.RemovedPlugin, error) {
	return all(ctx, s, func(r scanner) (v domain.RemovedPlugin, err error) {
		err = r.Scan(&v.PluginID, &v.SHA256, &v.Version, &v.GrantEnc, timeCol{&v.RemovedAt})
		return v, err
	}, `SELECT plugin_id, sha256, version, grant_enc, removed_at FROM plugins_removed WHERE plugin_id = ? ORDER BY removed_at DESC, sha256`, pluginID)
}

func (s *Store) ForgetRemovedPlugins(ctx context.Context, pluginID string) error {
	_, err := s.exec(ctx, `DELETE FROM plugins_removed WHERE plugin_id = ?`, pluginID)
	return err
}

// SetReplicaLocks notes whether a replica can lock a plugin's process.
func (s *Store) SetReplicaLocks(ctx context.Context, replicaID string, can bool) error {
	_, err := s.exec(ctx, `UPDATE replicas SET cannot_lock = ? WHERE id = ?`, !can, replicaID)
	return err
}

// ReplicasWithoutLock counts the live replicas, and those that can't lock a plugin's process.
func (s *Store) ReplicasWithoutLock(ctx context.Context) (without, live int, err error) {
	type row struct{ without, live int }
	v, err := one(ctx, s, func(r scanner) (v row, err error) { err = r.Scan(&v.without, &v.live); return v, err },
		`SELECT COALESCE(SUM(CASE WHEN cannot_lock THEN 1 ELSE 0 END), 0), COUNT(*) FROM replicas WHERE last_seen_at >= ?`, ms(s.clock.Now().Add(-replicaAlive)))
	return v.without, v.live, err
}
