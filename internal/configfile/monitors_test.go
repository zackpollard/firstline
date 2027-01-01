package configfile

import (
	"context"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	probes "github.com/zackpollard/firstline/internal/monitor"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// Forty jobs share one key, so none of them needs a variable of its own.
func TestHeartbeatsWithoutATokenOfTheirOwn(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		f := newFolder(t, fixture(db, clk))
		text := `pingKey: "${HOUSE_PING_KEY}"
monitors:
  - {name: Backup, kind: heartbeat, slug: backup, config: {schedule: "0 3 * * *", timezone: Europe/London}}
  - {name: Sync, kind: heartbeat, slug: sync, intervalSeconds: 3600}
  - {name: Router, kind: ping, intervalSeconds: 60, config: {hostname: 192.0.2.1}}
`
		if p := f.apply(text); !slices.Contains(p, "Create ping key") || len(p) != 4 {
			t.Fatal(p)
		}
		if p := f.apply(text); len(p) != 0 {
			t.Fatal("applying again changes", p)
		}
		key, hash, err := db.PingKey(ctx)
		must(t, err)
		if !key.Managed || key.Hint == "" || hash != f.hash("HOUSE_PING_KEY") {
			t.Fatal(key)
		}
		backup, err := db.HeartbeatBySlug(ctx, "backup")
		must(t, err)
		if want := time.Date(2026, 12, 21, 4, 0, 0, 0, time.UTC); !backup.NextRunAt.Equal(want) || backup.TokenHint != "" || !backup.CountsUnfinished() {
			t.Fatalf("%+v", backup)
		}

		// It's the same job under another name.
		p := f.apply(`pingKey: "${OTHER_PING_KEY}"
monitors:
  - {name: Nightly backup, kind: heartbeat, slug: backup, config: {schedule: "0 3 * * *", timezone: Europe/London}}
  - {name: Sync, kind: heartbeat, slug: sync2, intervalSeconds: 3600}
`)
		if !slices.Contains(p, "Update ping key") || !slices.Contains(p, "Update monitor Nightly backup, called Backup before") {
			t.Fatal(p)
		}
		renamed, err := db.HeartbeatBySlug(ctx, "backup")
		must(t, err)
		if renamed.ID != backup.ID {
			t.Fatal(renamed)
		}
		// Two of them can change places.
		f.apply(`monitors:
  - {name: Nightly backup, kind: heartbeat, slug: sync2, intervalSeconds: 60}
  - {name: Sync, kind: heartbeat, slug: backup, intervalSeconds: 3600}
`)
		if m, err := db.HeartbeatBySlug(ctx, "sync2"); err != nil || m.ID != backup.ID {
			t.Fatal(m, err)
		}
		if key, _, err := db.PingKey(ctx); err != nil || key != (domain.PingKey{}) {
			t.Error("the files no longer have a ping key:", key, err)
		}
	})
}

func TestFilesTakeOverWhatTheConsoleMade(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		f := newFolder(t, fixture(db, clk))
		must(t, db.EnsureBuiltinSource(ctx))
		must(t, db.PutPingKey(ctx, "secret-HOUSE_PING_KEY", false))
		c := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: "mon_1", Name: "photos"}
		must(t, db.CreateCheck(ctx, &c))
		old := domain.Monitor{ID: "mon_1", Kind: domain.MonitorHeartbeat, Name: "photos", Slug: "photos", CheckID: c.ID, Enabled: true, IntervalSeconds: 60, TokenHint: "…abcd", Config: domain.MonitorConfig{IgnoreUnfinished: new(true)}}
		must(t, db.CreateMonitor(ctx, old, new(id.Hash("flhb_old"))))
		text := "pingKey: \"${HOUSE_PING_KEY}\"\nmonitors: [{name: Photos backup, kind: heartbeat, slug: photos, intervalSeconds: 60}]\n"
		if p := f.apply(text); len(p) != 2 || p[1] != "Adopt ping key" {
			t.Fatal(p)
		}
		// Jobs that use its own address still get through, and long runs still don't matter.
		m, err := db.HeartbeatByHash(ctx, id.Hash("flhb_old"))
		must(t, err)
		if m.ID != old.ID || m.Name != "Photos backup" || !m.Managed || m.TokenHint != old.TokenHint || m.CountsUnfinished() {
			t.Fatalf("%+v", m)
		}
		if p := f.apply(text); len(p) != 0 {
			t.Fatal("applying again changes", p)
		}
		f.apply(nothing)
		key, hash, err := db.PingKey(ctx)
		must(t, err)
		if m, err := db.HeartbeatBySlug(ctx, "photos"); err != nil || m.Managed || key.Managed || hash != f.hash("HOUSE_PING_KEY") {
			t.Error("what the console made goes back to it:", m, key, err)
		}
	})
}

func TestMistakesInMonitors(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := newFolder(t, fixture(db, clk))
		f.refuse(`pingKey: plain-text-is-not-a-secret
monitors:
  - {name: A, kind: heartbeat, intervalSeconds: 60}
  - {name: B, kind: heartbeat, slug: same, intervalSeconds: 60}
  - {name: C, kind: heartbeat, slug: same, intervalSeconds: 60}
  - {name: D, kind: heartbeat, slug: d, intervalSeconds: 60, config: {schedule: "@daily"}}
  - {name: E, kind: ping, slug: e, intervalSeconds: 60, config: {hostname: nas}}
`, "firstline.yaml:1: A token must be an environment variable", `firstline.yaml:3: Heartbeat "A" needs a slug or a token`, `firstline.yaml:5: Duplicate slug "same"`,
			`Monitor "D": intervalSeconds`, `Monitor "E": slug`)
		f.refuse("pingKey: \"${SHORT}\"\n", "firstline.yaml:1: Ping key: use 16 to 200 letters")
		f.refuse("pingKey: \"${HOUSE_PING_KEY}\"\npingKey: \"${HOUSE_PING_KEY}\"\n")
		f.refuse("pingKey: [a]\n", "firstline.yaml:1")
	})
}

func TestAMonitorFromARunner(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		f := newFolder(t, fixture(db, clk))
		text := "monitors: [{name: Photos, kind: http, runner: attic, intervalSeconds: 60, config: {url: 'http://photos.internal'}}]\n"
		f.refuse(text, `Unknown runner "attic"`)
		r := domain.Runner{Name: "attic", PublicKey: "key"}
		must(t, db.CreateRunner(ctx, &r))
		f.apply(text)
		list, err := db.Monitors(ctx)
		must(t, err)
		if len(list) != 1 || list[0].RunnerID == nil || *list[0].RunnerID != r.ID {
			t.Fatalf("%+v", list)
		}
		if p := f.apply(text); len(p) != 0 {
			t.Error("applying again changes", p)
		}
		f.refuse("monitors: [{name: Photos, kind: http, runner: attic, intervalSeconds: 60, config: {url: 'http://photos.internal', headers: {A: b}}}]\n", "config.headers")
		f.apply("monitors: [{name: Photos, kind: http, intervalSeconds: 60, config: {url: 'http://photos.internal'}}]\n")
		list, err = db.Monitors(ctx)
		must(t, err)
		if list[0].RunnerID != nil {
			t.Error("still checked from the runner")
		}
	})
}

type ignored struct{ core.SignalSink }

func (ignored) Record(context.Context, string, string, []domain.Signal) error { return nil }

// A UUID that jobs already use can be the token, however it's spelled.
func TestTokensCanBeUUIDs(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		d := fixture(db, clk)
		d.Lookup = func(string) (string, bool) { return "5BF66975-D4C7-4BF5-BCC8-B8D8A82EA278", true }
		f := newFolder(t, d)
		f.apply("monitors: [{name: Backup, kind: heartbeat, intervalSeconds: 60, token: \"${BACKUP}\"}]\n")
		monitors := probes.New(probes.Deps{Store: db, Sink: ignored{}, Publisher: d.Publisher, Clock: clk})
		w := httptest.NewRecorder()
		monitors.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/ping/5bf66975-d4c7-4bf5-bcc8-b8d8a82ea278", nil))
		if w.Code != 200 {
			t.Error(w.Code, w.Body)
		}
	})
}

// The certificate's check goes with its monitor, unless an incident names either of them.
func TestDroppedMonitorsTakeTheirCertificateAlong(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		f := newFolder(t, fixture(db, clk))
		text := "monitors: [{name: Site, kind: http, intervalSeconds: 60, config: {url: \"https://example.org\"}}, {name: Shop, kind: http, intervalSeconds: 60, config: {url: \"https://example.com\"}}]\n"
		f.apply(text)
		list, err := db.Monitors(ctx)
		must(t, err)
		var certificates []domain.Check
		for _, m := range list {
			c := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: m.CertificateKey(), Name: m.CertificateName(), Labels: m.CertificateLabels(), State: domain.CheckFiring, Configured: true}
			must(t, db.CreateCheck(ctx, &c))
			certificates = append(certificates, c)
		}
		i := domain.Incident{Title: "Certificate", Status: domain.IncidentInvestigating}
		must(t, db.CreateIncident(ctx, &i))
		must(t, db.JoinIncidentCheck(ctx, i.ID, certificates[0].ID))
		if p := f.apply(text); len(p) != 0 {
			t.Fatal(p)
		}
		f.apply(nothing)
		left, err := db.Checks(ctx, store.CheckFilter{SourceID: domain.BuiltinSourceID})
		must(t, err)
		if len(left) != 2 || left[0].State != domain.CheckUnknown || left[1].State != domain.CheckUnknown {
			t.Errorf("%+v", left)
		}
	})
}

// The one that the files no longer have stays, because an incident names it, but not with a slug
// that another one took over.
func TestASlugMovesOnFromADroppedMonitor(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		f := newFolder(t, fixture(db, clk))
		f.apply(`monitors:
  - {name: Old backup, kind: heartbeat, slug: backup, intervalSeconds: 3600}
  - {name: New backup, kind: heartbeat, slug: new-backup, intervalSeconds: 3600}
`)
		old, err := db.HeartbeatBySlug(ctx, "backup")
		must(t, err)
		i := domain.Incident{Title: "Backup", Status: domain.IncidentInvestigating}
		must(t, db.CreateIncident(ctx, &i))
		must(t, db.JoinIncidentCheck(ctx, i.ID, old.CheckID))
		text := "monitors: [{name: New backup, kind: heartbeat, slug: backup, intervalSeconds: 3600}]\n"
		f.apply(text)
		if m, err := db.HeartbeatBySlug(ctx, "backup"); err != nil || m.Name != "New backup" {
			t.Error("the slug is with", m.Name, err)
		}
		if p := f.apply(text); len(p) != 0 {
			t.Error("applying again changes", p)
		}
	})
}

// An app report loads from the files as it is written there, and however its empty
// collections and its help's last line break are spelled, loading it again changes nothing.
func TestAnAppReportFromAFile(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		f := newFolder(t, fixture(db, clk))
		const components = "components: [{slug: library, name: Library}]\n"
		const namedRequest = `requests:
  - name: library-test-connections
    description: Test the app's sign-ins
    class: operate
    method: POST
    url: "https://library.example/test-connections"
`
		text := `monitors:
  - name: Library sign-ins
    kind: app
    component: library
    intervalSeconds: 86400
    config:
      request: library-test-connections
      read:
        list: ""
        only: {isValid: ["false"]}
        except: {retired: ["@any"]}
        id: [id]
        text: [validationFailures.errorMessage]
        link: wikiUrl
      help: |
        Sign in at the provider, make a new session and paste it into the app's settings.
`
		if p := f.apply(components + namedRequest + text); len(p) != 3 || !slices.Contains(p, "Create monitor Library sign-ins") {
			t.Fatal(p)
		}
		want := domain.MonitorConfig{
			Request: "library-test-connections",
			Read: &domain.AppRead{
				Only:   map[string][]string{"isValid": {"false"}},
				Except: map[string][]string{"retired": {"@any"}},
				ID:     []string{"id"},
				Text:   []string{"validationFailures.errorMessage"},
				Link:   "wikiUrl",
			},
			Help: "Sign in at the provider, make a new session and paste it into the app's settings.",
		}
		stored := func() domain.Monitor {
			t.Helper()
			list, err := db.Monitors(ctx)
			must(t, err)
			if len(list) != 1 {
				t.Fatalf("%+v", list)
			}
			return list[0]
		}
		if m := stored(); m.Kind != domain.MonitorApp || m.IntervalSeconds != 86400 || m.FailuresToFire != 2 || !reflect.DeepEqual(m.Config, want) {
			t.Fatalf("%+v", m)
		}
		// Applying the same text again changes nothing, and neither do these spellings.
		again := func(text string) {
			t.Helper()
			text = components + namedRequest + text
			f.apply(text)
			if p := f.apply(text); len(p) != 0 {
				t.Errorf("applying again changes: %v\n%s", p, text)
			}
		}
		again(text)
		again(`monitors:
  - name: Library sign-ins
    kind: app
    component: library
    intervalSeconds: 86400
    config:
      request: library-test-connections
      read:
        only: {}
        except: {}
        id: []
        text: [validationFailures.errorMessage]
        link: wikiUrl
      help: Sign in at the provider, make a new session and paste it into the app's settings.
`)
		if m := stored(); m.Config.Read.Only != nil || m.Config.Read.Except != nil || m.Config.Read.ID != nil || m.Config.Read.List != "" {
			t.Errorf("empty collections were stored: %+v", m.Config.Read)
		}
		again(`monitors:
  - name: Library sign-ins
    kind: app
    component: library
    intervalSeconds: 86400
    config:
      request: library-test-connections
      read:
        list: ""
        only: {isValid: ["false"]}
        except: {retired: ["@any"]}
        id: [id]
        text: [validationFailures.errorMessage]
        link: wikiUrl
      help: |
        Sign in at the provider, make a new session and paste it into the app's settings.

`)
		if m := stored(); !reflect.DeepEqual(m.Config, want) {
			t.Errorf("got %+v, want %+v", m.Config, want)
		}
	})
}

func TestMistakesInAnAppReport(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := newFolder(t, fixture(db, clk))
		f.refuse(`monitors:
  - name: Bad
    kind: app
    intervalSeconds: 86400
    config:
      request: Bad Request
      read:
        text: [message]
`, `firstline.yaml:2: Monitor "Bad": config.request`)
		f.refuse(`monitors:
  - name: Bad
    kind: app
    intervalSeconds: 60
    config:
      request: bad-request
      read:
        text: [message]
`, `Monitor "Bad": intervalSeconds: must be between 300 and 2678400`)
		f.refuse(`monitors:
  - name: Bad
    kind: app
    intervalSeconds: 86400
    config:
      request: bad-request
`, `Monitor "Bad": config.read.text: is required`)
		f.refuse(`monitors:
  - name: Bad
    kind: app
    intervalSeconds: 86400
    config:
      request: bad-request
      read:
        text: []
`, `Monitor "Bad": config.read.text: is required`)
		f.refuse(`monitors:
  - name: Bad
    kind: app
    intervalSeconds: 86400
    config:
      request: bad-request
      read:
        txt: [message]
`, "Unknown key txt")
		f.refuse(`monitors:
  - name: Bad
    kind: http
    intervalSeconds: 60
    config:
      url: https://example.org/
      help: Sign in.
`, `Monitor "Bad": config.help: only an app report has one`)
	})
}

// A dropped app report stays when an incident's record names one of its problem checks, and goes
// with them otherwise.
func TestADroppedAppReportKeepsItsProblemChecks(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		f := newFolder(t, fixture(db, clk))
		text := `requests:
  - {name: status, description: What is wrong, class: read, method: GET, url: "https://status.example/"}
monitors:
  - {name: Library, kind: app, intervalSeconds: 3600, config: {request: status, read: {id: [id], text: [message]}}}
  - {name: Shop, kind: app, intervalSeconds: 3600, config: {request: status, read: {id: [id], text: [message]}}}
`
		if p := f.apply(text); len(p) != 3 {
			t.Fatal(p)
		}
		list, err := db.Monitors(ctx)
		must(t, err)
		if len(list) != 2 {
			t.Fatal(list)
		}
		var problems []domain.Check
		for _, m := range list {
			c := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: m.ProblemKey("abc"), Name: m.ProblemName("Disk full"), Labels: m.ProblemLabels(), State: domain.CheckFiring, ReportedImpact: domain.ImpactDegraded, Configured: true}
			must(t, db.CreateCheck(ctx, &c))
			must(t, db.PutAppProblem(ctx, m.ID, domain.AppProblem{Key: "abc", CheckID: &c.ID, Text: "Disk full", FirstSeenAt: clk.Now(), LastSeenAt: clk.Now(), Seen: 2}))
			problems = append(problems, c)
		}
		i := domain.Incident{Title: "Library", Status: domain.IncidentInvestigating}
		must(t, db.CreateIncident(ctx, &i))
		must(t, db.JoinIncidentCheck(ctx, i.ID, problems[0].ID))

		f.apply(nothing)
		// The one whose problem check an incident names stays, switched off; the other goes.
		left, err := db.Monitors(ctx)
		must(t, err)
		if len(left) != 1 || left[0].ID != list[0].ID || left[0].Enabled {
			t.Errorf("%+v", left)
		}
		rows, err := db.AppProblems(ctx, list[0].ID)
		must(t, err)
		if len(rows) != 1 {
			t.Errorf("%+v", rows)
		}
		rows, err = db.AppProblems(ctx, list[1].ID)
		must(t, err)
		if len(rows) != 0 {
			t.Errorf("%+v", rows)
		}
		if _, err := db.Check(ctx, problems[1].ID); err == nil {
			t.Error("the dropped monitor's problem check is still there")
		}
	})
}

// The rule for app monitors when files are applied, judged on the state once the whole file is
// in: a monitor in the files has to be usable; any other monitor that's switched on fails the
// apply only when this apply takes its usable request away, including one this apply gives back
// to the console; one that's switched off and not in the files never does. All problems are
// reported together, in the order of the monitors' names, and the same files give the same
// message on every apply.

// applyErr applies the text and returns the error, so tests can compare messages between applies.
func applyErr(f folder, text string) error {
	f.t.Helper()
	_, err := New(f.d).Apply(f.t.Context(), f.write(text).dir, false)
	return err
}

const statusRead = `requests:
  - {name: status, description: What is wrong, class: read, method: GET, url: "https://status.example/"}
`

const statusWrite = `requests:
  - {name: status, description: What is wrong, class: write, method: GET, url: "https://status.example/"}
`

const libraryApp = `monitors:
  - {name: Library, kind: app, intervalSeconds: 3600, config: {request: status, read: {id: [id], text: [message]}}}
`

// consoleAppMonitor makes an app monitor as the console would, on the request the files manage.
func consoleAppMonitor(t *testing.T, ctx context.Context, db *store.Store, name string, enabled bool) domain.Monitor {
	t.Helper()
	must(t, db.EnsureBuiltinSource(ctx))
	key := "mon_" + strings.ToLower(name)
	c := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: key, Name: name}
	must(t, db.CreateCheck(ctx, &c))
	m := domain.Monitor{ID: key, Kind: domain.MonitorApp, Name: name, CheckID: c.ID, Enabled: enabled, IntervalSeconds: 3600,
		Config: domain.MonitorConfig{Request: "status", Read: &domain.AppRead{ID: []string{"id"}, Text: []string{"message"}}}}
	must(t, db.CreateMonitor(ctx, m, nil))
	return m
}

// Line 1: an app monitor that's in the files has to be usable.
func TestAnAppMonitorInTheFilesHasToBeUsable(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := newFolder(t, fixture(db, clk))
		f.apply(statusRead + libraryApp)
		// The request may not become one a monitor can't use while the monitor is in the files.
		bad := statusWrite + libraryApp
		f.refuse(bad, "firstline.yaml:4:", "Library uses the request status: it has the class write")
		// The same files give the same message on every apply, and with an unrelated change after.
		first := applyErr(f, bad)
		if second := applyErr(f, bad); second == nil || second.Error() != first.Error() {
			t.Errorf("the message changed between applies:\n%v\n%v", first, second)
		}
		if err := applyErr(f, bad+"components: [{slug: library, name: Library}]\n"); err == nil || err.Error() != first.Error() {
			t.Errorf("an unrelated change changed the message:\n%v\n%v", first, err)
		}
		// A monitor in the files whose request isn't there at all is refused too.
		f.refuse(`monitors:
  - {name: Library, kind: app, intervalSeconds: 3600, config: {request: gone, read: {id: [id], text: [message]}}}
`, "firstline.yaml:2:", "there's no request called gone")
	})
}

// Line 2: any other monitor that's switched on fails the apply when this apply takes its usable
// request away.
func TestAConsoleAppMonitorFailsWhenThisApplyTakesItsRequest(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		f := newFolder(t, fixture(db, clk))
		f.apply(statusRead)
		consoleAppMonitor(t, ctx, db, "Console", true)
		// This apply turns the request into one a monitor can't use: it fails, naming the
		// request's place in the file and the monitor.
		bad := statusWrite + "components: [{slug: library, name: Library}]\n"
		f.refuse(bad, "firstline.yaml:2:", "Console uses the request status: it has the class write")
		first := applyErr(f, bad)
		if second := applyErr(f, bad); second == nil || second.Error() != first.Error() {
			t.Errorf("the message changed between applies:\n%v\n%v", first, second)
		}
		if err := applyErr(f, statusWrite+"components: [{slug: library, name: Library}, {slug: shop, name: Shop}]\n"); err == nil || err.Error() != first.Error() {
			t.Errorf("an unrelated change changed the message:\n%v\n%v", first, err)
		}
	})
}

// Line 2, the other direction: an apply that doesn't take the request away doesn't fail, even
// when the monitor that's on can't use it.
func TestAnApplyThatLeavesABrokenRequestAloneDoesNotFail(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		f := newFolder(t, fixture(db, clk))
		// The request was already one a monitor can't use before any apply here.
		f.apply(statusWrite)
		consoleAppMonitor(t, ctx, db, "Console", true)
		text := statusWrite + "components: [{slug: library, name: Library}]\n"
		f.apply(text)
		f.apply(text)
		f.apply(statusWrite + "components: [{slug: library, name: Library}, {slug: shop, name: Shop}]\n")
	})
}

// Line 3: one that's switched off and not in the files never fails an apply.
func TestASwitchedOffAppMonitorNeverFailsAnApply(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		f := newFolder(t, fixture(db, clk))
		f.apply(statusRead)
		consoleAppMonitor(t, ctx, db, "Console", false)
		// The files turn the request into one a monitor can't use: the switched-off monitor
		// doesn't fail this apply, the next one, or one with an unrelated change after it.
		text := statusWrite + "components: [{slug: library, name: Library}]\n"
		f.apply(text)
		f.apply(text)
		f.apply(statusWrite + "components: [{slug: library, name: Library}, {slug: shop, name: Shop}]\n")
	})
}

// The bug: after a file drops an app monitor and its request, the monitor stays switched off
// because an incident names one of its problem checks, and from the next apply on every apply
// failed with "there's no request called status".
func TestADroppedAppReportDoesNotBlockLaterApplies(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		f := newFolder(t, fixture(db, clk))
		f.apply(statusRead + libraryApp)
		list, err := db.Monitors(ctx)
		must(t, err)
		m := list[0]
		c := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: m.ProblemKey("abc"), Name: m.ProblemName("Disk full"), Labels: m.ProblemLabels(), State: domain.CheckFiring, ReportedImpact: domain.ImpactDegraded, Configured: true}
		must(t, db.CreateCheck(ctx, &c))
		must(t, db.PutAppProblem(ctx, m.ID, domain.AppProblem{Key: "abc", CheckID: &c.ID, Text: "Disk full", FirstSeenAt: clk.Now(), LastSeenAt: clk.Now(), Seen: 2}))
		i := domain.Incident{Title: "Library", Status: domain.IncidentInvestigating}
		must(t, db.CreateIncident(ctx, &i))
		must(t, db.JoinIncidentCheck(ctx, i.ID, c.ID))

		// The files drop the monitor and its request together: fine, it stays switched off.
		f.apply(nothing)
		// The next apply, and one with an unrelated change after it, are fine too.
		f.apply(nothing)
		f.apply("components: [{slug: library, name: Library}]\n")
		left, err := db.Monitors(ctx)
		must(t, err)
		if len(left) != 1 || left[0].ID != m.ID || left[0].Enabled {
			t.Errorf("%+v", left)
		}
	})
}

// Line 2's parenthetical: a monitor this apply gives back to the console, switched on, fails the
// apply when this apply takes its usable request away with it.
func TestADroppedAppReportGivenBackToTheConsole(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		f := newFolder(t, fixture(db, clk))
		f.apply(statusRead)
		consoleAppMonitor(t, ctx, db, "Console", true)
		// The files take the monitor over, then drop it and the request together.
		if p := f.apply(statusRead + `monitors:
  - {name: Console, kind: app, intervalSeconds: 3600, config: {request: status, read: {id: [id], text: [message]}}}
`); !slices.Contains(p, "Adopt monitor Console") {
			t.Fatal(p)
		}
		// Giving it back to the console switched on, without its request, fails the apply, and
		// says the same thing on the next one.
		f.refuse(nothing, "Console", "there's no request called status")
		first := applyErr(f, nothing)
		if second := applyErr(f, nothing); second == nil || second.Error() != first.Error() {
			t.Errorf("the message changed between applies:\n%v\n%v", first, second)
		}
		// Once the console deletes the monitor, the same files apply.
		left, err := db.Monitors(ctx)
		must(t, err)
		must(t, db.DeleteMonitor(ctx, left[0]))
		f.apply(nothing)
		f.apply("components: [{slug: library, name: Library}]\n")
	})
}

// An error of a config file says whose monitor it is: two console monitors on one
// request must not give the same line twice.
func TestAConfigFileErrorSaysWhoseMonitorItIs(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		f := newFolder(t, fixture(db, clk))
		f.apply(statusRead)
		consoleAppMonitor(t, ctx, db, "Alpha", true)
		consoleAppMonitor(t, ctx, db, "Beta", true)
		// The file makes the request one a monitor can't use: both monitors are named,
		// each at the request's place in the file.
		err := applyErr(f, statusWrite)
		if err == nil {
			t.Fatal("expected the apply to fail")
		}
		msg := err.Error()
		for _, name := range []string{"Alpha", "Beta"} {
			want := name + " uses the request status: it has the class write, and a monitor only reads"
			if !strings.Contains(msg, want) {
				t.Errorf("want %q in:\n%s", want, msg)
			}
		}
		if strings.Count(msg, "firstline.yaml:2:") != 2 {
			t.Errorf("want both problems at the request's line:\n%s", msg)
		}
	})
}

// All problems are reported together, in the order of the monitors' names, not the file's.
func TestAppReportProblemsAreReportedTogetherInNameOrder(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := newFolder(t, fixture(db, clk))
		err := applyErr(f, statusWrite+`monitors:
  - {name: Zeta, kind: app, intervalSeconds: 3600, config: {request: status, read: {id: [id], text: [message]}}}
  - {name: Alpha, kind: app, intervalSeconds: 3600, config: {request: status, read: {id: [id], text: [message]}}}
`)
		if err == nil {
			t.Fatal("expected the apply to fail")
		}
		msg := err.Error()
		if strings.Count(msg, "uses the request status: it has the class write") != 2 {
			t.Errorf("want both problems in one message:\n%s", msg)
		}
		for _, name := range []string{"Alpha", "Zeta"} {
			if !strings.Contains(msg, name+" uses the request status") {
				t.Errorf("want %s named in:\n%s", name, msg)
			}
		}
		// Alpha is after Zeta in the file but before it by name, so its line comes first.
		if alpha, zeta := strings.Index(msg, "firstline.yaml:5:"), strings.Index(msg, "firstline.yaml:4:"); alpha < 0 || zeta < 0 || alpha > zeta {
			t.Errorf("problems not in the order of the monitors' names:\n%s", msg)
		}
	})
}
