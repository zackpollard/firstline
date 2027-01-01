package store

import (
	"context"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

// LockConfigApply lets one apply run at a time. Like any edit it takes its other locks
// before it writes, which also keeps a check that's about to go from gaining history.
func (s *Store) LockConfigApply(ctx context.Context) error {
	if !s.Replicated() {
		return nil
	}
	if _, err := s.q(ctx).ExecContext(ctx, `SELECT pg_advisory_xact_lock(4602544)`); err != nil {
		return err
	}
	return s.LockForEdit(ctx)
}

// ConfigComponentHistory holds the component, so it can't gain history before the
// caller deletes it.
func (s *Store) ConfigComponentHistory(ctx context.Context, key string) (bool, error) {
	if _, err := all(ctx, s, scanString, `SELECT id FROM components WHERE id=?`+s.signalRowLock(), key); err != nil {
		return false, err
	}
	var history bool
	err := s.q(ctx).QueryRowContext(ctx, s.rebind(`SELECT EXISTS(SELECT 1 FROM incident_components WHERE component_id=?)
 OR EXISTS(SELECT 1 FROM status_intervals WHERE component_id=? AND ended_at IS NOT NULL)
 OR EXISTS(SELECT 1 FROM maintenance_components WHERE component_id=?)`), key, key, key).Scan(&history)
	return history, err
}

// ConfigSourceInIncidents reports whether any check of a source is part of an incident's record.
// Deleting it would take that away.
func (s *Store) ConfigSourceInIncidents(ctx context.Context, sourceID string) (bool, error) {
	return one(ctx, s, scanBool, `SELECT EXISTS(SELECT 1 FROM incident_checks ic JOIN checks c ON c.id=ic.check_id WHERE c.source_id=?)`, sourceID)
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

// ConfigPutMonitor saves a monitor and its check. The token is kept when hash is nil.
func (s *Store) ConfigPutMonitor(ctx context.Context, m domain.Monitor, c domain.Check, hash *string) error {
	// Slugs that change places in one apply mustn't clash on the way. The other one gets its new
	// slug when its turn comes.
	if _, err := s.exec(ctx, `UPDATE monitors SET slug=NULL WHERE slug=? AND id<>? AND managed`, m.Slug, m.ID); err != nil {
		return err
	}
	if m.ID == "" {
		if err := s.EnsureBuiltinSource(ctx); err != nil {
			return err
		}
		m.ID, m.CreatedAt = id.New("mon"), m.UpdatedAt
		c.SourceID, c.ExternalKey = domain.BuiltinSourceID, m.ID
		if err := s.CreateCheck(ctx, &c); err != nil {
			return err
		}
		m.CheckID = c.ID
		return s.CreateMonitor(ctx, m, hash)
	}
	if err := s.ForgetPluginItem(ctx, "monitor", m.ID); err != nil {
		return err
	}
	if err := s.ConfigureCheck(ctx, &c); err != nil {
		return err
	}
	if err := s.UpdateMonitor(ctx, m); err != nil {
		return err
	}
	return s.execOne(ctx, `UPDATE monitors SET token_hash=COALESCE(?,token_hash),token_hint=?,managed=? WHERE id=?`, hash, m.TokenHint, m.Managed, m.ID)
}

func (s *Store) ConfigReleaseMonitor(ctx context.Context, m domain.Monitor) error {
	if err := s.execOne(ctx, `UPDATE checks SET managed=FALSE,configured=TRUE WHERE id=?`, m.CheckID); err != nil {
		return err
	}
	return s.execOne(ctx, `UPDATE monitors SET managed=FALSE WHERE id=?`, m.ID)
}

func (s *Store) ReleasePingKey(ctx context.Context) error {
	return s.execOne(ctx, `UPDATE settings SET managed=FALSE WHERE key=?`, PingKeySetting)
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
	return s.execOne(ctx, `UPDATE users SET name=?,role=?,timezone=?,hours=?,disabled=?,managed=?,managed_fields=?,updated_at=? WHERE id=?`,
		u.Name, u.Role, u.Timezone, asJSON(u.Hours), u.Disabled, u.Managed, asJSON(u.ManagedFields), ms(s.clock.Now()), u.ID)
}
