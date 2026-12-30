package store

import (
	"context"
	"encoding/base64"
	"fmt"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

const passkeyCols = "id, user_id, credential, public_key, domain, name, synced, created_at, last_used_at, phone_used_at"

func scanPasskey(r scanner) (k domain.Passkey, err error) {
	err = r.Scan(&k.ID, &k.UserID, bytesCol{&k.Credential}, bytesCol{&k.PublicKey}, &k.Domain, &k.Name, &k.Synced,
		timeCol{&k.CreatedAt}, timePtrCol{&k.LastUsedAt}, timePtrCol{&k.PhoneUsedAt})
	return k, err
}

// bytesCol scans a TEXT column with bytes in base64url.
type bytesCol struct{ b *[]byte }

func (c bytesCol) Scan(src any) (err error) {
	text, ok := src.(string)
	if !ok {
		return fmt.Errorf("expected text, got %T", src)
	}
	*c.b, err = base64.RawURLEncoding.DecodeString(text)
	return err
}

func asText(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// Passkeys are the ones of a person, the oldest first.
func (s *Store) Passkeys(ctx context.Context, userID string) ([]domain.Passkey, error) {
	return all(ctx, s, scanPasskey, "SELECT "+passkeyCols+" FROM passkeys WHERE user_id = ? ORDER BY created_at, id", userID)
}

func (s *Store) PasskeyByCredential(ctx context.Context, credential []byte) (domain.Passkey, error) {
	return one(ctx, s, scanPasskey, "SELECT "+passkeyCols+" FROM passkeys WHERE credential = ?", asText(credential))
}

// CountPasskeys says how many each person has for this host name. Whoever has none isn't in it.
func (s *Store) CountPasskeys(ctx context.Context, host string) (map[string]int, error) {
	type count struct {
		user string
		n    int
	}
	rows, err := all(ctx, s, func(r scanner) (c count, err error) { err = r.Scan(&c.user, &c.n); return c, err },
		"SELECT user_id, COUNT(*) FROM passkeys WHERE domain = ? GROUP BY user_id", host)
	counts := make(map[string]int, len(rows))
	for _, c := range rows {
		counts[c.user] = c.n
	}
	return counts, err
}

func (s *Store) AnyPasskey(ctx context.Context, host string) (bool, error) {
	return one(ctx, s, scanBool, "SELECT EXISTS (SELECT 1 FROM passkeys WHERE domain = ?)", host)
}

func (s *Store) InsertPasskey(ctx context.Context, k domain.Passkey) error {
	_, err := s.exec(ctx, "INSERT INTO passkeys ("+passkeyCols+") VALUES (?,?,?,?,?,?,?,?,?,?)",
		k.ID, k.UserID, asText(k.Credential), asText(k.PublicKey), k.Domain, k.Name, k.Synced, ms(k.CreatedAt), msPtr(k.LastUsedAt), msPtr(k.PhoneUsedAt))
	return err
}

// UpdatePasskey saves its name and its use. Nothing else about a passkey ever changes.
func (s *Store) UpdatePasskey(ctx context.Context, k domain.Passkey) error {
	return s.execOne(ctx, "UPDATE passkeys SET name = ?, synced = ?, last_used_at = ?, phone_used_at = ? WHERE id = ? AND user_id = ?",
		k.Name, k.Synced, msPtr(k.LastUsedAt), msPtr(k.PhoneUsedAt), k.ID, k.UserID)
}

// DeletePasskeys deletes one passkey of a person, or all of them without an ID, and returns what it deleted.
func (s *Store) DeletePasskeys(ctx context.Context, userID, passkeyID string) ([]domain.Passkey, error) {
	return all(ctx, s, scanPasskey, "DELETE FROM passkeys WHERE user_id = ? AND (id = ? OR ? = '') RETURNING "+passkeyCols, userID, passkeyID, passkeyID)
}

// Somebody who never answers can't fill the table.
const requestsPerSession = 20

func (s *Store) InsertPasskeyRequest(ctx context.Context, r domain.PasskeyRequest) error {
	return s.Tx(ctx, func(ctx context.Context) error {
		if _, err := s.exec(ctx, "INSERT INTO passkey_requests (id, user_id, session_id, statement, input, expires_at) VALUES (?,?,?,?,?,?)",
			r.ID, r.UserID, r.SessionID, r.Statement, r.Input, ms(r.ExpiresAt)); err != nil {
			return err
		}
		_, err := s.exec(ctx, `DELETE FROM passkey_requests WHERE session_id = ? AND id NOT IN
 (SELECT id FROM passkey_requests WHERE session_id = ? ORDER BY expires_at DESC, id DESC LIMIT ?)`, r.SessionID, r.SessionID, requestsPerSession)
		return err
	})
}

// TakePasskeyRequest returns what a person was asked in a session, and only the first who asks for it
// gets it. It's not found for everybody else, and once it's too late.
func (s *Store) TakePasskeyRequest(ctx context.Context, requestID, userID, sessionID string, now time.Time) (domain.PasskeyRequest, error) {
	return one(ctx, s, func(r scanner) (v domain.PasskeyRequest, err error) {
		err = r.Scan(&v.ID, &v.UserID, &v.SessionID, &v.Statement, &v.Input, timeCol{&v.ExpiresAt})
		return v, err
	}, `DELETE FROM passkey_requests WHERE id = ? AND user_id = ? AND session_id = ? AND expires_at > ?
 RETURNING id, user_id, session_id, statement, input, expires_at`, requestID, userID, sessionID, ms(now))
}

// SignsApprovals says whether a person has turned on that their passkey is asked for before they approve.
func (s *Store) SignsApprovals(ctx context.Context, userID string) (bool, error) {
	return one(ctx, s, scanBool, "SELECT signs_approvals FROM users WHERE id = ?", userID)
}

func (s *Store) SetSignsApprovals(ctx context.Context, userID string, on bool) error {
	return s.execOne(ctx, "UPDATE users SET signs_approvals = ? WHERE id = ?", on, userID)
}

// WhoSigns are the IDs of the people who have turned that on.
func (s *Store) WhoSigns(ctx context.Context) ([]string, error) {
	return all(ctx, s, scanString, "SELECT id FROM users WHERE signs_approvals ORDER BY id")
}

// MustSign says whether that's in force: they also have a passkey for this host name. Without one nobody
// could sign.
func (s *Store) MustSign(ctx context.Context, userID, host string) (bool, error) {
	return one(ctx, s, scanBool, `SELECT EXISTS (SELECT 1 FROM users u JOIN passkeys k ON k.user_id = u.id
 WHERE u.id = ? AND u.signs_approvals AND k.domain = ?)`, userID, host)
}
