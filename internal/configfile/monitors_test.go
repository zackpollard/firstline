package configfile

import (
	"context"
	"net/http/httptest"
	"slices"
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
