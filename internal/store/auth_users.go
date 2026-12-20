package store

import (
	"context"
	"time"
)

// AuthTx serializes account changes, including the first insert into an empty
// users table. SQLite already takes a write lock when a transaction begins.
func (s *Store) AuthTx(ctx context.Context, fn func(context.Context) error) error {
	return s.Tx(ctx, func(ctx context.Context) error {
		if s.Replicated() {
			if _, err := s.exec(ctx, "LOCK TABLE users IN SHARE ROW EXCLUSIVE MODE"); err != nil {
				return err
			}
		}
		return fn(ctx)
	})
}

func (s *Store) HasAdmin(ctx context.Context) (bool, error) {
	return one(ctx, s, scanBool, `SELECT EXISTS (SELECT 1 FROM users WHERE role = 'admin')`)
}

func (s *Store) HasOtherAdmin(ctx context.Context, except, issuer string) (bool, error) {
	prefix := issuer + "#"
	return one(ctx, s, scanBool, `SELECT EXISTS (SELECT 1 FROM users
 WHERE id <> ? AND role = 'admin' AND NOT disabled AND
 (password_hash <> '' OR (? <> '' AND substr(oidc_subject,1,?) = ?)))`, except, issuer, len([]rune(prefix)), prefix)
}

func scanBool(r scanner) (bool, error) {
	var v bool
	err := r.Scan(&v)
	return v, err
}

// Each state is a short-lived, one-use lease shared by all replicas.
func (s *Store) ConsumeOIDCState(ctx context.Context, hash string, expires time.Time) (bool, error) {
	n, err := s.exec(ctx, `INSERT INTO leases (name, holder, term, expires_at) VALUES (?, 'oidc', 1, ?)
 ON CONFLICT (name) DO NOTHING`, "oidc:"+hash, ms(expires))
	return n == 1, err
}
