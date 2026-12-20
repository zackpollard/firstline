package incident

import (
	"context"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

func (m *Maintenance) PostUpdate(ctx context.Context, by domain.Actor, id, body string) (*domain.Update, error) {
	var u *domain.Update
	err := m.d.Store.Tx(ctx, func(ctx context.Context) error {
		w, err := m.d.Store.MaintenanceForChange(ctx, id)
		if err != nil {
			return err
		}
		if err := m.d.validateUpdate(ctx, by, body, w.Public); err != nil {
			return err
		}
		u, err = m.post(ctx, by, w, body)
		return err
	})
	if err != nil {
		return nil, err
	}
	return u, nil
}

func (m *Maintenance) post(ctx context.Context, by domain.Actor, w domain.Maintenance, body string) (*domain.Update, error) {
	u := &domain.Update{MaintenanceID: &w.ID, Status: string(w.Status), Body: body, Actor: by}
	if err := m.d.Store.InsertUpdate(ctx, u); err != nil {
		return nil, err
	}
	return u, m.d.Publisher.Publish(ctx, core.EventUpdatePosted, "", u.ID, map[string]any{"maintenanceId": w.ID})
}

func (m *Maintenance) editUpdate(ctx context.Context, by domain.Actor, windowID, id, body string) (*domain.Update, error) {
	w, err := m.d.Store.MaintenanceForChange(ctx, windowID)
	if err != nil {
		return nil, err
	}
	if err := m.d.validateUpdate(ctx, by, body, w.Public); err != nil {
		return nil, err
	}
	u, err := m.d.Store.Update(ctx, id)
	if err != nil {
		return nil, err
	}
	if u.Body == body {
		return &u, nil
	}
	if err := m.d.Store.EditUpdate(ctx, id, body); err != nil {
		return nil, err
	}
	u, err = m.d.Store.Update(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := m.d.Store.AppendAudit(ctx, by, "update.edit", "update", id, w.Title, nil); err != nil {
		return nil, err
	}
	return &u, m.d.Publisher.Publish(ctx, core.EventUpdatePosted, "", id, map[string]any{"maintenanceId": w.ID, "edited": true})
}
