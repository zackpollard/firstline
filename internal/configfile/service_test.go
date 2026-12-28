package configfile

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/bus"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/ingest"
	probes "github.com/zackpollard/firstline/internal/monitor"
	"github.com/zackpollard/firstline/internal/paging"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func fixture(db *store.Store, clk clock.Clock) Deps {
	box, _ := secretbox.New(strings.Repeat("a", 32))
	u, _ := url.Parse("https://example.org")
	return Deps{Store: db, Clock: clk, Publisher: bus.New(db, slog.Default()), PublicURL: u, Box: box, Lookup: func(name string) (string, bool) { return "secret-" + name, true },
		ValidateMonitor: probes.Validate, ValidateSource: ingest.ValidateSource, ValidateChannel: paging.ValidateChannel}
}

// emptied is a directory that says the files define nothing any more.
func emptied(t *testing.T) string { return newFolder(t, Deps{}).write(nothing).dir }

func TestExample(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		dir := t.TempDir()
		must(t, os.Mkdir(filepath.Join(dir, "runbooks"), 0700))
		doc, err := os.ReadFile("../../docs/config-files.md")
		must(t, err)
		for fence, name := range map[string]string{"yaml": "firstline.yaml", "markdown": "runbooks/photos.md"} {
			_, after, ok := strings.Cut(string(doc), "```"+fence+"\n")
			if !ok {
				t.Fatal(name)
			}
			body, _, _ := strings.Cut(after, "```")
			must(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0600))
		}
		must(t, db.CreateRunner(ctx, &domain.Runner{Name: "edge"}))
		d := fixture(db, clk)
		p, err := New(d).Apply(ctx, dir, true)
		must(t, err)
		if len(p) < 15 || strings.Contains(strings.Join(p, " "), "secret-") {
			t.Fatal(p)
		}
		if rows, _ := db.Components(ctx); len(rows) != 0 {
			t.Fatal(rows)
		}
		real, err := New(d).Apply(ctx, dir, false)
		must(t, err)
		if strings.Join(real, "\n") != strings.Join(p, "\n") {
			t.Fatal(real, p)
		}
		clk.Advance(time.Hour)
		again, err := New(d).Apply(ctx, dir, false)
		must(t, err)
		if len(again) != 0 {
			t.Fatal(again)
		}
		photos, err := db.ComponentBySlug(ctx, "photos")
		must(t, err)
		storage, err := db.ComponentBySlug(ctx, "storage")
		must(t, err)
		if len(photos.DependsOn) != 1 || photos.DependsOn[0] != storage.ID || storage.RunnerID == nil || !photos.Managed {
			t.Fatal(photos)
		}
		src, err := db.SourceByTokenHash(ctx, id.Hash("secret-INGEST_TOKEN"))
		must(t, err)
		rules, err := db.CheckRules(ctx)
		must(t, err)
		if len(rules) != 1 || *rules[0].SourceID != src.ID || *rules[0].ComponentID != storage.ID {
			t.Fatal(rules)
		}
		users, err := db.Users(ctx)
		must(t, err)
		ch, err := db.Channels(ctx, users[0].ID)
		must(t, err)
		plain, err := d.Box.Open("channel/"+ch[0].ID, ch[0].ConfigEnc)
		must(t, err)
		if !strings.Contains(plain, "secret-NTFY_TOKEN") || strings.Contains(ch[0].ConfigEnc, "secret-") {
			t.Fatal("channel sealing")
		}
		book, err := db.RunbookBySlug(ctx, "photos-recovery")
		must(t, err)
		if !strings.Contains(book.Body, "free space") {
			t.Fatal(book)
		}
		monitors, err := db.Monitors(ctx)
		must(t, err)
		if len(monitors) != 6 {
			t.Fatal(monitors)
		}
		_, err = db.SetComponentStatus(ctx, storage.ID, domain.StatusOutage, clk.Now())
		must(t, err)
		p, err = New(d).Apply(ctx, emptied(t), false)
		must(t, err)
		if !strings.Contains(strings.Join(p, " "), "with history") {
			t.Fatal(p)
		}
		storage, err = db.Component(ctx, storage.ID)
		must(t, err)
		if storage.Managed {
			t.Fatal(storage)
		}
		if _, err = db.Component(ctx, photos.ID); !errors.Is(err, domain.ErrNotFound) {
			t.Fatal(err)
		}
		u, err := db.User(ctx, users[0].ID)
		must(t, err)
		if !u.Disabled || u.Managed {
			t.Fatal(u)
		}
		if checks, _ := db.Checks(ctx, store.CheckFilter{}); len(checks) != 0 {
			t.Fatal(checks)
		}
		p, err = New(d).Apply(ctx, emptied(t), false)
		must(t, err)
		if len(p) != 0 {
			t.Fatal(p)
		}
	})
}

type failingProjection struct{}

func (failingProjection) Recompute(context.Context, ...string) error {
	return errors.New("projection failed")
}

func TestAdoptionAndRollback(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		dir := t.TempDir()
		c := domain.Component{Slug: "db", Name: "Old"}
		must(t, db.PutComponent(ctx, &c))
		must(t, os.WriteFile(filepath.Join(dir, "one.yml"), []byte("components:\n  - slug: db\n    name: New\n    group: data\n"), 0600))
		must(t, os.WriteFile(filepath.Join(dir, "two.yaml"), []byte("groups: [{slug: data, name: Data}]"), 0600))
		d := fixture(db, clk)
		d.Projector = failingProjection{}
		if _, err := New(d).Apply(ctx, dir, false); err == nil {
			t.Fatal("expected rollback")
		}
		before, err := db.Component(ctx, c.ID)
		must(t, err)
		if before.Managed || before.Name != "Old" {
			t.Fatal(before)
		}
		d.Projector = nil
		p, err := New(d).Apply(ctx, dir, false)
		must(t, err)
		if !strings.Contains(strings.Join(p, " "), "Adopt component db") {
			t.Fatal(p)
		}
		_, err = New(d).Apply(ctx, emptied(t), false)
		must(t, err)
		after, err := db.Component(ctx, c.ID)
		must(t, err)
		if after.Managed || after.Name != "New" {
			t.Fatal(after)
		}
	})
}

func TestErrors(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		dir := t.TempDir()
		must(t, os.WriteFile(filepath.Join(dir, "bad.yaml"), []byte(`components:
  - slug: first
    name: First
    dependsOn: [second, missing]
    extra: true
    other: 1
  - slug: second
    name: Second
    dependsOn: [first]
  - slug: second
    name: Duplicate
    dependsOn: [first]
checkRules: [{source: nowhere}]
settings:
  paging: {typo: true}
`), 0600))
		must(t, os.WriteFile(filepath.Join(dir, "bad.yml"), []byte("users: [{email: bad, role: bad}]"), 0600))
		_, err := New(fixture(db, clk)).Apply(t.Context(), dir, false)
		if err == nil {
			t.Fatal("accepted invalid file")
		}
		for _, want := range []string{"bad.yaml:5:", "bad.yaml:6:", "bad.yml:1:", "Duplicate slug", "Unknown component", "Unknown source", "cycle", "typo", "role"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("missing %s in %v", want, err)
			}
		}
		if rows, _ := db.Components(t.Context()); len(rows) != 0 {
			t.Fatal(rows)
		}
	})
}

func TestWebSetting(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		dir := t.TempDir()
		must(t, os.WriteFile(filepath.Join(dir, "settings.yaml"), []byte("settings:\n  responder: {web: false}\n"), 0600))
		_, err := New(fixture(db, clk)).Apply(t.Context(), dir, false)
		must(t, err)
		raw, managed, err := db.Setting(t.Context(), "responder")
		must(t, err)
		if !managed || !strings.Contains(string(raw), `"web":false`) {
			t.Errorf("web setting: %s", raw)
		}
	})
}

func TestManagedUpdates(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		d := fixture(db, clk)
		dir := t.TempDir()
		file := filepath.Join(dir, "objects.yaml")
		raw := `components:
  - slug: site
    name: Site
sources:
  - name: Alerts
    kind: grafana
    token: "${SOURCE}"
monitors:
  - name: Backup
    kind: heartbeat
    component: site
    token: "${BACKUP}"
    intervalSeconds: 90
users:
  - email: me@example.org
    role: admin
    channels:
      - name: chat
        kind: telegram
        config: {botToken: "${TELEGRAM}", chatId: 5}
settings:
  statusPage: {title: New}
`
		must(t, os.WriteFile(file, []byte(raw), 0600))
		must(t, db.PutSetting(ctx, "statusPage", map[string]string{"title": "Old"}, false))
		u := domain.User{Email: "me@example.org", PasswordHash: "retained", Role: domain.RoleViewer}
		must(t, db.PutUser(ctx, &u))
		_, err := New(d).Apply(ctx, dir, false)
		must(t, err)
		src, err := db.SourceByTokenHash(ctx, id.Hash("secret-SOURCE"))
		must(t, err)
		check := domain.Check{SourceID: src.ID, Name: "Firing", ExternalKey: "one", State: domain.CheckFiring}
		must(t, db.CreateCheck(ctx, &check))
		monitors, err := db.Monitors(ctx)
		must(t, err)
		mc, err := db.Check(ctx, monitors[0].CheckID)
		must(t, err)
		mc.State = domain.CheckFiring
		must(t, db.ObserveCheck(ctx, &mc))
		old, err := db.Channels(ctx, u.ID)
		must(t, err)
		raw = strings.ReplaceAll(raw, "    token:", "    enabled: false\n    token:")
		must(t, os.WriteFile(file, []byte(raw), 0600))
		d.Lookup = func(name string) (string, bool) { return "rotated-" + name, true }
		plan, err := New(d).Apply(ctx, dir, false)
		must(t, err)
		if len(plan) != 3 {
			t.Fatal(plan)
		}
		for _, key := range []string{check.ID, mc.ID} {
			c, err := db.Check(ctx, key)
			must(t, err)
			if c.State != domain.CheckUnknown {
				t.Fatal(c)
			}
		}
		if _, err := db.SourceByTokenHash(ctx, id.Hash("secret-SOURCE")); !errors.Is(err, domain.ErrNotFound) {
			t.Fatal(err)
		}
		ch, err := db.Channels(ctx, u.ID)
		must(t, err)
		if ch[0].ID != old[0].ID || ch[0].ConfigEnc == old[0].ConfigEnc {
			t.Fatal("channel identity or rotation")
		}
		d.Lookup = nil
		if _, err := New(d).Apply(ctx, dir, false); err == nil || !strings.Contains(err.Error(), "TELEGRAM") {
			t.Fatal(err)
		}
		_, err = New(d).Apply(ctx, emptied(t), false)
		must(t, err)
		after, err := db.User(ctx, u.ID)
		must(t, err)
		if after.PasswordHash != "retained" || after.Managed || after.Disabled {
			t.Fatal("console identity changed")
		}
		val, managed, err := db.Setting(ctx, "statusPage")
		must(t, err)
		if val == nil || managed {
			t.Fatal("adopted settings removed")
		}
	})
}

type watcherEvents struct {
	db      *store.Store
	changes chan struct{}
}

func (w watcherEvents) Publish(ctx context.Context, kind, incident, key string, data any) error {
	if kind == "components.changed" {
		w.db.AfterCommit(ctx, func() { w.changes <- struct{}{} })
	}
	return nil
}

func TestWatch(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		dir := t.TempDir()
		name := filepath.Join(dir, "group.yml")
		write := func(title string) {
			must(t, os.WriteFile(name, []byte("groups: [{slug: apps, name: "+title+"}]"), 0600))
		}
		write("Original")
		d := fixture(db, clk)
		events := make(chan struct{}, 2)
		d.Publisher = watcherEvents{db, events}
		done := make(chan error, 1)
		go func() { done <- New(d).Watch(ctx, dir) }()
		for _, title := range []string{"Original", "Modified"} {
			if title == "Modified" {
				write(title)
			}
			select {
			case <-events:
				rows, err := db.Groups(ctx)
				must(t, err)
				if len(rows) != 1 || rows[0].Name != title {
					t.Fatal(rows)
				}
			case err := <-done:
				t.Fatal(err)
			case <-time.After(5 * time.Second):
				t.Fatal("watch did not apply changes")
			}
		}
		cancel()
		must(t, <-done)
	})
}
