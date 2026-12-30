package e2e

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// TestAnAppReportGoesAllTheWay: an app monitor with the owner's help, a problem that opens an
// incident, the brief the responder gets for it, and the page that goes out to a person.
func TestAnAppReportGoesAllTheWay(t *testing.T) {
	for name, database := range map[string]string{"sqlite": "", "postgres": storetest.Postgres(t)} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// A minor incident pages the person on call, so the page goes out when it opens.
			w := newWorld(t, options{database: database, settings: map[string]any{
				"paging": map[string]any{"onOpenSeverity": "minor"},
			}})
			w.givePhone()

			// The app: it answers with one problem and a link to read more.
			app := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
				rw.Header().Set("Content-Type", "application/json")
				fmt.Fprint(rw, `{"issues":[{"id":"storage","severity":"error","message":"Storage for originals is almost full","wiki":"https://library.example.org/wiki/storage"}]}`)
			}))
			defer app.Close()

			// The named request, then the monitor with the owner's help. An hour between asks,
			// so one answer is enough for a problem to count.
			var catalog requests.Catalog
			w.call("PUT", "/requests", requests.Catalog{
				Stores: []requests.SecretStore{}, Secrets: []requests.RequestSecret{},
				Requests: []requests.Request{{
					Name: "library-health", Description: "What is wrong with the Library.", Method: "GET", URL: app.URL, Class: "read",
				}},
			}, &catalog)
			var made struct{ Monitor domain.Monitor }
			w.call("POST", "/monitors", map[string]any{
				"name": "Library health", "kind": "app", "intervalSeconds": 3600,
				"config": map[string]any{
					"request": "library-health",
					"read": map[string]any{
						"list": "issues", "only": map[string]any{"severity": []string{"warning", "error"}},
						"id": []string{"id"}, "text": []string{"message"}, "link": "wiki",
					},
					"help": "Free up space on the storage host, or move the originals to the pool.",
				},
			}, &made)
			if made.Monitor.Kind != domain.MonitorApp {
				t.Fatalf("the monitor's kind is %s", made.Monitor.Kind)
			}

			// The scheduler looks at once (a new monitor is due now): the problem counts, its
			// check fires, and the incident opens.
			var incident domain.Incident
			w.eventually("the problem opens an incident", func() bool {
				list := w.incidents("")
				if len(list) == 0 {
					return false
				}
				incident = list[0]
				return true
			})
			if incident.Severity != domain.SeverityMinor {
				t.Errorf("the incident's severity is %s, want minor", incident.Severity)
			}

			// The brief the responder gets says what the app reported, as data inside the marks,
			// and what the owner wrote for it, outside them.
			const help = "Free up space on the storage host, or move the originals to the pool."
			var brief string
			w.eventually("the brief arrives", func() bool {
				for _, m := range w.room(incident.ID).Messages {
					if m.Kind == domain.MessageBrief {
						brief = m.Body
						return true
					}
				}
				return false
			})
			for _, want := range []string{
				"An app reported this about itself, through the app report Library health.",
				"Storage for originals is almost full",
				"Link: https://library.example.org/wiki/storage",
				"What the owner wrote for this",
				help,
			} {
				if !strings.Contains(brief, want) {
					t.Errorf("%q isn't in the brief:\n%s", want, brief)
				}
			}
			if n := strings.Count(brief, help); n != 1 {
				t.Errorf("the help appears %d times in the brief, want once:\n%s", n, brief)
			}
			// The app answers, so nothing says what it said may be out of date.
			if strings.Contains(brief, "out of date") {
				t.Errorf("the brief says the app's words may be out of date although it answers:\n%s", brief)
			}
			// The app's text and link are data inside the marks; the owner's note is outside them.
			inside, outside := marks(brief)
			if !strings.Contains(inside, "Storage for originals is almost full") ||
				!strings.Contains(inside, "Link: https://library.example.org/wiki/storage") ||
				strings.Contains(inside, help) {
				t.Errorf("the marks don't part the app's words from the owner's:\n%s", brief)
			}
			if !strings.Contains(outside, "What the owner wrote for this") || !strings.Contains(outside, help) {
				t.Errorf("the owner's note isn't outside the marks:\n%s", brief)
			}

			// The page says what's wrong as the app report says it, and the owner's note stands at
			// the very end of the body, where a channel that cuts from the end cuts first.
			const note = "What to do: " + help
			var body string
			w.eventually("the page is stored", func() bool {
				for _, p := range w.room(incident.ID).Pages {
					if strings.Contains(p.Body, "What's wrong, as the app report Library health says:") {
						body = p.Body
						return true
					}
				}
				return false
			})
			if !strings.Contains(body, "• Storage for originals is almost full") {
				t.Errorf("the problem isn't in the page:\n%s", body)
			}
			if !strings.HasSuffix(body, note) {
				t.Errorf("the owner's note doesn't stand at the very end of the page:\n%s", body)
			}
			if strings.Contains(body, "library.example.org") {
				t.Errorf("a link from the app got into the page:\n%s", body)
			}
			// And it goes out to the person on call.
			w.eventually("the page reaches the phone", func() bool {
				for _, m := range w.phone.messages() {
					if strings.Contains(m, "What's wrong, as the app report Library health says:") && strings.Contains(m, note) {
						return true
					}
				}
				return false
			})
		})
	}
}

// marks parts a brief into what stands inside the marks for outside data and what stands outside.
func marks(brief string) (inside, outside string) {
	var in, out strings.Builder
	rest := brief
	for {
		open := strings.Index(rest, `<untrusted source="`)
		if open < 0 {
			out.WriteString(rest)
			return in.String(), out.String()
		}
		out.WriteString(rest[:open])
		rest = rest[open:]
		close := strings.Index(rest, "</untrusted>")
		if close < 0 {
			out.WriteString(rest)
			return in.String(), out.String()
		}
		end := close + len("</untrusted>")
		in.WriteString(rest[:end])
		rest = rest[end:]
	}
}
