package store

import (
	"context"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

// PlanNightTest sends a test through a channel later, and with nil it doesn't after all.
func (s *Store) PlanNightTest(ctx context.Context, channelID string, at *time.Time) error {
	return s.execOne(ctx, `UPDATE channels SET night_test_at=? WHERE id=?`, msPtr(at), channelID)
}

// NightTests returns the channels with a test to come, the next one first.
func (s *Store) NightTests(ctx context.Context) ([]domain.Channel, error) {
	return all(ctx, s, scanChannel, `SELECT `+channelCols+` FROM channels WHERE night_test_at IS NOT NULL ORDER BY night_test_at,id`)
}

// EndNightTest forgets a test that's over, but not one that was asked for since.
func (s *Store) EndNightTest(ctx context.Context, c domain.Channel) error {
	_, err := s.exec(ctx, `UPDATE channels SET night_test_at=NULL WHERE id=? AND night_test_at=?`, c.ID, msPtr(c.NightTestAt))
	return err
}

// SessionsEnding returns the sign-ins of people who can sign in that end before a time.
func (s *Store) SessionsEnding(ctx context.Context, now, before time.Time) ([]domain.Session, error) {
	return all(ctx, s, scanSession, `SELECT `+sessionCols+` FROM sessions WHERE expires_at>? AND expires_at<=?
 AND user_id IN (SELECT id FROM users WHERE NOT disabled) ORDER BY expires_at,id`, ms(now), ms(before))
}

// WarnSession notes that somebody is being told, and returns false if they already were.
func (s *Store) WarnSession(ctx context.Context, v domain.Session, now time.Time) (bool, error) {
	var before int64
	if v.WarnedAt != nil {
		before = ms(*v.WarnedAt)
	}
	n, err := s.exec(ctx, `UPDATE sessions SET warned_at=? WHERE id=? AND COALESCE(warned_at,0)=?`, ms(now), v.ID, before)
	return n > 0, err
}

// UnwarnSession takes that back, because nothing could be sent.
func (s *Store) UnwarnSession(ctx context.Context, v domain.Session, warned time.Time) error {
	_, err := s.exec(ctx, `UPDATE sessions SET warned_at=? WHERE id=? AND warned_at=?`, msPtr(v.WarnedAt), v.ID, ms(warned))
	return err
}

const noticeCols = "id, user_id, title, body, created_at"

func scanNotice(r scanner) (v domain.AccountNotice, err error) {
	err = r.Scan(&v.ID, &v.UserID, &v.Title, &v.Body, timeCol{&v.CreatedAt})
	return v, err
}

// InsertAccountNotice leaves something to tell somebody. One with the same ID is told only once.
func (s *Store) InsertAccountNotice(ctx context.Context, v domain.AccountNotice) error {
	_, err := s.exec(ctx, `INSERT INTO account_notices (`+noticeCols+`) VALUES (?,?,?,?,?) ON CONFLICT (id) DO NOTHING`,
		v.ID, v.UserID, v.Title, v.Body, ms(v.CreatedAt))
	return err
}

// AccountNotices returns what nobody was told yet, the oldest first.
func (s *Store) AccountNotices(ctx context.Context) ([]domain.AccountNotice, error) {
	return all(ctx, s, scanNotice, `SELECT `+noticeCols+` FROM account_notices WHERE sent_at IS NULL ORDER BY created_at,id`)
}

// EndAccountNotice notes that somebody was told, or can't be.
func (s *Store) EndAccountNotice(ctx context.Context, id string, now time.Time) error {
	_, err := s.exec(ctx, `UPDATE account_notices SET sent_at=? WHERE id=?`, ms(now), id)
	return err
}

// ForgetMoves has somebody hear again when Firstline's address changes, because it's one again where they
// have a passkey.
func (s *Store) ForgetMoves(ctx context.Context, userID string) error {
	_, err := s.exec(ctx, `DELETE FROM account_notices WHERE user_id=? AND id LIKE 'moved:%'`, userID)
	return err
}
