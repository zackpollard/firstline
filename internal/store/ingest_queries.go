package store

import (
	"context"
	"errors"

	"github.com/zackpollard/firstline/internal/domain"
)

// EnsureBuiltinSource is safe when replicas start together. The empty hash
// cannot match a SHA-256 digest.
func (s *Store) EnsureBuiltinSource(ctx context.Context) error {
	now := ms(s.clock.Now())
	_, err := s.exec(ctx, `INSERT INTO sources (id,kind,name,token_hash,created_at,updated_at)
 VALUES (?,?,'Built-in monitors','',?,?) ON CONFLICT (id) DO NOTHING`, domain.BuiltinSourceID, domain.SourceBuiltin, now, now)
	return err
}

// signalRowLock leaves foreign key checks alone. FOR UPDATE would block them, and
// resolving an incident needs one on the source of a check it already holds.
func (s *Store) signalRowLock() string {
	if s.dialect == dialectPostgres {
		return " FOR NO KEY UPDATE"
	}
	return ""
}

// LockSource serializes first observations with one another and with disable
// and deletion. SQLite already holds the write lock when the transaction starts.
func (s *Store) LockSource(ctx context.Context, sourceID string) (domain.Source, error) {
	return one(ctx, s, scanSource, `SELECT `+sourceCols+` FROM sources WHERE id = ?`+s.signalRowLock(), sourceID)
}

// LockSourceToDelete also waits for whatever is about to refer to the source, such
// as a new check rule. Deleting needs that stronger lock, and raising it later can
// deadlock.
func (s *Store) LockSourceToDelete(ctx context.Context, sourceID string) (domain.Source, error) {
	query := `SELECT ` + sourceCols + ` FROM sources WHERE id = ?`
	if s.dialect == dialectPostgres {
		query += " FOR UPDATE"
	}
	return one(ctx, s, scanSource, query, sourceID)
}

func (s *Store) LockSourceByHash(ctx context.Context, hash string) (domain.Source, error) {
	return one(ctx, s, scanSource, `SELECT `+sourceCols+` FROM sources WHERE token_hash = ?`+s.signalRowLock(), hash)
}

// LockSourceChecks holds a source's checks, or only those with the given keys, in
// ID order. Every transaction that changes several checks locks them in that
// order, or two of them can deadlock. Too many keys for one statement lock them all.
func (s *Store) LockSourceChecks(ctx context.Context, sourceID string, keys ...string) ([]domain.Check, error) {
	query, args := `SELECT `+checkCols+` FROM checks WHERE source_id = ?`, []any{sourceID}
	if len(keys) > 0 && len(keys) <= 1000 {
		list, a := in(keys)
		query, args = query+` AND external_key IN `+list, append(args, a...)
	}
	return all(ctx, s, scanCheck, query+` ORDER BY id`+s.signalRowLock(), args...)
}

func (s *Store) LockRuleChecks(ctx context.Context) ([]domain.Check, error) {
	// Wait for in-flight check creation before taking the list to remap.
	if _, err := all(ctx, s, scanString, `SELECT id FROM sources ORDER BY id`+s.signalRowLock()); err != nil {
		return nil, err
	}
	return all(ctx, s, scanCheck, `SELECT `+checkCols+` FROM checks WHERE NOT managed AND NOT configured ORDER BY id`+s.signalRowLock())
}

// LatestAlertIdentity also returns the row ID so a transition back to a
// previously seen state can be distinguished without an external timestamp.
func (s *Store) LatestAlertIdentity(ctx context.Context, checkID string) (domain.Alert, error) {
	a, err := one(ctx, s, func(r scanner) (a domain.Alert, err error) {
		err = r.Scan(&a.ID, &a.IdempotencyKey, &a.State)
		return
	}, `SELECT id,idempotency_key,state FROM alerts WHERE check_id = ? ORDER BY occurred_at DESC,id DESC LIMIT 1`, checkID)
	if errors.Is(err, domain.ErrNotFound) {
		return a, nil
	}
	return a, err
}
