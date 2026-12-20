package statuspage

import (
	"context"
	"slices"

	"github.com/zackpollard/firstline/internal/domain"
)

func maintenancePage(id string) string { return "maintenance/" + id }

// maintenance copies what outsiders may know about a public window. Internal
// components it covers aren't named or counted, only the public ones that need them.
func (b base) maintenance(m domain.Maintenance, updates []domain.Update) maintenanceView {
	v := maintenanceView{
		ID: m.ID, Page: maintenancePage(m.ID), Title: m.Title,
		Markdown: m.Description, Description: render(m.Description),
		Status: string(m.Status), Word: maintenanceWords[m.Status], Window: b.window(m.StartsAt, m.EndsAt),
		Starts: b.moment(m.StartsAt), Ends: b.moment(m.EndsAt), Updates: b.maintenanceUpdates(m, updates),
	}
	for _, c := range b.listed {
		if b.covers(m, c) {
			v.Affects = append(v.Affects, c.Name)
		}
	}
	return v
}

// covers reports whether a window puts a component under maintenance, either by itself
// or through something it depends on.
func (b base) covers(m domain.Maintenance, c domain.Component) bool {
	return slices.ContainsFunc(append([]string{c.ID}, domain.Upstream(b.needs, c.ID)...), func(id string) bool {
		return slices.Contains(m.ComponentIDs, id)
	})
}

// maintenanceUpdates adds the end of a window when nobody wrote about it.
func (b base) maintenanceUpdates(m domain.Maintenance, updates []domain.Update) []updateView {
	out := make([]updateView, 0, len(updates)+1)
	for _, u := range updates {
		status := domain.MaintenanceStatus(u.Status)
		out = append(out, b.update(u, u.Status, maintenanceWords[status]))
	}
	over := m.Status == domain.MaintenanceCompleted || m.Status == domain.MaintenanceCancelled
	if over && m.CompletedAt != nil && (len(updates) == 0 || updates[0].Status != string(m.Status)) {
		end := updateView{ID: string(m.Status), Status: string(m.Status), Word: maintenanceWords[m.Status], At: b.moment(*m.CompletedAt)}
		out = append([]updateView{end}, out...)
	}
	return out
}

func (s *Service) maintenanceWithUpdates(ctx context.Context, b base, list []domain.Maintenance) ([]maintenanceView, error) {
	ids := make([]string, len(list))
	for i, m := range list {
		ids[i] = m.ID
	}
	updates, err := s.Store.MaintenanceUpdates(ctx, ids...)
	if err != nil {
		return nil, err
	}
	byWindow := map[string][]domain.Update{}
	for _, u := range updates {
		byWindow[*u.MaintenanceID] = append(byWindow[*u.MaintenanceID], u)
	}
	out := make([]maintenanceView, len(list))
	for i, m := range list {
		out[i] = b.maintenance(m, byWindow[m.ID])
	}
	return out, nil
}

// maintenanceContent is /maintenance/{id}.
func (s *Service) maintenanceContent(ctx context.Context, b base, id string) (content, error) {
	m, err := s.Store.Maintenance(ctx, id)
	if err != nil {
		return content{}, err
	}
	if !m.Public {
		return content{}, domain.ErrNotFound
	}
	views, err := s.maintenanceWithUpdates(ctx, b, []domain.Maintenance{m})
	if err != nil {
		return content{}, err
	}
	signal := signalView{State: stateNone, Kicker: "Maintenance", Headline: m.Title}
	switch m.Status {
	case domain.MaintenanceActive:
		signal.State, signal.Lead = string(domain.StatusMaintenance), b.maintenanceLead(m)
	case domain.MaintenanceScheduled:
		signal.State, signal.Lead = string(domain.StatusMaintenance), "This is planned work. It hasn't started yet."
	case domain.MaintenanceCompleted:
		signal.Lead = "This work is finished."
	case domain.MaintenanceCancelled:
		signal.Lead = "This work was cancelled."
	}
	return b.page(pageMaintenance, m.Title, signal, views[0]), nil
}

func (b base) maintenanceLead(m domain.Maintenance) string {
	if m.EndsAt.Before(b.now) {
		return "This is planned work. It's taking longer than expected."
	}
	return "This is planned work. It should be done by " + b.moment(m.EndsAt).Text + "."
}
