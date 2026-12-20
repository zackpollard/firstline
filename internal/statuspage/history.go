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
	from, err := time.Parse(monthLayout, months[at])
	if err != nil {
		return content{}, err
	}
	// A day more on either side covers the month in every zone. The page's own then decides.
	incidents, err := s.Store.Incidents(ctx, store.IncidentFilter{PublicOnly: true, OpenedSince: from.AddDate(0, 0, -1), OpenedBefore: from.AddDate(0, 1, 1), Limit: noLimit})
	if err != nil {
		return content{}, err
	}
	incidents = slices.DeleteFunc(incidents, func(v domain.Incident) bool { return b.month(v.OpenedAt) != months[at] })
	var view historyView
	if view.Entries, err = s.incidentEntries(ctx, b, incidents); err != nil {
		return content{}, err
	}
	for _, m := range windows {
		if b.month(began(m)) == months[at] {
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
		months = append(months, b.month(ref.OpenedAt))
	}
	for _, m := range windows {
		months = append(months, b.month(began(m)))
	}
	slices.Sort(months)
	slices.Reverse(months)
	return slices.Compact(months)
}

func (b base) month(t time.Time) string { return t.In(b.zone).Format(monthLayout) }

// began is when the work of a window started, or was due to if that isn't known.
func began(m domain.Maintenance) time.Time {
	if m.StartedAt != nil {
		return *m.StartedAt
	}
	return m.StartsAt
}

func (b base) monthLink(month string) *monthLink {
	name := month
	if t, err := time.Parse(monthLayout, month); err == nil {
		name = t.Format("January 2006")
	}
	return &monthLink{Page: historyPage(month), Name: name}
}

func (s *Service) incidentEntries(ctx context.Context, b base, list []domain.Incident) ([]entryView, error) {
	paused, err := s.Store.IncidentPauses(ctx, list)
	if err != nil {
		return nil, err
	}
	var out []entryView
	for _, v := range list {
		view := b.incident(v, nil, paused[v.ID])
		out = append(out, entryView{
			Page: view.Page, Title: view.Title, State: view.State, Word: view.Word,
			When: view.Opened, Lasted: view.Lasted,
		})
	}
	return out, nil
}

func (b base) maintenanceEntry(m domain.Maintenance) entryView {
	view := b.maintenance(m, nil)
	e := entryView{
		Page: view.Page, Title: view.Title, State: string(domain.StatusMaintenance), Word: "Maintenance finished",
		When: b.moment(began(m)),
	}
	if m.StartedAt != nil && m.CompletedAt != nil {
		e.Lasted = lasting(m.CompletedAt.Sub(*m.StartedAt))
	}
	return e
}
