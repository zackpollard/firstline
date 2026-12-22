package store

import (
	"context"
	"errors"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

func (s *Store) InsertRunnerToken(ctx context.Context, t *domain.RunnerToken) error {
	t.ID, t.CreatedAt = id.New("rtk"), s.clock.Now()
	_, err := s.exec(ctx, `INSERT INTO runner_tokens (id,name,token_hash,labels,created_by,created_at,expires_at) VALUES (?,?,?,?,?,?,?)`, t.ID, t.Name, t.TokenHash, asJSON(t.Labels), t.CreatedBy, ms(t.CreatedAt), ms(t.ExpiresAt))
	return err
}

// WithdrawRunnerToken competes with enrolment on the same row. A used token
// has to survive so a runner that lost its reply can ask again.
func (s *Store) WithdrawRunnerToken(ctx context.Context, by domain.Actor, tokenID string) error {
	return s.Tx(ctx, func(ctx context.Context) error {
		name, err := one(ctx, s, scanString, `DELETE FROM runner_tokens WHERE id=? AND used_at IS NULL RETURNING name`, tokenID)
		if errors.Is(err, domain.ErrNotFound) {
			if _, err := one(ctx, s, scanString, `SELECT id FROM runner_tokens WHERE id=?`, tokenID); err != nil {
				return err
			}
			return domain.Conflict("A runner has already used this enrolment token.")
		}
		if err != nil {
			return err
		}
		return s.AppendAudit(ctx, by, "runner_token.withdraw", "runner_token", tokenID, name, nil)
	})
}

func (s *Store) EnrollRunner(ctx context.Context, hash, key string) (domain.Runner, error) {
	var runner domain.Runner
	err := s.Tx(ctx, func(ctx context.Context) error {
		now := s.clock.Now()
		t, err := one(ctx, s, func(r scanner) (v domain.RunnerToken, err error) {
			err = r.Scan(&v.ID, &v.Name, jsonCol{&v.Labels})
			return
		}, `UPDATE runner_tokens SET used_at=? WHERE token_hash=? AND used_at IS NULL AND expires_at>? RETURNING id,name,labels`, ms(now), hash, ms(now))
		if errors.Is(err, domain.ErrNotFound) {
			return domain.ErrForbidden
		}
		if err != nil {
			return err
		}
		runner = domain.Runner{ID: id.New("rnr"), Name: t.Name, Labels: t.Labels, PublicKey: key, CreatedAt: now}
		n, err := s.exec(ctx, `INSERT INTO runners (id,name,public_key,labels,created_at) VALUES (?,?,?,?,?) ON CONFLICT DO NOTHING`, runner.ID, t.Name, key, asJSON(t.Labels), ms(now))
		if err != nil {
			return err
		}
		if n == 0 {
			return domain.ErrConflict
		}
		return s.execOne(ctx, `UPDATE runner_tokens SET runner_id=? WHERE id=?`, runner.ID, t.ID)
	})
	return runner, err
}

// EnrolledRunner returns the runner that a token and key already enrolled, until the
// token expires. It lets a runner that lost the reply ask again.
func (s *Store) EnrolledRunner(ctx context.Context, hash, key string) (domain.Runner, error) {
	return one(ctx, s, scanRunner, `SELECT `+runnerCols+` FROM runners WHERE public_key=? AND revoked_at IS NULL
 AND id IN (SELECT runner_id FROM runner_tokens WHERE token_hash=? AND expires_at>?)`, key, hash, ms(s.clock.Now()))
}

func (s *Store) RevokeRunner(ctx context.Context, runnerID string) error {
	return s.execOne(ctx, `UPDATE runners SET revoked_at=COALESCE(revoked_at,?),replica_id=NULL WHERE id=?`, ms(s.clock.Now()), runnerID)
}

// The connection timestamp doubles as a generation. Two logins may share a
// millisecond, and cleanup from the first must never disconnect the second.
// A longer absence is noted, because jobs there couldn't report during it and nobody could look at
// what it checks.
func (s *Store) ConnectRunner(ctx context.Context, replica string, v domain.Runner) (at time.Time, err error) {
	now := ms(s.clock.Now())
	away := now - domain.RunnerAway.Milliseconds()
	err = s.Tx(ctx, func(ctx context.Context) error {
		seen, err := one(ctx, s, scanInt64, `SELECT COALESCE(last_seen_at,0) FROM runners WHERE id=?`+s.signalRowLock(), v.ID)
		if err != nil {
			return err
		}
		if from := seen + domain.RunnerAway.Milliseconds(); from < now {
			if _, err := s.exec(ctx, `UPDATE monitors SET away_ms=away_ms+?-CASE WHEN unchecked_since>? THEN unchecked_since ELSE ? END
 WHERE runner_id=? AND unchecked_since<?`, now, from, from, v.ID, now); err != nil {
				return err
			}
		}
		at, err = one(ctx, s, func(r scanner) (at time.Time, err error) { err = r.Scan(timeCol{&at}); return },
			`UPDATE runners SET gap_from=CASE WHEN last_seen_at<=? THEN last_seen_at ELSE gap_from END,gap_until=CASE WHEN last_seen_at<=? THEN ? ELSE gap_until END,
 replica_id=?, connected_at=CASE WHEN connected_at>=? THEN connected_at+1 ELSE ? END,
 last_seen_at=?,version=?,os=?,arch=?,tools=? WHERE id=? AND public_key=? AND revoked_at IS NULL RETURNING connected_at`,
			away, away, now, replica, now, now, now, v.Version, v.OS, v.Arch, asJSON(v.Tools), v.ID, v.PublicKey)
		return err
	})
	return at, err
}

func (s *Store) DisconnectRunner(ctx context.Context, runnerID, replica string, at time.Time) (bool, error) {
	n, err := s.exec(ctx, `UPDATE runners SET replica_id=NULL WHERE id=? AND replica_id=? AND connected_at=?`, runnerID, replica, ms(at))
	return n > 0, err
}

func (s *Store) TouchRunner(ctx context.Context, runnerID, replica string, at time.Time) error {
	return s.execOne(ctx, `UPDATE runners SET last_seen_at=? WHERE id=? AND replica_id=? AND connected_at=? AND revoked_at IS NULL`, ms(s.clock.Now()), runnerID, replica, ms(at))
}

func (s *Store) RunnerConnections(ctx context.Context, replica string) (map[string]time.Time, error) {
	rows, err := all(ctx, s, func(r scanner) (v domain.Runner, err error) {
		err = r.Scan(&v.ID, timePtrCol{&v.ConnectedAt})
		return
	}, `SELECT id,connected_at FROM runners WHERE replica_id=? AND revoked_at IS NULL AND connected_at IS NOT NULL`, replica)
	if err != nil {
		return nil, err
	}
	result := make(map[string]time.Time, len(rows))
	for _, r := range rows {
		result[r.ID] = *r.ConnectedAt
	}
	return result, nil
}
