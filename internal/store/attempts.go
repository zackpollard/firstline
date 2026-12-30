package store

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
)

// Attempt is an action that ran in an incident, with what came of it.
type Attempt struct {
	CallID     string    `json:"callId"`
	IncidentID string    `json:"incidentId"`
	Number     int64     `json:"number"`
	Action     string    `json:"action"`
	Script     string    `json:"script,omitempty" doc:"The script that it ran, without its credentials"`
	At         time.Time `json:"at"`
	Checks     []string  `json:"checks"`
	Components []string  `json:"components"`
	Outcome    string    `json:"outcome"`
	Reason     string    `json:"reason"`
	// Undecided means its checks can still recover in time, so the outcome isn't one yet.
	Undecided bool `json:"-"`
	// Practice means that somebody had staged the incident.
	Practice bool `json:"-"`

	call         attemptCall
	componentIDs []string
	// stillFailed means that one of its checks said after it ended that it still fails, and hasn't
	// recovered since.
	stillFailed bool
}

const (
	helped     = "helped"
	didntHelp  = "didn't help"
	unclear    = "unclear"
	attemptFor = 10 * time.Minute // how long an action has to bring its checks back

	longestAttempt = 500 // characters of an action in a brief
)

// attemptCall is a call that ran, or one that says how an earlier one went.
type attemptCall struct {
	id, incidentID, origin, tool, args, runnerID, runner, outcome string

	class              domain.ToolClass
	status             domain.ToolCallStatus
	ran                domain.ToolRan
	isError            bool
	requested          time.Time
	started, finished  *time.Time
	needed             map[string]bool // what it acts on and all that those need
	affects            []string        // the components it acts on
	reportsItDidntHelp bool
}

// same reports whether a call is this one again: the exact arguments, before any masking. A named
// request is the same one after its settings changed.
func (c attemptCall) same(v *domain.ToolCall) bool {
	runner := ""
	if v.RunnerID != nil {
		runner = actsOn(v.Tool, *v.RunnerID)
	}
	return c.tool == v.Tool && c.runnerID == runner && ownArgs(c.tool, c.args) == ownArgs(v.Tool, string(v.Args))
}

// actsOn is the runner that a call changes something on. A named request only passes through one:
// the app it's for can be on any host.
func actsOn(tool, runnerID string) string {
	if namedRequest(tool) {
		return ""
	}
	return runnerID
}

// commandArgs is what a command does. The rest only says how it was approved: the container's ID
// is another one after each update, and the expected result is the responder's own words.
type commandArgs struct{ Container, Network, Command string }

func ownArgs(tool, args string) string {
	var c commandArgs
	if domain.IsCommand(tool) && json.Unmarshal([]byte(args), &c) == nil {
		c.Command = domain.Script(c.Command)
		return asJSON(c)
	}
	v := domain.ToolCall{Tool: tool, Args: json.RawMessage(args)}
	v.ShowRequest()
	return string(v.Args)
}

// words says what an action was and where, and which script it ran, without any credential. A
// stored secret only appears by its name.
func (c attemptCall) words() (action, script string) {
	v := domain.ToolCall{Tool: c.tool, Args: json.RawMessage(c.args)}
	var a struct {
		commandArgs
		Secrets string
	}
	if !domain.IsCommand(c.tool) || json.Unmarshal(v.Args, &a) != nil {
		v.ShowRequest()
		var b bytes.Buffer // some secrets only show by the name of their field
		if masked, err := redact.JSON(v.Args); err == nil && json.Compact(&b, []byte(masked)) == nil {
			v.Args = b.Bytes()
		}
		return redact.Secrets(v.ActionName(c.runner) + " " + v.ArgumentLines()), ""
	}
	if c.tool == "docker_network_connect" {
		return redact.Secrets(v.ActionName(c.runner) + ": " + domain.Visible(a.Container) + " to the network " + domain.Visible(a.Network)), ""
	}
	if a.Container != "" {
		v.Tool += " inside " + a.Container
	}
	action = v.ActionName(c.runner)
	var names []string
	if a.Secrets != "" {
		for item := range strings.SplitSeq(a.Secrets, ",") {
			_, name, _ := strings.Cut(item, "=")
			names = append(names, domain.Visible(strings.TrimSpace(name)))
		}
	}
	for _, k := range (domain.ToolCall{Tool: c.tool, Args: v.Args}).OneTimeKeys() {
		if k.Secret == "" {
			names = append(names, domain.Quote(k.Key)+" from the store "+domain.Visible(k.Store))
		}
	}
	if len(names) > 0 {
		what := " (with the secret "
		if len(names) > 1 {
			what = " (with the secrets "
		}
		action += what + strings.Join(names, ", ") + ")"
	}
	return redact.Secrets(action), redact.Secrets(domain.Script(a.Command))
}

// Text is the action on one line for the responder, with the start of a long script.
func (a Attempt) Text() string {
	if a.Script == "" {
		return a.Action
	}
	text := []rune(redact.Secrets(a.Action + ": " + domain.Visible(strconv.Quote(a.Script))))
	if len(text) <= longestAttempt {
		return string(text)
	}
	const left = `…" (shortened)`
	return strings.TrimRight(string(text[:longestAttempt-utf8.RuneCountInString(left)]), `\`) + left
}

func (c attemptCall) end() time.Time {
	if c.finished != nil {
		return c.finished.Add(attemptFor)
	}
	return c.started.Add(attemptFor)
}

// checkState is what a check of an incident reported, and the runner it was about by then.
type checkState struct {
	incidentID, checkID, runnerID string

	state domain.CheckState
	at    time.Time
}

// between is something that happened after an action.
type between struct {
	at   time.Time
	what string
	acts bool // it could have fixed or broken something itself
}

// attemptFacts is what the outcomes of some incidents' actions rest on. It's all records, never
// the text of a log or an alert.
type attemptFacts struct {
	merges  map[string]attemptMerge
	calls   map[string][]attemptCall
	checks  map[string][][]checkState // each check of an incident, oldest state first
	people  map[string][]between
	changes []domain.Change
	slugs   map[string]string // of a component
	// practice has the incidents that somebody staged.
	practice Practice
	ids      map[string]string // of a slug
	runners  map[string]string // that a component is on
	needs    map[string][]string
}

func (s *Store) Attempts(ctx context.Context, inc domain.Incident) ([]Attempt, error) {
	return s.attempts(ctx, []domain.Incident{inc})
}

// attempts asks the database the same few questions for any number of incidents.
func (s *Store) attempts(ctx context.Context, incidents []domain.Incident) ([]Attempt, error) {
	f, err := s.attemptFacts(ctx, incidents)
	if err != nil {
		return nil, err
	}
	var out []Attempt
	for _, inc := range incidents {
		calls := f.calls[inc.ID]
		for i := range calls {
			f.scope(inc, &calls[i])
		}
		for _, c := range calls {
			// What a running call will do isn't known yet.
			if !c.class.Acts() || c.started == nil || c.ran == domain.RanNo || c.status == domain.CallRunning {
				continue
			}
			a := Attempt{CallID: c.id, IncidentID: inc.ID, Number: inc.Number, At: *c.started, Practice: f.practice.At(c.origin, *c.started), call: c, componentIDs: c.affects}
			a.Action, a.Script = c.words()
			for _, id := range c.affects {
				a.Components = append(a.Components, f.slugs[id])
			}
			a.Outcome, a.Reason = f.judge(&a, s.clock.Now())
			if c.outcome != "" {
				a.Outcome, a.Reason, a.Undecided = c.outcome, "Corrected by a person", false
			}
			out = append(out, a)
		}
	}
	return out, nil
}

// scope says what a call acts on: the affected components, unless they're on another runner.
func (f attemptFacts) scope(inc domain.Incident, c *attemptCall) {
	at := c.requested // until it starts
	if c.started != nil {
		at = *c.started
	}
	for _, v := range inc.Components {
		if v.AddedAt.After(at) || v.RecoveredAt != nil && !v.RecoveredAt.After(at) {
			continue
		}
		if on := f.runners[v.ComponentID]; c.runnerID == "" || on == "" || on == c.runnerID {
			c.affects = append(c.affects, v.ComponentID)
		}
	}
	c.needed = map[string]bool{}
	for next := slices.Clone(c.affects); len(next) > 0; next = next[1:] {
		if !c.needed[next[0]] {
			c.needed[next[0]] = true
			next = append(next, f.needs[next[0]]...)
		}
	}
}

// touches reports whether what another call did could matter to this one. Without components to
// compare, it could.
func (c attemptCall) touches(other attemptCall) bool {
	return len(c.affects) == 0 || len(other.affects) == 0 || slices.ContainsFunc(other.affects, func(id string) bool { return c.needed[id] })
}

// judge works out what came of an action. It only gets the credit for a recovery when nothing
// else could have brought it. Without one, it didn't help, whatever else happened.
func (f attemptFacts) judge(a *Attempt, now time.Time) (outcome, reason string) {
	c := a.call
	var recovered, again time.Time
	waiting, left, missing := false, false, false
	for _, states := range f.checks[a.IncidentID] {
		next := slices.IndexFunc(states, func(v checkState) bool { return v.at.After(a.At) })
		if next < 0 {
			next = len(states)
		}
		if next == 0 || states[next-1].state != domain.CheckFiring && states[next-1].state != unseen {
			continue // it didn't count when the action started, or was fine already
		}
		if f.heldBy(states[next-1].incidentID, a.At) != f.heldBy(c.origin, a.At) {
			continue // The check belonged to another incident when this action started.
		}
		if on := states[next-1].runnerID; c.runnerID != "" && on != "" && on != c.runnerID {
			continue
		}
		a.Checks = append(a.Checks, states[0].checkID)
		a.stillFailed = a.stillFailed || c.stillFailed(states[next:])
		state, fixed := states[next-1].state, false
		for _, v := range states[next:] {
			if v.at.After(c.end()) {
				break
			}
			if v.state == unseen && f.onlyAnotherEnded(c, v.at) {
				continue // which takes back nothing that was seen after this one
			}
			state = v.state
			switch {
			case !fixed && state == domain.CheckOK:
				fixed, recovered = true, latest(recovered, v.at)
			case fixed && state == domain.CheckFiring && (again.IsZero() || v.at.Before(again)):
				again = v.at
			}
		}
		waiting = waiting || !fixed && state == domain.CheckFiring
		missing = missing || !fixed && state == unseen
		left = left || !fixed && state != domain.CheckFiring && state != unseen
	}
	slices.Sort(a.Checks)
	others, said := f.since(*a)
	switch {
	// A command that may never have run could still be the fix, whatever was seen after it.
	case said && (c.ran != domain.RanUnknown || !domain.IsCommand(c.tool)):
		return didntHelp, "Firstline saw that it didn't work"
	case c.ran == domain.RanUnknown:
		return unclear, "Its result was lost, so nobody knows how it ended"
	case len(a.Checks) == 0:
		return unclear, "No active checks"
	}
	// first finds the earliest thing that could explain what happened at a time.
	first := func(by time.Time, only func(between) bool) string {
		for _, o := range others {
			if !o.at.After(by) && only(o) {
				return o.what
			}
		}
		return ""
	}
	a.Undecided = again.IsZero() && (waiting || missing) && now.Before(c.end())
	switch {
	case !again.IsZero():
		if what := first(again, func(o between) bool { return o.acts }); what != "" {
			return unclear, what
		}
		return didntHelp, "A check failed again"
	case waiting && !a.Undecided:
		return didntHelp, "Checks did not clear within ten minutes"
	case left:
		return unclear, "A check left the incident without recovering"
	case missing && !a.Undecided:
		return unclear, "Nothing checked in time whether it helped"
	case waiting || missing:
		return unclear, "No recovery confirmed"
	}
	if what := first(recovered, func(between) bool { return true }); what != "" {
		return unclear, what
	}
	if c.isError {
		return unclear, "It returned an error"
	}
	return helped, "All checks recovered within ten minutes"
}

// onlyAnotherEnded reports whether checks were in doubt at a time because of another action than this
// one. DoubtChecks notes that at the very time that the action ended.
func (f attemptFacts) onlyAnotherEnded(c attemptCall, at time.Time) bool {
	return (c.finished == nil || !c.finished.Equal(at)) && slices.ContainsFunc(f.calls[c.incidentID], func(o attemptCall) bool {
		return o.class.Acts() && o.finished != nil && o.finished.Equal(at)
	})
}

// stillFailed reports whether the last word on a check since a call ended, whenever it came, is that
// it fails.
func (c attemptCall) stillFailed(since []checkState) (failed bool) {
	for _, v := range since {
		if c.finished != nil && !v.at.Before(*c.finished) && v.state != unseen {
			failed = v.state == domain.CheckFiring
		}
	}
	return failed
}

// since lists what happened after an action started, oldest first. said is true once Firstline
// recorded that this action didn't help.
func (f attemptFacts) since(a Attempt) (list []between, said bool) {
	for _, v := range f.people[a.IncidentID] {
		if v.at.After(a.At) { // approving the action itself doesn't count
			list = append(list, v)
		}
	}
	for _, o := range f.calls[a.IncidentID] {
		if o.id == a.call.id {
			continue
		}
		ran := o.class.Acts() && o.started != nil && o.ran != domain.RanNo
		if ran && a.call.touches(o) && (o.finished == nil || o.finished.After(a.At)) {
			list = append(list, between{latest(a.At, *o.started), "Another action ran", true})
		}
		switch {
		case o.reportsItDidntHelp:
			said = said || f.lastBefore(o) == a.call.id
		case o.requested.Equal(a.At): // asked for together with this action
		case o.tool == "propose_fix" || o.class.Acts() && (o.started == nil || o.started.After(a.At)) && a.call.touches(o):
			list = append(list, between{o.requested, "Firstline wanted another fix", false})
		}
	}
	for _, v := range f.changes {
		if len(v.Components) == 0 || len(a.call.needed) == 0 || slices.ContainsFunc(v.Components, func(slug string) bool { return a.call.needed[f.ids[slug]] }) {
			list = append(list, between{v.OccurredAt, "A change intervened", true})
		}
	}
	list = slices.DeleteFunc(list, func(o between) bool { return o.at.Before(a.At) })
	slices.SortStableFunc(list, func(x, y between) int {
		return cmp.Or(x.at.Compare(y.at), strings.Compare(x.what, y.what))
	})
	return list, said
}

type attemptMerge struct {
	id, into string
	at       time.Time
}

// heldBy follows only the merges that had happened when an action started.
func (f attemptFacts) heldBy(id string, at time.Time) string {
	for m, ok := f.merges[id]; ok && m.at.Before(at); m, ok = f.merges[id] {
		id = m.into
	}
	return id
}

// lastBefore is the action that a report is about: the last one that ran before it in the same incident.
func (f attemptFacts) lastBefore(report attemptCall) (id string) {
	var at time.Time
	for _, c := range f.calls[report.incidentID] {
		if !c.class.Acts() || c.started == nil || c.ran == domain.RanNo {
			continue
		}
		if !c.started.After(report.requested) && !c.started.Before(at) && c.origin == report.origin {
			id, at = c.id, *c.started
		}
	}
	return id
}

func latest(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func (s *Store) attemptFacts(ctx context.Context, incidents []domain.Incident) (f attemptFacts, err error) {
	var ids []string
	owners := map[string]string{}
	for _, i := range incidents {
		ids = append(ids, i.ID)
		for _, v := range i.MergedFrom {
			owners[v.ID] = i.ID
			ids = append(ids, v.ID)
		}
	}
	marks, args := in(ids)
	owner := func(id string) string { return cmp.Or(owners[id], id) }

	calls, err := all(ctx, s, func(r scanner) (c attemptCall, err error) {
		err = r.Scan(&c.id, &c.incidentID, &c.tool, &c.class, &c.args, &c.runnerID, &c.runner, &c.status, &c.ran, &c.isError, &c.outcome,
			timeCol{&c.requested}, timePtrCol{&c.started}, timePtrCol{&c.finished})
		c.runnerID = actsOn(c.tool, c.runnerID)
		if c.tool == "add_note" {
			var note struct {
				ActionFailed bool `json:"action_failed"`
			}
			_ = json.Unmarshal([]byte(c.args), &note) // the tool checked it
			c.reportsItDidntHelp = note.ActionFailed
		}
		return c, err
	}, `SELECT c.id, c.incident_id, c.tool, c.class, c.args, COALESCE(c.runner_id, ''), COALESCE(r.name, ''), c.status, c.ran, c.is_error, c.outcome,
			c.requested_at, c.started_at, c.finished_at
		FROM tool_calls c LEFT JOIN runners r ON r.id = c.runner_id
		WHERE c.incident_id IN `+marks+` AND (c.class IN ('operate', 'write', 'dangerous')
			OR c.status = 'succeeded' AND c.tool IN ('propose_fix', 'add_note'))
		ORDER BY c.requested_at, c.id`, args...)
	if err != nil {
		return f, err
	}
	f.calls = map[string][]attemptCall{}
	acted := false
	for _, c := range calls {
		c.origin, c.incidentID = c.incidentID, owner(c.incidentID)
		f.calls[c.incidentID] = append(f.calls[c.incidentID], c)
		acted = acted || c.class.Acts() && c.started != nil
	}
	if !acted {
		return f, nil
	}

	if len(owners) > 0 {
		merges, err := all(ctx, s, func(r scanner) (v attemptMerge, err error) {
			err = r.Scan(&v.id, &v.into, timeCol{&v.at})
			return
		}, `SELECT id, merged_into, resolved_at FROM incidents WHERE merged_into IS NOT NULL AND id IN `+marks, args...)
		if err != nil {
			return f, err
		}
		f.merges = map[string]attemptMerge{}
		for _, m := range merges {
			f.merges[m.id] = m
		}
	}

	states, err := all(ctx, s, func(r scanner) (v checkState, err error) {
		err = r.Scan(&v.incidentID, &v.checkID, &v.runnerID, &v.state, timeCol{&v.at})
		return v, err
	}, `SELECT incident_id, check_id, runner_id, state, at FROM incident_check_states
		WHERE incident_id IN `+marks+` ORDER BY check_id, at, incident_id`, args...)
	if err != nil {
		return f, err
	}
	f.checks = map[string][][]checkState{}
	for _, v := range states {
		id := owner(v.incidentID)
		list := f.checks[id]
		if n := len(list); n > 0 && list[n-1][0].checkID == v.checkID {
			list[n-1] = append(list[n-1], v)
		} else {
			list = append(list, []checkState{v})
		}
		f.checks[id] = list
	}

	if f.practice, err = s.PracticeRuns(ctx, ids...); err != nil {
		return f, err
	}

	f.people = map[string][]between{}
	type entry struct {
		incidentID string
		owner      domain.OwnerKind
		between
	}
	people, err := all(ctx, s, func(r scanner) (v entry, err error) {
		data := struct {
			To *domain.OwnerKind `json:"to"`
		}{&v.owner}
		err = r.Scan(&v.incidentID, jsonCol{&data}, timeCol{&v.at})
		return v, err
	}, `SELECT incident_id, data, created_at FROM timeline WHERE incident_id IN `+marks+` AND actor_kind = 'user'
		AND kind IN ('answer', 'message', 'note', 'page', 'owner') ORDER BY seq`, args...)
	if err != nil {
		return f, err
	}
	for _, v := range people {
		if v.owner == "" || v.owner == domain.OwnerUser { // not when they hand it back
			f.people[owner(v.incidentID)] = append(f.people[owner(v.incidentID)], between{v.at, "A person was working on it", true})
		}
	}

	type paged struct {
		incidentID string
		reasons    []domain.PageReason
	}
	pages, err := all(ctx, s, func(r scanner) (v paged, err error) {
		err = r.Scan(&v.incidentID, jsonCol{&v.reasons})
		return v, err
	}, `SELECT incident_id, reasons FROM pages WHERE incident_id IN `+marks+` ORDER BY created_at, id`, args...)
	if err != nil {
		return f, err
	}
	for _, v := range pages {
		for _, reason := range v.reasons {
			if reason.Kind != domain.ReasonApproval { // the call it's for says more
				f.people[owner(v.incidentID)] = append(f.people[owner(v.incidentID)], between{reason.At, "A person was paged", false})
			}
		}
	}

	f.changes, err = all(ctx, s, func(r scanner) (v domain.Change, err error) {
		err = r.Scan(&v.ID, jsonCol{&v.Components}, timeCol{&v.OccurredAt})
		return v, err
	}, `SELECT DISTINCT v.id, v.components, v.occurred_at FROM tool_calls c
		JOIN changes v ON v.occurred_at BETWEEN c.started_at AND COALESCE(c.finished_at, c.started_at) + ?
		WHERE c.incident_id IN `+marks+` AND c.class IN ('operate', 'write', 'dangerous') ORDER BY v.occurred_at, v.id`,
		slices.Concat([]any{attemptFor.Milliseconds()}, args)...)
	if err != nil {
		return f, err
	}

	components, err := s.Components(ctx)
	if err != nil {
		return f, err
	}
	f.slugs, f.ids, f.runners, f.needs = map[string]string{}, map[string]string{}, map[string]string{}, map[string][]string{}
	for _, v := range components {
		f.slugs[v.ID], f.ids[v.Slug], f.needs[v.ID] = v.Slug, v.ID, v.DependsOn
		if v.RunnerID != nil {
			f.runners[v.ID] = *v.RunnerID
		}
	}
	return f, nil
}

// JustFailed reports whether the last action of an incident was exactly this one and didn't help.
// Once anything else ran, trying it again can make sense.
func (s *Store) JustFailed(ctx context.Context, inc domain.Incident, v domain.ToolCall) (bool, error) {
	list, err := s.Attempts(ctx, inc)
	if err != nil || len(list) == 0 {
		return false, err
	}
	last := list[0]
	for _, a := range list {
		if !a.At.Before(last.At) { // of two that started at once, the same one as in lastBefore
			last = a
		}
	}
	return last.Outcome == didntHelp && last.call.same(&v), nil
}

// before is what ran in these incidents on the components that inc affects, newest first.
func (s *Store) before(ctx context.Context, inc domain.Incident, incidents []domain.Incident) ([]Attempt, error) {
	list, err := s.attempts(ctx, incidents)
	if err != nil {
		return nil, err
	}
	affected := map[string]bool{}
	for _, c := range inc.Components {
		affected[c.ComponentID] = true
	}
	list = slices.DeleteFunc(list, func(a Attempt) bool {
		return a.IncidentID != inc.ID && !slices.ContainsFunc(a.componentIDs, func(id string) bool { return affected[id] })
	})
	slices.SortStableFunc(list, func(x, y Attempt) int { return cmp.Or(cmp.Compare(y.Number, x.Number), y.At.Compare(x.At)) })
	return list, nil
}

// PreviousAttempts lists what was tried on the same components before, most useful first.
func (s *Store) PreviousAttempts(ctx context.Context, inc domain.Incident) (string, error) {
	past, err := s.SimilarIncidents(ctx, inc.ID, 10)
	if err != nil {
		return "", err
	}
	list, err := s.before(ctx, inc, past)
	if err != nil {
		return "", err
	}
	var lines, uncertain []string
	for _, a := range list {
		line := fmt.Sprintf("%.*s: %s on %s (#%d)", longestAttempt, a.Text(), a.cameOf(), a.At.Format("2 Jan 2006"), a.Number)
		if a.Outcome == unclear {
			uncertain = append(uncertain, line)
		} else {
			lines = append(lines, line)
		}
	}
	lines = append(lines, uncertain...)
	return strings.Join(lines[:min(len(lines), 8)], "\n"), nil
}

// Tried is how exactly this call went before, in this incident and in earlier ones on the same
// components: the last three times, newest first. Whoever approves it sees this everywhere.
func (s *Store) Tried(ctx context.Context, c domain.ToolCall) ([]Attempt, error) {
	if c.IncidentID == nil {
		return nil, nil
	}
	inc, err := s.Incident(ctx, *c.IncidentID)
	if err != nil {
		return nil, err
	}
	past, err := s.SimilarIncidents(ctx, inc.ID, 10)
	if err != nil {
		return nil, err
	}
	list, err := s.before(ctx, inc, append(past, inc))
	if err != nil {
		return nil, err
	}
	list = slices.DeleteFunc(list, func(a Attempt) bool { return !a.call.same(&c) })
	slices.SortStableFunc(list, func(x, y Attempt) int { return y.At.Compare(x.At) })
	return list[:min(len(list), 3)], nil
}

// RanSince is when exactly this call last ran after it was asked for, in any incident. Whoever is
// asked reads a count from before that. It's nil when it didn't.
func (s *Store) RanSince(ctx context.Context, c domain.ToolCall) (*time.Time, error) {
	runner := ""
	if c.RunnerID != nil {
		runner = *c.RunnerID
	}
	list, err := all(ctx, s, func(r scanner) (v ActionResult, err error) {
		err = r.Scan(&v.Args, timeCol{&v.At})
		return v, err
	}, `SELECT args,started_at FROM tool_calls WHERE tool=? AND COALESCE(runner_id,'')=? AND id<>? AND ran<>'no' AND started_at>?
		ORDER BY started_at DESC,id DESC`, c.Tool, runner, c.ID, ms(c.RequestedAt))
	own := ownArgs(c.Tool, string(c.Args))
	for _, v := range list {
		if ownArgs(c.Tool, v.Args) == own {
			return &v.At, err
		}
	}
	return nil, err
}

// TriedBefore is what Tried found, in words.
func TriedBefore(list []Attempt) string {
	var lines []string
	for n, a := range list {
		lines = append(lines, TriedLabel(n)+": "+a.At.UTC().Format("2 Jan 2006 15:04 UTC")+a.Result())
	}
	return strings.Join(lines, "\n")
}

// ApprovalAction is all that somebody reads before they approve a call: what would run, and how that went
// before. It's also what their passkey signs, so there's only this one text.
func (s *Store) ApprovalAction(ctx context.Context, c domain.ToolCall) (string, error) {
	runner := domain.Runner{}
	if c.RunnerID != nil {
		var err error
		if runner, err = s.Runner(ctx, *c.RunnerID); err != nil {
			return "", err
		}
	}
	tried, err := s.Tried(ctx, c)
	text := c.ApprovalAction(runner.Name)
	if len(tried) > 0 {
		text += "\n" + TriedBefore(tried)
	}
	return text, err
}

// TriedLabel names one of the times that something was tried.
func TriedLabel(n int) string {
	if n == 0 {
		return "Tried before"
	}
	return "Before that"
}

// Result goes after the time that an action ran.
func (a Attempt) Result() string { return fmt.Sprintf(", %s (#%d)", a.cameOf(), a.Number) }

func (a Attempt) cameOf() string {
	if a.Practice {
		return a.Outcome + " in a practice run"
	}
	return a.Outcome
}
