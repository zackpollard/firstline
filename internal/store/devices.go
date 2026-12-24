package store

import (
	"context"
	"errors"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

// StartPairing leaves a code that one app can use within ten minutes.
func (s *Store) StartPairing(ctx context.Context, codeHash, userID string, expires time.Time) error {
	_, err := s.exec(ctx, `INSERT INTO pairings (code_hash,user_id,expires) VALUES (?,?,?)`, codeHash, userID, ms(expires))
	return err
}

// TakePairing uses a code up and returns who showed it.
func (s *Store) TakePairing(ctx context.Context, codeHash string) (string, error) {
	return one(ctx, s, scanString, `DELETE FROM pairings WHERE code_hash=? AND expires>? RETURNING user_id`, codeHash, ms(s.clock.Now()))
}

func (s *Store) PrunePairings(ctx context.Context, before time.Time) (int64, error) {
	return s.exec(ctx, `DELETE FROM pairings WHERE expires<=?`, ms(before))
}

const deviceCols = `channel_id, key_hash, platform, version, speaks, phone, arrived_at`

func scanDevice(r scanner) (d domain.Device, err error) {
	err = r.Scan(&d.ChannelID, &d.KeyHash, &d.Platform, &d.Version, &d.Speaks, &d.Phone, timePtrCol{&d.ArrivedAt})
	return d, err
}

// Device is what's known of the browser or app behind a channel, which is nothing until it
// has said something itself.
func (s *Store) Device(ctx context.Context, channelID string) (domain.Device, error) {
	d, err := one(ctx, s, scanDevice, `SELECT `+deviceCols+` FROM devices WHERE channel_id=?`, channelID)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.Device{ChannelID: channelID}, nil
	}
	return d, err
}

func (s *Store) DeviceByKey(ctx context.Context, keyHash string) (domain.Device, error) {
	return one(ctx, s, scanDevice, `SELECT `+deviceCols+` FROM devices WHERE key_hash=?`, keyHash)
}

// PutDevice saves what an app said about itself. When something last arrived isn't its to say here.
func (s *Store) PutDevice(ctx context.Context, d domain.Device) error {
	_, err := s.exec(ctx, `INSERT INTO devices (channel_id,key_hash,platform,version,speaks,phone) VALUES (?,?,?,?,?,?)
 ON CONFLICT (channel_id) DO UPDATE SET key_hash=excluded.key_hash,platform=excluded.platform,version=excluded.version,speaks=excluded.speaks,phone=excluded.phone`,
		d.ChannelID, d.KeyHash, d.Platform, d.Version, d.Speaks, d.Phone)
	return err
}

// ForgetDevice is for a channel that leads somewhere else from now on.
func (s *Store) ForgetDevice(ctx context.Context, channelID string) error {
	_, err := s.exec(ctx, `DELETE FROM devices WHERE channel_id=?`, channelID)
	return err
}

// DeviceArrived remembers that a device says when something arrives, so that its silence means
// something if it's a phone. An app is on one whatever its report looks like.
func (s *Store) DeviceArrived(ctx context.Context, channelID string, phone bool, at time.Time) error {
	_, err := s.exec(ctx, `INSERT INTO devices (channel_id,phone,arrived_at) VALUES (?,?,?)
 ON CONFLICT (channel_id) DO UPDATE SET phone=(devices.phone OR excluded.phone),arrived_at=excluded.arrived_at`, channelID, phone, ms(at))
	return err
}

// PageArrived records the first report about a page, and says whether this was it.
func (s *Store) PageArrived(ctx context.Context, deliveryID string, at time.Time) (bool, error) {
	n, err := s.exec(ctx, `UPDATE page_deliveries SET arrived_at=? WHERE id=? AND arrived_at IS NULL`, ms(at), deliveryID)
	return n == 1, err
}

// MoveChannel gives a channel a new address, even while a page waits for an answer: a phone's push
// address can change at any time, and nothing has to be asked at the old one afterwards. It
// reports false if somebody else changed the channel first.
func (s *Store) MoveChannel(ctx context.Context, c domain.Channel, configEnc string, enabled bool) (bool, error) {
	n, err := s.exec(ctx, `UPDATE channels SET config_enc=?,enabled=?,last_error='',updated_at=? WHERE id=? AND config_enc=?`,
		configEnc, enabled, ms(s.clock.Now()), c.ID, c.ConfigEnc)
	return n == 1, err
}
