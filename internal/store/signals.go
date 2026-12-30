package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

// Sources ---------------------------------------------------------------------

const sourceCols = `id, kind, name, token_hint, config, enabled, managed, last_seen_at, created_at, updated_at`

func scanSource(r scanner) (v domain.Source, err error) {
	var config string
	err = r.Scan(&v.ID, &v.Kind, &v.Name, &v.TokenHint, &config, &v.Enabled, &v.Managed, timePtrCol{&v.LastSeenAt}, timeCol{&v.CreatedAt}, timeCol{&v.UpdatedAt})
	v.Config = json.RawMessage(config)
	return v, err
}

func (s *Store) Sources(ctx context.Context) ([]domain.Source, error) {
	return all(ctx, s, scanSource, `SELECT `+sourceCols+` FROM sources ORDER BY name`)
}

func (s *Store) Source(ctx context.Context, sourceID string) (domain.Source, error) {
	return one(ctx, s, scanSource, `SELECT `+sourceCols+` FROM sources WHERE id = ?`, sourceID)
}

func (s *Store) SourceByTokenHash(ctx context.Context, hash string) (domain.Source, error) {
	return one(ctx, s, scanSource, `SELECT `+sourceCols+` FROM sources WHERE token_hash = ?`, hash)
}

// CreateSource inserts a source. An ID may be given for fixed sources.
func (s *Store) CreateSource(ctx context.Context, v *domain.Source, tokenHash string) error {
	now := s.clock.Now()
	if v.ID == "" {
		v.ID = id.New("src")
	}
	if len(v.Config) == 0 {
		v.Config = json.RawMessage(`{}`)
	}
	v.CreatedAt, v.UpdatedAt = now, now
	_, err := s.exec(ctx, `INSERT INTO sources (id, kind, name, token_hash, token_hint, config, enabled, managed, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, v.ID, string(v.Kind), v.Name, tokenHash, v.TokenHint, string(v.Config), v.Enabled, v.Managed, ms(now), ms(now))
	return err
}

func (s *Store) UpdateSource(ctx context.Context, v *domain.Source) error {
	v.UpdatedAt = s.clock.Now()
	return s.execOne(ctx, `UPDATE sources SET name = ?, config = ?, enabled = ?, managed = ?, updated_at = ? WHERE id = ?`,
		v.Name, string(v.Config), v.Enabled, v.Managed, ms(v.UpdatedAt), v.ID)
}

func (s *Store) RotateSourceToken(ctx context.Context, sourceID, hash, hint string) error {
	return s.execOne(ctx, `UPDATE sources SET token_hash = ?, token_hint = ?, updated_at = ? WHERE id = ?`, hash, hint, ms(s.clock.Now()), sourceID)
}

func (s *Store) TouchSource(ctx context.Context, sourceID string, at time.Time) error {
	return s.execOne(ctx, `UPDATE sources SET last_seen_at = ? WHERE id = ?`, ms(at), sourceID)
}

func (s *Store) DeleteSource(ctx context.Context, sourceID string) error {
	return s.Tx(ctx, func(ctx context.Context) error {
		if err := s.leaveIncidents(ctx, `source_id = ?`, sourceID); err != nil {
			return err
		}
		return s.execOne(ctx, `DELETE FROM sources WHERE id = ?`, sourceID)
	})
}

// Checks ----------------------------------------------------------------------

const checkCols = `id, source_id, external_key, name, component_id, impact, reported_impact, grace_seconds, muted, configured, state, state_since,
	bad_since, summary, labels, url, incident_id, last_incident_id, suppressed_by, suppressed_until, managed, last_seen_at, created_at`

func scanCheck(r scanner) (c domain.Check, err error) {
	err = r.Scan(&c.ID, &c.SourceID, &c.ExternalKey, &c.Name, &c.ComponentID, &c.Impact, &c.ReportedImpact, &c.GraceSeconds, &c.Muted, &c.Configured, &c.State, timeCol{&c.StateSince},
		timePtrCol{&c.BadSince}, &c.Summary, jsonCol{&c.Labels}, &c.URL, &c.IncidentID, &c.LastIncidentID, &c.SuppressedBy, timePtrCol{&c.SuppressedUntil},
		&c.Managed, timeCol{&c.LastSeenAt}, timeCol{&c.CreatedAt})
	return c, err
}

// CheckFilter narrows Checks. Zero fields match everything.
type CheckFilter struct {
	SourceID     string
	ComponentIDs []string
	IncidentID   string
	State        domain.CheckState
	Unmapped     bool
	// Unattached matches firing checks that aren't part of an open incident.
	Unattached bool
}

func (s *Store) Checks(ctx context.Context, f CheckFilter) ([]domain.Check, error) {
	query, args := `SELECT `+checkCols+` FROM checks WHERE 1 = 1`, []any{}
	if f.SourceID != "" {
		query, args = query+` AND source_id = ?`, append(args, f.SourceID)
	}
	if f.ComponentIDs != nil {
		list, a := in(f.ComponentIDs)
		query, args = query+` AND component_id IN `+list, append(args, a...)
	}
	if f.IncidentID != "" {
		query, args = query+` AND incident_id = ?`, append(args, f.IncidentID)
	}
	if f.State != "" {
		query, args = query+` AND state = ?`, append(args, string(f.State))
	}
	if f.Unmapped {
		// Nobody has to map the ones that Firstline makes beside a monitor's own.
		query += ` AND component_id IS NULL AND NOT (source_id = '` + domain.BuiltinSourceID + `' AND external_key LIKE '%:%')`
	}
	if f.Unattached {
		query += ` AND state = 'firing' AND incident_id IS NULL`
	}
	return all(ctx, s, scanCheck, query+` ORDER BY name, id`, args...)
}

func (s *Store) Check(ctx context.Context, checkID string) (domain.Check, error) {
	return one(ctx, s, scanCheck, `SELECT `+checkCols+` FROM checks WHERE id = ?`, checkID)
}

func (s *Store) CheckByKey(ctx context.Context, sourceID, externalKey string) (domain.Check, error) {
	return one(ctx, s, scanCheck, `SELECT `+checkCols+` FROM checks WHERE source_id = ? AND external_key = ?`, sourceID, externalKey)
}

func (s *Store) CreateCheck(ctx context.Context, c *domain.Check) error {
	now := s.clock.Now()
	if c.ID == "" {
		c.ID = id.New("chk")
	}
	if c.ReportedImpact == "" {
		c.ReportedImpact = domain.ImpactOutage
	}
	if c.State == "" {
		c.State = domain.CheckUnknown
	}
	if c.StateSince.IsZero() {
		c.StateSince = now
	}
	if c.LastSeenAt.IsZero() {
		c.LastSeenAt = now
	}
	c.CreatedAt = now
	_, err := s.exec(ctx, `INSERT INTO checks (`+checkCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.SourceID, c.ExternalKey, c.Name, c.ComponentID, c.Impact, string(c.ReportedImpact), c.GraceSeconds, c.Muted, c.Configured, string(c.State), ms(c.StateSince),
		msPtr(c.BadSince), c.Summary, asJSON(c.Labels), c.URL, c.IncidentID, c.LastIncidentID, c.SuppressedBy, msPtr(c.SuppressedUntil), c.Managed, ms(c.LastSeenAt), ms(now))
	return err
}

// ConfigureCheck saves the fields people and rules decide: name, component, impact, grace and mute.
// A monitor that's compared with another tool's is muted for as long as that lasts.
func (s *Store) ConfigureCheck(ctx context.Context, c *domain.Check) error {
	return s.Tx(ctx, func(ctx context.Context) error {
		was, err := one(ctx, s, scanBool, `SELECT muted FROM checks WHERE id = ?`, c.ID)
		if err != nil {
			return err
		}
		if err := s.execOne(ctx, `UPDATE checks SET name = ?, component_id = ?, impact = ?, grace_seconds = ?, muted = ?, configured = ?, managed = ? WHERE id = ?`,
			c.Name, c.ComponentID, c.Impact, c.GraceSeconds, c.Muted, c.Configured, c.Managed, c.ID); err != nil {
			return err
		}
		if c.SourceID == domain.BuiltinSourceID && c.Muted != was {
			if strings.Contains(c.ExternalKey, domain.ProblemSuffix) {
				// Somebody changed the mute of a problem's check itself, so it is no longer the
				// monitor's to unmute.
				if _, err := s.exec(ctx, `UPDATE app_problems SET muted_with_monitor = FALSE WHERE check_id = ?`, c.ID); err != nil {
					return err
				}
			}
			if err := s.monitorMuted(ctx, c.ExternalKey, c.Muted); err != nil {
				return err
			}
		}
		return s.followRunners(ctx, c.ID)
	})
}

// ObserveCheck saves what a source reports now: name, state, times, summary, labels, URL and reported impact.
func (s *Store) ObserveCheck(ctx context.Context, c *domain.Check) error {
	return s.ObserveCheckAt(ctx, c, s.clock.Now())
}

// ObserveCheckAt is for a source that says when it looked. The message can arrive after an action that
// the look came before.
func (s *Store) ObserveCheckAt(ctx context.Context, c *domain.Check, looked time.Time) error {
	// What a muted check reports doesn't count for its incident until it's back.
	if c.IncidentID != nil && !c.Muted && c.EffectiveImpact() != domain.ImpactNone {
		type before struct {
			state, recorded string
			at              time.Time
		}
		was, err := one(ctx, s, func(r scanner) (v before, err error) {
			err = r.Scan(&v.state, &v.recorded, timeCol{&v.at})
			return v, err
		}, `SELECT c.state, COALESCE(i.state, ''), COALESCE(i.at, 0) FROM checks c LEFT JOIN incident_check_states i ON i.incident_id = ? AND i.check_id = c.id
			AND i.at = (SELECT MAX(at) FROM incident_check_states WHERE incident_id = ? AND check_id = ?) WHERE c.id = ?`, *c.IncidentID, *c.IncidentID, c.ID, c.ID)
		switch {
		case err != nil:
		case was.state != string(c.State):
			// A source can say late that this was so before anybody began to wait for a look.
			if _, err = s.exec(ctx, `DELETE FROM incident_check_states WHERE incident_id = ? AND check_id = ? AND state = ? AND at > ?`,
				*c.IncidentID, c.ID, string(unseen), ms(c.StateSince)); err == nil {
				err = s.addCheckState(ctx, *c.IncidentID, c.ID, c.StateSince, c.State)
			}
		case was.recorded == string(unseen) && c.State == domain.CheckFiring && !looked.Before(was.at): // somebody has looked again
			err = s.addCheckState(ctx, *c.IncidentID, c.ID, looked, c.State)
		}
		if err != nil {
			return err
		}
	}
	c.LastSeenAt = latest(c.LastSeenAt, looked)
	return s.execOne(ctx, `UPDATE checks SET name = ?, state = ?, state_since = ?, bad_since = ?, reported_impact = ?, summary = ?, url = ?, labels = ?, last_seen_at = ? WHERE id = ?`,
		c.Name, string(c.State), ms(c.StateSince), msPtr(c.BadSince), string(c.ReportedImpact), c.Summary, c.URL, asJSON(c.Labels), ms(c.LastSeenAt), c.ID)
}

// MarkCheckUnknown forgets a check's state, because its source stopped watching or
// someone said it's wrong.
func (s *Store) MarkCheckUnknown(ctx context.Context, checkID string, at time.Time) error {
	c, err := s.Check(ctx, checkID)
	if err != nil {
		return err
	}
	if c.SourceID == domain.BuiltinSourceID && c.State != domain.CheckUnknown {
		if at, err = s.LogUnknown(ctx, c, "", at); err != nil {
			return err
		}
	}
	return s.execOne(ctx, `UPDATE checks SET state = 'unknown', state_since = ?, bad_since = NULL WHERE id = ?`, ms(at), checkID)
}

// LogUnknown ends what a monitor's check said last, unless that has been done, and returns when. The
// monitor's uptime is what its check logged. The check itself stays as it is.
func (s *Store) LogUnknown(ctx context.Context, c domain.Check, why string, at time.Time) (time.Time, error) {
	last, err := s.LatestAlert(ctx, c.ID)
	if err != nil {
		return at, err
	}
	if !at.After(last.OccurredAt) {
		at = last.OccurredAt.Add(time.Millisecond)
	}
	if last.State == domain.CheckUnknown {
		return at, nil
	}
	_, err = s.InsertAlert(ctx, &domain.Alert{SourceID: c.SourceID, CheckID: c.ID, IdempotencyKey: id.New("unknown"), State: domain.CheckUnknown, Title: c.Name, Summary: why, OccurredAt: at})
	return at, err
}

// unseen is what an incident's record says of a check that was down when last seen: nobody can look
// at it any more, or nobody has since an action ended.
const unseen domain.CheckState = "unseen"

// LoseSight notes that nobody can look at what's down any more.
func (s *Store) LoseSight(ctx context.Context, c domain.Check, why string, at time.Time) error {
	at, err := s.LogUnknown(ctx, c, why, at)
	if err != nil || !c.InIncident() {
		return err
	}
	return s.addCheckState(ctx, *c.IncidentID, c.ID, at, unseen)
}

// LinkCheck attaches a check to an incident. ErrConflict means another incident
// has it, or got it first.
func (s *Store) LinkCheck(ctx context.Context, checkID, incidentID string) error {
	err := s.execOne(ctx, `UPDATE checks SET incident_id = ?, last_incident_id = ?, suppressed_by = NULL
		WHERE id = ? AND (incident_id IS NULL OR incident_id = ?)`, incidentID, incidentID, checkID, incidentID)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.ErrConflict
	}
	return err
}

// UnlinkChecks detaches every check of an incident that's being resolved.
func (s *Store) UnlinkChecks(ctx context.Context, incidentID string) error {
	checks, err := all(ctx, s, scanString, `SELECT check_id FROM incident_checks WHERE incident_id = ? AND cleared_at IS NULL ORDER BY check_id`, incidentID)
	if err != nil {
		return err
	}
	for _, checkID := range checks {
		if err := s.ClearIncidentCheck(ctx, incidentID, checkID); err != nil {
			return err
		}
	}
	_, err = s.exec(ctx, `UPDATE checks SET incident_id = NULL WHERE incident_id = ?`, incidentID)
	return err
}

// SuppressCheck marks a check as explained by maintenance. Passing nil lifts it
// and records when, so grace can start again from there.
func (s *Store) SuppressCheck(ctx context.Context, checkID string, maintenanceID *string, until *time.Time) error {
	return s.execOne(ctx, `UPDATE checks SET suppressed_by = ?, suppressed_until = ? WHERE id = ?`, maintenanceID, msPtr(until), checkID)
}

// leaveIncidents takes note that checks are about to go, because their incidents only have their
// own record of them after that.
func (s *Store) leaveIncidents(ctx context.Context, which, id string) error {
	if s.Replicated() { // everyone takes a check before its place in an incident
		if _, err := s.exec(ctx, `SELECT id FROM checks WHERE `+which+` ORDER BY id FOR UPDATE`, id); err != nil {
			return err
		}
	}
	checks, err := all(ctx, s, scanPair, `SELECT i.incident_id, i.check_id FROM incident_checks i JOIN checks c ON c.id = i.check_id AND c.incident_id = i.incident_id
		WHERE i.cleared_at IS NULL AND c.`+which+` ORDER BY i.check_id`, id)
	if err != nil {
		return err
	}
	for _, v := range checks {
		if err := s.ClearIncidentCheck(ctx, v[0], v[1]); err != nil {
			return err
		}
	}
	return nil
}

// DeleteCheck also makes room for another, so a source that was full no longer is.
func (s *Store) DeleteCheck(ctx context.Context, checkID string) error {
	return s.Tx(ctx, func(ctx context.Context) error {
		if err := s.leaveIncidents(ctx, `id = ?`, checkID); err != nil {
			return err
		}
		if _, err := s.exec(ctx, `UPDATE sources SET last_error = '' WHERE last_error <> '' AND id = (SELECT source_id FROM checks WHERE id = ?)`, checkID); err != nil {
			return err
		}
		return s.execOne(ctx, `DELETE FROM checks WHERE id = ?`, checkID)
	})
}

// Check rules -----------------------------------------------------------------

func (s *Store) CheckRules(ctx context.Context) ([]domain.CheckRule, error) {
	return all(ctx, s, func(r scanner) (v domain.CheckRule, err error) {
		err = r.Scan(&v.ID, &v.Position, &v.SourceID, &v.MatchName, jsonCol{&v.MatchLabels}, &v.ComponentID, &v.Impact, &v.GraceSeconds, &v.Muted, &v.Managed, timeCol{&v.CreatedAt}, timeCol{&v.UpdatedAt}, &v.Plugin, &v.Paused)
		return v, err
	}, `SELECT id, position, source_id, match_name, match_labels, component_id, impact, grace_seconds, muted, managed, created_at, updated_at`+fromPlugin("checkRule", "check_rules")+` FROM check_rules ORDER BY position, id`)
}

// ReplaceCheckRules swaps the whole ordered list.
func (s *Store) ReplaceCheckRules(ctx context.Context, rules []domain.CheckRule) error {
	return s.Tx(ctx, func(ctx context.Context) error {
		if _, err := s.exec(ctx, `DELETE FROM check_rules`); err != nil {
			return err
		}
		return s.insertCheckRules(ctx, rules, 0)
	})
}

func (s *Store) insertCheckRules(ctx context.Context, rules []domain.CheckRule, start int) error {
	now := s.clock.Now()
	for i := range rules {
		v := &rules[i]
		if v.ID == "" {
			v.ID = id.New("crl")
		}
		if v.CreatedAt.IsZero() {
			v.CreatedAt = now
		}
		v.Position, v.UpdatedAt = start+i, now
		if _, err := s.exec(ctx, `INSERT INTO check_rules (id, position, source_id, match_name, match_labels, component_id, impact, grace_seconds, muted, managed, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, v.ID, v.Position, v.SourceID, v.MatchName, asJSON(v.MatchLabels), v.ComponentID, v.Impact, v.GraceSeconds, v.Muted, v.Managed, ms(v.CreatedAt), ms(v.UpdatedAt)); err != nil {
			return err
		}
	}
	return nil
}

// Alerts ----------------------------------------------------------------------

// InsertAlert logs an alert. When the source already sent it, it reports false and only notes that it
// came again now.
func (s *Store) InsertAlert(ctx context.Context, a *domain.Alert) (inserted bool, err error) {
	if a.ID == "" {
		a.ID = id.New("alt")
	}
	a.ReceivedAt = s.clock.Now()
	n, err := s.exec(ctx, `INSERT INTO alerts (id, source_id, check_id, idempotency_key, state, title, summary, payload, occurred_at, received_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (source_id, idempotency_key) DO NOTHING`,
		a.ID, a.SourceID, a.CheckID, a.IdempotencyKey, string(a.State), a.Title, a.Summary, a.Payload, ms(a.OccurredAt), ms(a.ReceivedAt))
	if err != nil || n == 1 {
		return n == 1, err
	}
	_, err = s.exec(ctx, `UPDATE alerts SET received_at = ? WHERE source_id = ? AND idempotency_key = ?`, ms(a.ReceivedAt), a.SourceID, a.IdempotencyKey)
	return false, err
}

// Alerts returns the newest alerts of the given checks, or of all checks when none are given.
func (s *Store) Alerts(ctx context.Context, limit int, checkIDs ...string) ([]domain.Alert, error) {
	where, args := "", []any{}
	if len(checkIDs) > 0 {
		list, a := in(checkIDs)
		where, args = ` WHERE check_id IN `+list, a
	}
	return all(ctx, s, func(r scanner) (a domain.Alert, err error) {
		err = r.Scan(&a.ID, &a.SourceID, &a.CheckID, &a.State, &a.Title, &a.Summary, &a.Payload, timeCol{&a.OccurredAt}, timeCol{&a.ReceivedAt})
		return a, err
	}, `SELECT id, source_id, check_id, state, title, summary, payload, occurred_at, received_at FROM alerts`+where+` ORDER BY occurred_at DESC, id DESC LIMIT ?`, append(args, limit)...)
}

// PruneAlerts forgets old alerts, except the one that says when we last heard that a check fires. A
// monitor's own are kept until monitorsBefore, and so is the last one before that, which says how the
// time since then began.
func (s *Store) PruneAlerts(ctx context.Context, before, monitorsBefore time.Time) (int64, error) {
	n, err := s.exec(ctx, `DELETE FROM alerts WHERE received_at < ? AND source_id <> ? AND NOT (state = 'firing' AND check_id IN (SELECT id FROM checks WHERE state = 'firing')
		AND received_at = (SELECT MAX(received_at) FROM alerts later WHERE later.check_id = alerts.check_id AND later.state = 'firing'))`, ms(before), domain.BuiltinSourceID)
	if err != nil {
		return n, err
	}
	old, err := s.exec(ctx, `DELETE FROM alerts WHERE source_id = ? AND occurred_at < ? AND EXISTS (SELECT 1 FROM alerts later
		WHERE later.check_id = alerts.check_id AND later.occurred_at < ? AND (later.occurred_at, later.id) > (alerts.occurred_at, alerts.id))`,
		domain.BuiltinSourceID, ms(monitorsBefore), ms(monitorsBefore))
	return n + old, err
}
