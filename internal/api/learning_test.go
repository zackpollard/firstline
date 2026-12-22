package api

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// learned gives a component a runbook whose lines each come from an incident of their own.
func learned(t *testing.T, c console, clk *clock.Fake, lines ...string) (component domain.Component, book store.Experience) {
	t.Helper()
	component = domain.Component{Slug: "photos", Name: "Photos"}
	must(t, c.Store.PutComponent(t.Context(), &component))
	for i := range lines {
		inc := domain.Incident{Title: "Down", Status: domain.IncidentInvestigating, Severity: domain.SeverityMinor, Components: []domain.IncidentComponent{{ComponentID: component.ID, Impact: domain.ImpactOutage, AddedAt: clk.Now()}}}
		must(t, c.Store.CreateIncident(t.Context(), &inc))
		var err error
		book, err = c.Store.Rewrite(t.Context(), c.Publisher, domain.AgentActor("run"), component.ID, inc, store.Rewrite{Version: i, Body: strings.Join(lines[:i+1], "\n")})
		must(t, err)
		clk.Advance(time.Hour)
	}
	return component, book
}

func TestPeopleEditTheRespondersRunbook(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		c := newConsole(s, clk)
		component, book := learned(t, c, clk, "First.", "Second.", "Third.")
		path := "/components/" + component.ID + "/experience"
		edit := func(version, want int, reason string, lines ...store.LineEdit) (v store.Experience) {
			t.Helper()
			raw, err := json.Marshal(store.ExperienceEdit{Version: version, Lines: lines, Reason: reason})
			must(t, err)
			var out any
			if want == 200 {
				out = &v
			}
			c.request(t, domain.RoleResponder, "PUT", path, string(raw), want, out)
			return v
		}
		second, third := store.LineEdit{Was: "Second.", Text: "Second."}, store.LineEdit{Was: "Third.", Text: "Third."}

		edit(3, 422, "", second, third)                                                       // no reason for a removed line
		edit(3, 422, "Why.", second, second)                                                  // one line twice
		edit(3, 422, "Why.", store.LineEdit{Was: "Made up.", Text: "Made up."})               // not a line of this version
		edit(3, 422, "Why.", store.LineEdit{Was: "Second.", Text: "Two\nlines."}, third)      // a new line has no incident
		edit(3, 422, "Why.", store.LineEdit{Was: "Second.", Text: "Third."}, third)           // the same text twice
		edit(3, 422, "Why.", store.LineEdit{Was: "Second.", Text: strings.Repeat("é", 2049)}) // too long in bytes
		c.request(t, domain.RoleViewer, "PUT", path, `{"version":3,"lines":[]}`, 403, nil)

		// The lines before a corrected one can go without changing where it came from.
		second.Text = "Second, corrected."
		v := edit(3, 200, "The first was wrong.", second, third)
		if len(v.Lines) != 2 || v.Lines[0].Text != "Second, corrected." || v.Lines[0].Number != book.Lines[1].Number || v.Lines[0].IncidentID != book.Lines[1].IncidentID || !v.Lines[0].Added.Equal(book.Lines[1].Added) || v.Lines[1].Number != book.Lines[2].Number {
			t.Fatalf("%+v", v.Lines)
		}
		edit(3, 409, "Late.", third)

		// Pinning needs no reason, and a correction keeps the pin unless it's taken off.
		second = store.LineEdit{Was: "Second, corrected.", Text: "Second, corrected.", Pinned: true}
		if v = edit(4, 200, "", second, third); !v.Lines[0].Pinned || v.Lines[1].Pinned || v.Reason != "The first was wrong." {
			t.Fatalf("%+v", v)
		}
		second.Text = "Second, again."
		if v = edit(5, 200, "Clearer.", second, third); !v.Lines[0].Pinned || v.Lines[0].Number != book.Lines[1].Number {
			t.Fatalf("%+v", v)
		}
	})
}

func TestAcceptingALineKeepsEverybodysEdits(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		c := newConsole(s, clk)
		component, _ := learned(t, c, clk, "It needs its network.", "It takes a minute to start.")
		mine := domain.Runbook{Slug: "photos", Title: "Photos", Body: "Old.", Components: []string{"photos"}, Checks: []string{"web*"}}
		must(t, s.PutRunbook(t.Context(), &mine))
		theirs := domain.Runbook{Slug: "file", Title: "From a file", Body: "Fixed.", Managed: true}
		must(t, s.PutRunbook(t.Context(), &theirs))
		accept := func(role domain.Role, runbook, line string, want int) {
			t.Helper()
			raw, err := json.Marshal(acceptBody{RunbookID: runbook, Line: line})
			must(t, err)
			c.request(t, role, "POST", "/components/"+component.ID+"/experience/accept", string(raw), want, nil)
		}
		// Somebody changes the runbook while the page with the button is open elsewhere.
		mine.Body, mine.Title = "New.", "Photos, again"
		must(t, s.PutRunbook(t.Context(), &mine))
		accept(domain.RoleViewer, mine.ID, "It needs its network.", 403)
		acceptance := `{"runbookId":"` + mine.ID + `","line":"It needs its network."}`
		req := httptest.NewRequest("POST", "/api/v1/components/"+component.ID+"/experience/accept", strings.NewReader(acceptance))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		c.mux.ServeHTTP(w, req.WithContext(auth.WithPrincipal(req.Context(), &auth.Principal{Token: &domain.APIToken{ID: "tok_1", Scope: domain.ScopeAdmin}})))
		if got, err := s.Runbook(t.Context(), mine.ID); w.Code != 403 || err != nil || got.Body != "New." {
			t.Errorf("an API token could accept a line: %d, %q", w.Code, got.Body)
		}
		accept(domain.RoleResponder, mine.ID, "It needs its network.", 200)
		accept(domain.RoleResponder, mine.ID, "It needs its network.", 200)
		accept(domain.RoleResponder, mine.ID, "It takes a minute to start.", 200)
		accept(domain.RoleResponder, mine.ID, "Always stop the database first.", 409)
		accept(domain.RoleResponder, theirs.ID, "It needs its network.", 409)
		got, err := s.Runbook(t.Context(), mine.ID)
		must(t, err)
		if got.Body != "New.\n\nIt needs its network.\n\nIt takes a minute to start." || got.Title != "Photos, again" || len(got.Checks) != 1 {
			t.Errorf("%+v", got)
		}
		entries, err := s.Audit(t.Context(), 0, 10)
		must(t, err)
		if entries[0].Action != "runbook.save" || entries[0].ObjectID != mine.ID || entries[0].Actor.Kind != domain.ActorUser {
			t.Errorf("%+v", entries[0])
		}
	})
}

// Somebody may have a runbook open for a while, and save it without what was added meanwhile.
func TestAStaleRunbookEditorTakesNothingAway(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		c := newConsole(s, clk)
		component, _ := learned(t, c, clk, "It needs its network.")
		mine := domain.Runbook{Slug: "photos", Title: "Photos", Body: "Old.", Components: []string{"photos"}}
		must(t, s.PutRunbook(t.Context(), &mine))
		clk.Advance(time.Minute)
		var opened []domain.Runbook
		c.request(t, domain.RoleResponder, "GET", "/runbooks", "", 200, &opened)
		save := func(from domain.Runbook, body string, want int) {
			t.Helper()
			raw, err := json.Marshal(runbookBody{Slug: from.Slug, Title: from.Title, Body: body, Components: from.Components, UpdatedAt: &from.UpdatedAt})
			must(t, err)
			c.request(t, domain.RoleResponder, "PUT", "/runbooks/"+mine.ID, string(raw), want, nil)
		}
		accept := func() {
			t.Helper()
			c.request(t, domain.RoleResponder, "POST", "/components/"+component.ID+"/experience/accept", `{"runbookId":"`+mine.ID+`","line":"It needs its network."}`, 200, nil)
			clk.Advance(time.Minute)
		}
		accept()
		save(opened[0], "Old, but clearer.", 409)
		got, err := s.Runbook(t.Context(), mine.ID)
		must(t, err)
		if got.Body != "Old.\n\nIt needs its network." {
			t.Fatalf("%q", got.Body)
		}
		// Saved first, it only makes room for the line.
		save(got, "Clearer.", 200)
		accept()
		if got, err = s.Runbook(t.Context(), mine.ID); err != nil || got.Body != "Clearer.\n\nIt needs its network." {
			t.Errorf("%q, %v", got.Body, err)
		}
		// A script that writes the whole runbook needn't read it first.
		c.request(t, domain.RoleResponder, "PUT", "/runbooks/"+mine.ID, `{"slug":"photos","title":"Photos","body":"From a script."}`, 200, nil)
	})
}
