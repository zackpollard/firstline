package statuspage

import (
	"context"
	"slices"
	"sort"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
)

const monthLayout = "2006-01"

func historyPage(month string) string { return "history/" + month }

// historyContent is one month of the history. An empty month means the newest one
// with anything in it. Months without public entries don't exist.
func (s *Service) historyContent(ctx context.Context, b base, month string) (content, error) {
	windows, err := s.Store.PublicMaintenances(ctx, domain.MaintenanceCompleted)
	if err != nil {
		return content{}, err
	}
	index, err := s.Store.PublicIncidentIndex(ctx)
	if err != nil {
		return content{}, err
	}
	months := b.months(index, windows)
	if month == "" && len(months) == 0 {
		signal := signalView{State: stateNone, Kicker: "History", Headline: "Nothing has happened yet", Lead: "Past incidents and maintenance will be listed here."}
		return b.page(pageHistory, "History", signal, historyView{}), nil
	}
	at := 0
	if month != "" {
		at = slices.Index(months, month)
	}
	if at < 0 {
		return content{}, domain.ErrNotFound
	}
	from, err := time.ParseInLocation(monthLayout, months[at], b.zone)
	if err != nil {
		return content{}, err
	}
	to := from.AddDate(0, 1, 0)
	incidents, err := s.Store.Incidents(ctx, store.IncidentFilter{PublicOnly: true, OpenedSince: from, OpenedBefore: to, Limit: noLimit})
	if err != nil {
		return content{}, err
	}
	var view historyView
	for _, v := range incidents {
		view.Entries = append(view.Entries, b.incidentEntry(v))
	}
	for _, m := range windows {
		if !m.StartsAt.Before(from) && m.StartsAt.Before(to) {
			view.Entries = append(view.Entries, b.maintenanceEntry(m))
		}
	}
	sort.SliceStable(view.Entries, func(i, j int) bool { return view.Entries[i].When.ISO > view.Entries[j].When.ISO })
	if at+1 < len(months) {
		view.Older = b.monthLink(months[at+1])
	}
	if at > 0 {
		view.Newer = b.monthLink(months[at-1])
	}
	signal := signalView{State: stateNone, Kicker: "History", Headline: from.Format("January 2006")}
	return b.page(pageHistory, "History for "+signal.Headline, signal, view), nil
}

// months lists the months with public entries, newest first.
func (b base) months(index []store.PublicIncidentRef, windows []domain.Maintenance) []string {
	var months []string
	for _, ref := range index {
		months = append(months, ref.OpenedAt.In(b.zone).Format(monthLayout))
	}
	for _, m := range windows {
		months = append(months, m.StartsAt.In(b.zone).Format(monthLayout))
	}
	slices.Sort(months)
	slices.Reverse(months)
	return slices.Compact(months)
}

func (b base) monthLink(month string) *monthLink {
	name := month
	if t, err := time.Parse(monthLayout, month); err == nil {
		name = t.Format("January 2006")
	}
	return &monthLink{Page: historyPage(month), Name: name}
}

func (b base) incidentEntry(v domain.Incident) entryView {
	view := b.incident(v, nil)
	return entryView{
		Page: view.Page, Title: view.Title, State: view.State, Word: view.Word,
		When: view.Opened, Lasted: view.Lasted,
	}
}

func (b base) maintenanceEntry(m domain.Maintenance) entryView {
	view := b.maintenance(m, nil)
	e := entryView{
		Page: view.Page, Title: view.Title, State: string(domain.StatusMaintenance), Word: "Maintenance finished",
		When: view.Starts,
	}
	if m.StartedAt != nil && m.CompletedAt != nil {
		e.Lasted = lasting(m.CompletedAt.Sub(*m.StartedAt))
	}
	return e
}
