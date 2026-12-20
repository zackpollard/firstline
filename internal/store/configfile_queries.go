package store

import (
	"context"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

func (s *Store) LockConfigApply(ctx context.Context) error {
	if !s.Replicated() {
		return nil
	}
	_, err := s.q(ctx).ExecContext(ctx, `SELECT pg_advisory_xact_lock(4602544)`)
	return err
}

func (s *Store) ConfigComponentHistory(ctx context.Context, key string) (bool, error) {
	var history bool
	err := s.q(ctx).QueryRowContext(ctx, s.rebind(`SELECT EXISTS(SELECT 1 FROM incident_components WHERE component_id=?)
 OR EXISTS(SELECT 1 FROM status_intervals WHERE component_id=? AND ended_at IS NOT NULL)
 OR EXISTS(SELECT 1 FROM maintenance_components WHERE component_id=?)`), key, key, key).Scan(&history)
	return history, err
}

func (s *Store) ConfigRemoveSetting(ctx context.Context, key string) error {
	return s.execOne(ctx, `DELETE FROM settings WHERE key=? AND managed=TRUE`, key)
}

func (s *Store) ConfigSource(ctx context.Context, v domain.Source, hash string) error {
	if err := s.UpdateSource(ctx, &v); err != nil {
		return err
	}
	if err := s.RotateSourceToken(ctx, v.ID, hash, v.TokenHint); err != nil {
		return err
	}
	if !v.Enabled {
		_, err := s.exec(ctx, `UPDATE checks SET state='unknown',state_since=?,bad_since=NULL WHERE source_id=? AND state<>'unknown'`, ms(s.clock.Now()), v.ID)
		return err
	}
	return nil
}

func (s *Store) ConfigTokenHashes(ctx context.Context) (map[string]string, error) {
	pairs, err := all(ctx, s, scanPair, `SELECT id,token_hash FROM sources UNION ALL SELECT id,token_hash FROM monitors WHERE token_hash IS NOT NULL`)
	out := map[string]string{}
	for _, pair := range pairs {
		out[pair[0]] = pair[1]
	}
	return out, err
}

func (s *Store) ConfigMonitors(ctx context.Context) ([]domain.Monitor, error) {
	return all(ctx, s, func(r scanner) (m domain.Monitor, err error) {
		err = r.Scan(&m.ID, &m.Kind, &m.Name, &m.CheckID, jsonCol{&m.Config}, &m.IntervalSeconds, &m.TimeoutSeconds, &m.FailuresToFire, &m.TokenHint, &m.Enabled, &m.Managed)
		return
	}, `SELECT id,kind,name,check_id,config,interval_seconds,timeout_seconds,failures_to_fire,token_hint,enabled,managed FROM monitors ORDER BY name`)
}

func (s *Store) ConfigPutMonitor(ctx context.Context, m domain.Monitor, c domain.Check, token string, now time.Time) error {
	var hash *string
	if token != "" {
		v := id.Hash(token)
		hash = &v
	}
	if m.ID == "" {
		m.ID = id.New("mon")
		c.ExternalKey = m.ID
		c.SourceID = domain.BuiltinSourceID
		if _, err := s.exec(ctx, `INSERT INTO sources(id,kind,name,token_hash,created_at,updated_at) VALUES(?,'builtin','Built-in monitors',?,?,?) ON CONFLICT(id) DO NOTHING`, c.SourceID, id.Hash(id.Token("")), ms(now), ms(now)); err != nil {
			return err
		}
		if err := s.CreateCheck(ctx, &c); err != nil {
			return err
		}
	} else {
		if err := s.ConfigureCheck(ctx, &c); err != nil {
			return err
		}
		if !m.Enabled {
			if err := s.MarkCheckUnknown(ctx, c.ID, now); err != nil {
				return err
			}
		}
	}
	next := now
	if m.Kind == domain.MonitorHeartbeat {
		// Give the next ping a full interval. Being due now would mean being overdue.
		next = now.Add(time.Duration(m.IntervalSeconds+m.Config.HeartbeatGrace) * time.Second)
	}
	_, err := s.exec(ctx, `INSERT INTO monitors (id,kind,name,check_id,config,interval_seconds,timeout_seconds,failures_to_fire,token_hash,token_hint,enabled,managed,next_run_at,created_at,updated_at)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET config=excluded.config,interval_seconds=excluded.interval_seconds,
 timeout_seconds=excluded.timeout_seconds,failures_to_fire=excluded.failures_to_fire,token_hash=excluded.token_hash,token_hint=excluded.token_hint,
 enabled=excluded.enabled,managed=excluded.managed,next_run_at=excluded.next_run_at,updated_at=excluded.updated_at`,
		m.ID, m.Kind, m.Name, c.ID, asJSON(m.Config), m.IntervalSeconds, m.TimeoutSeconds, m.FailuresToFire, hash, m.TokenHint, m.Enabled, m.Managed, ms(next), ms(now), ms(now))
	return err
}

func (s *Store) ConfigReleaseMonitor(ctx context.Context, m domain.Monitor) error {
	if err := s.execOne(ctx, `UPDATE checks SET managed=FALSE,configured=TRUE WHERE id=?`, m.CheckID); err != nil {
		return err
	}
	return s.execOne(ctx, `UPDATE monitors SET managed=FALSE WHERE id=?`, m.ID)
}

// Release only ownership. Other components removed in the same apply may
// already have taken their dependency edges with them.
func (s *Store) ConfigReleaseComponent(ctx context.Context, key string) error {
	return s.execOne(ctx, `UPDATE components SET managed=FALSE,updated_at=? WHERE id=?`, ms(s.clock.Now()), key)
}

// A profile apply must not write back stale password or SSO fields.
func (s *Store) ConfigUser(ctx context.Context, u *domain.User) error {
	if u.ID == "" {
		return s.PutUser(ctx, u)
	}
	return s.execOne(ctx, `UPDATE users SET name=?,role=?,timezone=?,hours=?,disabled=?,managed=?,updated_at=? WHERE id=?`,
		u.Name, u.Role, u.Timezone, asJSON(u.Hours), u.Disabled, u.Managed, ms(s.clock.Now()), u.ID)
}
