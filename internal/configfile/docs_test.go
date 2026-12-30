package configfile

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/goccy/go-yaml/parser"
	"github.com/zackpollard/firstline/internal/appreport"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	probes "github.com/zackpollard/firstline/internal/monitor"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// fence cuts the YAML fenced block whose first lines are marker out of a Markdown document,
// and says what follows the block.
func fence(t *testing.T, doc, marker string) (body, rest string) {
	t.Helper()
	_, after, ok := strings.Cut(doc, "```yaml\n"+marker)
	if !ok {
		t.Fatalf("no YAML fence starting with %q", marker)
	}
	tail, rest, ok := strings.Cut(after, "```")
	if !ok {
		t.Fatalf("unclosed fence starting with %q", marker)
	}
	return marker + tail, rest
}

// fenceJSON turns a YAML fence into the JSON the loader would make of it.
func fenceJSON(t *testing.T, body string) []byte {
	t.Helper()
	doc, err := parser.ParseBytes([]byte(body), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Docs) != 1 || doc.Docs[0].Body == nil {
		t.Fatalf("expected one document, got %+v", doc.Docs)
	}
	data, err := asJSON(doc.Docs[0].Body)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestAppMonitorsExample applies the app monitors that docs/config-files.md shows under "Monitors",
// with their named requests. That they apply at all says each monitor's request is there and usable.
func TestAppMonitorsExample(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		doc, err := os.ReadFile("../../docs/config-files.md")
		must(t, err)
		body, _ := fence(t, string(doc), "components:\n  - slug: library")
		f := newFolder(t, fixture(db, clk))
		if plan := f.apply(body); len(plan) == 0 {
			t.Fatal("nothing planned")
		}
		ctx := t.Context()
		monitors, err := db.Monitors(ctx)
		must(t, err)
		if len(monitors) != 2 {
			t.Fatalf("monitors: %+v", monitors)
		}
		byName := make(map[string]domain.Monitor, len(monitors))
		for _, m := range monitors {
			byName[m.Name] = m
		}
		health, ok := byName["Library health"]
		if !ok {
			t.Fatalf("no Library health: %+v", monitors)
		}
		if health.Kind != domain.MonitorApp || health.Config.Request != "library-health" || health.Config.Read == nil || health.Config.Help == "" {
			t.Errorf("Library health: %+v", health)
		}
		if health.IntervalSeconds != 600 {
			t.Errorf("Library health interval: %d", health.IntervalSeconds)
		}
		daily, ok := byName["Library sign-ins"]
		if !ok {
			t.Fatalf("no Library sign-ins: %+v", monitors)
		}
		if daily.Config.Request != "library-test-connections" || daily.IntervalSeconds != 86400 || daily.TimeoutSeconds != 300 {
			t.Errorf("Library sign-ins: %+v", daily)
		}
		if len(daily.Config.ExpectStatus) != 2 || daily.Config.Help == "" {
			t.Errorf("Library sign-ins config: %+v", daily.Config)
		}
		// The named requests came with them.
		settings, err := fixture(db, clk).requestService().Load(ctx)
		must(t, err)
		names := map[string]bool{}
		for _, r := range settings.Catalog.Requests {
			names[r.Name] = true
		}
		if len(names) != 2 || !names["library-health"] || !names["library-test-connections"] {
			t.Errorf("requests: %v", names)
		}
		// A second apply of the same text changes nothing.
		if again := f.apply(body); len(again) != 0 {
			t.Fatal(again)
		}
	})
}

// TestAppReportExamples reads the JSON that docs/monitoring.md says the app answers, with the rules
// written beside it, and checks the problems that come out are the ones the text names.
func TestAppReportExamples(t *testing.T) {
	doc, err := os.ReadFile("../../docs/monitoring.md")
	must(t, err)
	text := string(doc)
	for _, x := range []struct {
		name   string
		marker string
		want   []appreport.Problem
	}{
		{
			name:   "listing",
			marker: "monitors:\n  - name: Library health",
			want: []appreport.Problem{
				{Text: "Storage for originals is almost full", Link: "https://library.example.org/wiki/storage"},
				{Text: "The map tiles can't be reached", Link: "https://library.example.org/wiki/tiles"},
			},
		},
		{
			name:   "testing sign-ins",
			marker: "monitors:\n  - name: Library sign-ins",
			want: []appreport.Problem{
				{Text: "Sign-in to the mail provider failed: the session expired"},
			},
		},
	} {
		t.Run(x.name, func(t *testing.T) {
			body, rest := fence(t, text, x.marker)
			var file struct {
				Monitors []monitor `json:"monitors"`
			}
			must(t, json.Unmarshal(fenceJSON(t, body), &file))
			if len(file.Monitors) != 1 {
				t.Fatalf("monitors: %+v", file.Monitors)
			}
			m := file.Monitors[0].monitor()
			// The monitor as the text writes it would save.
			if err := probes.Validate(&m); err != nil {
				t.Fatalf("the monitor wouldn't save: %v", err)
			}
			if m.Config.Read == nil {
				t.Fatal("no read")
			}
			_, after, ok := strings.Cut(rest, "```json\n")
			if !ok {
				t.Fatal("no JSON answer after the monitor")
			}
			answer, _, ok := strings.Cut(after, "```")
			if !ok {
				t.Fatal("unclosed JSON fence")
			}
			report, err := appreport.Read([]byte(answer), appreport.Rules(*m.Config.Read), nil)
			must(t, err)
			if len(report.Problems) != len(x.want) {
				t.Fatalf("problems: %+v", report.Problems)
			}
			seen := map[string]bool{}
			for i, want := range x.want {
				got := report.Problems[i]
				if got.Text != want.Text || got.Link != want.Link {
					t.Errorf("problem %d: got %+v, want text %q and link %q", i, got, want.Text, want.Link)
				}
				if len(got.Key) != 16 || seen[got.Key] {
					t.Errorf("problem %d: key %q", i, got.Key)
				}
				seen[got.Key] = true
			}
		})
	}
}
