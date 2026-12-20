package store

import (
	"context"
	"encoding/json"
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
	return s.execOne(ctx, `DELETE FROM sources WHERE id = ?`, sourceID)
}

// Checks ----------------------------------------------------------------------

const checkCols = `id, source_id, external_key, name, component_id, impact, grace_seconds, muted, state, state_since, summary, labels, url,
	incident_id, last_incident_id, suppressed_by, suppressed_until, managed, last_seen_at, created_at`

func scanCheck(r scanner) (c domain.Check, err error) {
	err = r.Scan(&c.ID, &c.SourceID, &c.ExternalKey, &c.Name, &c.ComponentID, &c.Impact, &c.GraceSeconds, &c.Muted, &c.State, timeCol{&c.StateSince},
		&c.Summary, jsonCol{&c.Labels}, &c.URL, &c.IncidentID, &c.LastIncidentID, &c.SuppressedBy, timePtrCol{&c.SuppressedUntil},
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
		query += ` AND component_id IS NULL`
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
	if c.Impact == "" {
		c.Impact = domain.ImpactOutage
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
	_, err := s.exec(ctx, `INSERT INTO checks (`+checkCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.SourceID, c.ExternalKey, c.Name, c.ComponentID, string(c.Impact), c.GraceSeconds, c.Muted, string(c.State), ms(c.StateSince),
		c.Summary, asJSON(c.Labels), c.URL, c.IncidentID, c.LastIncidentID, c.SuppressedBy, msPtr(c.SuppressedUntil), c.Managed, ms(c.LastSeenAt), ms(now))
	return err
}

// ConfigureCheck saves the fields people edit: name, component, impact, grace and mute.
func (s *Store) ConfigureCheck(ctx context.Context, c *domain.Check) error {
	return s.execOne(ctx, `UPDATE checks SET name = ?, component_id = ?, impact = ?, grace_seconds = ?, muted = ?, managed = ? WHERE id = ?`,
		c.Name, c.ComponentID, string(c.Impact), c.GraceSeconds, c.Muted, c.Managed, c.ID)
}

// ObserveCheck saves what a source reported. StateSince only moves when the state changes.
func (s *Store) ObserveCheck(ctx context.Context, checkID string, state domain.CheckState, summary, url string, labels map[string]string, occurredAt time.Time) error {
	return s.execOne(ctx, `UPDATE checks SET
			state_since = CASE WHEN state = ? THEN state_since ELSE ? END,
			state = ?, summary = ?, url = ?, labels = ?, last_seen_at = ?
		WHERE id = ?`, string(state), ms(occurredAt), string(state), summary, url, asJSON(labels), ms(s.clock.Now()), checkID)
}

// LinkCheck attaches a check to an incident, or detaches it with a nil incident.
// The last incident is remembered either way.
func (s *Store) LinkCheck(ctx context.Context, checkID string, incidentID *string) error {
	if incidentID == nil {
		return s.execOne(ctx, `UPDATE checks SET incident_id = NULL WHERE id = ?`, checkID)
	}
	return s.execOne(ctx, `UPDATE checks SET incident_id = ?, last_incident_id = ?, suppressed_by = NULL WHERE id = ?`, *incidentID, *incidentID, checkID)
}

// SuppressCheck marks a check as explained by maintenance. Passing nil lifts it
// and records when, so grace can start again from there.
func (s *Store) SuppressCheck(ctx context.Context, checkID string, maintenanceID *string, until *time.Time) error {
	return s.execOne(ctx, `UPDATE checks SET suppressed_by = ?, suppressed_until = ? WHERE id = ?`, maintenanceID, msPtr(until), checkID)
}

func (s *Store) DeleteCheck(ctx context.Context, checkID string) error {
	return s.execOne(ctx, `DELETE FROM checks WHERE id = ?`, checkID)
}

// Alerts ----------------------------------------------------------------------

// InsertAlert logs an alert. It reports false when the source already sent it.
func (s *Store) InsertAlert(ctx context.Context, a *domain.Alert) (inserted bool, err error) {
	if a.ID == "" {
		a.ID = id.New("alt")
	}
	a.ReceivedAt = s.clock.Now()
	n, err := s.exec(ctx, `INSERT INTO alerts (id, source_id, check_id, idempotency_key, state, title, summary, payload, occurred_at, received_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (source_id, idempotency_key) DO NOTHING`,
		a.ID, a.SourceID, a.CheckID, a.IdempotencyKey, string(a.State), a.Title, a.Summary, a.Payload, ms(a.OccurredAt), ms(a.ReceivedAt))
	return n == 1, err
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

func (s *Store) PruneAlerts(ctx context.Context, before time.Time) (int64, error) {
	return s.exec(ctx, `DELETE FROM alerts WHERE received_at < ?`, ms(before))
}
