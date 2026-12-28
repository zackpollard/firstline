package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

// Groups ----------------------------------------------------------------------

func scanGroup(r scanner) (g domain.ComponentGroup, err error) {
	err = r.Scan(&g.ID, &g.Slug, &g.Name, &g.Position, &g.Collapsed, &g.Managed, timeCol{&g.CreatedAt}, timeCol{&g.UpdatedAt})
	return g, err
}

const groupCols = `id, slug, name, position, collapsed, managed, created_at, updated_at`

func (s *Store) Groups(ctx context.Context) ([]domain.ComponentGroup, error) {
	return all(ctx, s, scanGroup, `SELECT `+groupCols+` FROM component_groups ORDER BY position, name`)
}

func (s *Store) Group(ctx context.Context, groupID string) (domain.ComponentGroup, error) {
	return one(ctx, s, scanGroup, `SELECT `+groupCols+` FROM component_groups WHERE id = ?`, groupID)
}

// PutGroup inserts a group, or updates it when the ID exists. It fills in ID and times.
func (s *Store) PutGroup(ctx context.Context, g *domain.ComponentGroup) error {
	now := s.clock.Now()
	if g.ID == "" {
		g.ID, g.CreatedAt = id.New("grp"), now
	}
	g.UpdatedAt = now
	_, err := s.exec(ctx, `INSERT INTO component_groups (`+groupCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET slug = excluded.slug, name = excluded.name, position = excluded.position,
			collapsed = excluded.collapsed, managed = excluded.managed, updated_at = excluded.updated_at`,
		g.ID, g.Slug, g.Name, g.Position, g.Collapsed, g.Managed, ms(g.CreatedAt), ms(g.UpdatedAt))
	return err
}

func (s *Store) DeleteGroup(ctx context.Context, groupID string) error {
	return s.execOne(ctx, `DELETE FROM component_groups WHERE id = ?`, groupID)
}

// Components ------------------------------------------------------------------

const componentCols = `id, slug, name, description, group_id, position, public, critical, always_page, escalation_policy_id, runner_id,
	status, status_since, override_status, override_reason, managed, created_at, updated_at`

func scanComponent(r scanner) (c domain.Component, err error) {
	err = r.Scan(&c.ID, &c.Slug, &c.Name, &c.Description, &c.GroupID, &c.Position, &c.Public, &c.Critical, &c.AlwaysPage, &c.EscalationPolicyID, &c.RunnerID,
		&c.Status, timeCol{&c.StatusSince}, &c.OverrideStatus, &c.OverrideReason, &c.Managed, timeCol{&c.CreatedAt}, timeCol{&c.UpdatedAt})
	c.DependsOn = []string{}
	return c, err
}

// Components returns every component in display order with its direct dependencies.
func (s *Store) Components(ctx context.Context) ([]domain.Component, error) {
	list, err := all(ctx, s, scanComponent, `SELECT `+componentCols+` FROM components ORDER BY position, name`)
	if err != nil {
		return nil, err
	}
	deps, err := s.Dependencies(ctx)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if up := deps[list[i].ID]; up != nil {
			list[i].DependsOn = up
		}
	}
	return list, nil
}

func (s *Store) Component(ctx context.Context, componentID string) (domain.Component, error) {
	return s.component(ctx, `id = ?`, componentID)
}

func (s *Store) ComponentBySlug(ctx context.Context, slug string) (domain.Component, error) {
	return s.component(ctx, `slug = ?`, slug)
}

func (s *Store) component(ctx context.Context, where string, arg any) (domain.Component, error) {
	c, err := one(ctx, s, scanComponent, `SELECT `+componentCols+` FROM components WHERE `+where, arg)
	if err != nil {
		return c, err
	}
	c.DependsOn, err = all(ctx, s, scanString, `SELECT depends_on FROM component_deps WHERE component_id = ? ORDER BY depends_on`, c.ID)
	return c, err
}

// Dependencies maps each component to the components it directly needs.
func (s *Store) Dependencies(ctx context.Context) (map[string][]string, error) {
	type edge struct{ from, to string }
	edges, err := all(ctx, s, func(r scanner) (e edge, err error) { err = r.Scan(&e.from, &e.to); return },
		`SELECT component_id, depends_on FROM component_deps ORDER BY component_id, depends_on`)
	if err != nil {
		return nil, err
	}
	deps := map[string][]string{}
	for _, e := range edges {
		deps[e.from] = append(deps[e.from], e.to)
	}
	return deps, nil
}

// PutComponent inserts or updates a component's definition and dependencies. It
// never touches the projected status of an existing component. A new one starts
// operational with an open status interval.
func (s *Store) PutComponent(ctx context.Context, c *domain.Component) error {
	return s.Tx(ctx, func(ctx context.Context) error {
		now := s.clock.Now()
		created := c.ID == ""
		if created {
			c.ID, c.CreatedAt, c.StatusSince, c.Status = id.New("cmp"), now, now, domain.StatusOperational
		}
		c.UpdatedAt = now
		_, err := s.exec(ctx, `INSERT INTO components (`+componentCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (id) DO UPDATE SET slug = excluded.slug, name = excluded.name, description = excluded.description,
				group_id = excluded.group_id, position = excluded.position, public = excluded.public, critical = excluded.critical,
				always_page = excluded.always_page, escalation_policy_id = excluded.escalation_policy_id, runner_id = excluded.runner_id,
				override_status = excluded.override_status, override_reason = excluded.override_reason, managed = excluded.managed, updated_at = excluded.updated_at`,
			c.ID, c.Slug, c.Name, c.Description, c.GroupID, c.Position, c.Public, c.Critical, c.AlwaysPage, c.EscalationPolicyID, c.RunnerID,
			string(c.Status), ms(c.StatusSince), c.OverrideStatus, c.OverrideReason, c.Managed, ms(c.CreatedAt), ms(c.UpdatedAt))
		if err != nil {
			return err
		}
		if _, err := s.exec(ctx, `DELETE FROM component_deps WHERE component_id = ?`, c.ID); err != nil {
			return err
		}
		for _, up := range c.DependsOn {
			if _, err := s.exec(ctx, `INSERT INTO component_deps (component_id, depends_on) VALUES (?, ?)`, c.ID, up); err != nil {
				return err
			}
		}
		if !created {
			return s.followRunners(ctx, c.ID)
		}
		_, err = s.exec(ctx, `INSERT INTO status_intervals (id, component_id, status, started_at) VALUES (?, ?, ?, ?)`,
			id.New("siv"), c.ID, string(c.Status), ms(now))
		return err
	})
}

// CheckComponentRemoval says what still needs a component that someone wants to delete.
func (s *Store) CheckComponentRemoval(ctx context.Context, c domain.Component) error {
	names, err := all(ctx, s, scanString, `SELECT name FROM components WHERE id IN
 (SELECT component_id FROM component_deps WHERE depends_on=?) ORDER BY name,id`, c.ID)
	if err != nil {
		return err
	}
	if len(names) > 0 {
		return domain.Conflict("Remove the dependency on %s from %s first.", c.Name, strings.Join(names, ", "))
	}
	windows, err := all(ctx, s, scanString, `SELECT title FROM maintenances WHERE status IN ('scheduled','active')
 AND id IN (SELECT maintenance_id FROM maintenance_components WHERE component_id=?) ORDER BY title,id`, c.ID)
	if err != nil {
		return err
	}
	if len(windows) > 0 {
		return domain.Conflict("%s is part of the maintenance window %s.", c.Name, strings.Join(windows, ", "))
	}
	return nil
}

func (s *Store) DeleteComponent(ctx context.Context, componentID string) error {
	return s.execOne(ctx, `DELETE FROM components WHERE id = ?`, componentID)
}

// SetComponentStatus records a projected status change. It reports false when
// the component already had that status.
func (s *Store) SetComponentStatus(ctx context.Context, componentID string, status domain.ComponentStatus, at time.Time) (changed bool, err error) {
	err = s.Tx(ctx, func(ctx context.Context) error {
		n, err := s.exec(ctx, `UPDATE components SET status = ?, status_since = ?, updated_at = ? WHERE id = ? AND status <> ?`,
			string(status), ms(at), ms(at), componentID, string(status))
		if err != nil || n == 0 {
			return err
		}
		changed = true
		if _, err := s.exec(ctx, `UPDATE status_intervals SET ended_at = ? WHERE component_id = ? AND ended_at IS NULL`, ms(at), componentID); err != nil {
			return err
		}
		_, err = s.exec(ctx, `INSERT INTO status_intervals (id, component_id, status, started_at) VALUES (?, ?, ?, ?)`,
			id.New("siv"), componentID, string(status), ms(at))
		return err
	})
	return changed, err
}

// StatusIntervals returns intervals overlapping [from, to), oldest first.
func (s *Store) StatusIntervals(ctx context.Context, from, to time.Time, componentIDs ...string) ([]domain.StatusInterval, error) {
	list, args := in(componentIDs)
	return all(ctx, s, func(r scanner) (v domain.StatusInterval, err error) {
		err = r.Scan(&v.ID, &v.ComponentID, &v.Status, timeCol{&v.StartedAt}, timePtrCol{&v.EndedAt})
		return v, err
	}, `SELECT id, component_id, status, started_at, ended_at FROM status_intervals
		WHERE started_at < ? AND (ended_at IS NULL OR ended_at > ?) AND component_id IN `+list+` ORDER BY component_id, started_at`,
		append([]any{ms(to), ms(from)}, args...)...)
}

// Maintenance -----------------------------------------------------------------

const maintenanceCols = `id, title, description, status, public, starts_at, ends_at, started_at, completed_at, created_by, created_at, updated_at`

func scanMaintenance(r scanner) (m domain.Maintenance, err error) {
	err = r.Scan(&m.ID, &m.Title, &m.Description, &m.Status, &m.Public, timeCol{&m.StartsAt}, timeCol{&m.EndsAt},
		timePtrCol{&m.StartedAt}, timePtrCol{&m.CompletedAt}, &m.CreatedBy, timeCol{&m.CreatedAt}, timeCol{&m.UpdatedAt})
	m.ComponentIDs = []string{}
	return m, err
}

// Maintenances returns windows with any of the given statuses, or all of them, latest start first.
func (s *Store) Maintenances(ctx context.Context, limit int, statuses ...domain.MaintenanceStatus) ([]domain.Maintenance, error) {
	query, args := `SELECT `+maintenanceCols+` FROM maintenances`, []any{}
	if len(statuses) > 0 {
		names := make([]string, len(statuses))
		for i, st := range statuses {
			names[i] = string(st)
		}
		list, a := in(names)
		query, args = query+` WHERE status IN `+list, a
	}
	found, err := all(ctx, s, scanMaintenance, query+` ORDER BY starts_at DESC, id DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	return found, s.fillMaintenanceComponents(ctx, found)
}

// MaintenanceAround returns the windows under way, those that ended since a time and those that are
// due to start before another, latest start first.
func (s *Store) MaintenanceAround(ctx context.Context, since, before time.Time) ([]domain.Maintenance, error) {
	found, err := all(ctx, s, scanMaintenance, `SELECT `+maintenanceCols+` FROM maintenances
		WHERE status = 'active' OR status = 'completed' AND completed_at >= ? OR status = 'scheduled' AND starts_at < ?
		ORDER BY starts_at DESC, id DESC`, ms(since), ms(before))
	if err != nil {
		return nil, err
	}
	return found, s.fillMaintenanceComponents(ctx, found)
}

func (s *Store) Maintenance(ctx context.Context, maintenanceID string) (domain.Maintenance, error) {
	m, err := one(ctx, s, scanMaintenance, `SELECT `+maintenanceCols+` FROM maintenances WHERE id = ?`, maintenanceID)
	if err != nil {
		return m, err
	}
	list := []domain.Maintenance{m}
	err = s.fillMaintenanceComponents(ctx, list)
	return list[0], err
}

func (s *Store) fillMaintenanceComponents(ctx context.Context, list []domain.Maintenance) error {
	ids, at := make([]string, len(list)), map[string]int{}
	for i, m := range list {
		ids[i], at[m.ID] = m.ID, i
	}
	marks, args := in(ids)
	pairs, err := all(ctx, s, scanPair, `SELECT maintenance_id, component_id FROM maintenance_components WHERE maintenance_id IN `+marks+` ORDER BY component_id`, args...)
	if err != nil {
		return err
	}
	for _, p := range pairs {
		i := at[p[0]]
		list[i].ComponentIDs = append(list[i].ComponentIDs, p[1])
	}
	return nil
}

// PutMaintenance saves a window's details. An existing window keeps its status;
// use MoveMaintenance for that.
func (s *Store) PutMaintenance(ctx context.Context, m *domain.Maintenance) error {
	return s.Tx(ctx, func(ctx context.Context) error {
		if err := s.LockProjector(ctx); err != nil {
			return err
		}
		now := s.clock.Now()
		if m.ID == "" {
			m.ID, m.CreatedAt = id.New("mnt"), now
		}
		m.UpdatedAt = now
		_, err := s.exec(ctx, `INSERT INTO maintenances (`+maintenanceCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (id) DO UPDATE SET title = excluded.title, description = excluded.description,
				public = excluded.public, starts_at = excluded.starts_at, ends_at = excluded.ends_at, updated_at = excluded.updated_at`,
			m.ID, m.Title, m.Description, string(m.Status), m.Public, ms(m.StartsAt), ms(m.EndsAt), msPtr(m.StartedAt), msPtr(m.CompletedAt),
			m.CreatedBy, ms(m.CreatedAt), ms(m.UpdatedAt))
		if err != nil {
			return err
		}
		if _, err := s.exec(ctx, `DELETE FROM maintenance_components WHERE maintenance_id = ?`, m.ID); err != nil {
			return err
		}
		for _, c := range m.ComponentIDs {
			if _, err := s.exec(ctx, `INSERT INTO maintenance_components (maintenance_id, component_id) VALUES (?, ?)`, m.ID, c); err != nil {
				return err
			}
		}
		return nil
	})
}

// MoveMaintenance changes a window's status if it's still in from, and returns
// ErrConflict if not.
func (s *Store) MoveMaintenance(ctx context.Context, maintenanceID string, from, to domain.MaintenanceStatus, at time.Time) error {
	column := ""
	switch to {
	case domain.MaintenanceActive:
		column = `, started_at = ?`
	case domain.MaintenanceCompleted, domain.MaintenanceCancelled:
		column = `, completed_at = ?`
	}
	args := []any{string(to), ms(at)}
	if column != "" {
		args = append(args, ms(at))
	}
	err := s.execOne(ctx, `UPDATE maintenances SET status = ?, updated_at = ?`+column+` WHERE id = ? AND status = ?`, append(args, maintenanceID, string(from))...)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.ErrConflict
	}
	return err
}

func scanString(r scanner) (v string, err error)  { err = r.Scan(&v); return v, err }
func scanInt64(r scanner) (v int64, err error)    { err = r.Scan(&v); return v, err }
func scanPair(r scanner) (v [2]string, err error) { err = r.Scan(&v[0], &v[1]); return v, err }
