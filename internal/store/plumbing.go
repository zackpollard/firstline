package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

// Events ----------------------------------------------------------------------

// AppendEvent adds to the outbox. Inside a Tx the event is written just before commit.
func (s *Store) AppendEvent(ctx context.Context, e domain.Event) error {
	if e.CreatedAt.IsZero() {
		e.CreatedAt = s.clock.Now()
	}
	if len(e.Data) == 0 {
		e.Data = json.RawMessage(`{}`)
	}
	if state, ok := ctx.Value(txKey{}).(*txState); ok {
		state.events = append(state.events, e)
		return nil
	}
	return s.Tx(ctx, func(ctx context.Context) error { return s.AppendEvent(ctx, e) })
}

// flushEvents writes queued events last, so the lock that keeps them in order is
// held only for the commit itself.
func (s *Store) flushEvents(ctx context.Context, state *txState) error {
	if len(state.events) == 0 {
		return nil
	}
	if s.dialect == dialectPostgres {
		// Sequence numbers are handed out before commit. Holding this lock until
		// commit makes them visible in order, so a reader that has seen N never
		// finds a smaller one later.
		if _, err := state.tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(4602542)`); err != nil {
			return err
		}
	}
	for _, e := range state.events {
		if _, err := s.exec(ctx, `INSERT INTO events (type, incident_id, object_id, data, created_at) VALUES (?, ?, ?, ?, ?)`,
			e.Type, e.IncidentID, e.ObjectID, string(e.Data), ms(e.CreatedAt)); err != nil {
			return err
		}
	}
	return nil
}

func scanEvent(r scanner) (domain.Event, error) {
	var e domain.Event
	var data string
	err := r.Scan(&e.Seq, &e.Type, &e.IncidentID, &e.ObjectID, &data, timeCol{&e.CreatedAt})
	e.Data = json.RawMessage(data)
	return e, err
}

// EventsAfter returns up to limit events following seq, oldest first.
func (s *Store) EventsAfter(ctx context.Context, seq int64, limit int) ([]domain.Event, error) {
	return all(ctx, s, scanEvent, `SELECT seq, type, incident_id, object_id, data, created_at FROM events WHERE seq > ? ORDER BY seq LIMIT ?`, seq, limit)
}

// LastEventSeq is the newest sequence number, or 0.
func (s *Store) LastEventSeq(ctx context.Context) (int64, error) {
	return one(ctx, s, func(r scanner) (seq int64, err error) { err = r.Scan(&seq); return }, `SELECT COALESCE(MAX(seq), 0) FROM events`)
}

// FirstEventSeq is the oldest sequence number still kept, or 0.
func (s *Store) FirstEventSeq(ctx context.Context) (int64, error) {
	return one(ctx, s, func(r scanner) (seq int64, err error) { err = r.Scan(&seq); return }, `SELECT COALESCE(MIN(seq), 0) FROM events`)
}

// PruneEvents removes events older than before, always keeping the newest one.
func (s *Store) PruneEvents(ctx context.Context, before time.Time) (int64, error) {
	return s.exec(ctx, `DELETE FROM events WHERE created_at < ? AND seq < (SELECT MAX(seq) FROM events)`, ms(before))
}

// Cursor is how far a durable reader of events got.
type Cursor struct {
	Seq         int64
	UpdatedAt   time.Time
	AttemptedAt *time.Time
	LastError   string
}

// Cursor returns a reader's position, and false when it has none yet.
func (s *Store) Cursor(ctx context.Context, name string) (Cursor, bool, error) {
	c, err := one(ctx, s, func(r scanner) (c Cursor, err error) {
		err = r.Scan(&c.Seq, timeCol{&c.UpdatedAt}, timePtrCol{&c.AttemptedAt}, &c.LastError)
		return c, err
	}, `SELECT seq, updated_at, attempted_at, last_error FROM cursors WHERE name = ?`, name)
	if errors.Is(err, domain.ErrNotFound) {
		return c, false, nil
	}
	return c, err == nil, err
}

// AdvanceCursor records success up to seq. A cursor never moves backwards.
func (s *Store) AdvanceCursor(ctx context.Context, name string, seq int64) error {
	now := ms(s.clock.Now())
	_, err := s.exec(ctx, `INSERT INTO cursors (name, seq, updated_at, attempted_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (name) DO UPDATE SET seq = CASE WHEN excluded.seq > cursors.seq THEN excluded.seq ELSE cursors.seq END,
			updated_at = excluded.updated_at, attempted_at = excluded.attempted_at, last_error = ''`, name, seq, now, now)
	return err
}

// FailCursor records a failed attempt without moving the cursor.
func (s *Store) FailCursor(ctx context.Context, name, lastError string) error {
	now := ms(s.clock.Now())
	_, err := s.exec(ctx, `INSERT INTO cursors (name, seq, updated_at, attempted_at, last_error) VALUES (?, -1, ?, ?, ?)
		ON CONFLICT (name) DO UPDATE SET attempted_at = excluded.attempted_at, last_error = excluded.last_error`, name, now, now, lastError)
	return err
}

// Leases ----------------------------------------------------------------------

// AcquireLease takes or renews a lease. It returns the lease's term, which grows
// each time the holder changes, and whether holder has the lease now.
func (s *Store) AcquireLease(ctx context.Context, name, holder string, ttl time.Duration) (term int64, held bool, err error) {
	now := s.clock.Now()
	type lease struct {
		term   int64
		holder string
	}
	got, err := one(ctx, s, func(r scanner) (l lease, err error) {
		err = r.Scan(&l.term, &l.holder)
		return l, err
	}, `
		INSERT INTO leases (name, holder, term, expires_at) VALUES (?, ?, 1, ?)
		ON CONFLICT (name) DO UPDATE SET
			term = leases.term + CASE WHEN leases.holder = excluded.holder THEN 0 ELSE 1 END,
			holder = excluded.holder,
			expires_at = excluded.expires_at
		WHERE leases.holder = excluded.holder OR leases.expires_at < ?
		RETURNING term, holder`, name, holder, ms(now.Add(ttl)), ms(now))
	if errors.Is(err, domain.ErrNotFound) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, translate(err)
	}
	return got.term, got.holder == holder, nil
}

// ReleaseLease gives a lease up early.
func (s *Store) ReleaseLease(ctx context.Context, name, holder string) error {
	_, err := s.exec(ctx, `UPDATE leases SET expires_at = 0 WHERE name = ? AND holder = ?`, name, holder)
	return err
}

// LeaseHolder returns who holds a lease now, or "".
func (s *Store) LeaseHolder(ctx context.Context, name string) (string, error) {
	v, err := one(ctx, s, func(r scanner) (v string, err error) { err = r.Scan(&v); return },
		`SELECT holder FROM leases WHERE name = ? AND expires_at >= ?`, name, ms(s.clock.Now()))
	if errors.Is(err, domain.ErrNotFound) {
		return "", nil
	}
	return v, err
}

// Replicas --------------------------------------------------------------------

func (s *Store) TouchReplica(ctx context.Context, replicaID, version string) error {
	now := ms(s.clock.Now())
	_, err := s.exec(ctx, `INSERT INTO replicas (id, version, started_at, last_seen_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET version = excluded.version, last_seen_at = excluded.last_seen_at`, replicaID, version, now, now)
	return err
}

// LiveReplicas returns the IDs of replicas seen since a time.
func (s *Store) LiveReplicas(ctx context.Context, since time.Time) ([]string, error) {
	return all(ctx, s, func(r scanner) (v string, err error) { err = r.Scan(&v); return }, `SELECT id FROM replicas WHERE last_seen_at >= ? ORDER BY id`, ms(since))
}

// SameVersion reports whether all live replicas run the same version. During an upgrade the one that
// leads may not know yet what a newer one writes.
func (s *Store) SameVersion(ctx context.Context) (bool, error) {
	return one(ctx, s, scanBool, `SELECT COUNT(DISTINCT version) <= 1 FROM replicas WHERE last_seen_at >= ?`, ms(s.clock.Now().Add(-replicaAlive)))
}

func (s *Store) RemoveReplica(ctx context.Context, replicaID string) error {
	_, err := s.exec(ctx, `DELETE FROM replicas WHERE id = ?`, replicaID)
	return err
}

// Settings and secrets --------------------------------------------------------

// Setting returns the stored JSON for a key, or nil.
func (s *Store) Setting(ctx context.Context, key string) (value json.RawMessage, managed bool, err error) {
	type row struct {
		value   string
		managed bool
	}
	r, err := one(ctx, s, func(r scanner) (v row, err error) { err = r.Scan(&v.value, &v.managed); return },
		`SELECT value, managed FROM settings WHERE key = ?`, key)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, false, nil
	}
	return json.RawMessage(r.value), r.managed, err
}

// ManagedSettings lists the keys that config files own.
func (s *Store) ManagedSettings(ctx context.Context) ([]string, error) {
	return all(ctx, s, scanString, `SELECT key FROM settings WHERE managed ORDER BY key`)
}

func (s *Store) PutSetting(ctx context.Context, key string, value any, managed bool) error {
	_, err := s.exec(ctx, `INSERT INTO settings (key, value, managed, updated_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value, managed = excluded.managed, updated_at = excluded.updated_at`,
		key, asJSON(value), managed, ms(s.clock.Now()))
	return err
}

// SealedSecret returns a stored secret still sealed, or "".
func (s *Store) SealedSecret(ctx context.Context, key string) (string, error) {
	v, err := one(ctx, s, func(r scanner) (v string, err error) { err = r.Scan(&v); return }, `SELECT value_enc FROM secrets WHERE key = ?`, key)
	if errors.Is(err, domain.ErrNotFound) {
		return "", nil
	}
	return v, err
}

func (s *Store) PutSealedSecret(ctx context.Context, key, sealed string) error {
	_, err := s.exec(ctx, `INSERT INTO secrets (key, value_enc, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (key) DO UPDATE SET value_enc = excluded.value_enc, updated_at = excluded.updated_at`, key, sealed, ms(s.clock.Now()))
	return err
}

// EnsureSealedSecret stores a secret only if there is none, and returns the one that's stored.
func (s *Store) EnsureSealedSecret(ctx context.Context, key, sealed string) (string, error) {
	if _, err := s.exec(ctx, `INSERT INTO secrets (key, value_enc, updated_at) VALUES (?, ?, ?) ON CONFLICT (key) DO NOTHING`, key, sealed, ms(s.clock.Now())); err != nil {
		return "", err
	}
	return s.SealedSecret(ctx, key)
}

func (s *Store) DeleteSecret(ctx context.Context, key string) error {
	_, err := s.exec(ctx, `DELETE FROM secrets WHERE key = ?`, key)
	return err
}

// SecretNames lists which secrets are set, never their values.
func (s *Store) SecretNames(ctx context.Context) ([]string, error) {
	return all(ctx, s, func(r scanner) (v string, err error) { err = r.Scan(&v); return }, `SELECT key FROM secrets ORDER BY key`)
}

// Audit -----------------------------------------------------------------------

// AppendAudit records who did what. objectName is what people call the object at that
// moment, which is all that's left of it once it's deleted. Some things have no name.
func (s *Store) AppendAudit(ctx context.Context, by domain.Actor, action, objectKind, objectID, objectName string, data any) error {
	if data == nil {
		data = map[string]any{}
	}
	_, err := s.exec(ctx, `INSERT INTO audit (id, actor_kind, actor_id, action, object_kind, object_id, object_name, data, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id.New("aud"), string(by.Kind), by.ID, action, objectKind, objectID, objectName, asJSON(data), ms(s.clock.Now()))
	return err
}

// Audit returns entries before a sequence number, newest first. Zero starts at the newest.
func (s *Store) Audit(ctx context.Context, beforeSeq int64, limit int) ([]domain.AuditEntry, error) {
	if beforeSeq <= 0 {
		beforeSeq = 1 << 62
	}
	return all(ctx, s, func(r scanner) (domain.AuditEntry, error) {
		var a domain.AuditEntry
		var data string
		err := r.Scan(&a.Seq, &a.ID, &a.Actor.Kind, &a.Actor.ID, &a.Action, &a.ObjectKind, &a.ObjectID, &a.ObjectName, &data, timeCol{&a.CreatedAt})
		a.Data = json.RawMessage(data)
		return a, err
	}, `SELECT seq, id, actor_kind, actor_id, action, object_kind, object_id, object_name, data, created_at FROM audit WHERE seq < ? ORDER BY seq DESC LIMIT ?`, beforeSeq, limit)
}
