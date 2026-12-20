package publish

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/zackpollard/firstline/internal/api"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/vault"
)

var _ api.PublishService = (*Service)(nil)

type render func(context.Context) (fs.FS, error)

func (r render) Render(ctx context.Context) (fs.FS, error) { return r(ctx) }
func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestPublishCursor(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		dir := filepath.Join(t.TempDir(), "site")
		cfg := domain.PublishSettings{Targets: []domain.PublishTarget{{ID: "site", Enabled: true, Kind: "directory", Path: dir}, {ID: "disabled", Kind: "directory"}}}
		must(t, db.PutSetting(ctx, "publish", cfg, false))
		calls := 0
		fail := false
		d := Deps{Store: db, Clock: clk, Settings: vault.New(db, nil, nil), Renderer: render(func(ctx context.Context) (fs.FS, error) {
			calls++
			if calls == 1 {
				if err := db.AppendEvent(ctx, domain.Event{Type: "incident.other"}); err != nil {
					return nil, err
				}
			}
			if fail {
				return nil, errors.New("private error")
			}
			return fstest.MapFS{"index.html": {Data: []byte("ok")}}, nil
		})}
		tick := func() { t.Helper(); _, err := New(d).Tick(ctx); must(t, err) }
		tick()
		cur, ok, err := db.Cursor(ctx, "publish:site")
		must(t, err)
		if !ok || cur.Seq != 0 || cur.LastError != "" {
			t.Fatal(cur)
		}
		clk.Advance(9 * time.Second)
		tick()
		if calls != 1 {
			t.Fatal(calls)
		}
		clk.Advance(time.Second)
		tick()
		if calls != 2 {
			t.Fatal("missed change during render")
		}
		clk.Advance(time.Minute)
		must(t, db.AppendEvent(ctx, domain.Event{Type: core.EventPageChanged}))
		tick()
		if calls != 2 {
			t.Fatal("unrelated event caused a publish")
		}
		for _, event := range []string{core.EventIncidentOpened, core.EventUpdatePosted, core.EventComponentStatus, core.EventComponentsChanged, core.EventMaintenance, core.EventSettingsChanged} {
			clk.Advance(10 * time.Second)
			must(t, db.AppendEvent(ctx, domain.Event{Type: event}))
			must(t, db.AppendEvent(ctx, domain.Event{Type: core.EventCheckChanged}))
			tick()
			latest, err := db.LastEventSeq(ctx)
			must(t, err)
			cur, _, err = db.Cursor(ctx, "publish:site")
			must(t, err)
			if cur.Seq != latest {
				t.Fatal(event, cur)
			}
		}
		fail = true
		clk.Advance(10 * time.Second)
		must(t, New(d).PublishNow(ctx))
		tick()
		failed, _, err := db.Cursor(ctx, "publish:site")
		must(t, err)
		if failed.Seq != cur.Seq || failed.LastError == "" || failed.AttemptedAt == nil || !failed.AttemptedAt.Equal(clk.Now()) {
			t.Fatal(failed)
		}
		fail = false
		before := calls
		clk.Advance(59 * time.Second)
		tick()
		if calls != before {
			t.Fatal("retried early")
		}
		clk.Advance(time.Second)
		tick()
		status, err := New(d).Status(ctx)
		must(t, err)
		if calls != before+1 || status[0].LastError != "" || status[0].LastSuccess == nil || status[1].LastAttempt != nil {
			t.Fatal(status)
		}
		clk.Advance(time.Minute)
		cur, _, err = db.Cursor(ctx, "publish:site")
		must(t, err)
		claimed, err := db.ClaimPublish(ctx, "publish:site", cur, true, clk.Now())
		must(t, err)
		if !claimed {
			t.Fatal("claim")
		}
		tick()
		clk.Advance(time.Minute)
		tick()
		if calls != before+2 {
			t.Fatal("failed to reclaim interrupted upload")
		}
		refresh := clk.Now().Add(15 * time.Minute)
		clk.Set(refresh.Add(-time.Millisecond))
		due, err := New(d).Tick(ctx)
		must(t, err)
		if !due.Equal(refresh) || calls != before+2 {
			t.Fatal(due, calls)
		}
		clk.Set(refresh)
		tick()
		tick()
		if calls != before+3 {
			t.Fatal("idle refresh count", calls)
		}
	})
}

func TestDirectory(t *testing.T) {
	for _, shared := range []bool{false, true} {
		dir := t.TempDir()
		ctx := t.Context()
		if shared {
			must(t, os.WriteFile(filepath.Join(dir, "keep"), []byte("unrelated"), 0600))
		}
		files := snapshot{"index.html": []byte("one"), "feed.xml": []byte("same"), "old/index.html": []byte("stale")}
		must(t, directory(ctx, dir, files))
		info, err := os.Stat(filepath.Join(dir, "feed.xml"))
		must(t, err)
		delete(files, "old/index.html")
		files["index.html"] = []byte("two")
		must(t, directory(ctx, dir, files))
		after, err := os.Stat(filepath.Join(dir, "feed.xml"))
		must(t, err)
		if !os.SameFile(info, after) {
			t.Fatal("rewrote identical file")
		}
		if _, err := os.Stat(filepath.Join(dir, "old/index.html")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(dir, "index.html"))
		must(t, err)
		if string(data) != "two" {
			t.Fatal(string(data))
		}
		if shared {
			data, err = os.ReadFile(filepath.Join(dir, "keep"))
			must(t, err)
			if string(data) != "unrelated" {
				t.Fatal(data)
			}
		}
		must(t, os.WriteFile(filepath.Join(dir, manifestName), []byte(`{"../other":""}`), 0600))
		if err := directory(ctx, dir, files); err == nil {
			t.Fatal("accepted unsafe path")
		}
	}
}

func TestDirectoryInterrupted(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	must(t, os.Symlink(outside, filepath.Join(dir, "external")))
	must(t, os.WriteFile(filepath.Join(dir, "stale"), []byte("partial"), 0600))
	must(t, os.WriteFile(filepath.Join(dir, manifestName), manifest{"stale": "", "index.html": ""}.bytes(), 0600))
	files := snapshot{"index.html": []byte("new")}
	must(t, directory(t.Context(), dir, files))
	if _, err := os.Stat(filepath.Join(dir, "stale")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err := directory(t.Context(), dir, snapshot{"external/escape": []byte("bad")}); err == nil {
		t.Fatal("followed symlink")
	}
	if _, err := os.Stat(filepath.Join(outside, "escape")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestIndependentTargets(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		cfg := domain.PublishSettings{Targets: []domain.PublishTarget{
			{ID: "missing", Enabled: true, Kind: "github", Repository: "team/repo"},
			{ID: "local", Enabled: true, Kind: "directory", Path: t.TempDir()},
		}}
		must(t, db.PutSetting(ctx, "publish", cfg, false))
		d := Deps{Store: db, Clock: clk, Settings: vault.New(db, nil, nil), Renderer: render(func(context.Context) (fs.FS, error) {
			return fstest.MapFS{"index.html": {Data: []byte("ok")}}, nil
		})}
		s := New(d)
		_, err := s.Tick(ctx)
		must(t, err)
		status, err := s.Status(ctx)
		must(t, err)
		if status[0].LastSuccess != nil || status[0].LastError == "" || status[1].LastSuccess == nil {
			t.Fatal(status)
		}
		clk.Advance(time.Second)
		must(t, s.PublishNow(ctx))
		due, err := New(d).Tick(ctx)
		must(t, err)
		if !due.Equal(clk.Now().Add(9 * time.Second)) {
			t.Fatal(due)
		}
		clk.Set(due)
		_, err = New(d).Tick(ctx)
		must(t, err)
		status, err = s.Status(ctx)
		must(t, err)
		if !status[1].LastSuccess.Equal(clk.Now()) || status[0].LastAttempt.Equal(clk.Now()) {
			t.Fatal(status)
		}
	})
}
