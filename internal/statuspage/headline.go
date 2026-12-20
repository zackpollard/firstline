package statuspage

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/domain"
)

// stageLead answers "do they know?" for each stage of an incident.
var stageLead = map[domain.IncidentStatus]string{
	domain.IncidentInvestigating: "We know, and we're looking into it.",
	domain.IncidentIdentified:    "We've found the cause and we're fixing it.",
	domain.IncidentMonitoring:    "We're monitoring the problem.",
}

// longestNamed is how many characters of names still fit a headline on a phone.
const longestNamed = 36

// frontSignal says how everything is in one plain sentence, and what's being done about it.
// open are the open public incidents, newest first, and active the public maintenance under way.
func (b base) frontSignal(open []incidentView, active []domain.Maintenance) signalView {
	byStatus := map[domain.ComponentStatus][]domain.Component{}
	for _, c := range b.listed {
		byStatus[c.Status] = append(byStatus[c.Status], c)
	}
	out, poor, paused := namesOf(byStatus[domain.StatusOutage]), namesOf(byStatus[domain.StatusDegraded]), byStatus[domain.StatusMaintenance]
	if len(out)+len(poor) > 0 {
		return troubleSignal(out, poor, len(b.listed), open)
	}
	// An incident can say something that no component shows.
	general := slices.DeleteFunc(slices.Clone(open), func(i incidentView) bool {
		return !i.hiddenImpact && (len(i.Affects) > 0 || i.Status == string(domain.IncidentMonitoring))
	})
	if len(general) > 0 {
		i := leastFixed(general)
		return signalView{State: i.State, Headline: i.Title}.about(i)
	}
	if len(paused) > 0 {
		return b.maintenanceSignal(paused, active)
	}
	if len(b.listed) == 0 && len(open) == 0 {
		return signalView{State: stateNone, Headline: "Nothing to show yet", Lead: "Services will appear here once they're added."}
	}
	v := signalView{State: string(domain.StatusOperational), Headline: "Everything is working"}
	if len(open) > 0 {
		v.Lead, v.Updated, v.More = "We're keeping an eye on a recent problem.", &open[0].Updates[0].At, open[0].Page
	}
	return v
}

func namesOf(components []domain.Component) []string {
	names := make([]string, len(components))
	for i, c := range components {
		names[i] = c.Name
	}
	return names
}

func troubleSignal(out, poor []string, listed int, open []incidentView) signalView {
	affected := append(slices.Clone(out), poor...)
	v := signalView{State: string(domain.StatusDegraded), Headline: troubleHeadline(out, poor, listed)}
	if len(out) > 0 {
		v.State = string(domain.StatusOutage)
	}
	if !strings.HasPrefix(v.Headline, affected[0]) {
		v.Names = domain.JoinNames(affected)
	}
	about := slices.DeleteFunc(slices.Clone(open), func(i incidentView) bool { return !sharesAny(i.Affects, affected) })
	if len(about) == 0 {
		v.Lead = "We don't have any details yet. We'll post them here."
		return v
	}
	return v.about(leastFixed(about))
}

func (b base) maintenanceSignal(paused []domain.Component, active []domain.Maintenance) signalView {
	names := namesOf(paused)
	v := signalView{State: string(domain.StatusMaintenance), Headline: subject(names) + " under maintenance", Lead: "This is planned work."}
	if !strings.HasPrefix(v.Headline, names[0]) {
		v.Names = domain.JoinNames(names)
	}
	// Give an end time only when one window accounts for everything in the headline.
	involved := slices.DeleteFunc(slices.Clone(active), func(m domain.Maintenance) bool {
		return !slices.ContainsFunc(paused, func(c domain.Component) bool { return b.covers(m, c) })
	})
	if len(involved) == 1 && !slices.ContainsFunc(paused, func(c domain.Component) bool { return !b.covers(involved[0], c) }) {
		v.Lead, v.More = b.maintenanceLead(involved[0]), maintenancePage(involved[0].ID)
	}
	return v
}

func troubleHeadline(out, poor []string, listed int) string {
	switch {
	case len(out) == listed && listed > 1:
		return "Everything is unavailable"
	case len(poor) == 0:
		return subject(out) + " unavailable"
	case len(out) == 0:
		return subject(poor) + " having problems"
	default:
		return fmt.Sprintf("%s are having problems", count(len(out)+len(poor), "service"))
	}
}

// subject names one or two services, or counts them, with the verb to match.
func subject(names []string) string {
	joined := domain.JoinNames(names)
	switch {
	case len(names) == 1:
		return joined + " is"
	case len(names) == 2 && utf8.RuneCountInString(joined) <= longestNamed:
		return joined + " are"
	default:
		return count(len(names), "service") + " are"
	}
}

// about adds how far an incident has got.
func (v signalView) about(i incidentView) signalView {
	v.Lead, v.Updated, v.More = stageLead[domain.IncidentStatus(i.Status)], &i.Updates[0].At, i.Page
	return v
}

// leastFixed picks the incident with the longest way to go, so the page never sounds
// better than things are. Of equals it takes the newest, which comes first.
func leastFixed(open []incidentView) incidentView {
	return slices.MinFunc(open, func(a, b incidentView) int { return a.stage() - b.stage() })
}

func (v incidentView) stage() int {
	return slices.IndexFunc(v.Steps, func(s stepView) bool { return s.Current })
}

func sharesAny(a, b []string) bool {
	return slices.ContainsFunc(a, func(name string) bool { return slices.Contains(b, name) })
}
