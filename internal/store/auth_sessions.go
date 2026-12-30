package store

import (
	"context"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

const sessionCols = "id, token_hash, user_id, user_agent, created_at, last_seen_at, expires_at, warned_at, signed_in_at"

func scanSession(r scanner) (v domain.Session, err error) {
	err = r.Scan(&v.ID, &v.TokenHash, &v.UserID, &v.UserAgent, timeCol{&v.CreatedAt}, timeCol{&v.LastSeenAt}, timeCol{&v.ExpiresAt}, timePtrCol{&v.WarnedAt}, timeCol{&v.SignedInAt})
	return v, err
}

func (s *Store) InsertSession(ctx context.Context, v domain.Session) error {
	_, err := s.exec(ctx, `INSERT INTO sessions (`+sessionCols+`) VALUES (?,?,?,?,?,?,?,?,?)`,
		v.ID, v.TokenHash, v.UserID, v.UserAgent, ms(v.CreatedAt), ms(v.LastSeenAt), ms(v.ExpiresAt), msPtr(v.WarnedAt), ms(v.SignedInAt))
	return err
}

func (s *Store) SessionByHash(ctx context.Context, hash string) (domain.Session, error) {
	return one(ctx, s, scanSession, "SELECT "+sessionCols+" FROM sessions WHERE token_hash = ?", hash)
}

func (s *Store) ActiveSessions(ctx context.Context, userID string, now time.Time) ([]domain.Session, error) {
	return all(ctx, s, scanSession, "SELECT "+sessionCols+" FROM sessions WHERE user_id = ? AND expires_at > ? ORDER BY last_seen_at DESC, id DESC", userID, ms(now))
}

func (s *Store) TouchSession(ctx context.Context, v domain.Session, now, expires time.Time) error {
	_, err := s.exec(ctx, `UPDATE sessions SET last_seen_at = ?, expires_at = ?
 WHERE id = ? AND last_seen_at = ? AND expires_at > ?`, ms(now), ms(expires), v.ID, ms(v.LastSeenAt), ms(now))
	return err
}

func (s *Store) DeleteSession(ctx context.Context, userID, sessionID string) (string, error) {
	return one(ctx, s, func(r scanner) (string, error) {
		var owner string
		err := r.Scan(&owner)
		return owner, err
	}, `DELETE FROM sessions WHERE id = ? AND (user_id = ? OR ? = '') RETURNING user_id`, sessionID, userID, userID)
}

func (s *Store) DeleteOtherSessions(ctx context.Context, userID, except string) error {
	_, err := s.exec(ctx, "DELETE FROM sessions WHERE user_id = ? AND id <> ?", userID, except)
	return err
}

func (s *Store) PruneAuth(ctx context.Context, now time.Time) error {
	if _, err := s.exec(ctx, "DELETE FROM sessions WHERE expires_at <= ?", ms(now)); err != nil {
		return err
	}
	if _, err := s.exec(ctx, "DELETE FROM passkey_requests WHERE expires_at <= ?", ms(now)); err != nil {
		return err
	}
	// What says that an address changed stays, or it would be told again at the next start.
	if _, err := s.exec(ctx, "DELETE FROM account_notices WHERE sent_at <= ? AND id NOT LIKE 'moved:%'", ms(now.AddDate(0, 0, -30))); err != nil {
		return err
	}
	_, err := s.exec(ctx, "DELETE FROM leases WHERE (name LIKE 'oidc:%' OR name LIKE 'passkey:%') AND expires_at <= ?", ms(now))
	return err
}

func (s *Store) CheckSession(ctx context.Context, userID, sessionID string, now time.Time) error {
	ok, err := one(ctx, s, scanBool, "SELECT EXISTS (SELECT 1 FROM sessions WHERE id = ? AND user_id = ? AND expires_at > ?)", sessionID, userID, ms(now))
	if err != nil {
		return err
	}
	if !ok {
		return domain.ErrForbidden
	}
	return nil
}
