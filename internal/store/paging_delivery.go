package store

import (
	"context"
	"slices"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

func (s *Store) QueuePageDelivery(ctx context.Context, d domain.PageDelivery) error {
	n, err := s.exec(ctx, `INSERT INTO page_deliveries (id,page_id,user_id,channel_id,channel_kind,step,round,status,next_attempt_at,ack_hash,created_at)
 VALUES (?,?,?,?,?,?,?,'pending',?,?,?) ON CONFLICT DO NOTHING`, d.ID, d.PageID, d.UserID, d.ChannelID, d.ChannelKind, d.Step, d.Round, ms(d.CreatedAt), d.AckHash, ms(d.CreatedAt))
	if err != nil {
		return err
	}
	if n == 0 {
		return domain.ErrConflict
	}
	return nil
}

func (s *Store) StopPageDeliveries(ctx context.Context, p domain.Page) error {
	if p.Status == domain.PageAcked {
		if _, err := s.exec(ctx, `UPDATE page_deliveries SET status='acked',acked_at=?,next_attempt_at=NULL
  WHERE page_id=? AND status='sent'`, msPtr(p.AckedAt), p.ID); err != nil {
			return err
		}
	}
	// A sender already on the wire can still record its receipt, until the time it was given is up.
	_, err := s.exec(ctx, `UPDATE page_deliveries SET status='dropped',next_attempt_at=CASE status WHEN 'sending' THEN next_attempt_at END
 WHERE page_id=? AND status IN ('pending','sending')`, p.ID)
	return err
}

func (s *Store) DuePageDeliveries(ctx context.Context, now time.Time) ([]domain.PageDelivery, error) {
	return all(ctx, s, scanDelivery, `SELECT `+deliveryCols+` FROM page_deliveries WHERE status IN ('pending','sending')
 AND next_attempt_at<=? ORDER BY next_attempt_at,id`, ms(now))
}

func (s *Store) ClaimPageDelivery(ctx context.Context, d domain.PageDelivery, now time.Time) (bool, error) {
	n, err := s.exec(ctx, `UPDATE page_deliveries SET status='sending',next_attempt_at=?,attempts=attempts+1
 WHERE id=? AND attempts=? AND status IN ('pending','sending') AND next_attempt_at<=?
 AND EXISTS(SELECT 1 FROM pages p JOIN incidents i ON i.id=p.incident_id WHERE p.id=page_deliveries.page_id
 AND p.status='active' AND p.step=page_deliveries.step AND p.round=page_deliveries.round
 AND i.status<>'resolved' AND p.created_at>=i.active_since)`, ms(now.Add(2*time.Minute)), d.ID, d.Attempts, ms(now))
	return n == 1, err
}

func (s *Store) RecordPageDelivery(ctx context.Context, d domain.PageDelivery) error {
	_, err := s.exec(ctx, `UPDATE page_deliveries SET status=?,next_attempt_at=?,provider_ref=?,cancel_token_enc=?,error=?,sent_at=?,arrive_by=?,acked_at=?
 WHERE id=? AND attempts=? AND status IN ('sending','dropped')`, d.Status, msPtr(d.NextAttemptAt), d.ProviderRef, d.CancelTokenEnc, d.Error, msPtr(d.SentAt), msPtr(d.ArriveBy), msPtr(d.AckedAt), d.ID, d.Attempts)
	return err
}

// Only the newest page of an incident can still be acknowledged. An exhausted one
// keeps its status when another takes over.
const (
	newerPage   = `EXISTS (SELECT 1 FROM pages n WHERE n.incident_id=p.incident_id AND (n.created_at,n.id)>(p.created_at,p.id))`
	pageWaiting = `(p.status IN ('held','active') OR p.status='exhausted' AND NOT ` + newerPage + `)`
	pageOver    = `(p.status IN ('acked','cancelled') OR p.status='exhausted' AND ` + newerPage + `)`
)

// PagingKinds are the kinds of channel that something still has to be asked or told after
// a page went out.
type PagingKinds struct {
	// Receipt can be asked about each page, Inbox about all of an account's, and Repeat has
	// to be told when to stop.
	Receipt, Inbox, Repeat []string
	// All is every kind there is. A page through any other can't be asked about any more.
	All []string
}

func (k PagingKinds) canPoll() (string, []any) {
	inbox, args := in(k.Inbox)
	receipt, more := in(k.Receipt)
	return `(d.status='sent' AND d.channel_id IS NOT NULL AND (d.channel_kind IN ` + inbox + ` OR d.channel_kind IN ` + receipt + ` AND d.provider_ref<>''))`, append(args, more...)
}

func (s *Store) PollPageDeliveries(ctx context.Context, kinds PagingKinds) ([]domain.PageDelivery, error) {
	canPoll, args := kinds.canPoll()
	return all(ctx, s, scanDelivery, `SELECT `+deliveryCols+` FROM page_deliveries d WHERE `+canPoll+`
 AND page_id IN (SELECT p.id FROM pages p WHERE `+pageWaiting+`) ORDER BY id`, args...)
}

func (s *Store) PageRepeats(ctx context.Context, kinds PagingKinds) ([]domain.PageDelivery, error) {
	repeating, args := in(kinds.Repeat)
	known, more := in(kinds.All)
	args = append(args, more...)
	return all(ctx, s, scanDelivery, `SELECT `+deliveryCols+` FROM page_deliveries WHERE (channel_kind IN `+repeating+` OR cancel_token_enc<>'' AND channel_kind NOT IN `+known+`) AND provider_ref<>'' AND
 (status='acked' OR page_id IN (SELECT p.id FROM pages p WHERE `+pageOver+`))`, args...)
}

func (s *Store) ClearPageRef(ctx context.Context, d domain.PageDelivery) error {
	_, err := s.exec(ctx, `UPDATE page_deliveries SET provider_ref='',cancel_token_enc='' WHERE id=? AND provider_ref=?`, d.ID, d.ProviderRef)
	return err
}

// A late response about an old subscription must not disable its replacement.
func (s *Store) PagingChannelResult(ctx context.Context, c domain.Channel, problem string, tested *time.Time, expired bool) error {
	return s.Tx(ctx, func(ctx context.Context) error {
		if expired { // one that its owner had switched off stays theirs
			if _, err := s.exec(ctx, `UPDATE devices SET expired=TRUE WHERE channel_id IN (SELECT id FROM channels WHERE id=? AND config_enc=? AND enabled)`, c.ID, c.ConfigEnc); err != nil {
				return err
			}
		}
		_, err := s.exec(ctx, `UPDATE channels SET last_error=?,tested_at=COALESCE(?,tested_at),
 enabled=CASE WHEN ? THEN FALSE ELSE enabled END WHERE id=? AND config_enc=?`, problem, msPtr(tested), expired, c.ID, c.ConfigEnc)
		return err
	})
}

// PagingWake is when the next send, step or hold is due, and nextPoll at the latest
// while a provider has to be asked about an acknowledgement or a repeat.
func (s *Store) PagingWake(ctx context.Context, kinds PagingKinds, nextPoll time.Time) (time.Time, error) {
	canPoll, polled := kinds.canPoll()
	repeating, repeated := in(kinds.Repeat)
	var at *time.Time
	err := s.q(ctx).QueryRowContext(ctx, s.rebind(`SELECT MIN(due) FROM (
 SELECT MIN(next_attempt_at) AS due FROM page_deliveries WHERE status IN ('pending','sending')
 UNION ALL SELECT MIN(next_at) FROM pages WHERE status IN ('held','active')
 UNION ALL SELECT CAST(? AS BIGINT) WHERE EXISTS (
 SELECT 1 FROM page_deliveries d JOIN pages p ON d.page_id=p.id
 WHERE (`+canPoll+` AND `+pageWaiting+`)
 OR (d.channel_kind IN `+repeating+` AND d.provider_ref<>'' AND `+pageOver+`))
 ) AS wake`), slices.Concat([]any{ms(nextPoll)}, polled, repeated)...).Scan(timePtrCol{&at})
	if at == nil {
		return time.Time{}, err
	}
	return *at, err
}

// PagingRound excludes completed rounds, which can grow without bound while
// a provider is offline.
func (s *Store) PagingRound(ctx context.Context, p domain.Page) ([]domain.PageDelivery, error) {
	return all(ctx, s, scanDelivery, `SELECT `+deliveryCols+` FROM page_deliveries WHERE page_id=? AND round=?`, p.ID, p.Round)
}

type PageRecipient struct{ UserID, Name, Channel string }

// PageRecipients lists the successful sends unless this step already has a timeline entry.
func (s *Store) PageRecipients(ctx context.Context, p domain.Page, data map[string]any) ([]PageRecipient, error) {
	return all(ctx, s, func(r scanner) (v PageRecipient, err error) {
		err = r.Scan(&v.UserID, &v.Name, &v.Channel)
		return v, err
	}, `SELECT u.id,COALESCE(NULLIF(u.name,''),u.email),c.name
 FROM page_deliveries d JOIN users u ON u.id=d.user_id JOIN channels c ON c.id=d.channel_id
 WHERE d.page_id=? AND d.round=? AND d.step=? AND d.sent_at IS NOT NULL
 AND NOT EXISTS(SELECT 1 FROM timeline WHERE incident_id=? AND kind=? AND data=?)
 ORDER BY u.name,u.id,c.position,c.id`, p.ID, p.Round, p.Step, p.IncidentID, domain.TimelinePage, asJSON(data))
}
