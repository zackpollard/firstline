package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

const subscriptionCols = `id,kind,target,secret_enc,token_hash,components,internal,confirmed_at,created_at`

func scanSubscription(r scanner) (v domain.Subscription, err error) {
	err = r.Scan(&v.ID, &v.Kind, &v.Target, &v.SecretEnc, &v.TokenHash, jsonCol{&v.Components}, &v.Internal, timePtrCol{&v.ConfirmedAt}, timeCol{&v.CreatedAt})
	return
}

func (s *Store) Subscriptions(ctx context.Context) ([]domain.Subscription, error) {
	return all(ctx, s, scanSubscription, `SELECT `+subscriptionCols+` FROM subscriptions ORDER BY created_at,id`)
}

func (s *Store) Subscription(ctx context.Context, key string) (domain.Subscription, error) {
	return one(ctx, s, scanSubscription, `SELECT `+subscriptionCols+` FROM subscriptions WHERE id=?`, key)
}

func (s *Store) SubscriptionByToken(ctx context.Context, hash string) (domain.Subscription, error) {
	return one(ctx, s, scanSubscription, `SELECT `+subscriptionCols+` FROM subscriptions WHERE kind='email' AND token_hash=?`, hash)
}

func (s *Store) CreateSubscription(ctx context.Context, v domain.Subscription) (bool, error) {
	n, err := s.exec(ctx, `INSERT INTO subscriptions (`+subscriptionCols+`) VALUES (?,?,?,?,?,?,?,?,?) ON CONFLICT DO NOTHING`,
		v.ID, v.Kind, v.Target, v.SecretEnc, v.TokenHash, asJSON(v.Components), v.Internal, msPtr(v.ConfirmedAt), ms(v.CreatedAt))
	return n == 1, err
}

func (s *Store) ConfirmSubscription(ctx context.Context, key, oldHash, newHash string) error {
	return s.execOne(ctx, `UPDATE subscriptions SET confirmed_at=?,token_hash=? WHERE id=? AND token_hash=? AND confirmed_at IS NULL`, ms(s.clock.Now()), newHash, key, oldHash)
}

func (s *Store) DeleteSubscription(ctx context.Context, key string) error {
	return s.execOne(ctx, `DELETE FROM subscriptions WHERE id=?`, key)
}

// Use expiring counters shared by all HTTP replicas.
func (s *Store) AllowSignup(ctx context.Context, key string, limit int) (bool, error) {
	now := s.clock.Now()
	if _, err := s.exec(ctx, `DELETE FROM leases WHERE name LIKE 'signup:%' AND expires_at<=?`, ms(now)); err != nil {
		return false, err
	}
	n, err := s.exec(ctx, `INSERT INTO leases(name,holder,term,expires_at) VALUES(?,'signup',1,?)
 ON CONFLICT(name) DO UPDATE SET term=leases.term+1 WHERE leases.term<?`, "signup:"+id.Hash(key), ms(now.Add(time.Hour)), limit)
	return n == 1, err
}

func (s *Store) QueueNotification(ctx context.Context, sub, key string, payload json.RawMessage) error {
	now := ms(s.clock.Now())
	_, err := s.exec(ctx, `INSERT INTO notifications (id,subscription_id,event_key,payload,status,next_attempt_at,created_at)
 SELECT ?,id,?,?,'pending',?,? FROM subscriptions WHERE id=? ON CONFLICT DO NOTHING`, id.New("ntf"), key, string(payload), now, now, sub)
	return err
}

func (s *Store) DueNotifications(ctx context.Context, now time.Time, limit int) ([]domain.Notification, error) {
	return all(ctx, s, func(r scanner) (v domain.Notification, err error) {
		var data string
		err = r.Scan(&v.ID, &v.SubscriptionID, &v.EventKey, &data, &v.Attempts)
		v.Payload = json.RawMessage(data)
		return
	}, `SELECT id,subscription_id,event_key,payload,attempts FROM notifications WHERE status IN ('pending','sending') AND next_attempt_at<=? ORDER BY next_attempt_at,id LIMIT ?`, ms(now), limit)
}

func (s *Store) NextNotification(ctx context.Context) (time.Time, error) {
	var next *time.Time
	err := s.q(ctx).QueryRowContext(ctx, `SELECT MIN(next_attempt_at) FROM notifications WHERE status IN ('pending','sending')`).Scan(timePtrCol{&next})
	if next == nil {
		return time.Time{}, err
	}
	return *next, err
}

func (s *Store) ClaimNotification(ctx context.Context, n domain.Notification, now time.Time) (bool, error) {
	count, err := s.exec(ctx, `UPDATE notifications SET status='sending',attempts=attempts+1,next_attempt_at=?
 WHERE id=? AND attempts=? AND status IN ('pending','sending') AND next_attempt_at<=?`, ms(now.Add(2*time.Minute)), n.ID, n.Attempts, ms(now))
	return count == 1, err
}

func (s *Store) FinishNotification(ctx context.Context, n domain.Notification) error {
	_, err := s.exec(ctx, `UPDATE notifications SET status=?,next_attempt_at=?,error=?,sent_at=? WHERE id=? AND status='sending' AND attempts=?`, n.Status, msPtr(n.NextAttemptAt), n.Error, msPtr(n.SentAt), n.ID, n.Attempts)
	return err
}

// QueueConfirmation sends a confirmation, or sends it again in case it got lost. One
// that's being sent already is left alone.
func (s *Store) QueueConfirmation(ctx context.Context, sub, key string) error {
	now := ms(s.clock.Now())
	_, err := s.exec(ctx, `INSERT INTO notifications (id,subscription_id,event_key,payload,status,next_attempt_at,created_at) VALUES (?,?,?,'{}','pending',?,?)
 ON CONFLICT (subscription_id,event_key) DO UPDATE SET status='pending',attempts=0,error='',sent_at=NULL,next_attempt_at=excluded.next_attempt_at
 WHERE notifications.status IN ('sent','failed','dropped')`, id.New("ntf"), sub, key, now, now)
	return err
}

// NotificationEvents skips high-volume unrelated events while retaining a
// fixed upper bound for the cursor advanced in this transaction.
func (s *Store) NotificationEvents(ctx context.Context, after, through int64, types []string, limit int) ([]domain.Event, error) {
	list, args := in(types)
	return all(ctx, s, scanEvent, `SELECT seq,type,incident_id,object_id,data,created_at FROM events
 WHERE seq>? AND seq<=? AND type IN `+list+` ORDER BY seq LIMIT ?`, append(append([]any{after, through}, args...), limit)...)
}
