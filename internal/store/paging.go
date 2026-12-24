package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

// Channels --------------------------------------------------------------------

const channelCols = `id, user_id, kind, name, config_enc, summary, hook_hash, position, urgent_only, enabled, managed, tested_at, last_error, created_at, updated_at, night_test_at`

func scanChannel(r scanner) (c domain.Channel, err error) {
	err = r.Scan(&c.ID, &c.UserID, &c.Kind, &c.Name, &c.ConfigEnc, &c.Summary, &c.HookHash, &c.Position, &c.UrgentOnly, &c.Enabled, &c.Managed,
		timePtrCol{&c.TestedAt}, &c.LastError, timeCol{&c.CreatedAt}, timeCol{&c.UpdatedAt}, timePtrCol{&c.NightTestAt})
	return c, err
}

// Channels returns the channels of the given users in their order.
func (s *Store) Channels(ctx context.Context, userIDs ...string) ([]domain.Channel, error) {
	list, args := in(userIDs)
	return all(ctx, s, scanChannel, `SELECT `+channelCols+` FROM channels WHERE user_id IN `+list+` ORDER BY user_id, position, id`, args...)
}

func (s *Store) Channel(ctx context.Context, channelID string) (domain.Channel, error) {
	return one(ctx, s, scanChannel, `SELECT `+channelCols+` FROM channels WHERE id = ?`, channelID)
}

func (s *Store) ChannelByHookHash(ctx context.Context, hash string) (domain.Channel, error) {
	return one(ctx, s, scanChannel, `SELECT `+channelCols+` FROM channels WHERE hook_hash = ?`, hash)
}

// PutChannel inserts or updates a channel. Set the ID beforehand when the sealed
// configuration is bound to it.
func (s *Store) PutChannel(ctx context.Context, c *domain.Channel) error {
	return s.Tx(ctx, func(ctx context.Context) error {
		if c.ID != "" {
			if err := s.checkChannelChange(ctx, c.ID, &c.ConfigEnc); err != nil {
				return err
			}
		}
		return s.putChannel(ctx, c)
	})
}

func (s *Store) putChannel(ctx context.Context, c *domain.Channel) error {
	now := s.clock.Now()
	if c.ID == "" {
		c.ID = id.New("chn")
	}
	if c.CreatedAt.IsZero() {
		c.CreatedAt = now
	}
	c.UpdatedAt = now
	_, err := s.exec(ctx, `INSERT INTO channels (`+channelCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET name = excluded.name, config_enc = excluded.config_enc, summary = excluded.summary, hook_hash = excluded.hook_hash,
			position = excluded.position, urgent_only = excluded.urgent_only, enabled = excluded.enabled, managed = excluded.managed,
			tested_at = excluded.tested_at, last_error = excluded.last_error, updated_at = excluded.updated_at`,
		c.ID, c.UserID, string(c.Kind), c.Name, c.ConfigEnc, c.Summary, c.HookHash, c.Position, c.UrgentOnly, c.Enabled, c.Managed,
		msPtr(c.TestedAt), c.LastError, ms(c.CreatedAt), ms(c.UpdatedAt), msPtr(c.NightTestAt))
	return err
}

func (s *Store) DeleteChannel(ctx context.Context, channelID string) error {
	return s.Tx(ctx, func(ctx context.Context) error {
		if err := s.checkChannelChange(ctx, channelID, nil); err != nil {
			return err
		}
		return s.execOne(ctx, `DELETE FROM channels WHERE id = ?`, channelID)
	})
}

// FOR UPDATE also waits for a delivery being queued through the foreign key.
// Check for the delivery in a fresh statement after taking the lock.
func (s *Store) checkChannelChange(ctx context.Context, id string, replacement *string) error {
	query := `SELECT config_enc FROM channels WHERE id=?`
	if s.Replicated() {
		query += " FOR UPDATE"
	}
	old, err := one(ctx, s, scanString, query, id)
	if errors.Is(err, domain.ErrNotFound) && replacement != nil {
		return nil
	}
	if err != nil || replacement != nil && old == *replacement {
		return err
	}
	return s.checkDeliveries(ctx, "channel_id", id)
}

func (s *Store) checkDeliveries(ctx context.Context, column, id string) error {
	used, err := one(ctx, s, scanBool, `SELECT EXISTS(SELECT 1 FROM page_deliveries d JOIN pages p ON p.id=d.page_id
 WHERE d.`+column+`=? AND `+pageWaiting+`)`, id)
	if err != nil {
		return err
	}
	if used {
		return domain.Conflict("A live page uses this channel. Acknowledge the page first.")
	}
	return nil
}

// Rotas -----------------------------------------------------------------------

const rotaCols = `id, slug, name, timezone, starts_at, shift_days, members, managed, created_at, updated_at`

func scanRota(r scanner) (v domain.Rota, err error) {
	err = r.Scan(&v.ID, &v.Slug, &v.Name, &v.Timezone, timeCol{&v.StartsAt}, &v.ShiftDays, jsonCol{&v.Members}, &v.Managed, timeCol{&v.CreatedAt}, timeCol{&v.UpdatedAt})
	return v, err
}

func (s *Store) Rotas(ctx context.Context) ([]domain.Rota, error) {
	return all(ctx, s, scanRota, `SELECT `+rotaCols+` FROM rotas ORDER BY name, id`)
}

func (s *Store) Rota(ctx context.Context, rotaID string) (domain.Rota, error) {
	return one(ctx, s, scanRota, `SELECT `+rotaCols+` FROM rotas WHERE id = ?`, rotaID)
}

func (s *Store) PutRota(ctx context.Context, v *domain.Rota) error {
	now := s.clock.Now()
	if v.ID == "" {
		v.ID, v.CreatedAt = id.New("rot"), now
	}
	v.UpdatedAt = now
	_, err := s.exec(ctx, `INSERT INTO rotas (`+rotaCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET slug = excluded.slug, name = excluded.name, timezone = excluded.timezone, starts_at = excluded.starts_at,
			shift_days = excluded.shift_days, members = excluded.members, managed = excluded.managed, updated_at = excluded.updated_at`,
		v.ID, v.Slug, v.Name, v.Timezone, ms(v.StartsAt), v.ShiftDays, asJSON(v.Members), v.Managed, ms(v.CreatedAt), ms(v.UpdatedAt))
	return err
}

func (s *Store) DeleteRota(ctx context.Context, rotaID string) error {
	return s.execOne(ctx, `DELETE FROM rotas WHERE id = ?`, rotaID)
}

// RotaOverrides returns overrides that end after a time, soonest first.
func (s *Store) RotaOverrides(ctx context.Context, endingAfter time.Time) ([]domain.RotaOverride, error) {
	return all(ctx, s, func(r scanner) (v domain.RotaOverride, err error) {
		err = r.Scan(&v.ID, &v.RotaID, &v.UserID, timeCol{&v.StartsAt}, timeCol{&v.EndsAt}, timeCol{&v.CreatedAt})
		return v, err
	}, `SELECT id, rota_id, user_id, starts_at, ends_at, created_at FROM rota_overrides WHERE ends_at > ? ORDER BY starts_at, id`, ms(endingAfter))
}

func (s *Store) InsertRotaOverride(ctx context.Context, v *domain.RotaOverride) error {
	v.ID, v.CreatedAt = id.New("rov"), s.clock.Now()
	_, err := s.exec(ctx, `INSERT INTO rota_overrides (id, rota_id, user_id, starts_at, ends_at, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		v.ID, v.RotaID, v.UserID, ms(v.StartsAt), ms(v.EndsAt), ms(v.CreatedAt))
	return err
}

func (s *Store) DeleteRotaOverride(ctx context.Context, overrideID string) error {
	return s.execOne(ctx, `DELETE FROM rota_overrides WHERE id = ?`, overrideID)
}

// Escalation policies ---------------------------------------------------------

const escalationCols = `id, slug, name, is_default, steps, repeat, managed, created_at, updated_at`

func scanEscalation(r scanner) (v domain.EscalationPolicy, err error) {
	err = r.Scan(&v.ID, &v.Slug, &v.Name, &v.IsDefault, jsonCol{&v.Steps}, &v.Repeat, &v.Managed, timeCol{&v.CreatedAt}, timeCol{&v.UpdatedAt})
	return v, err
}

func (s *Store) EscalationPolicies(ctx context.Context) ([]domain.EscalationPolicy, error) {
	return all(ctx, s, scanEscalation, `SELECT `+escalationCols+` FROM escalation_policies ORDER BY is_default DESC, name, id`)
}

func (s *Store) EscalationPolicy(ctx context.Context, policyID string) (domain.EscalationPolicy, error) {
	return one(ctx, s, scanEscalation, `SELECT `+escalationCols+` FROM escalation_policies WHERE id = ?`, policyID)
}

// PutEscalationPolicy saves a policy. Making one the default takes that from the others.
func (s *Store) PutEscalationPolicy(ctx context.Context, v *domain.EscalationPolicy) error {
	return s.Tx(ctx, func(ctx context.Context) error {
		now := s.clock.Now()
		if v.ID == "" {
			v.ID, v.CreatedAt = id.New("esc"), now
		}
		v.UpdatedAt = now
		if v.IsDefault {
			if _, err := s.exec(ctx, `UPDATE escalation_policies SET is_default = FALSE WHERE id <> ?`, v.ID); err != nil {
				return err
			}
		}
		_, err := s.exec(ctx, `INSERT INTO escalation_policies (`+escalationCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (id) DO UPDATE SET slug = excluded.slug, name = excluded.name, is_default = excluded.is_default, steps = excluded.steps,
				repeat = excluded.repeat, managed = excluded.managed, updated_at = excluded.updated_at`,
			v.ID, v.Slug, v.Name, v.IsDefault, asJSON(v.Steps), v.Repeat, v.Managed, ms(v.CreatedAt), ms(v.UpdatedAt))
		return err
	})
}

// DeleteEscalationPolicy refuses while components or a live page still need the policy.
func (s *Store) DeleteEscalationPolicy(ctx context.Context, policyID string) error {
	return s.Tx(ctx, func(ctx context.Context) error {
		names, err := all(ctx, s, scanString, `SELECT name FROM components WHERE escalation_policy_id = ? ORDER BY name, id`, policyID)
		if err != nil {
			return err
		}
		if len(names) > 0 {
			return domain.Conflict("Change the escalation policy for %s first.", strings.Join(names, ", "))
		}
		live, err := one(ctx, s, scanBool, `SELECT EXISTS(SELECT 1 FROM pages WHERE policy_id = ? AND status IN ('held', 'active'))`, policyID)
		if err != nil {
			return err
		}
		if live {
			return domain.Conflict("A live page uses this escalation policy. Acknowledge the page first.")
		}
		return s.execOne(ctx, `DELETE FROM escalation_policies WHERE id = ?`, policyID)
	})
}

func scanPolicyID(r scanner) (policyID *string, err error) {
	err = r.Scan(&policyID)
	return policyID, err
}

// IncidentPolicyID is the policy for an incident's next page: the one of its likely cause,
// else the default. Nil means the built-in one that pages every admin. Without a marked
// cause, the first component counts as it, as in domain.AutomaticTitle.
func (s *Store) IncidentPolicyID(ctx context.Context, incidentID string) (*string, error) {
	return one(ctx, s, scanPolicyID, `SELECT COALESCE(
		(SELECT c.escalation_policy_id FROM incident_components ic JOIN components c ON c.id = ic.component_id
			WHERE ic.incident_id = ? ORDER BY ic.root DESC, ic.added_at, ic.component_id LIMIT 1),
		(SELECT id FROM escalation_policies WHERE is_default ORDER BY name, id LIMIT 1))`, incidentID)
}

// Pages -----------------------------------------------------------------------

const pageCols = `id, incident_id, policy_id, urgency, status, title, body, reasons, step, round, rounds_left, lead_user_id, next_at, created_at, acked_at, acked_by, reminded_at, ended_at, updated_at`

func scanPage(r scanner) (p domain.Page, err error) {
	err = r.Scan(&p.ID, &p.IncidentID, &p.PolicyID, &p.Urgency, &p.Status, &p.Title, &p.Body, jsonCol{&p.Reasons}, &p.Step, &p.Round, &p.RoundsLeft, &p.LeadUserID, timePtrCol{&p.NextAt},
		timeCol{&p.CreatedAt}, timePtrCol{&p.AckedAt}, &p.AckedBy, timePtrCol{&p.RemindedAt}, timePtrCol{&p.EndedAt}, timeCol{&p.UpdatedAt})
	return p, err
}

func (s *Store) Page(ctx context.Context, pageID string) (domain.Page, error) {
	p, err := one(ctx, s, scanPage, `SELECT `+pageCols+` FROM pages WHERE id = ?`, pageID)
	if err != nil {
		return p, err
	}
	p.Deliveries, err = s.PageDeliveries(ctx, pageID)
	return p, err
}

// IncidentPages returns an incident's pages with their deliveries, newest first.
func (s *Store) IncidentPages(ctx context.Context, incidentID string) ([]domain.Page, error) {
	pages, err := all(ctx, s, scanPage, `SELECT `+pageCols+` FROM pages WHERE incident_id = ? ORDER BY created_at DESC, id DESC`, incidentID)
	if err != nil || len(pages) == 0 {
		return pages, err
	}
	ids, at := make([]string, len(pages)), map[string]int{}
	for i, p := range pages {
		ids[i], at[p.ID] = p.ID, i
	}
	deliveries, err := s.PageDeliveries(ctx, ids...)
	for _, d := range deliveries {
		pages[at[d.PageID]].Deliveries = append(pages[at[d.PageID]].Deliveries, d)
	}
	return pages, err
}

// LivePages returns every page still held or escalating, oldest first.
func (s *Store) LivePages(ctx context.Context) ([]domain.Page, error) {
	return all(ctx, s, scanPage, `SELECT `+pageCols+` FROM pages WHERE status IN ('held', 'active') ORDER BY created_at, id`)
}

const deliveryCols = `id, page_id, user_id, channel_id, channel_kind, step, round, status, attempts, next_attempt_at, provider_ref, cancel_token_enc, ack_hash, error, created_at, sent_at, arrive_by, arrived_at, acked_at`

func scanDelivery(r scanner) (d domain.PageDelivery, err error) {
	err = r.Scan(&d.ID, &d.PageID, &d.UserID, &d.ChannelID, &d.ChannelKind, &d.Step, &d.Round, &d.Status, &d.Attempts, timePtrCol{&d.NextAttemptAt},
		&d.ProviderRef, &d.CancelTokenEnc, &d.AckHash, &d.Error, timeCol{&d.CreatedAt}, timePtrCol{&d.SentAt}, timePtrCol{&d.ArriveBy}, timePtrCol{&d.ArrivedAt}, timePtrCol{&d.AckedAt})
	return d, err
}

func (s *Store) PageDeliveries(ctx context.Context, pageIDs ...string) ([]domain.PageDelivery, error) {
	list, args := in(pageIDs)
	return all(ctx, s, scanDelivery, `SELECT `+deliveryCols+` FROM page_deliveries WHERE page_id IN `+list+` ORDER BY created_at, id`, args...)
}

func (s *Store) PageDelivery(ctx context.Context, deliveryID string) (domain.PageDelivery, error) {
	return one(ctx, s, scanDelivery, `SELECT `+deliveryCols+` FROM page_deliveries WHERE id = ?`, deliveryID)
}

func (s *Store) DeliveryByAckHash(ctx context.Context, hash string) (domain.PageDelivery, error) {
	return one(ctx, s, scanDelivery, `SELECT `+deliveryCols+` FROM page_deliveries WHERE ack_hash = ?`, hash)
}
