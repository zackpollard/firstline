package store

import (
	"context"

	"github.com/zackpollard/firstline/internal/domain"
)

func (s *Store) LockEmailSubscription(ctx context.Context, address string) (domain.Subscription, error) {
	return one(ctx, s, scanSubscription, "SELECT "+subscriptionCols+" FROM subscriptions WHERE kind='email' AND target=?"+s.signalRowLock(), address)
}

// ProposeSubscriptionChange keeps another choice for a subscription until it's confirmed.
func (s *Store) ProposeSubscriptionChange(ctx context.Context, subID, hash string, components []string) error {
	_, err := s.exec(ctx, `INSERT INTO subscription_confirmations(token_hash,subscription_id,components) VALUES (?,?,?) ON CONFLICT DO NOTHING`, hash, subID, asJSON(components))
	return err
}

func (s *Store) SubscriptionChange(ctx context.Context, hash string) (domain.Subscription, error) {
	return one(ctx, s, func(row scanner) (sub domain.Subscription, err error) {
		err = row.Scan(&sub.ID, jsonCol{&sub.Components})
		return
	}, `SELECT subscription_id,components FROM subscription_confirmations WHERE token_hash=?`, hash)
}

// AcceptSubscriptionChange puts a choice in force. Someone who was subscribed already
// stays so from the same moment, or they'd miss what happened just now.
func (s *Store) AcceptSubscriptionChange(ctx context.Context, subID, hash, newHash string) error {
	return s.Tx(ctx, func(ctx context.Context) error {
		if _, err := one(ctx, s, scanString, "SELECT id FROM subscriptions WHERE id=?"+s.signalRowLock(), subID); err != nil {
			return err
		}
		components, err := one(ctx, s, scanString, `DELETE FROM subscription_confirmations WHERE subscription_id=? AND token_hash=? RETURNING components`, subID, hash)
		if err != nil {
			return err
		}
		return s.execOne(ctx, `UPDATE subscriptions SET components=?,token_hash=?,confirmed_at=COALESCE(confirmed_at,?) WHERE id=?`, components, newHash, ms(s.clock.Now()), subID)
	})
}
