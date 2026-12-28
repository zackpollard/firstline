package responder

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

// briefWindows is how many maintenance windows a message shows, and noticePeriod how long before
// one starts it's worth knowing about.
const (
	briefWindows = 10
	noticePeriod = 24 * time.Hour

	// It's here and not in the system prompt, because most incidents have nothing to do with it.
	maintenanceAdvice = `See first whether that explains what's wrong here. Look for what connects the two: when it started, a host, an address, an error.
- If they fit, this is down on purpose. Say so, don't repair anything or call anyone about it, and check again once the work is over. Name the dependency that Firstline should know, so that the next window covers this too.
- If it's likely but you can't prove it, look again in ten minutes before you call anyone.
- If nothing connects them, or the problem outlasts the work, treat it like any other outage.`
)

// briefMaintenance lists the work that people planned. A window keeps what it covers from opening an
// incident, so one that's under way is a likely cause of what it doesn't cover.
func (s *Service) briefMaintenance(_ context.Context, b briefing) (string, error) {
	if len(b.windows) == 0 {
		return "", nil
	}
	head := "## Planned maintenance\nPeople planned this work. What a window covers opens no incident while it's under way, but more can rely on it than Firstline knows."
	return head + "\n" + windowList(b.windows, b.inc, b.components) + "\n" + maintenanceAdvice, nil
}

// foremost keeps as many windows as a message shows: those under way, then the latest that are over,
// then what's coming.
func foremost(windows []domain.Maintenance) []domain.Maintenance {
	order := []domain.MaintenanceStatus{domain.MaintenanceActive, domain.MaintenanceCompleted, domain.MaintenanceScheduled}
	slices.SortStableFunc(windows, func(a, b domain.Maintenance) int {
		return slices.Index(order, a.Status) - slices.Index(order, b.Status)
	})
	return windows[:min(len(windows), briefWindows)]
}

func windowList(windows []domain.Maintenance, inc domain.Incident, components map[string]domain.Component) string {
	deps := make(map[string][]string, len(components))
	for id, c := range components {
		deps[id] = c.DependsOn
	}
	var lines []string
	for _, m := range windows {
		from, to := m.Window()
		line := "- " + short(m.Title, 300)
		switch m.Status {
		case domain.MaintenanceActive:
			line += fmt.Sprintf(": under way since %s, planned until %s", stamp(from), stamp(to))
		case domain.MaintenanceScheduled:
			line += fmt.Sprintf(": planned from %s until %s", stamp(from), stamp(to))
		default:
			line += fmt.Sprintf(": over, it went from %s until %s", stamp(from), stamp(to))
		}
		var names []string
		for _, id := range m.ComponentIDs {
			if c, ok := components[id]; ok {
				names = append(names, fmt.Sprintf("%s (slug %s)", c.Name, c.Slug))
			}
		}
		slices.Sort(names)
		line += ", on " + short(strings.Join(names, ", "), 500)
		if slices.ContainsFunc(inc.Components, func(ic domain.IncidentComponent) bool { return m.Covers(deps, ic.ComponentID) }) {
			line += " <- covers an affected component"
		}
		if !m.Public {
			line += ", internal: never mention it in public text"
		}
		if m.Description != "" {
			line += "\n  " + short(m.Description, 500)
		}
		lines = append(lines, line)
	}
	return quoteList("maintenance", lines)
}

// A window's mark is one number for what a run was told about it: how far it is, and the time that goes with that.
func windowMark(m domain.Maintenance) (key string, mark int64) {
	from, to := m.Window()
	at, state := to, int64(0)
	switch m.Status {
	case domain.MaintenanceScheduled:
		at, state = from, 1
	case domain.MaintenanceActive:
		state = 2
	default:
	}
	return "maintenance:" + m.ID, at.UnixMilli()*3 + state
}

// tellMaintenance says which windows started, ended or got another end since the run was last told.
// One that's only planned can wait until it starts.
func (s *Service) tellMaintenance(ctx context.Context, run domain.Run, inc domain.Incident) error {
	// There's hardly ever anything to say, so this doesn't lock the run to find out.
	if news, _, err := s.maintenanceNews(ctx, run); err != nil || len(news) == 0 {
		return err
	}
	return s.d.Store.Tx(ctx, func(ctx context.Context) error {
		if err := s.d.Store.KeepRun(ctx, run.ID); err != nil {
			return err
		}
		news, told, err := s.maintenanceNews(ctx, run) // another replica may have told it since
		if err != nil || len(news) == 0 {
			return err
		}
		for _, m := range news {
			key, mark := windowMark(m)
			if err := s.d.Store.TellCheck(ctx, run.ID, key, told[key], mark); err != nil {
				return err
			}
		}
		list, err := s.d.Store.Components(ctx)
		if err != nil {
			return err
		}
		components := make(map[string]domain.Component, len(list))
		for _, c := range list {
			components[c.ID] = c
		}
		body := "Planned maintenance started, ended or changed.\n" + windowList(news, inc, components) + "\n" + maintenanceAdvice
		return s.tell(ctx, domain.Message{IncidentID: inc.ID, RunID: &run.ID, Kind: domain.MessageNote, RefID: "maintenance", Body: body})
	})
}

// maintenanceNews returns what one message can say of it. The next tick has the rest.
func (s *Service) maintenanceNews(ctx context.Context, run domain.Run) (news []domain.Maintenance, told map[string]int64, err error) {
	windows, err := s.d.Store.MaintenanceAround(ctx, run.CreatedAt, run.CreatedAt)
	if err != nil || len(windows) == 0 {
		return nil, nil, err
	}
	if told, err = s.d.Store.ToldChecks(ctx, run.ID); err != nil {
		return nil, nil, err
	}
	return foremost(slices.DeleteFunc(windows, func(m domain.Maintenance) bool {
		key, mark := windowMark(m)
		return m.Status == domain.MaintenanceScheduled || told[key] == mark
	})), told, nil
}
