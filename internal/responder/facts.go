package responder

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/store"
)

// reviewFacts is what a review reads, and what it may change because of that.
type reviewFacts struct {
	text       string
	components []string       // slugs
	books      map[string]int // the version of each component's runbook that it has seen whole, by slug
	memories   map[string]int // and of each memory, by ID
	ask        string         // the question to ask if the review asks none
	evidence   []evidence     // what it may quote to show that nobody needs to be asked
	mayRepeat  bool           // somebody was asked for something that a rule could allow next time
	practice   bool           // a person said that somebody staged this, so there's nothing to look for
}

// factText builds the text in parts. Each has its own share of the room, so however much there is
// of one, the others stay.
type factText struct{ b strings.Builder }

// part adds entries, oldest first. When they don't fit it keeps the newest, cuts at the end of a
// line, and says what it left out.
func (f *factText) part(title string, room int, entries ...string) {
	var kept []string
	left := 0
	for i, e := range slices.Backward(entries) {
		if e = firstLines(redact.Secrets(strings.TrimSpace(e)), room/2); e == "" {
			continue
		}
		if len(kept) > 0 && len(e) >= room {
			left = i + 1
			break
		}
		room -= len(e) + 1
		kept = append(kept, e)
	}
	if len(kept) == 0 {
		return
	}
	fmt.Fprintf(&f.b, "\n## %s\n", title)
	if left > 0 {
		fmt.Fprintf(&f.b, "[%d older left out]\n", left)
	}
	for _, e := range slices.Backward(kept) {
		f.b.WriteString(e + "\n")
	}
}

// firstLines shortens text to the whole lines that fit in n bytes. A line that is too long by
// itself is cut between two characters.
func firstLines(text string, n int) string {
	if len(text) <= n {
		return text
	}
	if end := strings.LastIndexByte(text[:n], '\n'); end > 0 {
		return text[:end] + "\n[the rest of this is left out]"
	}
	return cut(text, n)
}

func (s *Service) reviewFacts(ctx context.Context, i domain.Incident) (reviewFacts, error) {
	db := s.d.Store
	r := reviewFacts{books: map[string]int{}, memories: map[string]int{}}
	if practice, err := s.practice(ctx, i); err != nil || practice {
		r.practice = practice
		return r, err
	}
	attempts, err := db.Attempts(ctx, i)
	if err != nil {
		return r, err
	}
	entries, err := db.TimelineTail(ctx, i.ID, 1000)
	if err != nil {
		return r, err
	}
	questions, err := db.IncidentQuestions(ctx, i.ID)
	if err != nil {
		return r, err
	}
	calls, err := db.IncidentToolCalls(ctx, i.ID)
	if err != nil {
		return r, err
	}
	texts, err := db.AgentTexts(ctx, i.ID, 10)
	if err != nil {
		return r, err
	}
	recovered := s.d.Clock.Now()
	if i.StableSince != nil {
		recovered = *i.StableSince
	} else if i.ResolvedAt != nil {
		recovered = *i.ResolvedAt
	}
	answers, err := db.QuietAnswers(ctx, i)
	if err != nil {
		return r, err
	}

	var summaries []string
	from := map[string]string{}
	for _, ref := range i.MergedFrom {
		source, err := db.Incident(ctx, ref.ID)
		if err != nil {
			return r, err
		}
		summaries = append(summaries, fmt.Sprintf("#%d %s: %s", ref.Number, ref.Title, source.Summary))
		from[ref.ID] = fmt.Sprintf("On #%d: ", ref.Number)
		more, err := db.TimelineTail(ctx, ref.ID, 1000)
		if err != nil {
			return r, err
		}
		entries = append(entries, more...)
		asked, err := db.IncidentQuestions(ctx, ref.ID)
		if err != nil {
			return r, err
		}
		questions = append(questions, asked...)
		did, err := db.IncidentToolCalls(ctx, ref.ID)
		if err != nil {
			return r, err
		}
		calls = append(calls, did...)
	}
	if len(from) > 0 {
		slices.SortStableFunc(entries, func(x, y domain.TimelineEntry) int { return x.CreatedAt.Compare(y.CreatedAt) })
		slices.SortStableFunc(questions, func(x, y domain.Question) int { return y.CreatedAt.Compare(x.CreatedAt) })
		slices.SortStableFunc(calls, func(x, y domain.ToolCall) int { return x.RequestedAt.Compare(y.RequestedAt) })
	}
	// Clearing a check on somebody's word isn't a recovery. What brought one came before the last check
	// that did recover, and if none did, nothing has to have fixed it.
	over, noRecovery := "Recovered "+clockTime(recovered), false
	changesTitle, afterwards := "Changes shortly before recovery", "After recovery: "
	if slices.ContainsFunc(entries, func(v domain.TimelineEntry) bool { return v.Dismissed() && !v.CreatedAt.Before(i.ActiveSince) }) {
		last, err := db.LastRecovery(ctx, i.ID, i.ActiveSince)
		if err != nil {
			return r, err
		}
		noRecovery = last == nil
		if noRecovery {
			over = "No check recovered, and none has counted since " + clockTime(recovered)
			changesTitle, afterwards = "Changes shortly before the checks stopped counting", "Afterwards: "
		} else {
			over = fmt.Sprintf("Recovered %s, and no check has counted since %s", clockTime(*last), clockTime(recovered))
			recovered = *last
		}
	}
	changes, err := db.Changes(ctx, recovered.Add(-30*time.Minute), recovered.Add(time.Millisecond), 20)
	if err != nil {
		return r, err
	}

	var f factText
	fmt.Fprintf(&f.b, "%s\nOpened %s. %s. Owner: %s.\n", short(i.Title, nameLimit), clockTime(i.ActiveSince), over, i.OwnerKind)
	when := func(at, about time.Time) string {
		if about.Before(i.ActiveSince) {
			return "[before it opened again] " + clockTime(at)
		}
		return clockTime(at)
	}
	var names []string // what an output has to mention to be about this
	for _, c := range i.Components {
		comp, err := db.Component(ctx, c.ComponentID)
		if err != nil {
			return r, err
		}
		r.components = append(r.components, comp.Slug)
		names = append(names, comp.Slug, comp.Name)
	}
	fmt.Fprintf(&f.b, "Components: %s\n", strings.Join(r.components, ", "))

	f.part("Merged incidents", 4000, summaries...)
	var tried []string
	acted, worked, last := false, false, i.ActiveSince
	for _, v := range attempts {
		if !v.At.Before(i.ActiveSince) { // what worked before it reopened doesn't explain this recovery
			acted, worked = true, worked || v.Outcome == "helped"
		}
		if v.At.After(last) {
			last = v.At
		}
		tried = append(tried, fmt.Sprintf("%s %s: %s. %s.", when(v.At, v.At), short(v.Text(), 500), v.Outcome, v.Reason))
	}
	f.part("What was tried", 4000, tried...)

	var people, found []string
	told := false
	var wrote time.Time // when a person last said something
	for _, v := range entries {
		title := v.Title
		if v.Dismissed() {
			title += ". Its source never said that it's fine, so this is no recovery, and it doesn't show that anything helped."
		}
		text := fmt.Sprintf("%s %s%s\n%s", when(v.CreatedAt, v.About()), from[v.IncidentID], title, v.Body)
		old := v.About().Before(i.ActiveSince)
		switch {
		case v.Actor.Kind == domain.ActorUser:
			if !old && (v.Kind == domain.TimelineMessage || v.Kind == domain.TimelineAnswer || v.Kind == domain.TimelineNote) {
				told = told || !v.CreatedAt.Before(last)
				if v.CreatedAt.After(wrote) {
					wrote = v.CreatedAt
				}
			}
			people = append(people, text)
			if ownWords(v.Kind) && !old {
				r.evidence = append(r.evidence, evidence{"what a person wrote", v.Body})
			}
		case v.Kind == domain.TimelineNote && v.CreatedAt.After(recovered):
			found = append(found, afterwards+text)
		case v.Kind == domain.TimelineNote, v.Dismissed():
			found = append(found, text)
		}
	}
	f.part("What people did and wrote", 5000, people...)
	f.part("Notes and proposed fixes", 5000, found...)
	var said []string
	for _, m := range texts {
		said = append(said, when(m.CreatedAt, m.CreatedAt)+" "+m.Body)
	}
	f.part("What the responder said last", 3000, said...)
	f.part("Summary", 2000, i.Summary)
	f.part("Postmortem", 4000, i.Postmortem)

	var changed []string
	for _, v := range slices.Backward(changes) {
		changed = append(changed, fmt.Sprintf("%s %s: %s", clockTime(v.OccurredAt), strings.Join(v.Components, ", "), short(v.Title, nameLimit)))
		r.evidence = append(r.evidence, evidence{"a recorded change", v.Title})
	}
	f.part(changesTitle, 1500, changed...)
	starts, unexplained := containerStarts(i, calls)
	f.part("When containers started, as last looked up", 1500, starts...)

	looks := lookups(i, calls)
	for _, c := range slices.Backward(looks) {
		r.evidence = append(r.evidence, evidence{"the output of " + c.Tool, c.Output})
	}
	names = append(names, actedOn(calls)...)
	for _, v := range unexplained {
		names = append(names, v.name)
	}
	f.part("What it looked up, with [...] for what was left out", lookedUpRoom+1<<10, lookedUp(looks, naming(names))...)

	refused, mayRepeat, err := s.askedFor(ctx, i, calls)
	if err != nil {
		return r, err
	}
	r.mayRepeat = mayRepeat
	f.part("What it had to ask for", 3000, refused...)
	if r.mayRepeat {
		before, err := s.suggestedBefore(ctx)
		if err != nil {
			return r, err
		}
		slices.Reverse(before)
		f.part("Rules suggested before", 3000, before...)
	}

	var asked []string
	open := false
	for _, q := range slices.Backward(questions) {
		note := q.IsNote() // among the notes already
		switch {
		case q.Status == domain.QuestionAnswered && (!note || q.Answer != domain.Noted):
			asked = append(asked, when(q.CreatedAt, q.CreatedAt)+" Question: "+q.Body+"\nAnswer: "+q.Answer)
		case q.Status == domain.QuestionOpen && !note:
			open = true
			asked = append(asked, "Not answered yet: "+q.Body)
		}
	}
	f.part("Questions", 3000, asked...)
	f.part("What people answered after earlier incidents", 2000, answers...)

	if err := s.reviewNotes(ctx, i, &f, &r); err != nil {
		return r, err
	}

	// What no record explains. A person may know, so this is asked if nothing else is.
	var unknown, ask []string
	for _, v := range unexplained {
		if wrote.After(v.at) { // whoever knew has had their say, and only a reader can tell if this was in it
			unknown = append(unknown, v.text+" No action here did that. See if what people wrote explains it.")
			continue
		}
		unknown = append(unknown, v.text+" Nothing here says who or what did that, or if it was needed.")
		ask = append(ask, v.text+" Did that belong to the fix?")
	}
	switch {
	case worked || told:
	case noRecovery:
		unknown = append(unknown, "If anything was broken, and what fixed it. No source reported a recovery, because its checks were cleared or marked as incorrect.")
	case acted:
		unknown = append(unknown, "What brought the recovery. No action here is known to have helped, and nobody wrote what did after the last one.")
		ask = slices.Insert(ask, 0, "Nothing Firstline tried is known to have fixed this. What did?")
	case i.OwnerKind == domain.OwnerUser:
		unknown = append(unknown, "What brought the recovery. A person had the incident, no action ran here, and nobody wrote what they did.")
		ask = slices.Insert(ask, 0, "What fixed this?")
	}
	if !open {
		r.ask = strings.Join(ask, " ")
	}
	f.part("Not known", 2000, unknown...)
	r.text = strings.TrimSpace(f.b.String())
	return r, nil
}

// practice reports whether a person has said that somebody staged an incident, as it last opened.
func (s *Service) practice(ctx context.Context, i domain.Incident) (bool, error) {
	runs, err := s.d.Store.PracticeRuns(ctx, i.ID)
	return runs.Last(i.ID), err
}

// reviewNotes adds the runbooks and memories the review may correct. A runbook is shown whole or
// not at all, because a review rewrites all of it.
func (s *Service) reviewNotes(ctx context.Context, i domain.Incident, f *factText, r *reviewFacts) error {
	room := 20 << 10
	var missing, notes []string
	for n, c := range i.Components {
		slug := r.components[n]
		list, err := s.d.Store.Experience(ctx, c.ComponentID, 1)
		if err != nil {
			return err
		}
		text, version := "version 0, still empty", 0
		if len(list) > 0 {
			if text, err = s.d.Store.ExperienceText(ctx, slug, list[0]); err != nil {
				return err
			}
			version = list[0].Version
		}
		if room -= len(text); room < 0 {
			missing = append(missing, slug)
			continue
		}
		r.books[slug] = version
		fmt.Fprintf(&f.b, "\n## Your runbook for %s\n%s\n", slug, strings.TrimSpace(text))

		memories, err := s.d.Store.Memories(ctx, store.MemoryFilter{Component: slug, Limit: 4})
		if err != nil {
			return err
		}
		for _, m := range memories {
			// One that is about other components too may hold there for reasons nobody sees here.
			elsewhere := slices.ContainsFunc(m.Components, func(slug string) bool { return !slices.Contains(r.components, slug) })
			if m.Author.Kind == domain.ActorAgent && m.Status == "unconfirmed" && !elsewhere && r.memories[m.ID] == 0 {
				r.memories[m.ID] = int(m.Version)
				notes = append(notes, fmt.Sprintf("%s version %d: %s\n%s", m.ID, m.Version, m.Title, m.Body))
			}
		}
	}
	if len(missing) > 0 {
		fmt.Fprintf(&f.b, "\nThere was no room for your runbooks for %s, so leave those as they are.\n", strings.Join(missing, ", "))
	}
	f.part("Your unconfirmed memories", 6000, notes...)
	return nil
}

// containerStart is when a container was last started, in words too.
type containerStart struct {
	name string
	at   time.Time
	text string
}

// containerStarts reads when each container last started from what the responder looked up.
// unexplained are those that no action here started.
func containerStarts(i domain.Incident, calls []domain.ToolCall) (starts []string, unexplained []containerStart) {
	seen := map[string]containerStart{}
	var names []string
	for _, c := range calls {
		var v struct {
			Name  string
			State struct{ StartedAt time.Time }
		}
		if c.Tool != "docker_inspect" || c.Status != domain.CallSucceeded || json.Unmarshal([]byte(c.Output), &v) != nil || v.Name == "" || v.State.StartedAt.IsZero() {
			continue
		}
		if _, ok := seen[v.Name]; !ok {
			names = append(names, v.Name)
		}
		seen[v.Name] = containerStart{v.Name, v.State.StartedAt, fmt.Sprintf("%s started %s.", short(v.Name, nameLimit), clockTime(v.State.StartedAt))}
	}
	const slack = 10 * time.Second // the host's clock may be a little off
	for _, name := range names {
		v := seen[name]
		starts = append(starts, v.text)
		known := slices.ContainsFunc(calls, func(c domain.ToolCall) bool {
			return c.Class.Acts() && c.StartedAt != nil && c.Ran != domain.RanNo && !v.at.Before(c.StartedAt.Add(-slack)) &&
				(c.FinishedAt == nil || !v.at.After(c.FinishedAt.Add(slack)))
		})
		if !known && v.at.After(i.ActiveSince) {
			unexplained = append(unexplained, v)
		}
	}
	return starts, unexplained
}

func clockTime(t time.Time) string { return t.UTC().Format("2 Jan 15:04:05 UTC") }
