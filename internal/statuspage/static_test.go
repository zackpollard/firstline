package statuspage

import (
	"errors"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

func TestStaticCopy(t *testing.T) {
	each(t, func(f *fixture) {
		f.settings.StatusPage.Subscriptions = true
		f.settings.StatusPage.LogoURL = "/logo.svg"
		photos := f.component("Photos", true, domain.StatusOperational)
		first := f.incident(domain.Incident{Public: true, PublicTitle: "Long ago"}, domain.ImpactOutage, photos)
		f.resolve(first)
		f.clock.Advance(40 * 24 * time.Hour)
		second := f.incident(domain.Incident{Public: true}, domain.ImpactOutage, photos)
		f.update(second, domain.IncidentInvestigating, "Looking")
		m := f.window(domain.Maintenance{Title: "New disks", Public: true, Status: domain.MaintenanceScheduled, StartsAt: f.clock.Now().Add(time.Hour)}, photos)

		files, err := f.service.Render(ctx)
		must(f.t, err)
		want := []string{
			"index.html", "404.html", "status.json", "feed.rss", "feed.atom", "assets/style.css", "assets/signal.woff2", "assets/outage.svg",
			"incidents/1/index.html", "incidents/2/index.html", "maintenance/" + m.ID + "/index.html",
			"history/index.html", "history/2026-12/index.html", "history/2027-01/index.html",
		}
		must(f.t, fstest.TestFS(files, want...))

		made := f.clock.Now().Format(time.RFC3339)
		must(f.t, fs.WalkDir(files, ".", func(name string, d fs.DirEntry, err error) error {
			if err != nil || !strings.HasSuffix(name, ".html") {
				return err
			}
			raw, err := fs.ReadFile(files, name)
			if err != nil {
				return err
			}
			body := string(raw)
			if !strings.Contains(body, `<p id="as-of">As of <time datetime="`+made+`"`) || !strings.Contains(body, `<p id="old" hidden>`) {
				f.t.Errorf("%s doesn't say how old it is", name)
			}
			if !strings.Contains(body, `<meta http-equiv="Content-Security-Policy"`) || !strings.Contains(body, "img-src &#39;self&#39; https://status.example.com;") {
				f.t.Errorf("%s has no policy", name)
			}
			if strings.Contains(body, "subscribe") || !strings.Contains(body, `<img src="https://status.example.com/logo.svg"`) {
				f.t.Errorf("%s has links only the live site can answer", name)
			}
			checkLinks(f.t, files, name, body)
			return nil
		}))
	})
}

// checkLinks follows every link within the copy the way a plain file host would.
func checkLinks(t *testing.T, files fs.FS, from, body string) {
	t.Helper()
	followed := 0
	for _, m := range regexp.MustCompile(`(?:href|src)="([^"#]+)"`).FindAllStringSubmatch(body, -1) {
		target, _, _ := strings.Cut(m[1], "?")
		if strings.Contains(target, ":") {
			continue
		}
		switch {
		case from == "404.html":
			if !strings.HasPrefix(target, "/") {
				t.Errorf("404.html is shown at any depth, so %s breaks", target)
			}
			target = target[1:]
		case strings.HasPrefix(target, "/"):
			t.Errorf("%s: %s only works at the top of a host", from, target)
			continue
		default:
			target = path.Join(path.Dir(from), target)
		}
		if info, err := fs.Stat(files, target); err != nil || info.IsDir() {
			t.Errorf("%s: link to %s, which isn't a file: %v", from, target, err)
		}
		followed++
	}
	if followed < 8 {
		t.Errorf("%s: followed only %d links", from, followed)
	}
}

func TestStaticCopySaysTheSameAsTheLivePage(t *testing.T) {
	each(t, func(f *fixture) {
		photos := f.component("Photos", true, domain.StatusOutage)
		v := f.incident(domain.Incident{Public: true}, domain.ImpactOutage, photos)
		f.update(v, domain.IncidentInvestigating, "Looking")
		files, err := f.service.Render(ctx)
		must(f.t, err)
		for live, static := range map[string]string{"/": "index.html", "/incidents/1": "incidents/1/index.html", "/history": "history/index.html"} {
			raw, err := fs.ReadFile(files, static)
			must(f.t, err)
			if words(f.get(live).Body.String()) != strings.Replace(words(string(raw)), "As of 20 Dec, 12:00 UTC ", "", 1) {
				f.t.Errorf("%s and %s differ", live, static)
			}
		}
	})
}

// words is what a page says, without its markup or spacing.
func words(body string) string {
	_, body, _ = strings.Cut(body, "<main>")
	body, _, _ = strings.Cut(body, "</main>")
	return strings.Join(strings.Fields(regexp.MustCompile(`<[^>]+>`).ReplaceAllString(body, " ")), " ")
}

func TestRenderFailsWhole(t *testing.T) {
	each(t, func(f *fixture) {
		f.broken.Store(true)
		if files, err := f.service.Render(ctx); err == nil || files != nil {
			f.t.Fatal("published something without its settings")
		}
	})
}

func TestHistoryPaging(t *testing.T) {
	each(t, func(f *fixture) {
		f.settings.StatusPage.Timezone = "Asia/Tokyo"
		photos := f.component("Photos", true, domain.StatusOperational)
		if body := f.page("/history"); !strings.Contains(body, "Nothing has happened yet") {
			f.t.Error("no words for an empty history")
		}
		at := func(when time.Time, title string, public bool) {
			f.clock.Set(when)
			f.resolve(f.incident(domain.Incident{Public: public, PublicTitle: title}, domain.ImpactOutage, photos))
		}
		at(time.Date(2026, 9, 10, 8, 0, 0, 0, time.UTC), "September", true)
		at(time.Date(2026, 10, 10, 8, 0, 0, 0, time.UTC), "Hidden October", false)
		at(time.Date(2026, 11, 30, 16, 0, 0, 0, time.UTC), "Already December in Tokyo", true)
		now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
		f.clock.Set(now)
		started, ended := now.Add(-3*time.Hour), now.Add(-time.Hour)
		f.window(domain.Maintenance{Title: "Finished work", Public: true, Status: domain.MaintenanceCompleted, StartsAt: started, StartedAt: &started, CompletedAt: &ended}, photos)
		f.window(domain.Maintenance{Title: "Future work", Public: true, Status: domain.MaintenanceScheduled, StartsAt: now.Add(100 * 24 * time.Hour)}, photos)

		newest := f.page("/history")
		if !strings.Contains(newest, "December 2026") || strings.Index(newest, "Finished work") > strings.Index(newest, "Already December in Tokyo") || !strings.Contains(newest, "Already December in Tokyo") {
			f.t.Error("want December's maintenance and incident, newest first")
		}
		if !strings.Contains(newest, "Maintenance finished after 2 hours") {
			f.t.Error("doesn't say how long the work took")
		}
		// October and November have nothing public, so paging skips them.
		if !strings.Contains(newest, `rel="prev" href="/history/2026-09"`) || strings.Contains(newest, `rel="next"`) {
			f.t.Error("wrong neighbours for the newest month")
		}
		if oldest := f.page("/history/2026-09"); !strings.Contains(oldest, `rel="next" href="/history/2026-12"`) || strings.Contains(oldest, `rel="prev"`) || !strings.Contains(oldest, ">September</a>") {
			f.t.Error("wrong neighbours for the oldest month")
		}
		for _, month := range []string{"2026-10", "2026-11", "2027-03", "2026-9", "december"} {
			if w := f.get("/history/" + month); w.Code != http.StatusNotFound {
				f.t.Errorf("%s: %d", month, w.Code)
			}
		}
	})
}

// Work can start long after it was due, and the history tells what happened.
func TestHistoryUsesWhenWorkBegan(t *testing.T) {
	each(t, func(f *fixture) {
		photos := f.component("Photos", true, domain.StatusOperational)
		due := time.Date(2026, 11, 30, 23, 0, 0, 0, time.UTC)
		started, ended := due.Add(2*time.Hour), due.Add(2*time.Hour+15*time.Minute)
		f.window(domain.Maintenance{Title: "New disks", Public: true, Status: domain.MaintenanceCompleted, StartsAt: due, StartedAt: &started, CompletedAt: &ended}, photos)
		if body := f.page("/history/2026-12"); !strings.Contains(body, "Maintenance finished after 15 minutes") || !strings.Contains(body, "1 Dec, 01:00 UTC") {
			f.t.Error("doesn't say when the work began")
		}
	})
}

// In Asunción the clocks went from 23:59 to 01:00 as October 2023 began.
func TestHistoryOfAMonthWithoutItsFirstMidnight(t *testing.T) {
	each(t, func(f *fixture) {
		f.settings.StatusPage.Timezone = "America/Asuncion"
		photos := f.component("Photos", true, domain.StatusOperational)
		for title, at := range map[string]time.Time{
			"September": time.Date(2023, 10, 1, 3, 30, 0, 0, time.UTC), "October": time.Date(2023, 10, 1, 4, 30, 0, 0, time.UTC),
		} {
			f.clock.Set(at)
			f.resolve(f.incident(domain.Incident{Public: true, PublicTitle: title + " problem"}, domain.ImpactOutage, photos))
		}
		for month, want := range map[string]string{"2023-09": "September", "2023-10": "October"} {
			body := f.page("/history/" + month)
			if _, headline, _ := signalOf(f.t, body); headline != want+" 2023" || !strings.Contains(body, want+" problem") || strings.Count(body, " problem</a>") != 1 {
				f.t.Errorf("%s is headed %s", month, headline)
			}
		}
	})
}

func TestCopyFailsWithItsContent(t *testing.T) {
	broken := content{write: func(*time.Time) ([]byte, error) { return nil, errors.New("no") }}
	if err := newCopy().add("index.html", broken, base{}); err == nil {
		t.Fatal("wrote a file that couldn't be rendered")
	}
}

func TestLocations(t *testing.T) {
	for _, tc := range []struct {
		at         location
		page, want string
	}{
		{live, "", "/"}, {live, "incidents/4", "/incidents/4"},
		{copyAt("index.html"), "", "index.html"}, {copyAt("index.html"), "incidents/4", "incidents/4/index.html"},
		{copyAt("incidents/4/index.html"), "", "../../index.html"}, {copyAt("history/index.html"), "history/2026-12", "../history/2026-12/index.html"},
	} {
		if got := tc.at.Link(tc.page); got != tc.want {
			t.Errorf("%+v %q: %s, want %s", tc.at, tc.page, got, tc.want)
		}
	}
}

func TestStaticRefreshChangesOnlyFreshnessAndNewContent(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		photos := f.component("Photos", true, domain.StatusOperational)
		incident := f.incident(domain.Incident{Public: true}, domain.ImpactOutage, photos)
		f.window(domain.Maintenance{Title: "New disks", Public: true, Status: domain.MaintenanceScheduled, StartsAt: f.clock.Now().Add(time.Hour)}, photos)
		snapshot := func() map[string]string {
			tree, err := New(f.service.Deps).Render(ctx)
			must(t, err)
			out := map[string]string{}
			must(t, fs.WalkDir(tree, ".", func(name string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				body, err := fs.ReadFile(tree, name)
				out[name] = string(body)
				return err
			}))
			return out
		}
		first := snapshot()
		f.clock.Advance(15 * time.Minute)
		second := snapshot()
		for name, body := range first {
			fresh := name == "index.html" || name == "status.json" || name == "feed.atom" || name == "feed.rss"
			if (body != second[name]) != fresh {
				t.Errorf("%s changed = %t", name, !fresh)
			}
		}
		f.clock.Advance(time.Minute)
		f.update(incident, domain.IncidentInvestigating, "Looking")
		third := snapshot()
		detail := third["incidents/1/index.html"]
		if !strings.Contains(detail, `data-freshness="../../status.json"`) || !strings.Contains(detail, `id="as-of">As of <time datetime="2026-12-20T12:16:00Z"`) || third["history/index.html"] != first["history/index.html"] {
			t.Fatal("wrong stamp after incident update")
		}
	})
}
