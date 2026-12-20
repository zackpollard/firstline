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

func (s *Store) signalRowLock() string {
	if s.dialect == dialectPostgres {
		return " FOR UPDATE"
	}
	return ""
}

// LockSource serializes first observations with one another and with disable
// and deletion. SQLite already holds the write lock when the transaction starts.
func (s *Store) LockSource(ctx context.Context, sourceID string) (domain.Source, error) {
	return one(ctx, s, scanSource, `SELECT `+sourceCols+` FROM sources WHERE id = ?`+s.signalRowLock(), sourceID)
}

func (s *Store) LockSourceByHash(ctx context.Context, hash string) (domain.Source, error) {
	return one(ctx, s, scanSource, `SELECT `+sourceCols+` FROM sources WHERE token_hash = ?`+s.signalRowLock(), hash)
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
