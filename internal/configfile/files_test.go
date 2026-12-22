package configfile

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/ingest"
	probes "github.com/zackpollard/firstline/internal/monitor"
	"github.com/zackpollard/firstline/internal/paging"
	_ "github.com/zackpollard/firstline/internal/providers"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/vault"
)

// folder is a configuration directory that a test rewrites as it goes.
type folder struct {
	t   *testing.T
	dir string
	d   Deps
}

func newFolder(t *testing.T, d Deps) folder { return folder{t, t.TempDir(), d} }

func (f folder) write(text string) folder {
	f.t.Helper()
	must(f.t, os.WriteFile(filepath.Join(f.dir, "firstline.yaml"), []byte(text), 0600))
	return f
}

func (f folder) apply(text string) Plan {
	f.t.Helper()
	p, err := New(f.d).Apply(f.t.Context(), f.write(text).dir, false)
	must(f.t, err)
	return p
}

func (f folder) refuse(text string, wants ...string) {
	f.t.Helper()
	p, err := New(f.d).Apply(f.t.Context(), f.write(text).dir, false)
	if err == nil {
		f.t.Fatalf("accepted %s\n%v", text, p)
	}
	for _, want := range wants {
		if !strings.Contains(err.Error(), want) {
			f.t.Errorf("want %q in: %v", want, err)
		}
	}
}

const nothing = "components: []\n"

func TestEmptyDirectoryChangesNothing(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		f := newFolder(t, fixture(db, clk))
		f.apply("components: [{slug: web, name: Web}]\nusers: [{email: a@example.org, role: admin}]\n")
		onlyNotes := t.TempDir()
		must(t, os.WriteFile(filepath.Join(onlyNotes, "firstline.yaml"), []byte("# nothing yet\n"), 0600))
		placeholder := t.TempDir()
		must(t, os.WriteFile(filepath.Join(placeholder, "firstline.yaml"), []byte("settings: {}\n"), 0600))
		halfWritten := t.TempDir()
		must(t, os.WriteFile(filepath.Join(halfWritten, "firstline.yaml"), nil, 0600))
		for _, dir := range []string{t.TempDir(), onlyNotes, placeholder, halfWritten, filepath.Join(t.TempDir(), "missing")} {
			if p, err := New(f.d).Apply(ctx, dir, false); err == nil || !strings.Contains(err.Error(), dir) {
				t.Errorf("%v %v", p, err)
			}
			c, err := db.ComponentBySlug(ctx, "web")
			must(t, err)
			u, err := db.UserByEmail(ctx, "a@example.org")
			must(t, err)
			if !c.Managed || !u.Managed || u.Disabled {
				t.Fatal("a failed mount changed the installation", c, u)
			}
		}
		// Saying so is different from saying nothing.
		if p := f.apply(nothing); len(p) != 2 {
			t.Fatal(p)
		}
	})
}

func TestChannelsWork(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		var got []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got = append(got, r.Header.Get("Authorization"))
			io.WriteString(w, `{"id":"x"}`)
		}))
		defer srv.Close()
		d := fixture(db, clk)
		people := paging.New(paging.Deps{Store: db, Box: d.Box, Clock: clk, Secrets: vault.New(db, d.Box, nil), PublicURL: d.PublicURL})
		me := domain.User{Email: "me@example.org", Name: "Me", Role: domain.RoleAdmin, PasswordHash: "x"}
		must(t, db.PutUser(ctx, &me))
		old, err := people.Channels().Create(ctx, domain.UserActor(me.ID), domain.Channel{UserID: me.ID, Name: "Phone", Kind: "ntfy", Enabled: true}, []byte(`{"topic":"old"}`))
		must(t, err)
		f := newFolder(t, d)
		f.apply(`users:
  - email: me@example.org
    role: admin
    channels:
      - {name: Phone, kind: ntfy, config: {server: "` + srv.URL + `", topic: pages, token: "${NTFY}"}}
      - {name: Tablet, kind: ntfy, config: {server: "` + srv.URL + `", topic: 1234}}
      - {name: Group, kind: telegram, enabled: false, config: {botToken: "${BOT}", chatId: -1001234567890}}
`)
		list, err := db.Channels(ctx, me.ID)
		must(t, err)
		if len(list) != 3 || list[0].ID != old.ID || list[0].Summary != "ntfy" {
			t.Fatal(list)
		}
		for _, ch := range list[:2] {
			if err := people.Channels().Test(ctx, ch.ID); err != nil {
				t.Errorf("a channel from a file can't page anyone: %v", err)
			}
		}
		if len(got) != 2 || got[0] != "Bearer secret-NTFY" {
			t.Fatal(got)
		}
		// A new secret key makes the sealed copy unreadable. The files still have it.
		f.d.Box, err = secretbox.New(strings.Repeat("b", 32))
		must(t, err)
		text, err := os.ReadFile(filepath.Join(f.dir, "firstline.yaml"))
		must(t, err)
		if p := f.apply(string(text)); len(p) != 3 {
			t.Fatal(p)
		}
		f.refuse("users: [{email: me@example.org, role: admin, channels: [{name: Chat, kind: telegram, config: {token: \"${X}\", chatId: 5}}]}]", "firstline.yaml:1:", "Chat", "botToken")
		f.refuse("users: [{email: me@example.org, role: admin, channels: [{name: Phone, kind: pushover, config: {token: a, user: b}}]}]", "firstline.yaml:1:", "Phone")
	})
}

func TestApprovalFromAChatIsAudited(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := newFolder(t, fixture(db, clk))
		var got []string
		for _, approve := range []string{"false", "true", "true", "false"} {
			f.apply(`users: [{email: me@example.org, role: admin, channels: [{name: Chat, kind: telegram, config: {botToken: "${BOT}", chatId: 5, approve: ` + approve + `}}]}]`)
			entries, err := db.Audit(t.Context(), 1<<60, 100)
			must(t, err)
			got = nil
			for _, e := range entries {
				if e.Action == "channel.approvals" && e.Actor == domain.System && e.ObjectName == "Chat" {
					got = append(got, string(e.Data))
				}
			}
		}
		if len(got) != 2 || !strings.Contains(got[0], "false") || !strings.Contains(got[1], "true") {
			t.Fatal("each change should be there once", got)
		}
	})
}

func TestMonitorsAndSourcesAreCheckedLikeTheConsoleDoes(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := newFolder(t, fixture(db, clk))
		f.apply("monitors: [{name: Names, kind: dns, intervalSeconds: 60, config: {hostname: example.org, resolver: 9.9.9.9}}]")
		list, err := db.Monitors(t.Context())
		must(t, err)
		// The probe looks up nothing, and so always fails, without a record type.
		if c := list[0].Config; c.RecordType != "A" || c.Resolver != "9.9.9.9:53" {
			t.Fatal(c)
		}
		for text, want := range map[string]string{
			"monitors: [{name: Site, kind: http, intervalSeconds: 60, config: {url: 'https://example.org', expectStatus: [2xx]}}]": "config.expectStatus",
			"monitors: [{name: Site, kind: http, intervalSeconds: 1, config: {url: 'https://example.org'}}]":                       "intervalSeconds",
			"monitors: [{name: Names, kind: dns, intervalSeconds: 60, config: {hostname: example.org, recordType: SRV}}]":          "config.recordType",
			"monitors: [{name: Port, kind: tcp, intervalSeconds: 60, config: {address: 'example.org:http'}}]":                      "config.address",
			"sources: [{name: Hook, kind: webhook, token: \"${T}\", config: {stat: state}}]":                                       "field paths",
		} {
			f.refuse(text, "firstline.yaml:1:", want)
		}
	})
}

func TestEditingAHeartbeatDoesntFireIt(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		f := newFolder(t, fixture(db, clk))
		sink := ingest.New(ingest.Deps{Store: db, Publisher: f.d.Publisher, Projector: noProjection{}, Settings: vault.New(db, nil, nil), Clock: clk, Log: slog.Default()})
		monitors := probes.New(probes.Deps{Store: db, Sink: sink, Publisher: f.d.Publisher, Clock: clk, Log: slog.Default()})
		text := "components: [{slug: nas, name: NAS}]\nmonitors: [{name: Backup, kind: heartbeat, intervalSeconds: 86400, failuresToFire: 1, token: \"${BACKUP}\"}]\n"
		f.apply(text)
		w := httptest.NewRecorder()
		monitors.Handler().ServeHTTP(w, httptest.NewRequest("POST", "/hb/secret-BACKUP", nil))
		if w.Code != 200 {
			t.Fatal(w.Code)
		}
		clk.Advance(time.Hour)
		f.apply(strings.ReplaceAll(text, "kind: heartbeat", "kind: heartbeat, component: nas"))
		state := func() domain.CheckState {
			_, err := monitors.Tick(ctx)
			must(t, err)
			list, err := db.Checks(ctx, store.CheckFilter{})
			must(t, err)
			return list[0].State
		}
		if got := state(); got != domain.CheckOK {
			t.Fatal("moving a daily backup to another component an hour after it ran made it overdue:", got)
		}
		clk.Advance(24 * time.Hour)
		if got := state(); got != domain.CheckFiring {
			t.Fatal("never came due", got)
		}
	})
}

type noProjection struct{}

func (noProjection) Recompute(context.Context, ...string) error { return nil }

func TestRenamingKeepsHistory(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		f := newFolder(t, fixture(db, clk))
		text := `sources: [{name: Home, kind: kuma, token: "${HOME_TOKEN}"}]
monitors: [{name: Backup, kind: heartbeat, intervalSeconds: 60, token: "${BACKUP}"}]
`
		f.apply(text)
		src, err := db.SourceByTokenHash(ctx, f.hash("HOME_TOKEN"))
		must(t, err)
		check := domain.Check{SourceID: src.ID, Name: "Disk", ExternalKey: "1", State: domain.CheckFiring}
		must(t, db.CreateCheck(ctx, &check))
		before, err := db.Monitors(ctx)
		must(t, err)
		p := f.apply(strings.NewReplacer("Home,", "House,", "Backup,", "Nightly backup,").Replace(text))
		if len(p) != 2 {
			t.Error(p)
		}
		after, err := db.Source(ctx, src.ID)
		must(t, err)
		kept, err := db.Check(ctx, check.ID)
		must(t, err)
		monitors, err := db.Monitors(ctx)
		must(t, err)
		own, err := db.Check(ctx, monitors[0].CheckID)
		must(t, err)
		if after.Name != "House" || kept.State != domain.CheckFiring || len(monitors) != 1 || monitors[0].ID != before[0].ID || monitors[0].Name != "Nightly backup" || own.Name != "Nightly backup" {
			t.Fatal(after, kept, monitors, own)
		}
	})
}

func TestChecksThatMadeIncidentsAreKept(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		f := newFolder(t, fixture(db, clk))
		text := `sources:
  - {name: Home, kind: kuma, token: "${HOME_TOKEN}"}
  - {name: Unused, kind: kuma, token: "${UNUSED}"}
monitors:
  - {name: Site, kind: http, intervalSeconds: 60, config: {url: "https://example.org"}}
  - {name: Spare, kind: http, intervalSeconds: 60, config: {url: "https://example.org"}}
`
		f.apply(text)
		src, err := db.SourceByTokenHash(ctx, f.hash("HOME_TOKEN"))
		must(t, err)
		check := domain.Check{SourceID: src.ID, Name: "Disk", ExternalKey: "1", State: domain.CheckFiring}
		must(t, db.CreateCheck(ctx, &check))
		monitors, err := db.Monitors(ctx)
		must(t, err)
		i := domain.Incident{Title: "Disk", Status: domain.IncidentInvestigating}
		must(t, db.CreateIncident(ctx, &i))
		for _, checkID := range []string{check.ID, monitors[0].CheckID} {
			must(t, db.JoinIncidentCheck(ctx, i.ID, checkID))
		}
		// Taken out, put back and taken out again ends the same way.
		for range 2 {
			f.apply(nothing)
			linked, err := db.IncidentChecks(ctx, i.ID)
			must(t, err)
			if len(linked) != 2 {
				t.Fatal("the incident forgot what caused it", linked)
			}
			sources, err := db.Sources(ctx)
			must(t, err)
			monitors, err = db.Monitors(ctx)
			must(t, err)
			for _, s := range sources {
				if s.Name == "Unused" || s.Name == "Home" && (s.Enabled || s.Managed) {
					t.Fatal(s)
				}
			}
			if len(monitors) != 1 || monitors[0].Enabled || monitors[0].Managed {
				t.Fatal(monitors)
			}
			c, err := db.Check(ctx, check.ID)
			must(t, err)
			if c.State != domain.CheckUnknown {
				t.Fatal("a source nobody listens to keeps its incident open", c)
			}
			if p := f.apply(nothing); len(p) != 0 {
				t.Fatal(p)
			}
			f.apply(text)
			src, err := db.Source(ctx, src.ID)
			must(t, err)
			if !src.Enabled || !src.Managed {
				t.Fatal(src)
			}
		}
	})
}

// An incident picks up a check at the moment the files drop it.
func TestHistoryMadeMeanwhileIsKept(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		f := newFolder(t, fixture(db, clk))
		f.apply(`components: [{slug: web, name: Web}]
monitors: [{name: Site, kind: http, intervalSeconds: 60, component: web, config: {url: "https://example.org"}}]
`)
		web, err := db.ComponentBySlug(ctx, "web")
		must(t, err)
		monitors, err := db.Monitors(ctx)
		must(t, err)
		f.write(nothing)
		done := make(chan error, 1)
		i := domain.Incident{Title: "Down", Status: domain.IncidentTriggered, Components: []domain.IncidentComponent{{ComponentID: web.ID, Impact: domain.ImpactOutage}}}
		must(t, db.Tx(ctx, func(ctx context.Context) error {
			if err := db.CreateIncident(ctx, &i); err != nil {
				return err
			}
			if err := db.JoinIncidentCheck(ctx, i.ID, monitors[0].CheckID); err != nil {
				return err
			}
			go func() { _, err := New(f.d).Apply(t.Context(), f.dir, false); done <- err }()
			time.Sleep(300 * time.Millisecond)
			return nil
		}))
		must(t, <-done)
		i, err = db.Incident(ctx, i.ID)
		must(t, err)
		checks, err := db.IncidentChecks(ctx, i.ID)
		must(t, err)
		if len(i.Components) != 1 || len(checks) != 1 {
			t.Fatal("the incident lost its record", i.Components, checks)
		}
	})
}

// An alert locks its source and then updates the component.
func TestApplyDoesntDeadlockWithAnAlert(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		f := newFolder(t, fixture(db, clk))
		f.apply("components: [{slug: web, name: Web}]\nsources: [{name: Home, kind: kuma, token: \"${HOME_TOKEN}\"}]\n")
		web, err := db.ComponentBySlug(ctx, "web")
		must(t, err)
		src, err := db.SourceByTokenHash(ctx, f.hash("HOME_TOKEN"))
		must(t, err)
		f.write("components: [{slug: web, name: Website}]\nsources: [{name: House, kind: kuma, token: \"${HOME_TOKEN}\"}]\n")
		done := make(chan error, 1)
		must(t, db.Tx(ctx, func(ctx context.Context) error {
			if _, err := db.LockSource(ctx, src.ID); err != nil {
				return err
			}
			go func() { _, err := New(f.d).Apply(t.Context(), f.dir, false); done <- err }()
			time.Sleep(300 * time.Millisecond)
			_, err := db.SetComponentStatus(ctx, web.ID, domain.StatusOutage, clk.Now())
			return err
		}))
		must(t, <-done)
	})
}

func TestRemovedUserStaysOut(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		f := newFolder(t, fixture(db, clk))
		text := "users: [{email: left@example.org, role: admin}]\n"
		f.apply(text)
		u, err := db.UserByEmail(ctx, "left@example.org")
		must(t, err)
		must(t, db.InsertSession(ctx, domain.Session{ID: "ses_1", UserID: u.ID, TokenHash: "hash", CreatedAt: clk.Now(), LastSeenAt: clk.Now(), ExpiresAt: clk.Now().Add(time.Hour)}))
		for range 2 {
			f.apply(nothing)
			u, err = db.UserByEmail(ctx, "left@example.org")
			must(t, err)
			if !u.Disabled || u.Managed {
				t.Fatal("someone taken out of the files can still sign in", u)
			}
			if _, err := db.SessionByHash(ctx, "hash"); !errors.Is(err, domain.ErrNotFound) {
				t.Fatal("their session comes back to life if they're ever enabled again", err)
			}
			f.apply(text)
		}
	})
}

func TestFilesNeverLockEveryAdminOut(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		f := newFolder(t, fixture(db, clk))
		me := domain.User{Email: "me@example.org", Name: "Me", Role: domain.RoleAdmin, PasswordHash: "x"}
		must(t, db.PutUser(ctx, &me))
		f.refuse("users: [{email: me@example.org, role: viewer}]", "no admin")
		// Nobody has ever signed in as this one, and nobody can.
		f.refuse("users: [{email: me@example.org, role: viewer}, {email: new@example.org, role: admin}]", "no admin")
		u, err := db.User(ctx, me.ID)
		must(t, err)
		if u.Role != domain.RoleAdmin || u.Managed {
			t.Fatal(u)
		}
		f.apply("users: [{email: me@example.org, role: admin}]")
		f.refuse("users: [{email: me@example.org, role: responder}]", "no admin")
		// Someone who has come in through single sign-on can take over, but not an
		// address that may have a typo in it.
		f.d.OIDCIssuer = "https://id.example.org"
		handover := "users: [{email: me@example.org, role: viewer}, {email: new@example.org, role: admin}]"
		f.refuse(handover, "no admin")
		f.apply("users: [{email: me@example.org, role: admin}, {email: new@example.org, role: admin}]")
		u, err = db.UserByEmail(ctx, "new@example.org")
		must(t, err)
		subject := "https://id.example.org#42"
		u.OIDCSubject = &subject
		must(t, db.PutUser(ctx, &u))
		f.apply(handover)
		// A file that made the only admin can't just drop them.
		f.refuse(nothing, "no admin")
		u, err = db.UserByEmail(ctx, "new@example.org")
		must(t, err)
		if u.Disabled {
			t.Fatal(u)
		}
	})
}

type lines struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lines) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }
func (l *lines) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(8 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal(what)
		}
	}
}

func TestWatchOutlivesBadFiles(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		log := &lines{}
		d := fixture(db, clk)
		d.Log = slog.New(slog.NewTextHandler(log, nil))
		f := newFolder(t, d).write("components: [{slug: web}]")
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- New(d).Watch(ctx, f.dir) }()
		named := func(slug, name string) func() bool {
			return func() bool { c, err := db.ComponentBySlug(t.Context(), slug); return err == nil && c.Name == name }
		}
		eventually(t, "the log doesn't say what's wrong with the files", func() bool { return strings.Contains(log.String(), "firstline.yaml:1") })
		time.Sleep(2100 * time.Millisecond)
		if n := strings.Count(log.String(), "firstline.yaml:1"); n != 1 {
			t.Errorf("logged the same mistake %d times", n)
		}
		f.write("components: [{slug: web, name: Web}, {slug: db, name: Database}]")
		eventually(t, "a bad file at the start ended the watching", named("db", "Database"))
		// An editor empties the file and then writes it again.
		for range 12 {
			f.write("components: [{slug: web, name: Web}] #" + time.Now().String())
			half := time.Now()
			time.Sleep(100 * time.Millisecond)
			if time.Since(half) > 500*time.Millisecond {
				break // this machine is too busy for what follows to mean anything
			}
			f.write("components: [{slug: web, name: Web}, {slug: db, name: Database}] #" + time.Now().String())
			time.Sleep(100 * time.Millisecond)
			if !named("db", "Database")() {
				t.Fatal("applied a file that was still being written")
			}
		}
		must(t, os.Remove(filepath.Join(f.dir, "firstline.yaml")))
		time.Sleep(2100 * time.Millisecond)
		if !named("db", "Database")() && !named("web", "Web")() {
			t.Fatal("an empty directory wiped the installation")
		}
		cancel()
		must(t, <-done)
	})
}

func TestMistakesAreNamed(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := newFolder(t, fixture(db, clk))
		f.refuse("components:\n  - slug: web\n    name: Web\n    position: first\n", "firstline.yaml:4:", "position")
		f.refuse("components:\n  - &web\n    slug: web\n    name: Web\n    criticl: true\n", "firstline.yaml:5:", "criticl")
		f.refuse("users: [{email: a@example.org, role: viewer}]\nescalationPolicies: [{slug: p, name: P, repeat: 5000, steps: [{waitMinutes: 1, targets: [{user: a@example.org}]}]}]", "firstline.yaml:2:", "10")
		f.d.Lookup = func(string) (string, bool) { return "", false }
		_, err := New(f.d).Apply(t.Context(), f.write("sources: [{name: Home, kind: kuma, token: \"${HOME_TOKEN}\"}, {name: Work, kind: kuma, token: \"${WORK_TOKEN}\"}]").dir, false)
		if err == nil || len(strings.Split(err.Error(), "\n")) != 2 {
			t.Fatalf("two unset variables are two problems: %v", err)
		}
	})
}

func (f folder) hash(name string) string { return id.Hash("secret-" + name) }

func TestProfileOwnership(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := newFolder(t, fixture(db, clk))
		const minimal = "users: [{email: ada@example.org, role: viewer}]"
		read := func() domain.User {
			u, err := db.UserByEmail(t.Context(), "ada@example.org")
			must(t, err)
			return u
		}
		f.apply(minimal)
		u := read()
		u.Name, u.Timezone = "Ada", "Europe/London"
		u.Hours = []domain.HoursWindow{{Days: []int{1}, Start: "09:00", End: "18:00"}}
		must(t, db.PutUser(t.Context(), &u))
		if plan := f.apply(minimal); len(plan) != 0 {
			t.Fatal(plan)
		}
		if v := read(); v.Name != "Ada" || v.Timezone != u.Timezone || len(v.Hours) != 1 {
			t.Fatal(v)
		}
		f.apply("users: [{email: ada@example.org, role: viewer, name: A, timezone: UTC, hours: []}]")
		v := read()
		if !v.ManagedFields.Name || !v.ManagedFields.Timezone || !v.ManagedFields.Hours || len(v.Hours) != 0 || v.Name != "A" || v.Timezone != "UTC" {
			t.Fatal(v)
		}
		f.apply(minimal)
		if v := read(); v.ManagedFields != (domain.ManagedFields{}) || v.Name != "A" {
			t.Fatal(v)
		}
	})
}

func TestWatchChecksForDriftAndReportsOnce(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		d := fixture(db, clk)
		log := &lines{}
		d.Log = slog.New(slog.NewTextHandler(log, nil))
		const good = "components: [{slug: web, name: Web}]"
		f := newFolder(t, d).write(good)
		s := New(d)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		s.Load(ctx, f.dir)
		ticks := make(chan time.Time)
		done := make(chan error, 1)
		go func() { done <- s.watch(ctx, f.dir, ticks) }()
		poll := func(n int) {
			for range n {
				ticks <- clk.Advance(time.Second)
			}
		}
		poll(65)
		c, err := db.ComponentBySlug(ctx, "web")
		must(t, err)
		if !c.UpdatedAt.Equal(storetest.Start) || strings.Count(log.String(), "Applied configuration") != 1 {
			t.Fatal(log.String(), c)
		}
		c.Name = "Elsewhere"
		must(t, db.PutComponent(ctx, &c))
		poll(31)
		c, err = db.ComponentBySlug(ctx, "web")
		must(t, err)
		if c.Name != "Web" || strings.Count(log.String(), "Applied configuration") != 2 {
			t.Fatal(log.String(), c)
		}
		f.write("components: [{slug: web}]")
		poll(64)
		if !strings.Contains(s.Problem(), "firstline.yaml:1") || strings.Count(log.String(), "Could not apply") != 1 {
			t.Fatal(s.Problem(), log.String())
		}
		f.write(good)
		poll(4)
		cancel()
		must(t, <-done)
		if s.Problem() != "" || strings.Count(log.String(), "Applied configuration") != 2 {
			t.Fatal(s.Problem(), log.String())
		}
	})
}

func TestComponentPolicyAndPublicWords(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		f := newFolder(t, fixture(db, clk))
		const input = `components: [{slug: web, name: Web, escalationPolicy: main}]
users: [{email: a@example.org, role: admin}]
escalationPolicies: [{slug: main, name: Main, repeat: 1, steps: [{waitMinutes: 5, targets: [{user: a@example.org}]}]}]
settings:
  statusPage:
    neverSay: ["Private Product"]
`
		f.apply(input)
		if plan := f.apply(input); len(plan) != 0 {
			t.Fatal(plan)
		}
		f.refuse(strings.Replace(input, "escalationPolicy: main", "escalationPolicy: missing", 1), "missing")
		cs, err := db.Components(ctx)
		must(t, err)
		ps, err := db.EscalationPolicies(ctx)
		must(t, err)
		if len(cs) != 1 || len(ps) != 1 || cs[0].EscalationPolicyID == nil || *cs[0].EscalationPolicyID != ps[0].ID {
			t.Fatal(cs, ps)
		}
		cfg, err := vault.New(db, nil, nil).Settings(ctx)
		must(t, err)
		if strings.Join(cfg.StatusPage.NeverSay, ",") != "Private Product" {
			t.Fatal(cfg)
		}
		if sections, err := db.ManagedSettings(ctx); err != nil || strings.Join(sections, ",") != "statusPage" {
			t.Fatal(sections, err)
		}
		other := domain.Component{Slug: "other", Name: "Other", EscalationPolicyID: &ps[0].ID}
		must(t, db.PutComponent(ctx, &other))
		const clear = "components: [{slug: web, name: Web}]\nusers: [{email: a@example.org, role: admin}]\n"
		f.refuse(clear, "Other")
		other.EscalationPolicyID = nil
		must(t, db.PutComponent(ctx, &other))
		f.apply(clear)
		ps, err = db.EscalationPolicies(ctx)
		must(t, err)
		if len(ps) != 0 {
			t.Fatal(ps)
		}
	})
}

// A component with history goes back to the console when it leaves the files. Its policy
// can leave with it, because nobody could change the component before this apply is done.
func TestReleasedComponentLetsItsPolicyGo(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		f := newFolder(t, fixture(db, clk))
		const people = "users: [{email: a@example.org, role: admin}]\n"
		const policies = "escalationPolicies: [{slug: main, name: Main, repeat: 1, steps: [{waitMinutes: 5, targets: [{user: a@example.org}]}]}]\n"
		f.apply("components: [{slug: web, name: Web, escalationPolicy: main}]\n" + people + policies)
		web, err := db.ComponentBySlug(ctx, "web")
		must(t, err)
		must(t, db.CreateIncident(ctx, &domain.Incident{Title: "Web is down", Status: domain.IncidentResolved, Components: []domain.IncidentComponent{{ComponentID: web.ID, AddedAt: clk.Now()}}}))
		f.apply("components: []\n" + people + policies)
		kept, err := db.Component(ctx, web.ID)
		must(t, err)
		if kept.Managed || kept.EscalationPolicyID == nil {
			t.Fatal("the policy is still there, so the component keeps it", kept)
		}
		f.refuse("components: []\n"+people, "Web")

		f.apply("components: [{slug: web, name: Web, escalationPolicy: main}]\n" + people + policies)
		f.apply("components: []\n" + people)
		kept, err = db.Component(ctx, web.ID)
		must(t, err)
		if kept.Managed || kept.EscalationPolicyID != nil {
			t.Fatal(kept)
		}
	})
}

func TestPublicNamesKeepWordsPrivate(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		f := newFolder(t, fixture(db, clk))
		const private = "settings: {statusPage: {neverSay: [Atlas]}}\n"
		refuse := func(files string) {
			t.Helper()
			f.refuse(private+files, "Atlas")
			must(t, db.PutSetting(ctx, "statusPage", map[string]any{"neverSay": []string{"Atlas"}}, false))
			f.refuse(files, "Atlas")
		}
		refuse("components: [{slug: web, name: Atlas web, public: true}]\n")
		refuse("components: [{slug: web, name: Web, description: On atlas, public: true}]\n")
		refuse("groups: [{slug: x, name: Atlas}]\ncomponents: [{slug: web, name: Web, group: x, public: true}]\n")

		f.apply("groups: [{slug: x, name: Atlas}]\ncomponents: [{slug: web, name: Atlas web, group: x}]\n")
		f.apply("groups: [{slug: x, name: Media}]\ncomponents: [{slug: web, name: Web, group: x}]\n")
		groups, err := db.Groups(ctx)
		must(t, err)
		must(t, db.PutComponent(ctx, &domain.Component{Slug: "photos", Name: "Photos", Public: true, GroupID: &groups[0].ID}))
		refuse("groups: [{slug: x, name: Atlas}]\ncomponents: []\n")

		// What people can read already doesn't stop the files from working.
		must(t, db.PutSetting(ctx, "statusPage", map[string]any{"neverSay": []string{"Media"}}, false))
		f.apply("groups: [{slug: x, name: Media}]\ncomponents: [{slug: mail, name: Mail, group: x, public: true}]\n")
	})
}

func TestRepositoryFiles(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		d := fixture(db, clk)
		d.Lookup = func(key string) (string, bool) { return "private-value", key == "TOKEN" }
		f := newFolder(t, d)
		const body = `repositories:
  - name: deploy
    branch: main
    url: https://git.example.invalid/team/app
    description: '${TOKEN}'
    credential: {token: '${TOKEN}'}
    hidden: ["private/*"]
    changes: {branch: stable, workflow: apply.yml, paths: ["apps/*.yaml"], token: '${TOKEN}'}
`
		f.apply(body)
		if p := f.apply(body); len(p) != 0 {
			t.Fatal(p)
		}
		rows, err := db.Repositories(t.Context())
		must(t, err)
		if len(rows) != 1 || !rows[0].Managed || rows[0].Description != "${TOKEN}" || strings.Contains(rows[0].CredentialEnc, "private-value") {
			t.Fatal(rows)
		}
		token, err := d.Box.Open(rows[0].ID, rows[0].TokenEnc)
		must(t, err)
		if token != "private-value" || rows[0].Changes == nil || rows[0].Changes.Branch != "stable" {
			t.Fatal("missing workflow settings")
		}
		var c struct{ Token string }
		must(t, d.Box.OpenJSON(rows[0].ID, rows[0].CredentialEnc, &c))
		if c.Token != "private-value" {
			t.Fatal("token wasn't expanded")
		}
		const public = "repositories: [{name: deploy, branch: main, url: https://git.example.invalid/team/app"
		f.refuse(public+"}]", "firstline.yaml:1:", "deploy", "public: true")
		f.refuse(public+", public: true, credential: {token: '${TOKEN}'}}]", "public")
		f.apply(public + ", public: true}]")
		if p := f.apply(public + ", public: true}]"); len(p) != 0 {
			t.Fatal(p)
		}
		rows, err = db.Repositories(t.Context())
		must(t, err)
		if len(rows) != 1 || !rows[0].Public || rows[0].CredentialEnc != "" {
			t.Fatal(rows)
		}
		f.apply(nothing)
		rows, err = db.Repositories(t.Context())
		must(t, err)
		if len(rows) != 0 {
			t.Fatal(rows)
		}
	})
}

func TestGitHubFiles(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	must(t, err)
	raw := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		d := fixture(db, clk)
		d.Lookup = func(name string) (string, bool) { return raw, name == "KEY" }
		f := newFolder(t, d)
		const repos = `repositories:
  - name: deploy
    url: https://github.com/team/deploy.git
    branch: main
    credential: {githubApp: true}
    changes: {githubApp: true, branch: main, paths: ["*.yaml"], workflow: apply.yml}
`
		const app = "githubApp: {id: 42, privateKey: '${KEY}', installation: 7}\n"
		f.apply(repos)
		version := func() string {
			rows, err := db.Repositories(t.Context())
			must(t, err)
			if len(rows) != 1 || !rows[0].GitHubApp || !rows[0].Changes.GitHubApp {
				t.Fatal("lost GitHub reference")
			}
			return store.RepositoryVersion(rows...)
		}
		before := version()
		f.apply(app + repos)
		after := version()
		if before == after || len(f.apply(app+repos)) != 0 || version() != after {
			t.Fatal("incorrect approval version")
		}
		saved, err := db.GitHubApp(t.Context())
		must(t, err)
		opened, err := d.Box.Open("github-app", saved.KeyEnc)
		must(t, err)
		if opened != raw || !saved.Managed || saved.Installation != 7 {
			t.Fatal("incorrect app")
		}
		f.apply(strings.Replace(app, "42", "43", 1) + repos)
		if version() == after {
			t.Fatal("app replacement kept approvals")
		}
		f.apply(repos)
		saved, err = db.GitHubApp(t.Context())
		must(t, err)
		if saved.KeyEnc != "" || saved.ID != 0 {
			t.Fatal("app not removed")
		}
	})
}
