package statuspage

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

func incidentPage(number int64) string { return fmt.Sprintf("incidents/%d", number) }

// incident copies what outsiders may know about a public incident. updates are its
// public updates, newest first. paused is how long it was resolved before reopening.
func (b base) incident(v domain.Incident, updates []domain.Update, paused time.Duration) incidentView {
	status := v.Status.Public()
	out := incidentView{
		Number: v.Number, Page: incidentPage(v.Number), Title: domain.PublicTitle(v, b.byID),
		Status: string(status), Word: incidentWords[status], State: b.incidentState(v),
		Affects: domain.PublicNames(v, b.byID), Steps: steps(status), hiddenImpact: b.hiddenImpact(v),
		Opened: b.moment(v.OpenedAt), Updates: b.incidentUpdates(v, updates),
	}
	if v.PostmortemPublic {
		out.Postmortem = render(v.Postmortem)
	}
	if !v.Status.Open() {
		if v.ResolvedAt != nil {
			out.Resolved, out.Lasted = b.momentPtr(v.ResolvedAt), lasting(v.ResolvedAt.Sub(v.OpenedAt)-paused)
		}
		return out
	}
	for _, ic := range v.Components {
		if b.byID[ic.ComponentID].Public && ic.EffectiveImpact() != domain.ImpactNone {
			out.affecting = append(out.affecting, ic.ComponentID)
		}
	}
	return out
}

// hiddenImpact reports whether someone set an impact that no status on the page shows.
func (b base) hiddenImpact(v domain.Incident) bool {
	return slices.ContainsFunc(v.Components, func(ic domain.IncidentComponent) bool {
		return ic.ManualImpact != nil && !b.byID[ic.ComponentID].Public
	})
}

// incidentState is the worst thing the incident is doing to a public component now. While
// it's open, only a recovery makes that nothing.
func (b base) incidentState(v domain.Incident) string {
	if !v.Status.Open() {
		return string(domain.StatusOperational)
	}
	worst := domain.StatusOperational
	for _, ic := range v.Components {
		if b.byID[ic.ComponentID].Public {
			worst = domain.WorstStatus(worst, ic.EffectiveImpact().Status())
		}
	}
	recovered := !b.hiddenImpact(v) && (v.Status == domain.IncidentMonitoring || len(domain.PublicNames(v, b.byID)) > 0)
	if worst == domain.StatusOperational && !recovered {
		worst = domain.StatusDegraded
	}
	return string(worst)
}

func steps(now domain.IncidentStatus) []stepView {
	order := []domain.IncidentStatus{domain.IncidentInvestigating, domain.IncidentIdentified, domain.IncidentMonitoring, domain.IncidentResolved}
	out := make([]stepView, len(order))
	reached := true
	for i, st := range order {
		out[i] = stepView{Word: incidentWords[st], Done: reached && st != now, Current: st == now}
		if st == now {
			reached = false
		}
	}
	return out
}

// incidentUpdates adds an opening, reopening or resolution that nobody wrote about, so
// the newest entry always says how things stand.
func (b base) incidentUpdates(v domain.Incident, updates []domain.Update) []updateView {
	unwritten := func(status domain.IncidentStatus, at time.Time) domain.Update {
		return domain.Update{ID: fmt.Sprintf("%s-%d-%d", status, v.Number, at.Unix()), Status: string(status), CreatedAt: at}
	}
	// Updates from before it last reopened say nothing about this time.
	current := slices.DeleteFunc(slices.Clone(updates), func(u domain.Update) bool { return u.CreatedAt.Before(v.ActiveSince) })
	resolved := len(current) > 0 && current[0].Status == string(domain.IncidentResolved)

	all := slices.Clone(updates)
	if len(current) == 0 {
		all = append(all, unwritten(domain.IncidentInvestigating, v.ActiveSince))
	}
	if !v.Status.Open() && v.ResolvedAt != nil && !resolved {
		all = append([]domain.Update{unwritten(domain.IncidentResolved, *v.ResolvedAt)}, all...)
	}
	slices.SortStableFunc(all, func(a, b domain.Update) int { return b.CreatedAt.Compare(a.CreatedAt) })

	out := make([]updateView, len(all))
	for i, u := range all {
		status := domain.IncidentStatus(u.Status).Public()
		out[i] = b.update(u, string(status), incidentWords[status])
	}
	return out
}

func (b base) update(u domain.Update, status, word string) updateView {
	if word == "" {
		status, word = "update", "Update"
	}
	return updateView{
		ID: u.ID, Status: status, Word: word, At: b.moment(u.CreatedAt), Edited: b.momentPtr(u.EditedAt),
		Markdown: u.Body, Body: render(u.Body),
	}
}

// incidentsWithUpdates builds views for several incidents with one query for their updates.
func (s *Service) incidentsWithUpdates(ctx context.Context, b base, list []domain.Incident) ([]incidentView, error) {
	ids := make([]string, len(list))
	for i, v := range list {
		ids[i] = v.ID
	}
	updates, err := s.Store.IncidentUpdates(ctx, ids...)
	if err != nil {
		return nil, err
	}
	byIncident := map[string][]domain.Update{}
	for _, u := range updates {
		byIncident[*u.IncidentID] = append(byIncident[*u.IncidentID], u)
	}
	paused, err := s.pauses(ctx, list)
	if err != nil {
		return nil, err
	}
	out := make([]incidentView, len(list))
	for i, v := range list {
		out[i] = b.incident(v, byIncident[v.ID], paused[v.ID])
	}
	return out, nil
}

// pauses adds up how long each incident was resolved before someone or something reopened it.
func (s *Service) pauses(ctx context.Context, list []domain.Incident) (map[string]time.Duration, error) {
	var reopened []string
	for _, v := range list {
		if v.ActiveSince.After(v.OpenedAt) {
			reopened = append(reopened, v.ID)
		}
	}
	if len(reopened) == 0 {
		return nil, nil
	}
	entries, err := s.Store.ImpactHistory(ctx, reopened)
	if err != nil {
		return nil, err
	}
	resolved, paused := map[string]time.Time{}, map[string]time.Duration{}
	for _, e := range entries {
		switch e.Kind {
		case domain.TimelineResolved:
			resolved[e.IncidentID] = e.CreatedAt
		case domain.TimelineReopened:
			paused[e.IncidentID] += e.CreatedAt.Sub(resolved[e.IncidentID])
		}
	}
	return paused, nil
}

// incidentContent is /incidents/{number}.
func (s *Service) incidentContent(ctx context.Context, b base, number int64) (content, error) {
	v, err := s.Store.IncidentByNumber(ctx, number)
	if err != nil {
		return content{}, err
	}
	if !v.Public {
		return content{}, domain.ErrNotFound
	}
	views, err := s.incidentsWithUpdates(ctx, b, []domain.Incident{v})
	if err != nil {
		return content{}, err
	}
	view := views[0]
	signal := signalView{
		State: view.State, Kicker: fmt.Sprintf("Incident %d", view.Number), Headline: view.Title,
		Lead: stageLead[v.Status.Public()], Updated: &view.Updates[0].At,
	}
	title := view.Title
	if view.Resolved != nil {
		// The title says what was wrong at the time, which would be the wrong thing to read first.
		title = "Resolved: " + view.Title
		signal.Kicker += ": " + view.Title
		signal.Headline, signal.Lead = "This is fixed", "It lasted "+view.Lasted+"."
	}
	return b.page(pageIncident, title, signal, view), nil
}
