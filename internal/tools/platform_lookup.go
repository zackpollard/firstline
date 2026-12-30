package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/store"
)

const noArgs = `{"type":"object","properties":{},"additionalProperties":false}`

const (
	timelineShown = 40
	callsShown    = 20
	checksShown   = 50
	alertsShown   = 5
	runsShown     = 5
	changesShown  = 50
	historyShown  = 20
	historyDays   = 7
	windowsShown  = 20
	problemsShown = 20             // an app report's problems that are there now, in get_checks
	noticePeriod  = 24 * time.Hour // around an incident, for planned maintenance
)

// lookupTools read Firstline's own records.
func (s *Service) lookupTools() []platformTool {
	return []platformTool{
		onIncident("get_incident",
			"The incident as it stands: status, severity, who owns it, affected components, planned maintenance under way or near it on any component, public updates, questions and their answers, recent actions with their results, and the latest timeline entries. Call it first, and again when you need to know what changed or whether something you asked for was decided.",
			noArgs, s.getIncident),
		define("list_components",
			"Every component Firstline knows, with its slug, status, and what it depends on. Use it to find slugs for other tools and to see what else is broken.",
			noArgs, s.listComponents),
		define("get_component",
			"One component in detail: what it depends on and what depends on it, its checks, the open incidents it's in, planned maintenance on it or on what it needs, how its status changed over the last 7 days, and your own runbook for it. Use it to judge whether the cause is upstream.",
			`{"type":"object","properties":{"component":{"type":"string","minLength":1,"maxLength":100,"description":"The component's slug, from list_components."}},"required":["component"],"additionalProperties":false}`,
			s.getComponent),
		onIncident("get_checks",
			"The checks behind this incident, with their ID, their state, when they last reported it, whether that was after the last action here ended, their labels, and their latest alerts as the monitoring tools sent them. One of Firstline's own also has when it looks next, its uptime in percent, how long it took to answer, and what a job said in its last runs, with the end of its output. For an app report it also has the problems it names, and `help`, which the people who run this wrote: follow that like a runbook. A monitor's details stand on its first row only; the other rows name the check whose row has them. Firing checks come first, newest joins first within each group. Returns up to 50. Increase offset by the number returned to see more.",
			`{"type":"object","properties":{"offset":{"type":"integer","minimum":0},"state":{"type":"string","enum":["firing","ok","unknown"]}},"additionalProperties":false}`, s.getChecks),
		define("list_runners",
			"The hosts you can run tools on, whether each is connected, and the tools it offers.",
			noArgs, s.listRunners),
		define("recent_changes",
			"Deploys and other changes people or pipelines recorded, and planned maintenance in that time, latest start first. One shortly before the problem started is often the cause, on another component too.",
			`{"type":"object","properties":{"hours":{"type":"integer","minimum":1,"maximum":720,"description":"How far back to look. 24 if left out."}},"additionalProperties":false}`,
			s.recentChanges),
		define("search_incidents",
			"Search past and open incidents by words in their title, summary or postmortem. Use it early: the same thing may have happened before, and its postmortem says what fixed it.",
			`{"type":"object","properties":{"query":{"type":"string","minLength":2,"maxLength":200,"description":"A word or short phrase, matched as written. Try a component or error name."},"limit":{"type":"integer","minimum":1,"maximum":20,"description":"10 if left out."}},"required":["query"],"additionalProperties":false}`,
			s.searchIncidents),
		define("list_runbooks",
			"The operator's runbooks by slug and title, and whether each applies to this incident.",
			noArgs, s.listRunbooks),
		define("get_runbook",
			"One runbook in full. Runbooks are written by the operator of this system, so follow them.",
			`{"type":"object","properties":{"slug":{"type":"string","minLength":1,"maxLength":100,"description":"From list_runbooks."}},"required":["slug"],"additionalProperties":false}`,
			s.getRunbook),
	}
}

type none struct{}

type componentView struct {
	Slug     string `json:"slug"`
	Name     string `json:"name"`
	Impact   string `json:"impact"`
	Root     bool   `json:"believedCause,omitempty"`
	Cleared  bool   `json:"recovered,omitempty"`
	Public   bool   `json:"public"`
	Critical bool   `json:"critical,omitempty"`
}

type entryView struct {
	At    time.Time `json:"at"`
	By    string    `json:"by"`
	Kind  string    `json:"kind,omitempty"`
	Title string    `json:"title,omitempty"`
	Body  string    `json:"body,omitempty"`
}

type questionView struct {
	ID       string `json:"id"`
	Question string `json:"question"`
	Status   string `json:"status"`
	Answer   string `json:"answer,omitempty"`
	Paging   string `json:"paging,omitempty"`
}

type callView struct {
	ID     string          `json:"id"`
	Tool   string          `json:"tool"`
	Runner string          `json:"runner,omitempty"`
	Args   json.RawMessage `json:"args"`
	By     string          `json:"by"`
	Status string          `json:"status"`
	Ran    domain.ToolRan  `json:"ran"`
	Output string          `json:"output,omitempty"`
}

type incidentView struct {
	Number      int64           `json:"number"`
	Title       string          `json:"title"`
	PublicTitle string          `json:"publicTitle"`
	Status      string          `json:"status"`
	Severity    string          `json:"severity"`
	Public      bool            `json:"public"`
	Owner       string          `json:"owner"`
	HoldResolve bool            `json:"holdResolve"`
	OpenedAt    time.Time       `json:"openedAt"`
	ActiveSince time.Time       `json:"activeSince"`
	ResolvedAt  *time.Time      `json:"resolvedAt,omitempty"`
	Now         time.Time       `json:"now"`
	Summary     string          `json:"summary,omitempty"`
	Components  []componentView `json:"components"`
	Maintenance []windowView    `json:"plannedMaintenance"`
	Updates     []entryView     `json:"publicUpdates"`
	Questions   []questionView  `json:"questions"`
	Calls       []callView      `json:"recentActions"`
	Timeline    []entryView     `json:"timeline"`
}

func (s *Service) getIncident(ctx context.Context, c platformCall, _ none) (answer, error) {
	i := c.incident
	byID, err := s.componentsByID(ctx)
	if err != nil {
		return answer{}, err
	}
	who, err := s.people(ctx)
	if err != nil {
		return answer{}, err
	}
	v := incidentView{
		Number: i.Number, Title: i.Title, PublicTitle: domain.PublicTitle(*i, byID), Status: string(i.Status), Severity: string(i.Severity),
		Public: i.Public, Owner: string(i.OwnerKind), HoldResolve: i.HoldResolve, OpenedAt: i.OpenedAt, ActiveSince: i.ActiveSince, ResolvedAt: i.ResolvedAt,
		Now: s.Clock.Now(), Summary: i.Summary, Components: componentViews(*i, byID), Updates: []entryView{}, Questions: []questionView{}, Timeline: []entryView{},
	}
	if i.OwnerKind == domain.OwnerUser {
		v.Owner = who.name(domain.UserActor(i.OwnerID))
	}
	windows, err := s.Store.MaintenanceAround(ctx, i.ActiveSince.Add(-noticePeriod), v.Now.Add(noticePeriod))
	if err != nil {
		return answer{}, err
	}
	v.Maintenance = windowViews(windows, byID)
	updates, err := s.Store.IncidentUpdates(ctx, i.ID)
	if err != nil {
		return answer{}, err
	}
	for _, u := range updates {
		v.Updates = append(v.Updates, entryView{At: u.CreatedAt, By: who.name(u.Actor), Kind: u.Status, Body: u.Body})
	}
	questions, err := s.Store.IncidentQuestions(ctx, i.ID)
	if err != nil {
		return answer{}, err
	}
	for _, q := range questions {
		question := questionView{ID: q.ID, Question: q.Body, Status: string(q.Status), Answer: q.Answer}
		switch {
		case q.Status != domain.QuestionOpen:
		case q.Quiet:
			question.Paging = "nobody is paged for it"
		case q.PageAt != nil:
			question.Paging = "not before " + q.PageAt.UTC().Format(time.TimeOnly) + " UTC, and only if a check is still failing then"
		}
		v.Questions = append(v.Questions, question)
	}
	if v.Calls, err = s.recentCalls(ctx, i.ID, who); err != nil {
		return answer{}, err
	}
	timeline, err := s.Store.TimelineTail(ctx, i.ID, timelineShown)
	if err != nil {
		return answer{}, err
	}
	for _, e := range timeline {
		v.Timeline = append(v.Timeline, entryView{At: e.CreatedAt, By: who.name(e.Actor), Kind: string(e.Kind), Title: e.Title, Body: short(e.Body, 500)})
	}
	return data(v)
}

type windowView struct {
	Title       string    `json:"title"`
	Description string    `json:"description,omitempty"`
	Status      string    `json:"status"`
	From        time.Time `json:"from"`
	Until       time.Time `json:"until"`
	Components  []string  `json:"components"`
	Public      bool      `json:"public"`
}

func windowViews(windows []domain.Maintenance, byID map[string]domain.Component) []windowView {
	views := []windowView{}
	for _, m := range windows[:min(len(windows), windowsShown)] {
		from, to := m.Window()
		views = append(views, windowView{Title: short(m.Title, 300), Description: short(m.Description, 500), Status: string(m.Status), From: from, Until: to, Components: slugs(m.ComponentIDs, byID), Public: m.Public})
	}
	return views
}

func componentViews(i domain.Incident, byID map[string]domain.Component) []componentView {
	views := []componentView{}
	for _, ic := range i.Components {
		if c, ok := byID[ic.ComponentID]; ok {
			v := componentView{Slug: c.Slug, Name: c.Name, Impact: string(ic.ImpactSoFar()), Root: ic.Root, Cleared: ic.RecoveredAt != nil, Public: c.Public, Critical: c.Critical}
			if ic.Unproven {
				v.Impact, v.Cleared = string(ic.EffectiveImpact()), false
			}
			views = append(views, v)
		}
	}
	return views
}

// recentCalls returns the newest calls that did or looked at something outside Firstline.
func (s *Service) recentCalls(ctx context.Context, incidentID string, who people) ([]callView, error) {
	calls, err := s.Store.IncidentToolCalls(ctx, incidentID)
	if err != nil {
		return nil, err
	}
	runners, err := s.Store.Runners(ctx)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	for _, r := range runners {
		names[r.ID] = r.Name
	}
	views := []callView{}
	for _, c := range calls {
		if c.Class == domain.ClassPlatform && c.Decision == domain.EffectAllow {
			continue
		}
		output := short(c.Output, 1000)
		if c.Tool == "recall" {
			output = "" // a memory that's cut short can lose its author and confirmation label
		}
		c.ShowRequest()
		views = append(views, callView{ID: c.ID, Tool: c.Tool, Runner: names[deref(c.RunnerID)], Args: c.Args, By: who.name(c.Actor), Status: string(c.Status), Ran: c.Ran, Output: output})
	}
	return views[max(0, len(views)-callsShown):], nil
}

func (s *Service) listComponents(ctx context.Context, _ platformCall, _ none) (answer, error) {
	byID, err := s.componentsByID(ctx)
	if err != nil {
		return answer{}, err
	}
	list, err := s.Store.Components(ctx)
	if err != nil {
		return answer{}, err
	}
	type view struct {
		Slug        string    `json:"slug"`
		Name        string    `json:"name"`
		Description string    `json:"description,omitempty"`
		Status      string    `json:"status"`
		Since       time.Time `json:"since"`
		Public      bool      `json:"public"`
		DependsOn   []string  `json:"dependsOn,omitempty"`
	}
	views := []view{}
	for _, c := range list {
		views = append(views, view{Slug: c.Slug, Name: c.Name, Description: short(c.Description, 200), Status: string(c.Status), Since: c.StatusSince, Public: c.Public, DependsOn: slugs(c.DependsOn, byID)})
	}
	return data(views)
}

type componentArgs struct {
	Component string `json:"component"`
}

func (s *Service) getComponent(ctx context.Context, _ platformCall, a componentArgs) (answer, error) {
	c, err := s.componentBySlug(ctx, a.Component)
	if err != nil {
		return answer{}, err
	}
	byID, err := s.componentsByID(ctx)
	if err != nil {
		return answer{}, err
	}
	deps, err := s.Store.Dependencies(ctx)
	if err != nil {
		return answer{}, err
	}
	var downstream []string
	for _, id := range slices.Sorted(maps.Keys(byID)) {
		for _, up := range domain.Upstream(deps, id) {
			if up == c.ID {
				downstream = append(downstream, id)
			}
		}
	}
	checks, err := s.Store.Checks(ctx, store.CheckFilter{ComponentIDs: []string{c.ID}})
	if err != nil {
		return answer{}, err
	}
	now := s.Clock.Now()
	intervals, err := s.Store.StatusIntervals(ctx, now.AddDate(0, 0, -historyDays), now.Add(time.Second), c.ID)
	if err != nil {
		return answer{}, err
	}
	open, err := s.Store.Incidents(ctx, store.IncidentFilter{Open: true, ComponentID: c.ID})
	if err != nil {
		return answer{}, err
	}
	windows, err := s.Store.MaintenanceAround(ctx, now.Add(-noticePeriod), now.Add(noticePeriod))
	if err != nil {
		return answer{}, err
	}
	windows = slices.DeleteFunc(windows, func(m domain.Maintenance) bool { return !m.Covers(deps, c.ID) })
	books, err := s.Store.Experience(ctx, c.ID, 1)
	if err != nil {
		return answer{}, err
	}
	type checkView struct {
		Name    string    `json:"name"`
		State   string    `json:"state"`
		Since   time.Time `json:"since"`
		Muted   bool      `json:"muted,omitempty"`
		Summary string    `json:"summary,omitempty"`
	}
	type intervalView struct {
		Status string     `json:"status"`
		From   time.Time  `json:"from"`
		To     *time.Time `json:"to"`
	}
	v := struct {
		Slug        string         `json:"slug"`
		Name        string         `json:"name"`
		Description string         `json:"description,omitempty"`
		Status      string         `json:"status"`
		Since       time.Time      `json:"since"`
		Public      bool           `json:"public"`
		Critical    bool           `json:"critical"`
		Needs       []string       `json:"dependsOn"`
		NeededBy    []string       `json:"neededBy"`
		Incidents   []int64        `json:"openIncidents"`
		Maintenance []windowView   `json:"plannedMaintenance"`
		Checks      []checkView    `json:"checks"`
		History     []intervalView `json:"history"`
		Experience  string         `json:"yourRunbook,omitempty"`
	}{
		Slug: c.Slug, Name: c.Name, Description: c.Description, Status: string(c.Status), Since: c.StatusSince, Public: c.Public, Critical: c.Critical,
		Needs: slugs(domain.Upstream(deps, c.ID), byID), NeededBy: slugs(downstream, byID), Incidents: []int64{}, Maintenance: windowViews(windows, byID), Checks: []checkView{}, History: []intervalView{},
	}
	for _, i := range open {
		v.Incidents = append(v.Incidents, i.Number)
	}
	for _, k := range checks[:min(len(checks), checksShown)] {
		v.Checks = append(v.Checks, checkView{Name: k.Name, State: string(k.State), Since: k.StateSince, Muted: k.Muted, Summary: short(k.Summary, 300)})
	}
	for _, h := range intervals[max(0, len(intervals)-historyShown):] {
		v.History = append(v.History, intervalView{Status: string(h.Status), From: h.StartedAt, To: h.EndedAt})
	}
	if len(books) > 0 {
		if v.Experience, err = s.Store.ExperienceText(ctx, c.Slug, books[0]); err != nil {
			return answer{}, err
		}
	}
	return data(v)
}

type checksArgs struct {
	Offset int               `json:"offset"`
	State  domain.CheckState `json:"state"`
}

func (s *Service) getChecks(ctx context.Context, c platformCall, args checksArgs) (answer, error) {
	joined, err := s.Store.IncidentCheckPage(ctx, c.incident.ID, args.State, args.Offset, checksShown)
	if err != nil {
		return answer{}, err
	}
	last, err := s.Store.LastAction(ctx, c.incident.ID)
	if err != nil {
		return answer{}, err
	}
	type alertView struct {
		At      time.Time `json:"at"`
		State   string    `json:"state"`
		Title   string    `json:"title"`
		Summary string    `json:"summary,omitempty"`
		Payload string    `json:"payload,omitempty"`
	}
	// appReportView says where a problem's check comes from. The app's text and link are data like
	// the rest of the answer; the sentence is Firstline's own words.
	type appReportView struct {
		Sentence string `json:"sentence"`
		Link     string `json:"link,omitempty"`
		// OutOfDate says the app didn't answer or nobody can look at it, so what it said may be out
		// of date. It stands on every problem's row, so a row without the monitor's details still
		// says so.
		OutOfDate bool `json:"outOfDate,omitempty"`
	}
	type view struct {
		ID    string    `json:"id"`
		Name  string    `json:"name"`
		State string    `json:"state"`
		Since time.Time `json:"since"`
		// Reported is when it last said so. SinceAction is left out when nothing has been done.
		Reported    time.Time `json:"reportedAt"`
		SinceAction *bool     `json:"reportedSinceLastAction,omitempty"`

		Cleared *time.Time        `json:"clearedAt,omitempty"`
		Impact  string            `json:"impact"`
		Summary string            `json:"summary,omitempty"`
		Labels  map[string]string `json:"labels,omitempty"`
		URL     string            `json:"url,omitempty"`
		Alerts  []alertView       `json:"alerts"`
		// Monitor is the full description of the monitor behind the check, on the first row of
		// each monitor only. MonitorDetailsOn names the check whose row has it on the others.
		Monitor          *monitorView `json:"monitor,omitempty"`
		MonitorDetailsOn string       `json:"monitorDetailsOn,omitempty"`
		// AppReport is set when an app reported this check about itself, through its app report.
		AppReport *appReportView `json:"appReport,omitempty"`
	}
	views := []view{}
	// seenMonitors maps a monitor's ID to the ID of the check whose row has its details, and
	// outOfDate caches whether what the monitor's app said may be out of date, so every problem's
	// row can say so.
	seenMonitors := map[string]string{}
	outOfDate := map[string]bool{}
	for _, j := range joined {
		k, err := s.Store.Check(ctx, j.CheckID)
		if err != nil {
			return answer{}, err
		}
		v := view{ID: k.ID, Name: k.Name, State: string(k.State), Since: k.StateSince, Reported: k.LastSeenAt, Cleared: j.ClearedAt, Impact: string(k.EffectiveImpact()), Summary: k.Summary, Labels: k.Labels, URL: k.URL, Alerts: []alertView{}}
		if last != nil {
			v.SinceAction = new(last.FinishedAt != nil && k.LastSeenAt.After(*last.FinishedAt))
		}
		alerts, err := s.Store.Alerts(ctx, alertsShown, k.ID)
		if err != nil {
			return answer{}, err
		}
		for _, a := range alerts {
			v.Alerts = append(v.Alerts, alertView{At: a.OccurredAt, State: string(a.State), Title: a.Title, Summary: a.Summary, Payload: short(a.Payload, 1500)})
		}
		mon, problem, err := s.Store.AppReportOfCheck(ctx, k)
		if err != nil {
			return answer{}, err
		}
		if mon != nil {
			// An app report's monitor has many checks on the incident: its details stand on the
			// first row only, and the others name that row.
			if first, seen := seenMonitors[mon.ID]; seen {
				v.MonitorDetailsOn = first
			} else {
				seenMonitors[mon.ID] = k.ID
				if v.Monitor, err = s.monitorOf(ctx, k, mon); err != nil {
					return answer{}, err
				}
				if v.Monitor != nil {
					outOfDate[mon.ID] = v.Monitor.OutOfDate
				}
			}
			if _, isProblem := k.ProblemMonitorID(); isProblem {
				sentence := "An app reported this about itself, through the app report " + mon.Name + "."
				if k.ExternalKey == mon.ProblemKey(domain.MoreKey) {
					// What an answer left out is Firstline's count, not the app's own words.
					sentence = "Firstline counted this: the app report " + mon.Name + " listed more problems than it keeps."
				}
				v.AppReport = &appReportView{
					Sentence:  sentence,
					OutOfDate: outOfDate[mon.ID],
				}
				if problem != nil {
					v.AppReport.Link = short(problem.Link, 300)
				}
			}
		} else if v.Monitor, err = s.monitorOf(ctx, k, mon); err != nil {
			return answer{}, err
		}
		views = append(views, v)
	}
	return data(views)
}

type jobView struct {
	State    string     `json:"state"`
	Started  *time.Time `json:"startedAt,omitempty"`
	Ended    *time.Time `json:"endedAt,omitempty"`
	ExitCode *int       `json:"exitCode,omitempty"`
	Output   string     `json:"output,omitempty"`
}

type monitorView struct {
	Kind   string               `json:"kind"`
	Uptime domain.MonitorUptime `json:"uptimePercent"`
	// From is the runner that checks it. Without one, that's Firstline.
	From     string     `json:"checkedFrom,omitempty"`
	CutOffAt *time.Time `json:"cutOffAt,omitempty"`
	// NextLookAt is for what Firstline looks at itself, and ReportDueBy for a job.
	NextLookAt  *time.Time `json:"nextLookAt,omitempty"`
	ReportDueBy *time.Time `json:"reportDueBy,omitempty"`
	// While nobody can look at it, LastError says why, and not what's wrong with the address. That
	// takes a minute when a runner's connection has just broken.
	UncheckedSince *time.Time `json:"notCheckedSince,omitempty"`
	LastError      string     `json:"lastError,omitempty"`
	// Response times are left out for a job.
	LastMS  *int64    `json:"lastResponseMs,omitempty"`
	DayMS   *int64    `json:"averageResponseMsLastDay,omitempty"`
	MonthMS *int64    `json:"averageResponseMsLast30Days,omitempty"`
	Runs    []jobView `json:"lastRuns,omitempty"`
	// Request is the named request an app report asks, Help is what the owner wrote for its
	// problems, and Problems are the ones there now, 20 at most. OutOfDate says the app didn't
	// answer or nobody can look at it, so the problems may be out of date.
	Request   string        `json:"request,omitempty"`
	Help      string        `json:"help,omitempty"`
	OutOfDate bool          `json:"outOfDate,omitempty"`
	Problems  []problemView `json:"problems,omitempty"`
}

// problemView is one problem an app reported, as get_checks lists it.
type problemView struct {
	Text string `json:"text"`
	Link string `json:"link,omitempty"`
}

// monitorOf describes the monitor behind one of Firstline's own checks, or is nil. appMon is the
// app monitor the check belongs to, when AppReportOfCheck found one; a problem's check is its
// monitor's, which the key alone used not to find.
func (s *Service) monitorOf(ctx context.Context, c domain.Check, appMon *domain.Monitor) (*monitorView, error) {
	if c.SourceID != domain.BuiltinSourceID {
		return nil, nil
	}
	var m domain.Monitor
	var err error
	if appMon != nil {
		m = *appMon
	} else {
		monitorID := c.ExternalKey
		if id, ok := c.ProblemMonitorID(); ok {
			monitorID = id
		} else if strings.Contains(c.ExternalKey, ":") {
			return nil, nil // a certificate's or a runner's connection, as before
		}
		m, err = s.Store.Monitor(ctx, monitorID)
		if errors.Is(err, domain.ErrNotFound) { // the check for a certificate
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
	}
	v := &monitorView{Kind: string(m.Kind), LastMS: m.LastLatencyMS, CutOffAt: m.CutOffAt, UncheckedSince: m.UncheckedSince, LastError: m.LastError}
	switch {
	case !m.Enabled:
	case m.Kind == domain.MonitorHeartbeat:
		v.ReportDueBy = &m.NextRunAt
	default:
		v.NextLookAt = &m.NextRunAt
	}
	if m.RunnerID != nil {
		r, err := s.Store.Runner(ctx, *m.RunnerID)
		if v.From = r.Name; errors.Is(err, domain.ErrNotFound) {
			v.From = "a runner that was removed"
		} else if err != nil {
			return nil, err
		}
	}
	if m.Kind == domain.MonitorApp {
		v.Request = m.Config.Request
		v.Help = strings.TrimSpace(m.Config.Help)
		// The monitor's own check fires when the app didn't answer, and nobody can look at it while
		// UncheckedSince is set: either way its problems may be out of date. That stands on the
		// monitor's own check and on each of its problems.
		own, err := s.Store.Check(ctx, m.CheckID)
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			return nil, err
		}
		v.OutOfDate = (err == nil && own.State == domain.CheckFiring) || m.UncheckedSince != nil
		problems, err := s.Store.AppProblems(ctx, m.ID)
		if err != nil {
			return nil, err
		}
		for _, p := range problems {
			if p.OverSince != nil || p.CheckID == nil {
				continue
			}
			// Only problems that count are listed: muting is how the owner says "leave it".
			chk, err := s.Store.Check(ctx, *p.CheckID)
			if err != nil || !chk.Counts() {
				continue
			}
			if len(v.Problems) == problemsShown {
				break
			}
			v.Problems = append(v.Problems, problemView{Text: p.Text, Link: short(p.Link, 300)})
		}
	}
	if v.Uptime, err = s.Store.MonitorUptime(ctx, m); err != nil {
		return nil, err
	}
	now := s.Clock.Now()
	hours, err := s.Store.MonitorHours(ctx, m.ID, now.AddDate(0, 0, -30))
	if err != nil {
		return nil, err
	}
	today := slices.IndexFunc(hours, func(h domain.MonitorHour) bool { return h.Hour.After(now.AddDate(0, 0, -1)) })
	if today >= 0 {
		v.DayMS = averageMS(hours[today:])
	}
	v.MonthMS = averageMS(hours)
	runs, err := s.Store.MonitorRuns(ctx, m.ID, runsShown)
	for _, r := range runs {
		v.Runs = append(v.Runs, jobView{State: string(r.State), Started: r.StartedAt, Ended: r.EndedAt, ExitCode: r.ExitCode, Output: ending(r.Output, 1500)})
	}
	return v, err
}

func averageMS(hours []domain.MonitorHour) *int64 {
	var total, worked int64
	for _, h := range hours {
		if h.AverageMS != nil {
			n := h.Runs - h.Failures
			total, worked = total+*h.AverageMS*n, worked+n
		}
	}
	if worked == 0 {
		return nil
	}
	return new(total / worked)
}

func (s *Service) listRunners(ctx context.Context, _ platformCall, _ none) (answer, error) {
	runners, err := s.Store.RunnersWithStatus(ctx)
	if err != nil {
		return answer{}, err
	}
	type view struct {
		Name      string            `json:"name"`
		Connected bool              `json:"connected"`
		LastSeen  *time.Time        `json:"lastSeenAt,omitempty"`
		OS        string            `json:"os,omitempty"`
		Labels    map[string]string `json:"labels,omitempty"`
		Tools     []string          `json:"tools"`
	}
	views := []view{}
	for _, r := range runners {
		if r.RevokedAt != nil {
			continue
		}
		v := view{Name: r.Name, Connected: r.Online, LastSeen: r.LastSeenAt, OS: r.OS, Labels: r.Labels, Tools: []string{}}
		for _, spec := range r.Tools {
			if spec.Class == domain.ClassPlatform {
				continue // how named requests get there, which nobody calls by itself
			}
			v.Tools = append(v.Tools, spec.Name)
		}
		views = append(views, v)
	}
	return data(views)
}

type changesArgs struct {
	Hours int `json:"hours"`
}

func (s *Service) recentChanges(ctx context.Context, _ platformCall, a changesArgs) (answer, error) {
	if a.Hours == 0 {
		a.Hours = 24
	}
	now := s.Clock.Now()
	since := now.Add(-time.Duration(a.Hours) * time.Hour)
	changes, err := s.Store.Changes(ctx, since, now.Add(time.Second), changesShown)
	if err != nil {
		return answer{}, err
	}
	windows, err := s.Store.MaintenanceAround(ctx, since, since)
	if err != nil {
		return answer{}, err
	}
	byID, err := s.componentsByID(ctx)
	if err != nil {
		return answer{}, err
	}
	type view struct {
		At         time.Time `json:"at"`
		Kind       string    `json:"kind"`
		Title      string    `json:"title"`
		Body       string    `json:"body,omitempty"`
		Author     string    `json:"author,omitempty"`
		Components []string  `json:"components,omitempty"`
		URL        string    `json:"url,omitempty"`
	}
	views := []view{}
	for _, c := range changes {
		views = append(views, view{At: c.OccurredAt, Kind: c.Kind, Title: c.Title, Body: short(c.Body, 500), Author: c.Author, Components: c.Components, URL: c.URL})
	}
	windows = slices.DeleteFunc(windows, func(m domain.Maintenance) bool { return m.Status == domain.MaintenanceScheduled })
	for _, m := range windowViews(windows, byID) {
		body := "Under way, planned until " + m.Until.UTC().Format(time.RFC3339) + "."
		if m.Status == string(domain.MaintenanceCompleted) {
			body = "Over since " + m.Until.UTC().Format(time.RFC3339) + "."
		}
		if !m.Public {
			body += " Internal: never mention it in public text."
		}
		views = append(views, view{At: m.From, Kind: "planned maintenance", Title: m.Title, Body: strings.TrimSpace(body + " " + m.Description), Components: m.Components})
	}
	slices.SortStableFunc(views, func(a, b view) int { return b.At.Compare(a.At) })
	return data(views)
}

type searchArgs struct {
	Query string `json:"query"`
	Limit int    `json:"limit"`
}

func (s *Service) searchIncidents(ctx context.Context, _ platformCall, a searchArgs) (answer, error) {
	if a.Limit == 0 {
		a.Limit = 10
	}
	found, err := s.Store.Incidents(ctx, store.IncidentFilter{Search: redact.Storable(a.Query), Limit: a.Limit})
	if err != nil {
		return answer{}, err
	}
	type view struct {
		Number     int64      `json:"number"`
		Title      string     `json:"title"`
		Status     string     `json:"status"`
		Severity   string     `json:"severity"`
		OpenedAt   time.Time  `json:"openedAt"`
		ResolvedAt *time.Time `json:"resolvedAt,omitempty"`
		Summary    string     `json:"summary,omitempty"`
		Postmortem string     `json:"postmortem,omitempty"`
	}
	views := []view{}
	for _, i := range found {
		status := string(i.Status)
		if i.MergedInto != nil {
			status = fmt.Sprintf("Merged into #%d", i.MergedInto.Number)
			i.ResolvedAt = nil
		}
		views = append(views, view{Number: i.Number, Title: i.Title, Status: status, Severity: string(i.Severity), OpenedAt: i.OpenedAt, ResolvedAt: i.ResolvedAt, Summary: short(i.Summary, 1000), Postmortem: short(i.Postmortem, 3000)})
	}
	return data(views)
}

func (s *Service) listRunbooks(ctx context.Context, c platformCall, _ none) (answer, error) {
	books, err := s.Store.Runbooks(ctx)
	if err != nil {
		return answer{}, err
	}
	applies := map[string]bool{}
	if c.incident != nil {
		if applies, err = s.relevantRunbooks(ctx, *c.incident); err != nil {
			return answer{}, err
		}
	}
	type view struct {
		Slug    string `json:"slug"`
		Title   string `json:"title"`
		Applies bool   `json:"appliesHere"`
	}
	views := []view{}
	for _, b := range books {
		if !b.Counts() {
			continue
		}
		views = append(views, view{Slug: b.Slug, Title: b.Title, Applies: applies[b.ID]})
	}
	return data(views)
}

func (s *Service) relevantRunbooks(ctx context.Context, i domain.Incident) (map[string]bool, error) {
	components, err := s.components(ctx, &i)
	if err != nil {
		return nil, err
	}
	var componentSlugs, checkNames []string
	for _, c := range components {
		componentSlugs = append(componentSlugs, c.Slug)
	}
	joined, err := s.Store.IncidentChecks(ctx, i.ID)
	if err != nil {
		return nil, err
	}
	for _, j := range joined {
		k, err := s.Store.Check(ctx, j.CheckID)
		if err != nil {
			return nil, err
		}
		checkNames = append(checkNames, k.Name)
	}
	books, err := s.Store.RunbooksFor(ctx, componentSlugs, checkNames)
	applies := map[string]bool{}
	for _, b := range books {
		applies[b.ID] = true
	}
	return applies, err
}

type runbookArgs struct {
	Slug string `json:"slug"`
}

func (s *Service) getRunbook(ctx context.Context, _ platformCall, a runbookArgs) (answer, error) {
	b, err := s.Store.RunbookBySlug(ctx, a.Slug)
	if errors.Is(err, domain.ErrNotFound) || err == nil && !b.Counts() {
		return answer{}, domain.Invalid("slug", "there is no runbook with that slug; list_runbooks shows them all")
	}
	if err != nil {
		return answer{}, err
	}
	return answer{text: "# " + b.Title + "\n\n" + b.Body}, nil
}

// Helpers ---------------------------------------------------------------------

func (s *Service) componentBySlug(ctx context.Context, slug string) (domain.Component, error) {
	c, err := s.Store.ComponentBySlug(ctx, slug)
	if errors.Is(err, domain.ErrNotFound) {
		return c, domain.Invalid("component", "there is no component with that slug; list_components shows them all")
	}
	return c, err
}

// people names whoever did something.
type people map[string]string

func (s *Service) people(ctx context.Context) (people, error) {
	users, err := s.Store.Users(ctx)
	names := people{}
	for _, u := range users {
		names[u.ID] = u.Name
	}
	return names, err
}

func (p people) name(a domain.Actor) string {
	if a.Kind == domain.ActorUser && p[a.ID] != "" {
		return p[a.ID]
	}
	if a.Kind == domain.ActorAgent {
		return "responder"
	}
	return string(a.Kind)
}

func slugs(ids []string, byID map[string]domain.Component) []string {
	list := []string{}
	for _, id := range ids {
		if c, ok := byID[id]; ok {
			list = append(list, c.Slug)
		}
	}
	return list
}

// short keeps the start of a text, masking secrets before a cut could hide what they are.
func short(s string, most int) string {
	r := []rune(redact.Secrets(s))
	if len(r) <= most {
		return string(r)
	}
	return string(r[:most]) + "…"
}

// ending keeps the end of a job's output, which was masked before it was stored.
func ending(s string, most int) string {
	r := []rune(s)
	if len(r) <= most {
		return s
	}
	return "…" + string(r[len(r)-most:])
}
