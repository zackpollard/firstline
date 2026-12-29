package store

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

const incidentCols = `id, number, title, public_title, status, severity, title_locked, severity_locked, public, public_locked, automatic, hold_resolve,
	owner_kind, owner_id, summary, postmortem, postmortem_public, opened_at, active_since, acknowledged_at, stable_since, resolved_at, updated_at, version`

func scanIncident(r scanner) (v domain.Incident, err error) {
	err = r.Scan(&v.ID, &v.Number, &v.Title, &v.PublicTitle, &v.Status, &v.Severity, &v.TitleLocked, &v.SeverityLocked, &v.Public, &v.PublicLocked, &v.Automatic, &v.HoldResolve,
		&v.OwnerKind, &v.OwnerID, &v.Summary, &v.Postmortem, &v.PostmortemPublic, timeCol{&v.OpenedAt}, timeCol{&v.ActiveSince}, timePtrCol{&v.AcknowledgedAt},
		timePtrCol{&v.StableSince}, timePtrCol{&v.ResolvedAt}, timeCol{&v.UpdatedAt}, &v.Version)
	v.Components = []domain.IncidentComponent{}
	return v, err
}

// CreateIncident inserts an incident with the next number.
func (s *Store) CreateIncident(ctx context.Context, v *domain.Incident) error {
	now := s.clock.Now()
	v.ID, v.OpenedAt, v.ActiveSince, v.UpdatedAt, v.Version = id.New("inc"), now, now, now, 1
	if v.OwnerKind == "" {
		v.OwnerKind = domain.OwnerNone
	}
	return s.Tx(ctx, func(ctx context.Context) error {
		if err := s.LockOpenings(ctx); err != nil {
			return err
		}
		number, err := one(ctx, s, scanInt64, `SELECT COALESCE(MAX(number), 0) + 1 FROM incidents`)
		if err != nil {
			return err
		}
		v.Number = number
		_, err = s.exec(ctx, `INSERT INTO incidents (`+incidentCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			v.ID, v.Number, v.Title, v.PublicTitle, string(v.Status), string(v.Severity), v.TitleLocked, v.SeverityLocked, v.Public, v.PublicLocked, v.Automatic, v.HoldResolve,
			string(v.OwnerKind), v.OwnerID, v.Summary, v.Postmortem, v.PostmortemPublic, ms(v.OpenedAt), ms(v.ActiveSince), msPtr(v.AcknowledgedAt),
			msPtr(v.StableSince), msPtr(v.ResolvedAt), ms(v.UpdatedAt), v.Version)
		if err != nil {
			return err
		}
		return s.putIncidentComponents(ctx, v, now)
	})
}

// UpdateIncident saves every field if nobody else changed the row since it was
// read, and ErrConflict otherwise. It bumps v.Version.
func (s *Store) UpdateIncident(ctx context.Context, v *domain.Incident) error {
	return s.Tx(ctx, func(ctx context.Context) error {
		now := s.clock.Now()
		err := s.execOne(ctx, `UPDATE incidents SET title = ?, public_title = ?, status = ?, severity = ?, title_locked = ?, severity_locked = ?, public = ?, public_locked = ?,
				hold_resolve = ?, owner_kind = ?, owner_id = ?, summary = ?, postmortem = ?, postmortem_public = ?, active_since = ?, acknowledged_at = ?, stable_since = ?,
				resolved_at = ?, updated_at = ?, version = version + 1
			WHERE id = ? AND version = ?`,
			v.Title, v.PublicTitle, string(v.Status), string(v.Severity), v.TitleLocked, v.SeverityLocked, v.Public, v.PublicLocked,
			v.HoldResolve, string(v.OwnerKind), v.OwnerID, v.Summary, v.Postmortem, v.PostmortemPublic, ms(v.ActiveSince), msPtr(v.AcknowledgedAt), msPtr(v.StableSince),
			msPtr(v.ResolvedAt), ms(now), v.ID, v.Version)
		if errors.Is(err, domain.ErrNotFound) {
			return domain.ErrConflict
		}
		if err != nil {
			return err
		}
		v.UpdatedAt = now
		v.Version++
		return s.putIncidentComponents(ctx, v, now)
	})
}

func (s *Store) putIncidentComponents(ctx context.Context, v *domain.Incident, now time.Time) error {
	for n := range v.Components {
		v.Components[n].Remember(now)
	}
	for batch := range slices.Chunk(v.Components, 500) {
		var args []any
		for _, c := range batch {
			args = append(args, v.ID, c.ComponentID, cmp.Or(c.Impact, domain.ImpactNone), c.ManualImpact, c.WorstImpact, c.Root, ms(c.AddedAt), msPtr(c.RecoveredAt), msPtr(c.OutageEndedAt))
		}
		rows := strings.TrimSuffix(strings.Repeat("(?, ?, ?, ?, ?, ?, ?, ?, ?), ", len(batch)), ", ")
		_, err := s.exec(ctx, `INSERT INTO incident_components (incident_id, component_id, impact, manual_impact, worst_impact, root, added_at, recovered_at, outage_ended_at) VALUES `+rows+`
			ON CONFLICT (incident_id, component_id) DO UPDATE SET impact = excluded.impact, manual_impact = excluded.manual_impact, worst_impact = excluded.worst_impact, root = excluded.root, recovered_at = excluded.recovered_at, outage_ended_at = excluded.outage_ended_at`, args...)
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) Incident(ctx context.Context, incidentID string) (domain.Incident, error) {
	return s.incident(ctx, `id = ?`, incidentID)
}

func (s *Store) IncidentByNumber(ctx context.Context, number int64) (domain.Incident, error) {
	return s.incident(ctx, `number = ?`, number)
}

func (s *Store) incident(ctx context.Context, where string, arg any) (domain.Incident, error) {
	v, err := one(ctx, s, scanIncident, `SELECT `+incidentCols+` FROM incidents WHERE `+where, arg)
	if err != nil {
		return v, err
	}
	list := []domain.Incident{v}
	err = s.fillIncidentComponents(ctx, list)
	return list[0], err
}

// OpenIncidentIDs returns every open incident, optionally limited to one component.
func (s *Store) OpenIncidentIDs(ctx context.Context, componentID string) ([]string, error) {
	query := `SELECT id FROM incidents WHERE status <> 'resolved'`
	var args []any
	if componentID != "" {
		query += ` AND id IN (SELECT incident_id FROM incident_components WHERE component_id = ?)`
		args = append(args, componentID)
	}
	return all(ctx, s, scanString, query+" ORDER BY id", args...)
}

// IncidentFilter narrows Incidents. Zero fields match everything.
type IncidentFilter struct {
	Open          bool
	Resolved      bool
	PublicOnly    bool
	ComponentID   string
	CheckIDs      []string
	ResolvedSince time.Time
	OpenedSince   time.Time
	OpenedBefore  time.Time
	BeforeNumber  int64 // for paging through history
	Search        string
	Limit         int
}

// Incidents returns matching incidents, newest first. With ResolvedSince, the last one
// resolved comes first.
func (s *Store) Incidents(ctx context.Context, f IncidentFilter) ([]domain.Incident, error) {
	query, args, order := `SELECT `+incidentCols+` FROM incidents WHERE 1 = 1`, []any{}, `number DESC`
	if f.Open {
		query += ` AND status <> 'resolved'`
	}
	if f.Resolved {
		query += ` AND status = 'resolved'`
	}
	if f.PublicOnly {
		query += ` AND public = TRUE AND merged_into IS NULL`
	}
	if f.ComponentID != "" {
		query, args = query+` AND id IN (SELECT incident_id FROM incident_components WHERE component_id = ?)`, append(args, f.ComponentID)
	}
	if f.CheckIDs != nil {
		list, a := in(f.CheckIDs)
		query, args = query+` AND id IN (SELECT incident_id FROM incident_checks WHERE check_id IN `+list+`)`, append(args, a...)
	}
	if !f.ResolvedSince.IsZero() {
		query, args, order = query+` AND resolved_at >= ?`, append(args, ms(f.ResolvedSince)), `resolved_at DESC, number DESC`
	}
	if !f.OpenedSince.IsZero() {
		query, args = query+` AND opened_at >= ?`, append(args, ms(f.OpenedSince))
	}
	if !f.OpenedBefore.IsZero() {
		query, args = query+` AND opened_at < ?`, append(args, ms(f.OpenedBefore))
	}
	if f.BeforeNumber > 0 {
		query, args = query+` AND number < ?`, append(args, f.BeforeNumber)
	}
	if f.Search != "" {
		pattern := "%" + escapeLike(f.Search) + "%"
		query += ` AND (LOWER(title) LIKE LOWER(?) ESCAPE '\' OR LOWER(summary) LIKE LOWER(?) ESCAPE '\' OR LOWER(postmortem) LIKE LOWER(?) ESCAPE '\')`
		args = append(args, pattern, pattern, pattern)
	}
	if f.Limit <= 0 {
		f.Limit = 100
	}
	list, err := all(ctx, s, scanIncident, query+` ORDER BY `+order+` LIMIT ?`, append(args, f.Limit)...)
	if err != nil {
		return nil, err
	}
	return list, s.fillIncidentComponents(ctx, list)
}

// fillIncidentComponents also fills in the merges. Some lists have no limit, and a statement may only
// have so many parameters.
func (s *Store) fillIncidentComponents(ctx context.Context, list []domain.Incident) error {
	for batch := range slices.Chunk(list, 500) {
		if err := s.fillIncidentBatch(ctx, batch); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) fillIncidentBatch(ctx context.Context, list []domain.Incident) error {
	ids, at := make([]string, len(list)), map[string]int{}
	for i, v := range list {
		ids[i], at[v.ID] = v.ID, i
	}
	type row struct {
		incidentID string
		domain.IncidentComponent
	}
	marks, args := in(ids)
	rows, err := all(ctx, s, func(r scanner) (v row, err error) {
		err = r.Scan(&v.incidentID, &v.ComponentID, &v.Impact, &v.ManualImpact, &v.WorstImpact, &v.Root, timeCol{&v.AddedAt}, timePtrCol{&v.RecoveredAt}, &v.Unproven, timePtrCol{&v.OutageEndedAt})
		return v, err
	}, `SELECT incident_id, component_id, impact, manual_impact, worst_impact, root, added_at, recovered_at,
		recovered_at IS NOT NULL AND EXISTS (SELECT 1 FROM incident_checks l JOIN incident_check_states v ON v.incident_id = l.incident_id AND v.check_id = l.check_id
			WHERE l.incident_id = i.incident_id AND l.counted_component = i.component_id AND v.state = 'unknown'
			AND v.at = (SELECT MAX(at) FROM incident_check_states WHERE incident_id = v.incident_id AND check_id = v.check_id)),
		outage_ended_at FROM incident_components i WHERE incident_id IN `+marks+` ORDER BY root DESC, added_at, component_id`, args...)
	if err != nil {
		return err
	}
	for _, r := range rows {
		// A row from before the upgrade, or from a leader of an earlier version during it, doesn't
		// say when an outage ended. Then it ended when the component recovered or, if it hasn't, joined.
		r.Remember(*cmp.Or(r.RecoveredAt, &r.AddedAt))
		i := at[r.incidentID]
		list[i].Components = append(list[i].Components, r.IncidentComponent)
	}
	return s.fillMerges(ctx, list, ids, at)
}

// Incident checks -------------------------------------------------------------

// JoinIncidentCheck records a check in an incident. A cleared check that joins
// again counts as joining now.
func (s *Store) JoinIncidentCheck(ctx context.Context, incidentID, checkID string) error {
	return s.Tx(ctx, func(ctx context.Context) error {
		c, err := s.Check(ctx, checkID)
		if err != nil {
			return err
		}
		last, err := one(ctx, s, scanString, `SELECT COALESCE((SELECT state FROM incident_check_states WHERE incident_id = ? AND check_id = ? ORDER BY at DESC LIMIT 1), 'unknown')`, incidentID, checkID)
		if err != nil {
			return err
		}
		now := s.clock.Now()
		at := now // while it was muted it didn't count, even if it failed all along
		if last != string(domain.CheckUnknown) {
			at = c.StateSince // it may have failed again well before anything looked
		}
		if c.SourceID == domain.BuiltinSourceID && c.State == domain.CheckFiring {
			said, err := s.LatestAlert(ctx, checkID)
			if err != nil {
				return err
			}
			if said.State == domain.CheckUnknown {
				c.State = unseen
			}
		}
		if err := s.addCheckState(ctx, incidentID, checkID, at, c.State); err != nil {
			return err
		}
		_, err = s.exec(ctx, `INSERT INTO incident_checks (incident_id, check_id, joined_at) VALUES (?, ?, ?)
		ON CONFLICT (incident_id, check_id) DO UPDATE SET
			joined_at = CASE WHEN incident_checks.cleared_at IS NULL THEN incident_checks.joined_at ELSE excluded.joined_at END, cleared_at = NULL`, incidentID, checkID, ms(now))
		return err
	})
}

// addCheckState keeps what a check of an incident reports. A source's clock may be behind ours,
// so nothing goes before what came earlier.
func (s *Store) addCheckState(ctx context.Context, incidentID, checkID string, at time.Time, state domain.CheckState) error {
	_, err := s.exec(ctx, `INSERT INTO incident_check_states (incident_id, check_id, state, runner_id, at)
		SELECT ?, ?, ?, COALESCE((SELECT p.runner_id FROM checks c JOIN components p ON p.id = c.component_id WHERE c.id = ?), ''), MAX(at)
		FROM (SELECT CAST(? AS BIGINT) AS at UNION ALL SELECT (SELECT MAX(at) FROM incident_check_states WHERE incident_id = ? AND check_id = ?)) v WHERE TRUE
		ON CONFLICT (incident_id, check_id, at) DO UPDATE SET state = excluded.state, runner_id = excluded.runner_id`,
		incidentID, checkID, string(state), checkID, ms(at), incidentID, checkID)
	return err
}

// followRunners takes note of the runner that open incidents' checks are about from here on, after
// a check, a component or a runner has changed. What ran before stays with the one it was about then.
func (s *Store) followRunners(ctx context.Context, changedID string) error {
	type moved struct {
		incidentID, checkID string
		state               domain.CheckState
	}
	list, err := all(ctx, s, func(r scanner) (v moved, err error) {
		err = r.Scan(&v.incidentID, &v.checkID, &v.state)
		return v, err
	}, `SELECT v.incident_id, v.check_id, v.state FROM checks c LEFT JOIN components p ON p.id = c.component_id
		JOIN incident_check_states v ON v.incident_id = c.incident_id AND v.check_id = c.id
			AND v.at = (SELECT MAX(at) FROM incident_check_states WHERE incident_id = c.incident_id AND check_id = c.id)
		WHERE (c.id = ? OR c.component_id = ? OR v.runner_id = ?) AND v.runner_id <> COALESCE(p.runner_id, '')`, changedID, changedID, changedID)
	if err != nil {
		return err
	}
	for _, v := range list {
		if err := s.addCheckState(ctx, v.incidentID, v.checkID, s.clock.Now(), v.state); err != nil {
			return err
		}
	}
	return nil
}

// ClearIncidentCheck takes note that a check no longer counts. Unless it recovered, nobody knows
// how it is from here on.
func (s *Store) ClearIncidentCheck(ctx context.Context, incidentID, checkID string) error {
	return s.Tx(ctx, func(ctx context.Context) error {
		c, err := s.Check(ctx, checkID)
		if err != nil {
			return err
		}
		now := s.clock.Now()
		if c.State != domain.CheckOK {
			c.State, c.StateSince = domain.CheckUnknown, now
		}
		if err := s.addCheckState(ctx, incidentID, checkID, c.StateSince, c.State); err != nil {
			return err
		}
		return s.execOne(ctx, `UPDATE incident_checks SET cleared_at = COALESCE(cleared_at, ?) WHERE incident_id = ? AND check_id = ?`, ms(now), incidentID, checkID)
	})
}

func (s *Store) IncidentChecks(ctx context.Context, incidentID string) ([]domain.IncidentCheck, error) {
	return all(ctx, s, func(r scanner) (v domain.IncidentCheck, err error) {
		err = r.Scan(&v.IncidentID, &v.CheckID, timeCol{&v.JoinedAt}, timePtrCol{&v.ClearedAt})
		return v, err
	}, `SELECT incident_id, check_id, joined_at, cleared_at FROM incident_checks WHERE incident_id = ? ORDER BY joined_at, check_id`, incidentID)
}

// Updates ---------------------------------------------------------------------

func scanUpdate(r scanner) (u domain.Update, err error) {
	err = r.Scan(&u.ID, &u.IncidentID, &u.MaintenanceID, &u.Status, &u.Body, &u.Actor.Kind, &u.Actor.ID, timeCol{&u.CreatedAt}, timePtrCol{&u.EditedAt})
	return u, err
}

const updateCols = `id, incident_id, maintenance_id, status, body, actor_kind, actor_id, created_at, edited_at`

func (s *Store) InsertUpdate(ctx context.Context, u *domain.Update) error {
	u.ID, u.CreatedAt = id.New("upd"), s.clock.Now()
	_, err := s.exec(ctx, `INSERT INTO updates (`+updateCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		u.ID, u.IncidentID, u.MaintenanceID, u.Status, u.Body, string(u.Actor.Kind), u.Actor.ID, ms(u.CreatedAt), msPtr(u.EditedAt))
	return err
}

func (s *Store) EditUpdate(ctx context.Context, updateID, body string) error {
	return s.execOne(ctx, `UPDATE updates SET body = ?, edited_at = ? WHERE id = ?`, body, ms(s.clock.Now()), updateID)
}

func (s *Store) Update(ctx context.Context, updateID string) (domain.Update, error) {
	return one(ctx, s, scanUpdate, `SELECT `+updateCols+` FROM updates WHERE id = ?`, updateID)
}

// IncidentUpdates returns public updates of incidents, newest first.
func (s *Store) IncidentUpdates(ctx context.Context, incidentIDs ...string) ([]domain.Update, error) {
	list, args := in(incidentIDs)
	return all(ctx, s, scanUpdate, `SELECT `+updateCols+` FROM updates WHERE incident_id IN `+list+` ORDER BY created_at DESC, id DESC`, args...)
}

func (s *Store) MaintenanceUpdates(ctx context.Context, maintenanceIDs ...string) ([]domain.Update, error) {
	list, args := in(maintenanceIDs)
	return all(ctx, s, scanUpdate, `SELECT `+updateCols+` FROM updates WHERE maintenance_id IN `+list+` ORDER BY created_at DESC, id DESC`, args...)
}

// SeverityLocker includes incidents opened with an explicit severity.
func (s *Store) SeverityLocker(ctx context.Context, id string) (string, error) {
	return one(ctx, s, scanString, `SELECT COALESCE(NULLIF(u.name, ''), t.actor_id)
		FROM timeline t LEFT JOIN users u ON u.id = t.actor_id
		WHERE t.incident_id = ? AND t.kind IN ('severity', 'opened') AND t.actor_kind = 'user'
		ORDER BY t.seq DESC LIMIT 1`, id)
}

// Timeline --------------------------------------------------------------------

func (s *Store) AppendTimeline(ctx context.Context, e *domain.TimelineEntry) error {
	e.ID, e.CreatedAt = id.New("tml"), s.clock.Now()
	if len(e.Data) == 0 {
		e.Data = json.RawMessage(`{}`)
	}
	seq, err := one(ctx, s, scanInt64, `INSERT INTO timeline (id, incident_id, kind, actor_kind, actor_id, title, body, data, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING seq`,
		e.ID, e.IncidentID, string(e.Kind), string(e.Actor.Kind), e.Actor.ID, e.Title, e.Body, string(e.Data), ms(e.CreatedAt))
	e.Seq = seq
	return translate(err)
}

const timelineCols = `seq, id, incident_id, kind, actor_kind, actor_id, title, body, data, created_at`

func scanTimelineEntry(r scanner) (e domain.TimelineEntry, err error) {
	var data string
	err = r.Scan(&e.Seq, &e.ID, &e.IncidentID, &e.Kind, &e.Actor.Kind, &e.Actor.ID, &e.Title, &e.Body, &data, timeCol{&e.CreatedAt})
	e.Data = json.RawMessage(data)
	return e, err
}

// Timeline returns entries after a sequence number, oldest first.
func (s *Store) Timeline(ctx context.Context, incidentID string, afterSeq int64, limit int) ([]domain.TimelineEntry, error) {
	return all(ctx, s, scanTimelineEntry, `SELECT `+timelineCols+` FROM timeline
		WHERE incident_id = ? AND seq > ? ORDER BY seq LIMIT ?`, incidentID, afterSeq, limit)
}

func escapeLike(v string) string {
	out := make([]rune, 0, len(v))
	for _, r := range v {
		if r == '\\' || r == '%' || r == '_' {
			out = append(out, '\\')
		}
		out = append(out, r)
	}
	return string(out)
}
