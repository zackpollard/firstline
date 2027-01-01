package configfile

import (
	"errors"
	"log/slog"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/bus"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	probes "github.com/zackpollard/firstline/internal/monitor"
	_ "github.com/zackpollard/firstline/internal/providers"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// awkward are texts that mean something else in YAML without care.
var awkward = []string{
	"yes", "null", "~", "0777", "1e3", "12:30", "2026-12-22", "- a", "a: b", "a #b", "#b", "'a", `"a"`, `a\nb`, "{a}", "[a]", "&a", "*a", "!a", "%a", "@a", "`a`", "|", ">", "?", "? a", ":", "a:", "--- a", "...", "${A}", "ä€😀", "=", "<<",
}

// Everything that a monitor has comes back when the text is loaded, and nothing changes.
func TestMonitorsAsTheFilesHaveThem(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		tokens := map[string]string{}
		d := fixture(db, clk)
		d.Lookup = func(name string) (string, bool) { v, ok := tokens[name]; return v, ok }
		f := newFolder(t, d)
		const components = "components: [{slug: photos, name: Photos}]\n"
		f.apply(components)
		must(t, db.EnsureBuiltinSource(ctx))
		photos, err := db.ComponentBySlug(ctx, "photos")
		must(t, err)
		runner := domain.Runner{Name: "attic", PublicKey: "key"}
		must(t, db.CreateRunner(ctx, &runner))
		s := probes.New(probes.Deps{Store: db, Clock: clk, Publisher: bus.New(db, nil), PublicURL: &url.URL{Scheme: "https", Host: "fl.example"}})
		address := map[string]string{}
		add := func(m domain.Monitor, settings core.CheckSettings) {
			t.Helper()
			made, link, err := s.Create(ctx, domain.System, m, settings)
			must(t, err)
			address[made.Name] = link[strings.LastIndex(link, "/")+1:]
		}
		web := func(name string, c domain.MonitorConfig) domain.Monitor {
			return domain.Monitor{Name: name, Kind: domain.MonitorHTTP, Enabled: true, IntervalSeconds: 60, Config: c}
		}
		degraded := domain.ImpactDegraded
		add(web("Photos", domain.MonitorConfig{URL: "https://photos.example/?a=1&b=2#c", Method: "HEAD", Headers: map[string]string{"X-Key": "{{secret.photos}}"}, ExpectStatus: []string{"200", "300-399"}, NoRedirects: true, CertWarnDays: new(0)}),
			core.CheckSettings{ComponentID: &photos.ID, Impact: &degraded, GraceSeconds: new(int64(0))})
		off := web("Off", domain.MonitorConfig{URL: "https://off.example/", CertDaysLeft: 5, ExpectBody: "Ready\n  and <waiting>\n"})
		off.Enabled, off.TimeoutSeconds, off.FailuresToFire = false, 60, 20
		add(off, core.CheckSettings{})
		add(domain.Monitor{Name: "DNS", Kind: domain.MonitorDNS, Enabled: true, IntervalSeconds: 60, RunnerID: &runner.ID, Config: domain.MonitorConfig{Hostname: "a.example", RecordType: "MX", Resolver: "192.0.2.1", ExpectRecord: "mail.example"}}, core.CheckSettings{})
		add(domain.Monitor{Name: "Port", Kind: domain.MonitorTCP, Enabled: true, IntervalSeconds: 60, Config: domain.MonitorConfig{Address: "[2001:db8::1]:22"}}, core.CheckSettings{})
		add(domain.Monitor{Name: "Router", Kind: domain.MonitorPing, Enabled: true, IntervalSeconds: 2678400, Config: domain.MonitorConfig{Hostname: "192.0.2.1"}}, core.CheckSettings{})
		add(domain.Monitor{Name: "Nightly backup", Kind: domain.MonitorHeartbeat, Enabled: true, Config: domain.MonitorConfig{Schedule: "0 3 * * *", Timezone: "Europe/London", IgnoreUnfinished: new(true)}}, core.CheckSettings{})
		add(domain.Monitor{Name: "nightly-backup", Kind: domain.MonitorHeartbeat, Enabled: true, IntervalSeconds: 60}, core.CheckSettings{})
		add(domain.Monitor{Name: "Sync", Slug: "sync", Kind: domain.MonitorHeartbeat, Enabled: true, IntervalSeconds: 60, Config: domain.MonitorConfig{HeartbeatGrace: 5}}, core.CheckSettings{})
		// An app report with text that YAML would read as something else, and a help of several lines.
		// Its request is saved first: a monitor can't be made without the request it names.
		named := &requests.Service{DB: db, Clock: clk, Log: slog.New(slog.DiscardHandler)}
		_, err = named.Save(ctx, domain.System, requests.Settings{}, requests.Catalog{
			Requests: []requests.Request{{
				Name: "library-test-connections", Description: "Test the app's sign-ins", Method: "POST",
				URL: "https://library.example/test-connections", Class: domain.ClassOperate,
			}},
		})
		must(t, err)
		add(domain.Monitor{Name: "Library sign-ins", Kind: domain.MonitorApp, Enabled: true, IntervalSeconds: 86400, Config: domain.MonitorConfig{
			Request: "library-test-connections",
			Read: &domain.AppRead{
				Only:   map[string][]string{"isValid": {"false"}, "a: b": {"1.0"}},
				Except: map[string][]string{"retired": {"@any"}},
				ID:     []string{"id"},
				Text:   []string{"validationFailures.errorMessage"},
				Link:   "wikiUrl",
			},
			Help: "Sign in at the provider.\nMake a new session and paste it into the app's settings.",
		}}, core.CheckSettings{})
		for _, text := range awkward {
			add(web(text, domain.MonitorConfig{URL: "http://a.example/", ExpectBody: text, Headers: map[string]string{"X-Text": text}}), core.CheckSettings{})
		}
		_, err = s.Import(ctx, domain.System, "kuma", []core.MonitorImport{{Key: "1", TheirName: "Compared", Name: "Compared", Kind: domain.MonitorPing, IntervalSeconds: 60, Enabled: true, Config: domain.MonitorConfig{Hostname: "a.example"}}})
		must(t, err)
		tokens["PING_NIGHTLY_BACKUP"], tokens["PING_NIGHTLY_BACKUP_2"] = address["Nightly backup"], address["nightly-backup"]

		type both struct {
			Monitor domain.Monitor
			Check   domain.Check
		}
		stored := func() map[string]both {
			t.Helper()
			list, err := db.Monitors(ctx)
			must(t, err)
			out := map[string]both{}
			for _, m := range list {
				c, err := db.Check(ctx, m.CheckID)
				must(t, err)
				m.Managed, c.Managed, c.Configured = false, false, false // which is all that the files change
				m.UpdatedAt, m.NextRunAt = m.CreatedAt, m.CreatedAt
				out[m.Name] = both{m, c}
			}
			return out
		}
		before := stored()
		hashes, err := db.ConfigTokenHashes(ctx)
		must(t, err)
		text, err := New(f.d).Monitors(ctx, nil)
		must(t, err)
		if p := f.apply(components + text); len(p) != len(before) || slices.ContainsFunc(p, func(line string) bool { return !strings.HasPrefix(line, "Adopt ") }) {
			t.Fatal(p)
		}
		for name, was := range before {
			if is := stored()[name]; !reflect.DeepEqual(is, was) {
				t.Errorf("%s\nwas %+v\nis  %+v", name, was, is)
			}
		}
		if after, err := db.ConfigTokenHashes(ctx); err != nil || !reflect.DeepEqual(after, hashes) {
			t.Error("a job's address changed", err)
		}
		// Written again it's the same, and that has nothing to change.
		again, err := New(f.d).Monitors(ctx, nil)
		must(t, err)
		if p := f.apply(components + again); again != text || len(p) != 0 {
			t.Error(p, again)
		}
		if strings.Contains(text, address["Nightly backup"]) || strings.Contains(text, "aren't in your config files") {
			t.Error(text)
		}

		// It counts once the files no longer mute it.
		f.apply(components + strings.Replace(again, "    muted: true\n", "", 1))
		if m := stored()["Compared"]; m.Monitor.Comparing || m.Check.Muted {
			t.Errorf("%+v", m)
		}
	})
}

func TestTheTextForOneMonitor(t *testing.T) {
	db, clk := storetest.New(t)
	ctx := t.Context()
	must(t, db.EnsureBuiltinSource(ctx))
	photos := domain.Component{Slug: "photos", Name: "Photos"}
	must(t, db.PutComponent(ctx, &photos))
	s := probes.New(probes.Deps{Store: db, Clock: clk, Publisher: bus.New(db, nil), PublicURL: &url.URL{Scheme: "https", Host: "fl.example"}})
	named := &requests.Service{DB: db, Clock: clk, Log: slog.New(slog.DiscardHandler)}
	_, err := named.Save(ctx, domain.System, requests.Settings{}, requests.Catalog{
		Requests: []requests.Request{{
			Name: "library-test-connections", Description: "Test the app's sign-ins", Method: "POST",
			URL: "https://library.example/test-connections", Class: domain.ClassOperate,
		}},
	})
	must(t, err)
	backup, _, err := s.Create(ctx, domain.System, domain.Monitor{Name: "Backup", Kind: domain.MonitorHeartbeat, Enabled: true, IntervalSeconds: 86400, Config: domain.MonitorConfig{HeartbeatGrace: 600}}, core.CheckSettings{ComponentID: &photos.ID})
	must(t, err)
	made, err := s.Import(ctx, domain.System, "kuma", []core.MonitorImport{{Key: "1", TheirName: "Photos", Name: "Photos", Kind: domain.MonitorHTTP, IntervalSeconds: 60, Enabled: true, Config: domain.MonitorConfig{URL: "https://photos.example/", Method: "GET"}}})
	must(t, err)
	app, _, err := s.Create(ctx, domain.System, domain.Monitor{Name: "Library sign-ins", Kind: domain.MonitorApp, Enabled: true, IntervalSeconds: 86400, Config: domain.MonitorConfig{
		Request: "library-test-connections",
		Read: &domain.AppRead{
			Only: map[string][]string{"isValid": {"false"}},
			ID:   []string{"id"},
			Text: []string{"validationFailures.errorMessage"},
			Link: "wikiUrl",
		},
		Help: "Sign in at the provider.",
	}}, core.CheckSettings{})
	must(t, err)
	files := New(fixture(db, clk))
	for want, ids := range map[string][]string{
		`# These components aren't in your config files yet, and have to be: photos
monitors:
  - name: Backup
    kind: heartbeat
    component: photos
    intervalSeconds: 86400
    # The end of its address. Firstline can't show that again, so set it in the environment.
    token: "${PING_BACKUP}"
    config:
      heartbeatGraceSeconds: 600
`: {backup.ID},
		`monitors:
  - name: Photos
    kind: http
    # It's still compared with the tool it came from. Take this out when it should count.
    muted: true
    intervalSeconds: 60
    config:
      url: https://photos.example/
`: {made[0].Monitor.ID},
		`monitors:
  - name: Library sign-ins
    kind: app
    intervalSeconds: 86400
    config:
      request: library-test-connections
      read:
        only:
          isValid:
            - "false"
        id:
          - id
        text:
          - validationFailures.errorMessage
        link: wikiUrl
      help: Sign in at the provider.
`: {app.ID},
	} {
		if got, err := files.Monitors(ctx, ids); err != nil || got != want {
			t.Errorf("%v\n%s", err, got)
		}
	}
	if _, err := files.Monitors(ctx, []string{backup.ID, "missing"}); !errors.Is(err, domain.ErrNotFound) {
		t.Error(err)
	}
}
