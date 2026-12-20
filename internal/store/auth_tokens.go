package store

import (
	"context"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

const apiTokenCols = "id, name, token_hash, hint, scope, created_by, created_at, expires_at, last_used_at"

func scanAPIToken(r scanner) (v domain.APIToken, err error) {
	err = r.Scan(&v.ID, &v.Name, &v.TokenHash, &v.Hint, &v.Scope, &v.CreatedBy, timeCol{&v.CreatedAt}, timePtrCol{&v.ExpiresAt}, timePtrCol{&v.LastUsedAt})
	return v, err
}

func (s *Store) InsertAPIToken(ctx context.Context, v domain.APIToken) error {
	_, err := s.exec(ctx, `INSERT INTO api_tokens (`+apiTokenCols+`) VALUES (?,?,?,?,?,?,?,?,NULL)`,
		v.ID, v.Name, v.TokenHash, v.Hint, v.Scope, v.CreatedBy, ms(v.CreatedAt), msPtr(v.ExpiresAt))
	return err
}

func (s *Store) APITokenByHash(ctx context.Context, hash string) (domain.APIToken, error) {
	return one(ctx, s, scanAPIToken, "SELECT "+apiTokenCols+" FROM api_tokens WHERE token_hash = ?", hash)
}

func (s *Store) APITokens(ctx context.Context) ([]domain.APIToken, error) {
	return all(ctx, s, scanAPIToken, "SELECT "+apiTokenCols+" FROM api_tokens ORDER BY created_at DESC, id DESC")
}

func (s *Store) TouchAPIToken(ctx context.Context, tokenID string, now time.Time) error {
	_, err := s.exec(ctx, `UPDATE api_tokens SET last_used_at = ? WHERE id = ? AND (last_used_at IS NULL OR last_used_at <= ?)`,
		ms(now), tokenID, ms(now.Add(-time.Minute)))
	return err
}

// DeleteAPIToken returns the name of the token it deleted.
func (s *Store) DeleteAPIToken(ctx context.Context, tokenID string) (string, error) {
	return one(ctx, s, scanString, "DELETE FROM api_tokens WHERE id = ? RETURNING name", tokenID)
}
