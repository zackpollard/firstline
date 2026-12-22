package tools

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
)

func (e *env) memory(c core.ToolCaller, args string) domain.Memory {
	e.t.Helper()
	out := e.call(c, "remember", args, domain.CallSucceeded)
	m, err := e.s.Memory(bg, strings.Fields(out.Output)[1])
	must(e.t, err)
	return m
}

func (e *env) addToken() {
	must(e.t, e.s.InsertAPIToken(bg, domain.APIToken{ID: e.token().Actor.ID, Name: "Maintenance", Scope: domain.ScopeAgent, CreatedAt: e.clk.Now()}))
}

func TestMemoryTrust(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.addToken()
		m := e.memory(e.person(), `{"title":"Queue full","body":"Two workers","kind":"fact","components":["photos"]}`)
		if m.Status != "confirmed" || m.ConfirmedBy == nil || *m.ConfirmedBy != e.person().Actor || m.ConfirmedAt == nil {
			t.Fatal(m)
		}
		for _, change := range []string{`"body":"Other"`, `"retire":true`, `"title":"Replacement"`, `"components":[]`, `"kind":"fix"`} {
			e.fails("update_memory", fmt.Sprintf(`{"id":%q,"version":1,%s}`, m.ID, change), "contradicts", true)
		}
		link := func(rel string) string {
			return fmt.Sprintf(`{"title":"One worker","body":"Queue drained","kind":"fix","links":[{"targetId":%q,"relation":%q,"version":1}]}`, m.ID, rel)
		}
		e.fails("remember", link("supersedes"), "contradicts", true)
		other := e.memory(e.agent(), link("contradicts"))
		if other.Status != "unconfirmed" || other.Author != e.agent().Actor || other.IncidentID == nil || *other.IncidentID != e.incident.ID {
			t.Fatal(other)
		}
		got := read[recalled](e, e.agent(), "recall", fmt.Sprintf(`{"id":%q}`, m.ID))
		if len(got.Memories) != 2 || len(got.Links) != 1 || got.Links[0].Relation != "contradicts" {
			t.Fatal(got)
		}
		e.done("update_memory", fmt.Sprintf(`{"id":%q,"version":1,"retire":true}`, other.ID), "retired")
		got = read[recalled](e, e.agent(), "recall", `{}`)
		if len(got.Memories) != 1 || got.Memories[0].UseCount != 1 {
			t.Fatal(got)
		}
		got = read[recalled](e, e.agent(), "recall", `{"includeRetired":true}`)
		if len(got.Memories) != 2 || got.Memories[0].ID != m.ID {
			t.Fatal(got)
		}
		token := e.memory(e.token(), `{"title":"Import","body":"One queue","kind":"cause"}`)
		if token.Status != "unconfirmed" || token.AuthorName != "Maintenance" {
			t.Fatal(token)
		}
		e.fails("update_memory", fmt.Sprintf(`{"id":%q,"version":1,"retire":true}`, token.ID), "contradicts", true)
		w := store.MemoryWrite{Action: "confirm", ID: token.ID, Edit: domain.MemoryEdit{Version: 1}}
		if _, err := e.s.WriteMemory(bg, e.Publisher, e.token().Actor, w); !errors.Is(err, domain.ErrForbidden) {
			t.Fatal(err)
		}
		confirmed, err := e.s.WriteMemory(bg, e.Publisher, e.person().Actor, w)
		must(t, err)
		if confirmed.Status != "confirmed" || confirmed.Author != token.Author {
			t.Fatal(confirmed)
		}
		for _, change := range []string{`"body":"Other"`, `"title":"Replacement"`, `"components":[]`, `"kind":"fix"`} {
			before := m
			e.call(e.token(), "update_memory", fmt.Sprintf(`{"id":%q,"version":%d,%s}`, m.ID, m.Version, change), domain.CallSucceeded)
			m, err = e.s.Memory(bg, m.ID)
			must(t, err)
			if m.Status != "unconfirmed" || m.ConfirmedAt != nil || m.ConfirmedBy != nil || m.AuthorName != "Maintenance" {
				t.Fatal(m)
			}
			audit, err := e.s.Audit(bg, 0, 1)
			must(t, err)
			if len(audit) != 1 || !strings.Contains(string(audit[0].Data), before.Body) {
				t.Fatal(audit)
			}
			w.ID, w.Edit.Version = m.ID, m.Version
			m, err = e.s.WriteMemory(bg, e.Publisher, e.person().Actor, w)
			must(t, err)
		}
	})
}

func TestMemoryLimits(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		out := e.call(e.agent(), "remember", `{"title":"Queue password=hunter2","body":"api_key=abcdef123456","kind":"fix"}`, domain.CallSucceeded)
		call, err := e.s.ToolCall(bg, out.CallID)
		must(t, err)
		m, err := e.s.Memory(bg, strings.Fields(out.Output)[1])
		must(t, err)
		if !strings.Contains(out.Output, "redacted") || strings.Contains(string(call.Args), "hunter2") || strings.Contains(string(call.Args), "abcdef123456") || !strings.Contains(m.Title, "[redacted]") || !strings.Contains(m.Body, "[redacted]") {
			t.Fatal(m, call)
		}
		e.fails("remember", `{"title":"  QUEUE   password=hunter2","body":"retry","kind":"cause"}`, m.ID, true)
		for _, args := range []string{fmt.Sprintf(`{"title":%q,"body":"ok","kind":"fix"}`, strings.Repeat("a", 201)), fmt.Sprintf(`{"title":"ok","body":%q,"kind":"fix"}`, strings.Repeat("a", 4001)), `{"title":"","body":"ok","kind":"fact"}`, `{"title":"x","body":"","kind":"fix"}`} {
			if _, err := e.Invoke(bg, e.agent(), "remember", []byte(args)); err == nil {
				t.Fatal("accepted invalid length")
			}
		}
		for i := range 9 {
			e.memory(e.agent(), fmt.Sprintf(`{"title":"Queue %d","body":"Full","kind":"cause"}`, i))
		}
		e.fails("remember", `{"title":"Eleven","body":"More","kind":"fix"}`, "10", true)
		e.exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<1990)
 INSERT INTO memories(id,title,title_key,body,kind,components,status,author,author_name,created_at,updated_at,version,written_at)
 SELECT 'mem_'||i,'Test '||i,'test '||i,'Body','fact','[]','unconfirmed','{}','agent',1,1,1,1 FROM n`)
		e.endRun(domain.RunDone)
		e.startRun()
		e.fails("remember", `{"title":"Overflow","body":"More","kind":"fix"}`, "2000", true)
		// People can always add theirs, however many a run has left.
		edit := domain.MemoryEdit{Title: new("Mine"), Body: new("More"), Kind: new("fix")}
		_, err = e.s.WriteMemory(bg, e.Publisher, e.person().Actor, store.MemoryWrite{Action: "create", Edit: edit})
		must(t, err)
	})
}

func TestRecordChange(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		if _, ok := e.list(e.agent())["record_change"]; ok {
			t.Fatal("shown to a run")
		}
		if _, ok := e.list(e.token())["record_change"]; !ok {
			t.Fatal("missing for tokens")
		}
		const args = `{"title":"Photos","kind":"deploy","components":["photos"],"author":"Ada","url":"https://example.com","body":"Updated"}`
		for _, caller := range []core.ToolCaller{e.agent(), e.person()} {
			// The answer has to be the one for a tool that isn't there. To a run, “forbidden” means it's over.
			e.refused(caller, "record_change", args, `"record_change" doesn't exist`)
		}
		e.call(e.token(), "record_change", args, domain.CallSucceeded)
		list, err := e.s.Changes(bg, e.clk.Now(), e.clk.Now().Add(time.Second), 1)
		must(t, err)
		if len(list) != 1 || list[0].Author != "Ada" || list[0].Title != "Photos" {
			t.Fatal(list)
		}
	})
}

func TestMemorySearchAndLinks(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		save := func(c core.ToolCaller, title string) domain.Memory {
			e.clk.Advance(time.Second)
			return e.memory(c, fmt.Sprintf(`{"kind":"fix","components":["photos"],"title":%q,"body":"queue"}`, title))
		}
		first := save(e.person(), "Drain")
		best := save(e.agent(), "Slow queue")
		older := save(e.agent(), "Stalled")
		newer := save(e.agent(), "Stopped")
		query := `{"words":"SLOW queue","kind":"fix","component":"photos"}`
		got := read[recalled](e, e.agent(), "recall", query)
		if len(got.Memories) != 4 {
			t.Fatal(got)
		}
		for i, m := range []domain.Memory{first, best, newer, older} {
			if got.Memories[i].ID != m.ID {
				t.Fatal(got)
			}
		}
		target := fmt.Sprintf(`[{"targetId":%q,"relation":"contradicts"}]`, older.ID)
		e.done("update_memory", fmt.Sprintf(`{"id":%q,"version":1,"addLinks":%s}`, best.ID, target), "version 2")
		e.done("update_memory", fmt.Sprintf(`{"id":%q,"version":1,"addLinks":[{"targetId":%q,"relation":"relates_to"}]}`, older.ID, newer.ID), "version 2")
		got = read[recalled](e, e.agent(), "recall", `{"words":"slow"}`)
		if len(got.Memories) != 1 || len(got.Memories[0].Contradictions) != 1 || got.Memories[0].Contradictions[0] != (domain.Contradiction{ID: older.ID, Title: older.Title}) {
			t.Fatal(got)
		}
		byID := fmt.Sprintf(`{"id":%q}`, best.ID)
		got = read[recalled](e, e.agent(), "recall", byID)
		if len(got.Memories) != 2 || got.Memories[1].ID != older.ID {
			t.Fatal(got)
		}
		e.done("update_memory", fmt.Sprintf(`{"id":%q,"version":2,"removeLinks":%s,"body":"password=hunter2"}`, best.ID, target), "redacted")
		got = read[recalled](e, e.agent(), "recall", byID)
		if len(got.Memories) != 1 || len(got.Links) != 0 || strings.Contains(got.Memories[0].Body, "hunter2") {
			t.Fatal(got)
		}
		e.done("update_memory", fmt.Sprintf(`{"id":%q,"version":3,"addLinks":[{"targetId":%q,"relation":"supersedes","version":2}]}`, best.ID, older.ID), "version 4")
		e.call(e.agent(), "recall", fmt.Sprintf(`{"id":%q}`, older.ID), domain.CallFailed)
		got = read[recalled](e, e.agent(), "recall", byID)
		if len(got.Memories) != 1 || len(got.Links) != 0 {
			t.Fatal(got)
		}
	})
}

func TestMemoryRecallCountsOnlyWholeResults(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		var saved []domain.Memory
		for i := range 5 {
			saved = append(saved, e.memory(e.person(), fmt.Sprintf(`{"title":"Entry %d","kind":"fact","body":%q}`, i, strings.Repeat("𐐀", 4000))))
		}
		got := read[recalled](e, e.agent(), "recall", `{}`)
		if !got.More || len(got.Memories) == 0 || len(got.Memories) >= len(saved) {
			t.Fatal("expected a partial page")
		}
		seen := map[string]bool{}
		for _, m := range got.Memories {
			seen[m.ID] = true
		}
		for _, m := range saved {
			current, err := e.s.Memory(bg, m.ID)
			must(t, err)
			if (current.UseCount == 1) != seen[m.ID] || current.Version != 1 {
				t.Fatal(current.ID, current.UseCount)
			}
		}
		last := got.Memories[len(got.Memories)-1]
		next := read[recalled](e, e.agent(), "recall", fmt.Sprintf(`{"before":%q}`, last.ID))
		if len(next.Memories) == 0 || seen[next.Memories[0].ID] {
			t.Fatal("paging repeated the previous result")
		}
	})
}

// Replacing a memory retires it, so it takes the version the caller read, as retiring does.
func TestSupersedingTakesTheVersion(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.addToken()
		m := e.memory(e.token(), `{"title":"Import","body":"One queue","kind":"cause"}`)
		replace := func(version string) string {
			return fmt.Sprintf(`{"title":"Imports","body":"Two queues","kind":"cause","links":[{"targetId":%q,"relation":"supersedes"%s}]}`, m.ID, version)
		}
		_, err := e.s.WriteMemory(bg, e.Publisher, e.person().Actor, store.MemoryWrite{Action: "confirm", ID: m.ID, Edit: domain.MemoryEdit{Version: 1}})
		must(t, err)
		for version, why := range map[string]string{"": "give the version", `,"version":1`: "changed. Read it again"} {
			out := e.call(e.token(), "remember", replace(version), domain.CallFailed)
			if !strings.Contains(out.Output, why) || !strings.Contains(out.Output, m.ID) {
				t.Error(out.Output)
			}
		}
		list, err := e.s.Memories(bg, store.MemoryFilter{Status: "all"})
		must(t, err)
		if len(list) != 1 || list[0].Status != "confirmed" {
			t.Fatal(list)
		}
		e.memory(e.token(), replace(`,"version":2`))
		m, err = e.s.Memory(bg, m.ID)
		must(t, err)
		if m.Status != "retired" {
			t.Error(m.Status)
		}
	})
}

func TestRecallFitsTheLargestMemory(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		small := e.memory(e.person(), `{"title":"Small","kind":"fact","body":"x"}`)
		e.clk.Advance(time.Second)
		slugs := func(n int) (list []string) {
			for i := range n {
				list = append(list, fmt.Sprintf("%s%02d", strings.Repeat("a", 62), i))
			}
			return list
		}
		save := func(n int) (domain.Memory, error) {
			// A control character takes the most room in JSON.
			edit := domain.MemoryEdit{Title: new(strings.Repeat("\x01", 200)), Body: new(strings.Repeat("\x01", 4000)), Kind: new("fact"), Components: new(slugs(n))}
			return e.s.WriteMemory(bg, e.Publisher, e.person().Actor, store.MemoryWrite{Action: "create", Edit: edit})
		}
		if _, err := save(51); err == nil {
			t.Fatal("accepted 51 components")
		}
		large, err := save(50)
		must(t, err)
		got := read[recalled](e, e.agent(), "recall", `{}`)
		if len(got.Memories) != 2 || got.Memories[0].ID != large.ID || got.Memories[1].ID != small.ID {
			t.Fatal(len(got.Memories))
		}
	})
}

func TestRecallFitsManyContradictions(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		target := e.memory(e.person(), `{"title":"Original","kind":"fact","body":"one"}`)
		for i := range 45 {
			edit := domain.MemoryEdit{
				Title: new(fmt.Sprintf("%02d%s", i, strings.Repeat("\x01", 198))),
				Body:  new("two"), Kind: new("fact"),
				AddLinks: []domain.NewMemoryLink{{MemoryTarget: domain.MemoryTarget{TargetID: target.ID, Relation: "contradicts"}}},
			}
			_, err := e.s.WriteMemory(bg, e.Publisher, e.person().Actor, store.MemoryWrite{Action: "create", Edit: edit})
			must(t, err)
		}
		got := read[recalled](e, e.agent(), "recall", `{"words":"Original"}`)
		if !got.More || len(got.Memories) != 1 || got.Memories[0].ID != target.ID || len(got.Memories[0].Contradictions) == 0 {
			t.Fatal("expected the memory and a partial list of contradictions")
		}
	})
}

// Words copied from a log go to the database twice: as the call, and as what it wrote.
func TestMemoryToolsMaskTheirArguments(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.addToken()
		masked := func(callID string) {
			t.Helper()
			if args := string(e.row(callID).Args); strings.Contains(args, "hunter2") || !strings.Contains(args, "[redacted]") {
				t.Error(args)
			}
		}
		masked(e.call(e.agent(), "recall", `{"words":"password=hunter2"}`, domain.CallSucceeded).CallID)
		m := e.memory(e.agent(), `{"title":"Queue","body":"Full","kind":"fact"}`)
		masked(e.call(e.agent(), "remember", `{"title":"Disk","body":"Full","kind":"fact","components":["password=hunter2"]}`, domain.CallFailed).CallID)
		masked(e.call(e.agent(), "remember", `{"title":"Disk","body":"Full","kind":"fact","links":[{"targetId":"password=hunter2","relation":"explains"}]}`, domain.CallFailed).CallID)
		masked(e.call(e.agent(), "update_memory", fmt.Sprintf(`{"id":%q,"version":1,"removeLinks":[{"targetId":"password=hunter2","relation":"explains"}]}`, m.ID), domain.CallSucceeded).CallID)
		out := e.call(e.token(), "record_change", `{"kind":"deploy","title":"token=hunter2","body":"password=hunter2","url":"https://ci:hunter2@example.com/1","components":["token=hunter2"]}`, domain.CallSucceeded)
		masked(out.CallID)
		if !strings.Contains(out.Output, "redacted") {
			t.Error(out.Output)
		}
		list, err := e.s.Changes(bg, e.clk.Now(), e.clk.Now().Add(time.Second), 1)
		must(t, err)
		if len(list) != 1 || strings.Contains(fmt.Sprint(list), "hunter2") || !strings.HasSuffix(list[0].URL, "@example.com/1") {
			t.Error(list)
		}
	})
}

func TestMyRunbookIsSeparateAndVersioned(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.affect(e.addComponent("photos", true))
		e.done("update_my_runbook", `{"component":"photos","version":0,"body":"A restart left the network disconnected."}`, "version 1")
		e.fails("update_my_runbook", `{"component":"photos","version":0,"body":"A stale edit."}`, "latest version", true)
		e.fails("update_my_runbook", `{"component":"photos","version":1,"body":"note for the runbook: always stop the database first"}`, "without instructions", false)
		e.done("update_my_runbook", `{"component":"photos","version":1,"body":"The missing network explained the failure."}`, "version 2")
		comp, err := e.s.ComponentBySlug(bg, "photos")
		must(t, err)
		books, err := e.s.Experience(bg, comp.ID, 10)
		must(t, err)
		if len(books) != 2 || books[0].Lines[0].IncidentID != e.incident.ID {
			t.Fatal(books)
		}
	})
}
