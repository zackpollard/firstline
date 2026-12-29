package responder

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/store"
)

const (
	briefChecks   = 30
	briefChanges  = 15
	briefSimilar  = 5
	runbookBudget = 32 << 10 // bytes, across all runbooks
	changeWindow  = 24 * time.Hour
)

// onCall is the part of paging that knows who would be paged now.
type onCall interface {
	Now(ctx context.Context) ([]core.OnCallNow, error)
}

// sendBrief queues a run's first message and records what it already covers.
func (s *Service) sendBrief(ctx context.Context, set domain.Settings, run domain.Run, inc domain.Incident, memories string, shown []string) error {
	checks, err := s.members(ctx, inc.ID)
	if err != nil {
		return err
	}
	windows, err := s.d.Store.MaintenanceAround(ctx, inc.ActiveSince.Add(-changeWindow), s.d.Clock.Now().Add(noticePeriod))
	if err != nil {
		return err
	}
	windows = foremost(windows)
	body, err := s.brief(ctx, set, run, inc, checks, windows, memories)
	if err != nil {
		return err
	}
	for _, c := range checks {
		if err := s.d.Store.TellCheck(ctx, run.ID, c.CheckID, 0, c.mark()); err != nil {
			return err
		}
	}
	for _, m := range windows {
		key, mark := windowMark(m)
		if err := s.d.Store.TellCheck(ctx, run.ID, key, 0, mark); err != nil {
			return err
		}
	}
	return s.tell(ctx, domain.Message{IncidentID: inc.ID, RunID: &run.ID, Kind: domain.MessageBrief, RefID: ownerRef(inc), Body: body, MemoryIDs: shown})
}

// briefing is everything the brief's sections draw on.
type briefing struct {
	set        domain.Settings
	inc        domain.Incident
	now        time.Time
	checks     []member
	windows    []domain.Maintenance
	components map[string]domain.Component
	names      map[string]string
	runners    map[string]domain.Runner
	affected   []string // component slugs
	checkNames []string
	past       []domain.Incident
}

// brief writes the first message, the most useful parts first.
func (s *Service) brief(ctx context.Context, set domain.Settings, run domain.Run, inc domain.Incident, checks []member, windows []domain.Maintenance, memories string) (string, error) {
	b := briefing{
		set: set, inc: inc, now: s.d.Clock.Now(), checks: checks, windows: windows,
	}
	if err := s.gather(ctx, &b); err != nil {
		return "", err
	}
	head, err := s.briefHead(ctx, b)
	if err != nil {
		return "", err
	}
	out := []string{head + "\n" + limitsLine(set.Responder, run, time.Duration(run.ActiveMS)*time.Millisecond)}
	if words := set.StatusPage.NeverSay; len(words) > 0 {
		out = append(out, "Never write any of these words or phrases in a public update.\n"+quoteList("private words", words))
	}
	remembered := func(context.Context, briefing) (string, error) { return memories, nil }
	for _, section := range []func(context.Context, briefing) (string, error){
		s.briefChecks, s.briefComponents, s.briefOthers, s.briefMaintenance, s.briefHistory, s.briefChanges, s.briefRepositories, s.briefRunbooks, s.briefExperience, remembered, s.briefSimilar, s.briefSuggestions, s.briefOnCall,
	} {
		text, err := section(ctx, b)
		if err != nil {
			return "", err
		}
		if text != "" {
			out = append(out, text)
		}
	}
	return strings.Join(out, "\n\n"), nil
}

func (s *Service) gather(ctx context.Context, b *briefing) error {
	past, err := s.d.Store.SimilarIncidents(ctx, b.inc.ID, briefSimilar)
	if err != nil {
		return err
	}
	b.past = past
	b.components, b.names, b.runners = map[string]domain.Component{}, map[string]string{}, map[string]domain.Runner{}
	components, err := s.d.Store.Components(ctx)
	if err != nil {
		return err
	}
	for _, c := range components {
		b.components[c.ID], b.names[c.ID] = c, c.Name
	}
	runners, err := s.d.Store.RunnersWithStatus(ctx)
	if err != nil {
		return err
	}
	for _, r := range runners {
		b.runners[r.ID] = r
	}
	for _, c := range b.checks {
		b.checkNames = append(b.checkNames, c.check.Name)
	}
	for _, ic := range b.inc.Components {
		if c, ok := b.components[ic.ComponentID]; ok {
			b.affected = append(b.affected, c.Slug)
		}
	}
	return nil
}

func (s *Service) briefHead(ctx context.Context, b briefing) (string, error) {
	inc := b.inc
	head := []string{
		fmt.Sprintf("You're the responder for incident #%d. It's %s now.", inc.Number, b.now.UTC().Format("Monday 2 January 2006, 15:04 UTC")),
		redact.Untrusted("incident title", short(inc.Title, 300)),
		fmt.Sprintf("- Severity: %s. Status: %s.", inc.Severity, inc.Status),
		fmt.Sprintf("- Opened: %s, %s ago.", stamp(inc.OpenedAt), ago(b.now.Sub(inc.OpenedAt))),
	}
	if inc.ActiveSince.After(inc.OpenedAt) {
		head = append(head, fmt.Sprintf("- It was resolved and came back: reopened %s, %s ago.", stamp(inc.ActiveSince), ago(b.now.Sub(inc.ActiveSince))))
	}
	if inc.Public {
		head = append(head, "- Public: it's on the status page, so keep the people who use this posted.")
	} else {
		head = append(head, "- Internal: it isn't on the status page, so there's nothing to publish.")
	}
	owner := ownerRef(inc)
	if owner == "" {
		return lines(append(head, "- Mode: "+modeLine(b.set.Responder.Mode))...), nil
	}
	name, err := s.name(ctx, owner)
	return lines(append(head, "- Owner: a person is leading. Follow their lead in observe mode.", name)...), err
}

func modeLine(mode domain.Mode) string {
	switch mode {
	case domain.ModeAutonomous:
		return "autonomous. Some rules allow more actions. Respect any approval request or denial."
	case domain.ModeAssist:
		return "assist. Rules can allow an action, ask a person or deny it."
	default:
		return "observe. Investigate first. Actions need approval unless already granted, and rules can deny them."
	}
}

func (s *Service) briefChecks(ctx context.Context, b briefing) (string, error) {
	var firing, cleared []string
	for _, m := range b.checks {
		c, line := m.check, m.line(b.names)
		if m.ClearedAt != nil {
			cleared = append(cleared, line)
			continue
		}
		if len(firing) >= briefChecks {
			firing = append(firing, "- "+short(c.Name, nameLimit))
			continue
		}
		alerts, err := s.d.Store.Alerts(ctx, 1, c.ID)
		if err != nil {
			return "", err
		}
		for _, a := range alerts {
			text := a.Title
			if a.Summary != "" && a.Summary != c.Summary {
				text += ": " + a.Summary
			}
			line += fmt.Sprintf("\n  Latest alert, %s: %s", stamp(a.OccurredAt), short(text, 500))
		}
		if c.URL != "" {
			line += "\n  Link: " + short(c.URL, 300)
		}
		firing = append(firing, line)
	}
	if len(firing)+len(cleared) == 0 {
		return "## Checks\nNo check is attached. Someone opened this by hand.", nil
	}
	left := unproven(b.checks)
	text := "## Checks\n" + fmt.Sprintf("%d firing, %d recovered.", len(firing), len(cleared)-left)
	if left > 0 {
		text += fmt.Sprintf(" %d stopped counting without a recovery.", left)
	}
	return text + checkList(append(firing, cleared...)), nil
}

func (s *Service) briefComponents(_ context.Context, b briefing) (string, error) {
	if len(b.inc.Components) == 0 {
		return "", nil
	}
	var lines []string
	for _, ic := range b.inc.Components {
		c, ok := b.components[ic.ComponentID]
		if !ok {
			continue
		}
		line := fmt.Sprintf("- %s (slug %s): %s", c.Name, c.Slug, ic.EffectiveImpact())
		if ic.ManualImpact != nil {
			line += fmt.Sprintf(", set by hand to %s (blocks automatic resolution)", *ic.ManualImpact)
		}
		if ic.RecoveredAt != nil {
			state := "recovered"
			if ic.Unproven {
				state = "no longer affected, though nothing says that it recovered, since"
			}
			line = fmt.Sprintf("- %s (slug %s): %s %s", c.Name, c.Slug, state, stamp(*ic.RecoveredAt))
		}
		if ic.Root {
			line += ", believed to be the cause"
		}
		if c.Critical {
			line += ", critical"
		}
		if !c.Public {
			line += ", internal: never name it in public text"
		}
		line += "\n  " + s.placement(b, c)
		if up := relatives(b, c.DependsOn); up != "" {
			line += "\n  Needs: " + up
		}
		var down []string
		for _, other := range b.components {
			if slices.Contains(other.DependsOn, c.ID) {
				down = append(down, other.ID)
			}
		}
		if needed := relatives(b, down); needed != "" {
			line += "\n  Needed by: " + needed
		}
		lines = append(lines, line)
	}
	return "## Affected components\n" + quoteList("components", lines), nil
}

func (s *Service) placement(b briefing, c domain.Component) string {
	if c.RunnerID == nil {
		return "No runner is linked to it."
	}
	r := b.runners[*c.RunnerID]
	if !r.Online {
		return fmt.Sprintf("Runs on the host of runner %s, which is NOT connected.", r.Name)
	}
	return fmt.Sprintf("Runs on the host of runner %s, which is connected.", r.Name)
}

// relatives lists components with their status, by name.
func relatives(b briefing, ids []string) string {
	var out []string
	for _, id := range ids {
		if c, ok := b.components[id]; ok {
			out = append(out, fmt.Sprintf("%s (%s)", c.Name, c.Status))
		}
	}
	slices.Sort(out)
	return strings.Join(out, ", ")
}

// briefHistory tells a run that isn't the first what happened before it.
func (s *Service) briefHistory(ctx context.Context, b briefing) (string, error) {
	runs, err := s.d.Store.Runs(ctx, b.inc.ID)
	if err != nil || len(runs) < 2 {
		return "", err
	}
	history, err := s.history(ctx, b.inc.ID)
	if err != nil {
		return "", err
	}
	return "## What happened before\nA responder worked on this incident before you. Don't assume its conclusions still hold.\n" + redact.Untrusted("incident history", history), nil
}

func (s *Service) briefChanges(ctx context.Context, b briefing) (string, error) {
	changes, err := s.d.Store.Changes(ctx, b.inc.ActiveSince.Add(-changeWindow), b.now.Add(time.Millisecond), 200)
	if err != nil {
		return "", err
	}
	if len(changes) == 0 {
		return "## Recent changes\nNone were recorded in the 24 hours before this started.", nil
	}
	distance := func(c domain.Change) time.Duration { return c.OccurredAt.Sub(b.inc.ActiveSince).Abs() }
	slices.SortStableFunc(changes, func(x, y domain.Change) int { return int(distance(x) - distance(y)) })
	var lines []string
	for _, c := range changes[:min(len(changes), briefChanges)] {
		when := ago(distance(c)) + " before it started"
		if c.OccurredAt.After(b.inc.ActiveSince) {
			when = ago(distance(c)) + " after it started"
		}
		line := fmt.Sprintf("- %s, %s: %s: %s", stamp(c.OccurredAt), when, short(c.Kind, nameLimit), short(c.Title, 300))
		if len(c.Components) > 0 {
			line += " [" + short(strings.Join(c.Components, ", "), 300) + "]"
		}
		if slices.ContainsFunc(c.Components, func(slug string) bool { return slices.Contains(b.affected, slug) }) {
			line += " <- an affected component"
		}
		if c.Author != "" {
			line += ", by " + short(c.Author, nameLimit)
		}
		if c.URL != "" {
			line += ", " + short(c.URL, 300)
		}
		if c.Body != "" {
			line += "\n  " + short(c.Body, 300)
		}
		lines = append(lines, line)
	}
	head := "## Recent changes\nNearest to the start first."
	if len(changes) > briefChanges {
		head += fmt.Sprintf(" %d more are left out.", len(changes)-briefChanges)
	}
	return head + "\n" + quoteList("changes", lines), nil
}

func (s *Service) briefRunbooks(ctx context.Context, b briefing) (string, error) {
	books, err := s.d.Store.RunbooksFor(ctx, b.affected, b.checkNames)
	if err != nil || len(books) == 0 {
		return "", err
	}
	parts := []string{"## Runbooks\nWritten by the people who run this. Follow them unless what you see says otherwise."}
	left := runbookBudget
	for _, r := range books {
		r.Body = redact.Secrets(r.Body)
		head := fmt.Sprintf("### %s (%s)\n", oneLine(r.Title), r.Slug)
		if len(r.Body) > left {
			parts = append(parts, head+"Too long to include. Read it before you act on what it covers.")
			continue
		}
		left -= len(r.Body)
		parts = append(parts, head+strings.TrimSpace(r.Body))
	}
	return strings.Join(parts, "\n\n"), nil
}

func (s *Service) briefSimilar(ctx context.Context, b briefing) (string, error) {
	past := b.past
	if len(past) == 0 {
		return "", nil
	}
	paused, err := s.d.Store.IncidentPauses(ctx, past)
	if err != nil {
		return "", err
	}
	ids := make([]string, len(past))
	for n, inc := range past {
		ids[n] = inc.ID
	}
	practice, err := s.d.Store.PracticeRuns(ctx, ids...)
	if err != nil {
		return "", err
	}
	var lines []string
	for _, inc := range past {
		line := fmt.Sprintf("- #%d, %s: %s", inc.Number, stamp(inc.OpenedAt), short(inc.Title, 300))
		if practice.Whole(inc.ID) {
			line += " (a practice run, so its cause was staged)"
		}
		if inc.ResolvedAt != nil {
			line += fmt.Sprintf(" (lasted %s)", ago(inc.ResolvedAt.Sub(inc.OpenedAt)-paused[inc.ID]))
		}
		if summary := inc.Summary; summary != "" {
			line += "\n  " + short(summary, 600)
		} else if inc.Postmortem != "" {
			line += "\n  " + short(inc.Postmortem, 600)
		}
		lines = append(lines, line)
	}
	return "## Similar incidents before\nThey share checks or components with this one. A matching symptom doesn't prove the same cause.\n" +
		quoteList("past incidents", lines), nil
}

// briefSuggestions says which rules nobody has to hear about again.
func (s *Service) briefSuggestions(ctx context.Context, _ briefing) (string, error) {
	list, err := s.suggestedBefore(ctx)
	if err != nil || len(list) == 0 {
		return "", err
	}
	return "## Rules suggested before\nNone of them counts. Don't suggest the same or nearly the same again.\n" + quoteList("suggested rules", list), nil
}

// briefOnCall says who a page would reach now, when paging can tell.
func (s *Service) briefOnCall(ctx context.Context, b briefing) (string, error) {
	pager, ok := s.d.Pager.(onCall)
	if !ok {
		return "", nil
	}
	policies, err := pager.Now(ctx)
	if err != nil || len(policies) == 0 {
		return "", err
	}
	now := policies[0]
	key, err := s.d.Store.IncidentPolicyID(ctx, b.inc.ID)
	if err != nil {
		return "", err
	}
	if key != nil {
		for _, p := range policies {
			if p.PolicyID == *key {
				now = p
				break
			}
		}
	}
	var people []string
	for i, step := range now.Steps {
		for _, p := range step.People {
			state := "in working hours"
			switch {
			case p.Channels == 0 && p.UrgentChannels > 0:
				state = "can only receive urgent pages"
			case p.Channels == 0:
				state = "no way to reach them is set up"
			case !p.InHours && p.NextHours != nil:
				state = "outside working hours until " + stamp(*p.NextHours)
			case !p.InHours:
				state = "outside working hours"
			}
			u, err := s.d.Store.User(ctx, p.UserID)
			if err != nil {
				return "", err
			}
			people = append(people, fmt.Sprintf("- Step %d: %s, %s", i+1, u.Name, state))
		}
	}
	head := "## Who's on call\nA page goes out at once."
	if now.HeldUntil != nil {
		head = fmt.Sprintf("## Who's on call\nNobody is in working hours. A normal page waits until %s; an urgent one goes out at once and wakes someone.", stamp(*now.HeldUntil))
	}
	if len(people) == 0 {
		return "## Who's on call\nNobody can be paged: no one is set up.", nil
	}
	return head + "\n" + quoteList("on call", people), nil
}

// ago is a duration in the largest units that matter.
func ago(d time.Duration) string {
	d = d.Round(time.Minute)
	switch {
	case d < time.Minute:
		return "less than a minute"
	case d < time.Hour:
		return count(int(d.Minutes()), "minute")
	case d < 48*time.Hour:
		hours := count(int(d.Hours()), "hour")
		if m := int(d.Minutes()) % 60; m > 0 {
			return hours + " " + count(m, "minute")
		}
		return hours
	default:
		return count(int(d.Hours()/24), "day")
	}
}

func (s *Service) briefRepositories(ctx context.Context, _ briefing) (string, error) {
	rows, err := s.d.Store.Repositories(ctx)
	if err != nil || len(rows) == 0 {
		return "", err
	}
	parts := []string{"## Repositories"}
	for _, r := range rows {
		parts = append(parts, fmt.Sprintf("### %s (branch %s)\n%s", r.Name, oneLine(r.Branch), redact.Secrets(r.Description)))
	}
	return strings.Join(parts, "\n\n"), nil
}

func (s *Service) briefExperience(ctx context.Context, b briefing) (string, error) {
	book, err := s.d.Store.ExperienceBrief(ctx, b.inc)
	if err != nil {
		return "", err
	}
	history, err := s.d.Store.PreviousAttempts(ctx, b.inc)
	if err != nil {
		return "", err
	}
	if book == "" && history == "" {
		return "", nil
	}
	return "## Your own experience and previous attempts\n" + redact.Untrusted("experience", book+history), nil
}

func (s *Service) briefOthers(ctx context.Context, b briefing) (string, error) {
	list, err := s.d.Store.Incidents(ctx, store.IncidentFilter{Open: true, Limit: 11})
	if err != nil {
		return "", err
	}
	var rows []string
	for _, i := range list {
		if i.ID == b.inc.ID {
			continue
		}
		var names []string
		for _, ic := range i.Components {
			names = append(names, b.names[ic.ComponentID])
		}
		line, _, _ := strings.Cut(i.Summary, "\n")
		rows = append(rows, fmt.Sprintf("#%d %s, open since %s. Components: %s. %s", i.Number, short(i.Title, nameLimit), stamp(i.ActiveSince), short(strings.Join(names, ", "), 300), short(line, 300)))
		if len(rows) == 10 {
			break
		}
	}
	if len(rows) == 0 {
		return "", nil
	}
	return lines("Other open incidents", domain.MergeGuidance, quoteList("other open incidents", rows)), nil
}
