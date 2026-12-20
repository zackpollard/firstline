package incident

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

type Maintenance struct{ d Deps }

func NewMaintenance(d Deps) *Maintenance { return &Maintenance{d: d} }

var _ core.Ticker = (*Maintenance)(nil)

func (m *Maintenance) Schedule(ctx context.Context, by domain.Actor, in domain.Maintenance) (*domain.Maintenance, error) {
	in.ID = ""
	return m.save(ctx, by, in, true)
}

func (m *Maintenance) Edit(ctx context.Context, by domain.Actor, in domain.Maintenance) (*domain.Maintenance, error) {
	return m.save(ctx, by, in, false)
}

func (m *Maintenance) save(ctx context.Context, by domain.Actor, in domain.Maintenance, create bool) (*domain.Maintenance, error) {
	in.StartsAt = in.StartsAt.UTC().Truncate(time.Millisecond)
	in.EndsAt = in.EndsAt.UTC().Truncate(time.Millisecond)
	in.ComponentIDs = slices.Clone(in.ComponentIDs)
	slices.Sort(in.ComponentIDs)
	w := domain.Maintenance{Status: domain.MaintenanceScheduled, CreatedBy: by.ID}
	err := m.d.Store.Tx(ctx, func(ctx context.Context) error {
		now := m.d.Clock.Now()
		action := "schedule"
		if !create {
			old, err := m.d.Store.MaintenanceForChange(ctx, in.ID)
			if err != nil {
				return err
			}
			switch old.Status {
			case domain.MaintenanceScheduled:
			case domain.MaintenanceActive:
				if !old.StartsAt.Equal(in.StartsAt) || !slices.Equal(old.ComponentIDs, in.ComponentIDs) || old.Public != in.Public {
					return domain.Conflict("only the end time, title and description can change during maintenance")
				}
			default:
				return domain.Conflict("this maintenance is over")
			}
			w, action = old, "edit"
			if w.Title == in.Title && w.Description == in.Description && w.Public == in.Public && w.StartsAt.Equal(in.StartsAt) && w.EndsAt.Equal(in.EndsAt) && slices.Equal(w.ComponentIDs, in.ComponentIDs) {
				return nil
			}
		}
		if err := m.validate(ctx, by, in, now); err != nil {
			return err
		}
		w.Title, w.Description, w.Public = in.Title, in.Description, in.Public
		w.ComponentIDs, w.StartsAt, w.EndsAt = in.ComponentIDs, in.StartsAt, in.EndsAt
		if err := m.d.Store.PutMaintenance(ctx, &w); err != nil {
			return err
		}
		if w.Status == domain.MaintenanceScheduled && !w.StartsAt.After(now) {
			if err := m.move(ctx, by, &w, domain.MaintenanceActive, now); err != nil {
				return err
			}
		} else if err := m.changed(ctx, by, w, action); err != nil {
			return err
		}
		return m.d.Projector.Recompute(ctx)
	})
	if err != nil {
		return nil, err
	}
	return &w, nil
}

func (m *Maintenance) validate(ctx context.Context, by domain.Actor, w domain.Maintenance, now time.Time) error {
	switch {
	case strings.TrimSpace(w.Title) == "":
		return domain.Invalid("title", "is required")
	case w.StartsAt.IsZero():
		return domain.Invalid("startsAt", "is required")
	case !w.EndsAt.After(w.StartsAt) || !w.EndsAt.After(now):
		return domain.Invalid("endsAt", "must be in the future and after the start")
	case len(w.ComponentIDs) == 0:
		return domain.Invalid("componentIds", "choose at least one component")
	}
	for i, id := range w.ComponentIDs {
		if i > 0 && id == w.ComponentIDs[i-1] {
			return domain.Invalid("componentIds", "each component can appear only once")
		}
		if _, err := m.d.Store.Component(ctx, id); err != nil {
			return err
		}
	}
	if w.Public {
		if err := m.d.publicText(ctx, by, "title", w.Title); err != nil {
			return err
		}
		return m.d.publicText(ctx, by, "description", w.Description)
	}
	return nil
}

func (m *Maintenance) StartNow(ctx context.Context, by domain.Actor, id string, endsAt *time.Time) (*domain.Maintenance, error) {
	return m.transition(ctx, by, id, domain.MaintenanceScheduled, domain.MaintenanceActive, endsAt)
}

func (m *Maintenance) Complete(ctx context.Context, by domain.Actor, id string) (*domain.Maintenance, error) {
	return m.transition(ctx, by, id, domain.MaintenanceActive, domain.MaintenanceCompleted, nil)
}

func (m *Maintenance) Cancel(ctx context.Context, by domain.Actor, id string) (*domain.Maintenance, error) {
	return m.transition(ctx, by, id, domain.MaintenanceScheduled, domain.MaintenanceCancelled, nil)
}

func (m *Maintenance) transition(ctx context.Context, by domain.Actor, id string, from, to domain.MaintenanceStatus, endsAt *time.Time) (*domain.Maintenance, error) {
	var w domain.Maintenance
	err := m.d.Store.Tx(ctx, func(ctx context.Context) error {
		current, err := m.d.Store.MaintenanceForChange(ctx, id)
		if err != nil {
			return err
		}
		if current.Status != from {
			return domain.Conflict("this maintenance is %s, not %s", current.Status, from)
		}
		w = current
		now := m.d.Clock.Now()
		if to == domain.MaintenanceActive {
			w.EndsAt = now.Add(current.EndsAt.Sub(current.StartsAt))
			if endsAt != nil {
				w.EndsAt = endsAt.UTC().Truncate(time.Millisecond)
			}
			if !w.EndsAt.After(now) {
				return domain.Invalid("endsAt", "must be in the future")
			}
			w.StartsAt = now
			if err := m.d.Store.PutMaintenance(ctx, &w); err != nil {
				return err
			}
		}
		if err := m.move(ctx, by, &w, to, now); err != nil {
			return err
		}
		return m.d.Projector.Recompute(ctx)
	})
	if err != nil {
		return nil, err
	}
	return &w, nil
}

func (m *Maintenance) move(ctx context.Context, by domain.Actor, w *domain.Maintenance, to domain.MaintenanceStatus, now time.Time) error {
	if err := m.d.Store.MoveMaintenance(ctx, w.ID, w.Status, to, now); err != nil {
		return err
	}
	w.Status, w.UpdatedAt = to, now
	var text string
	if to == domain.MaintenanceActive {
		w.StartedAt = &now
		text = "Maintenance has started."
	} else {
		w.CompletedAt = &now
		if to == domain.MaintenanceCompleted {
			text = "Maintenance is complete."
		}
	}
	if err := m.changed(ctx, by, *w, string(to)); err != nil {
		return err
	}
	if w.Public && text != "" {
		_, err := m.post(ctx, domain.System, *w, text)
		return err
	}
	return nil
}

func (m *Maintenance) changed(ctx context.Context, by domain.Actor, w domain.Maintenance, action string) error {
	if err := m.d.Store.AppendAudit(ctx, by, "maintenance."+action, "maintenance", w.ID, w.Title, nil); err != nil {
		return err
	}
	return m.d.Publisher.Publish(ctx, core.EventMaintenance, "", w.ID, map[string]any{"status": w.Status})
}
