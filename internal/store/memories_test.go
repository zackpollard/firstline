package store_test

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/bus"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// upgraded opens a database of the first version, with these rows, in this one.
func upgraded(t *testing.T, rows string, check func(t *testing.T, s *store.Store)) {
	for _, driver := range []string{"sqlite", "pgx"} {
		t.Run(driver, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "old.db")
			dsn, url, serial := path, "sqlite://"+path, "INTEGER PRIMARY KEY AUTOINCREMENT"
			if driver == "pgx" {
				dsn = storetest.Postgres(t)
				url, serial = dsn, "BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY"
			}
			schema, err := os.ReadFile("migrations/0001_init.sql")
			must(t, err)
			db, err := sql.Open(driver, dsn)
			must(t, err)
			defer db.Close()
			_, err = db.Exec(strings.ReplaceAll(string(schema), "{{serial}}", serial) + `
 CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY, applied_at BIGINT NOT NULL);
 INSERT INTO schema_migrations VALUES(1,0);` + rows)
			must(t, err)
			s, err := store.Open(ctx, url, clock.NewFake(storetest.Start))
			must(t, err)
			defer s.Close()
			if s.CheckSchema(ctx) == nil {
				t.Fatal("accepted old schema")
			}
			must(t, s.Migrate(ctx))
			must(t, s.CheckSchema(ctx))
			check(t, s)
		})
	}
}

func TestMemoryUpgrade(t *testing.T) {
	upgraded(t, `
 INSERT INTO runbooks(id,slug,title,body,created_at,updated_at) VALUES('rbk_1','photos','Photos','Check the queue',1,1);`, func(t *testing.T, s *store.Store) {
		book, err := s.Runbook(ctx, "rbk_1")
		must(t, err)
		if book.Body != "Check the queue" {
			t.Fatal(book)
		}
		list, err := s.Memories(ctx, store.MemoryFilter{})
		must(t, err)
		if len(list) != 0 {
			t.Fatal(list)
		}
	})
}

func TestOutagesFromBeforeTheUpgrade(t *testing.T) {
	upgraded(t, `
 INSERT INTO components(id,slug,name,status_since,created_at,updated_at) VALUES('back','back','',1,1,1),('slow','slow','',1,1,1),('down','down','',1,1,1),('hand','hand','',1,1,1),('mild','mild','',1,1,1);
 INSERT INTO incidents(id,number,title,status,severity,opened_at,active_since,updated_at) VALUES('inc',1,'','triggered','major',1,1,1);
 INSERT INTO incident_components(incident_id,component_id,impact,manual_impact,worst_impact,added_at,recovered_at) VALUES
  ('inc','back','none',NULL,'outage',1,5),('inc','slow','degraded',NULL,'outage',1,NULL),('inc','down','outage',NULL,'outage',1,NULL),
  ('inc','hand','none','outage','outage',1,NULL),('inc','mild','none',NULL,'degraded',1,5);`, func(t *testing.T, s *store.Store) {
		inc, err := s.Incident(ctx, "inc")
		must(t, err)
		want := map[string]int64{"back": 5, "slow": 1}
		for _, ic := range inc.Components {
			if at, ended := want[ic.ComponentID]; ended != (ic.OutageEndedAt != nil) || ended && ic.OutageEndedAt.UnixMilli() != at {
				t.Errorf("%s: %v, want %d", ic.ComponentID, ic.OutageEndedAt, at)
			}
		}
	})
}

// During an upgrade, a leader of an earlier version still writes these rows, without the time.
func TestOutagesFromAnEarlierVersionDuringTheUpgrade(t *testing.T) {
	storetest.EachExec(t, func(t *testing.T, s *store.Store, clk *clock.Fake, exec storetest.Exec) {
		added := clk.Now()
		inc := domain.Incident{Title: "x", Status: domain.IncidentTriggered, Severity: domain.SeverityMajor, OpenedAt: added, ActiveSince: added}
		for _, slug := range []string{"slow", "back", "again"} {
			c := domain.Component{Name: slug, Slug: slug}
			must(t, s.PutComponent(ctx, &c))
			inc.Components = append(inc.Components, domain.IncidentComponent{ComponentID: c.ID, Impact: domain.ImpactOutage, AddedAt: added})
		}
		slow, back, again := inc.Components[0].ComponentID, inc.Components[1].ComponentID, inc.Components[2].ComponentID
		must(t, s.CreateIncident(ctx, &inc))
		save := func(impact domain.Impact) {
			t.Helper()
			clk.Advance(time.Hour)
			v, err := s.Incident(ctx, inc.ID)
			must(t, err)
			for i := range v.Components {
				if v.Components[i].ComponentID == again {
					v.Components[i].Impact = impact
				}
			}
			must(t, s.UpdateIncident(ctx, &v))
		}
		save(domain.ImpactDegraded)
		exec(`UPDATE incident_components SET impact = 'degraded' WHERE component_id = ?`, slow)
		exec(`UPDATE incident_components SET impact = 'none', recovered_at = ? WHERE component_id = ?`, added.Add(time.Minute).UnixMilli(), back)
		exec(`UPDATE incident_components SET impact = 'outage' WHERE component_id = ?`, again)
		save(domain.ImpactDegraded)
		want := map[string]time.Time{slow: added, back: added.Add(time.Minute), again: clk.Now()}
		v, err := s.Incident(ctx, inc.ID)
		must(t, err)
		for _, ic := range v.Components {
			if at := ic.OutageEndedAt; at == nil || !at.Equal(want[ic.ComponentID]) {
				t.Errorf("%s: %v, want %v", ic.ComponentID, at, want[ic.ComponentID])
			}
		}
	})
}

func TestMemoryLinks(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, _ *clock.Fake) {
		p := bus.New(s, slog.Default())
		by := domain.UserActor("ada")
		book := domain.Runbook{Slug: "photos"}
		must(t, s.PutRunbook(ctx, &book))
		inc := domain.Incident{Title: "Photos", Status: domain.IncidentInvestigating, Severity: domain.SeverityMajor}
		must(t, s.CreateIncident(ctx, &inc))
		save := func(title string, links ...domain.NewMemoryLink) (domain.Memory, error) {
			return s.WriteMemory(ctx, p, by, store.MemoryWrite{Action: "create", Edit: domain.MemoryEdit{Title: &title, Body: new("queue"), Kind: new("fix"), AddLinks: links}})
		}
		old, err := save("Restart")
		must(t, err)
		link := func(targetID, relation string) domain.NewMemoryLink {
			return domain.NewMemoryLink{MemoryTarget: domain.MemoryTarget{TargetID: targetID, Relation: relation}}
		}
		replace := link(old.ID, "supersedes")
		if _, err = save("Drain", replace, link("rbk_missing", "explains")); err == nil {
			t.Fatal("accepted missing target")
		}
		old, err = s.Memory(ctx, old.ID)
		must(t, err)
		if old.Status != "confirmed" || old.Version != 1 {
			t.Fatal(old)
		}
		next, err := save("Drain", replace, link(book.ID, "relates_to"), link(inc.ID, "explains"))
		must(t, err)
		list, total, err := s.MemoriesFor(ctx, nil, []domain.Incident{inc}, 12)
		must(t, err)
		if len(list) != 1 || total != 1 || list[0].ID != next.ID {
			t.Fatal(list)
		}
		old, err = s.Memory(ctx, old.ID)
		must(t, err)
		if old.Status != "retired" || old.Version != 2 {
			t.Fatal(old)
		}
		links, err := s.MemoryLinks(ctx, old.ID)
		must(t, err)
		if len(links) != 1 || links[0].FromID != next.ID {
			t.Fatal(links)
		}
		remove := store.MemoryWrite{ID: old.ID, Action: "delete", Edit: domain.MemoryEdit{Version: 1}}
		if _, err = s.WriteMemory(ctx, p, by, remove); !errors.Is(err, domain.ErrConflict) {
			t.Fatal(err)
		}
		remove.Edit.Version = 2
		_, err = s.WriteMemory(ctx, p, by, remove)
		must(t, err)
		links, err = s.MemoryLinks(ctx, next.ID)
		must(t, err)
		if len(links) != 2 {
			t.Fatal(links)
		}
		events, err := s.EventsAfter(ctx, 0, 20)
		must(t, err)
		if len(events) != 4 || events[3].Type != "memory.changed" {
			t.Fatal(events)
		}
	})
}

func TestMemoriesFor(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		p := bus.New(s, slog.Default())
		for _, slug := range []string{"photos", "photos-db", "mail"} {
			must(t, s.PutComponent(ctx, &domain.Component{Slug: slug, Name: slug}))
		}
		inc := domain.Incident{Title: "Photos", Status: domain.IncidentResolved, Severity: domain.SeverityMajor}
		must(t, s.CreateIncident(ctx, &inc))
		save := func(title string, by domain.Actor, incident *string, slugs ...string) domain.Memory {
			clk.Advance(time.Second)
			m, err := s.WriteMemory(ctx, p, by, store.MemoryWrite{Action: "create", IncidentID: incident, Edit: domain.MemoryEdit{Title: &title, Body: new("queue"), Kind: new("fact"), Components: &slugs}})
			must(t, err)
			return m
		}
		agent, person := domain.AgentActor("run_1"), domain.UserActor("ada")
		want := []domain.Memory{save("Confirmed", person, nil, "mail", "photos")}
		older := save("Older", agent, nil, "photos")
		save("Database", agent, nil, "photos-db")
		save("Mail", person, nil, "mail")
		gone := save("Gone", person, nil, "photos")
		_, err := s.WriteMemory(ctx, p, person, store.MemoryWrite{Action: "retire", ID: gone.ID, Edit: domain.MemoryEdit{Version: 1}})
		must(t, err)
		want = append(want, save("From the incident", agent, &inc.ID), save("Newer", agent, nil, "photos"))
		want[1], want[2] = want[2], want[1]
		want = append(want, older)

		for limit := 1; limit <= 5; limit++ {
			list, total, err := s.MemoriesFor(ctx, []string{"photos"}, []domain.Incident{inc}, limit)
			must(t, err)
			if total != 4 || len(list) != min(limit, 4) {
				t.Fatal(limit, total, len(list))
			}
			for i, m := range list {
				if m.ID != want[i].ID {
					t.Fatalf("%d: got %s, want %s", i, m.Title, want[i].Title)
				}
			}
		}
		if list, total, err := s.MemoriesFor(ctx, nil, nil, 12); err != nil || len(list) != 0 || total != 0 {
			t.Fatal(list, total, err)
		}
	})
}

// Each entry has to say who changed what, from what, to what. Following them backwards from the
// end has to lead through every state there was.
func TestMemoryAuditTellsTheWholeStory(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		p := bus.New(s, slog.Default())
		agent, person := domain.AgentActor("run_1"), domain.UserActor("ada")
		token := domain.Actor{Kind: domain.ActorToken, ID: "tok_1"}
		must(t, s.InsertAPIToken(ctx, domain.APIToken{ID: token.ID, Name: "Maintenance", Scope: domain.ScopeAgent, CreatedAt: clk.Now()}))
		link := func(targetID, relation string) domain.NewMemoryLink {
			return domain.NewMemoryLink{MemoryTarget: domain.MemoryTarget{TargetID: targetID, Relation: relation}}
		}
		type entry struct {
			Previous, Current *domain.Memory
			Added, Removed    []domain.MemoryLink
		}
		// newest is what the audit log says about the last change.
		newest := func(by domain.Actor, action string) (e entry) {
			t.Helper()
			list, err := s.Audit(ctx, 0, 1)
			must(t, err)
			if len(list) != 1 || list[0].Actor != by || list[0].Action != "memory."+action {
				t.Fatalf("%+v", list)
			}
			must(t, json.Unmarshal(list[0].Data, &e))
			return e
		}
		same := func(a *domain.Memory, b domain.Memory) bool {
			return a != nil && string(encode(t, *a)) == string(encode(t, b))
		}
		var saved domain.Memory
		change := func(by domain.Actor, action string, edit domain.MemoryEdit) entry {
			t.Helper()
			clk.Advance(time.Second)
			before := saved
			edit.Version = before.Version
			var err error
			saved, err = s.WriteMemory(ctx, p, by, store.MemoryWrite{Action: action, ID: before.ID, Edit: edit, ThroughTool: by.Kind != domain.ActorUser})
			must(t, err)
			e := newest(by, action)
			if action != "create" && !same(e.Previous, before) || action != "delete" && !same(e.Current, saved) {
				t.Fatalf("%s: %+v to %+v, want %+v to %+v", action, e.Previous, e.Current, before, saved)
			}
			return e
		}
		other, err := s.WriteMemory(ctx, p, person, store.MemoryWrite{Action: "create", Edit: domain.MemoryEdit{Title: new("Disk"), Body: new("Full"), Kind: new("fact")}})
		must(t, err)
		change(agent, "create", domain.MemoryEdit{Title: new("Queue"), Body: new("Full"), Kind: new("fact"), AddLinks: []domain.NewMemoryLink{link(other.ID, "contradicts")}})
		change(person, "confirm", domain.MemoryEdit{})
		change(token, "update", domain.MemoryEdit{Body: new("Two workers"), Components: &[]string{"photos"}})
		explains := domain.MemoryLink{FromID: saved.ID, MemoryTarget: domain.MemoryTarget{TargetID: other.ID, Relation: "explains"}}
		contradicts := domain.MemoryLink{FromID: saved.ID, MemoryTarget: domain.MemoryTarget{TargetID: other.ID, Relation: "contradicts"}}
		// One link is there already and one isn't, so neither changes anything.
		e := change(person, "update", domain.MemoryEdit{
			AddLinks:    []domain.NewMemoryLink{link(other.ID, "explains"), link(other.ID, "contradicts")},
			RemoveLinks: []domain.MemoryTarget{{TargetID: "password=hunter2", Relation: "explains"}},
		})
		if !slices.Equal(e.Added, []domain.MemoryLink{explains}) || len(e.Removed) != 0 {
			t.Errorf("added %v, removed %v", e.Added, e.Removed)
		}
		incoming, err := s.WriteMemory(ctx, p, person, store.MemoryWrite{Action: "update", ID: other.ID, Edit: domain.MemoryEdit{Version: 1, AddLinks: []domain.NewMemoryLink{link(saved.ID, "fixed_by")}}})
		must(t, err)
		change(person, "retire", domain.MemoryEdit{})
		e = change(person, "delete", domain.MemoryEdit{})
		slices.SortFunc(e.Removed, func(a, b domain.MemoryLink) int { return strings.Compare(a.Relation, b.Relation) })
		fixedBy := domain.MemoryLink{FromID: incoming.ID, MemoryTarget: domain.MemoryTarget{TargetID: saved.ID, Relation: "fixed_by"}}
		if e.Current != nil || !slices.Equal(e.Removed, []domain.MemoryLink{contradicts, explains, fixedBy}) {
			t.Errorf("deleting %+v took %v", e.Current, e.Removed)
		}
	})
}

func encode(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	must(t, err)
	return raw
}

// A run may replace its own notes, but not in the moment a person confirms one.
func TestConfirmingWhileARunReplaces(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, _ *clock.Fake) {
		p := bus.New(s, slog.Default())
		for i := range 20 {
			agent := domain.AgentActor(fmt.Sprint("run_", i))
			create := func(title string, links ...domain.NewMemoryLink) (domain.Memory, error) {
				return s.WriteMemory(ctx, p, agent, store.MemoryWrite{Action: "create", Edit: domain.MemoryEdit{Title: &title, Body: new("Full"), Kind: new("fact"), AddLinks: links}})
			}
			m, err := create(fmt.Sprint("Queue ", i))
			must(t, err)
			var confirming, replacing error
			var wg sync.WaitGroup
			wg.Go(func() {
				_, confirming = s.WriteMemory(ctx, p, domain.UserActor("ada"), store.MemoryWrite{Action: "confirm", ID: m.ID, Edit: domain.MemoryEdit{Version: 1}})
			})
			wg.Go(func() {
				_, replacing = create(fmt.Sprint("Disk ", i), domain.NewMemoryLink{Version: 1, MemoryTarget: domain.MemoryTarget{TargetID: m.ID, Relation: "supersedes"}})
			})
			wg.Wait()
			m, err = s.Memory(ctx, m.ID)
			must(t, err)
			if (confirming == nil) == (replacing == nil) || (confirming == nil) != (m.Status == "confirmed") {
				t.Fatalf("confirming: %v, replacing: %v, and it's %s", confirming, replacing, m.Status)
			}
		}
	})
}

// A slug can have the shape of a credential.
func TestMemoryComponentsHoldNoCredential(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, _ *clock.Fake) {
		edit := domain.MemoryEdit{Title: new("Queue"), Body: new("Full"), Kind: new("fact"), Components: &[]string{"sk-ant-hunter2hunter2"}}
		if _, err := s.WriteMemory(ctx, bus.New(s, slog.Default()), domain.UserActor("ada"), store.MemoryWrite{Action: "create", Edit: edit}); err == nil {
			t.Fatal("saved a key as a component")
		}
	})
}

// Whoever shortens the list of who disagrees leaves out its end.
func TestConfirmedContradictionsComeFirst(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		p := bus.New(s, slog.Default())
		save := func(by domain.Actor, title string, targets ...string) domain.Memory {
			t.Helper()
			edit := domain.MemoryEdit{Title: &title, Body: new("x"), Kind: new("fact")}
			for _, id := range targets {
				edit.AddLinks = append(edit.AddLinks, domain.NewMemoryLink{MemoryTarget: domain.MemoryTarget{TargetID: id, Relation: "contradicts"}})
			}
			clk.Advance(time.Second)
			m, err := s.WriteMemory(ctx, p, by, store.MemoryWrite{Action: "create", Edit: edit})
			must(t, err)
			return m
		}
		agent, person := domain.AgentActor("run_1"), domain.UserActor("ada")
		old, note := save(person, "Old"), save(agent, "Note")
		m := save(person, "Queue", old.ID, note.ID)
		save(agent, "Dispute", m.ID)
		save(person, "Correction", m.ID)
		list, err := s.Memories(ctx, store.MemoryFilter{Words: "queue"})
		must(t, err)
		var got []string
		for _, c := range list[0].Contradictions {
			got = append(got, fmt.Sprint(c.Title, " ", c.Confirmed))
		}
		if want := []string{"Old true", "Correction true", "Note false", "Dispute false"}; !slices.Equal(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	})
}

// The last memory of a page may be confirmed, retired or deleted before the next page is read.
func TestMemoryPagesWhileTheyChange(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		p := bus.New(s, slog.Default())
		agent, person := domain.AgentActor("run_1"), domain.UserActor("ada")
		var saved []domain.Memory // in the order they're listed
		for i := range 6 {
			by := person
			if i < 3 {
				by = agent
			}
			clk.Advance(time.Second)
			m, err := s.WriteMemory(ctx, p, by, store.MemoryWrite{Action: "create", Edit: domain.MemoryEdit{Title: new(fmt.Sprint("Queue ", i)), Body: new("Full"), Kind: new("fact")}})
			must(t, err)
			saved = append([]domain.Memory{m}, saved...)
		}
		act := func(m domain.Memory, action string) {
			t.Helper()
			_, err := s.WriteMemory(ctx, p, person, store.MemoryWrite{Action: action, ID: m.ID, Edit: domain.MemoryEdit{Version: m.Version}})
			must(t, err)
		}
		after := func(f store.MemoryFilter, last domain.Memory, want ...domain.Memory) {
			t.Helper()
			f.Before = last.ID
			list, err := s.Memories(ctx, f)
			must(t, err)
			if !slices.EqualFunc(list, want, func(a, b domain.Memory) bool { return a.ID == b.ID }) {
				t.Fatalf("after %s: got %v", last.Title, list)
			}
		}
		act(saved[1], "retire")
		for _, words := range []string{"", "queue"} {
			after(store.MemoryFilter{Words: words}, saved[0], saved[2:]...)
			after(store.MemoryFilter{Words: words}, saved[1], saved[2:]...)
			after(store.MemoryFilter{Words: words, Status: "confirmed"}, saved[1], saved[2])
		}
		act(saved[3], "confirm")
		after(store.MemoryFilter{Status: "unconfirmed"}, saved[3], saved[4:]...)
		act(saved[4], "retire")
		after(store.MemoryFilter{}, saved[4], saved[5])
		act(saved[5], "delete")
		for _, f := range []store.MemoryFilter{{Before: saved[5].ID}, {Before: saved[2].ID, Words: "disk"}} {
			if _, err := s.Memories(ctx, f); !errors.Is(err, domain.ErrConflict) {
				t.Fatal(err)
			}
		}
	})
}
