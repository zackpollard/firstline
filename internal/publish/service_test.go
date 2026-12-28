package publish

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/zackpollard/firstline/internal/api"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/integration"
	_ "github.com/zackpollard/firstline/internal/providers"
	"github.com/zackpollard/firstline/internal/publish/targets"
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
		for _, event := range []string{core.EventIncidentOpened, core.EventIncidentMerged, core.EventUpdatePosted, core.EventComponentStatus, core.EventComponentsChanged, core.EventMaintenance, core.EventSettingsChanged} {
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

type roundTrip func(*http.Request) (*http.Response, error)

func (r roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return r(req) }

type everySecret struct{ core.Secrets }

func (everySecret) Secret(_ context.Context, name string) (string, error) {
	return "value of " + name, nil
}

func TestGeneratedSecretsStayHere(t *testing.T) {
	sent := 0
	s := New(Deps{Secrets: everySecret{}, Renderer: render(func(context.Context) (fs.FS, error) {
		return fstest.MapFS{"index.html": {Data: []byte("ok")}}, nil
	})})
	s.client.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
		sent++
		return nil, errors.New("offline")
	})
	for _, name := range core.GeneratedSecrets {
		if err := s.upload(t.Context(), domain.PublishTarget{Kind: "github", Repository: "team/pages", SecretName: name}); err == nil || sent != 0 {
			t.Errorf("%s was sent to GitHub: %v", name, err)
		}
	}
}

// init adds a target that repeats its credential when it fails.
func init() {
	targets.Register(targets.Definition{
		Info: integration.Info{
			Kind: "talkative", Name: "Talkative", Description: "Only for tests.", Docs: "docs/integrations.md",
			Fields:       []integration.Field{integration.Optional("secretName", "Stored secret", "text")},
			Capabilities: []integration.Capability{{Name: "credential"}},
			Display:      integration.Display{Credential: &integration.Credential{Label: "Key", Fields: []integration.Field{integration.Required("key", "Key", "secret")}}},
		},
		Upload: func(_ context.Context, _ integration.Runtime, _ targets.Target, _ targets.Files, secret string) error {
			return errors.New("couldn't sign in with " + secret)
		},
		Example:       func(string) targets.Target { return targets.Target{} },
		ExampleSecret: "private-value",
	})
}

func TestCredentialsStayOutOfProblems(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		must(t, db.PutSetting(ctx, "publish", domain.PublishSettings{Targets: []domain.PublishTarget{{ID: "site", Enabled: true, Kind: "talkative", SecretName: "page"}}}, false))
		var log strings.Builder
		s := New(Deps{
			Store: db, Clock: clk, Settings: vault.New(db, nil, nil), Secrets: everySecret{}, Log: slog.New(slog.NewTextHandler(&log, nil)),
			Renderer: render(func(context.Context) (fs.FS, error) {
				return fstest.MapFS{"index.html": {Data: []byte("ok")}}, nil
			}),
		})
		_, err := s.Tick(ctx)
		must(t, err)
		status, err := s.Status(ctx)
		must(t, err)
		if !strings.Contains(status[0].LastError, "contains a credential") || strings.Contains(status[0].LastError+log.String(), "value of page") {
			t.Fatal(status[0].LastError, log.String())
		}
	})
}

func TestUnknownTargetLeavesTheOthersAlone(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		must(t, db.PutSetting(ctx, "publish", domain.PublishSettings{Targets: []domain.PublishTarget{
			{ID: "old", Enabled: true, Kind: "gone"},
			{ID: "local", Enabled: true, Kind: "directory", Path: t.TempDir()},
		}}, false))
		s := New(Deps{Store: db, Clock: clk, Settings: vault.New(db, nil, nil), Renderer: render(func(context.Context) (fs.FS, error) {
			return fstest.MapFS{"index.html": {Data: []byte("ok")}}, nil
		})})
		_, err := s.Tick(ctx)
		must(t, err)
		status, err := s.Status(ctx)
		must(t, err)
		if !strings.Contains(status[0].LastError, `this version of Firstline has no publish target called "gone"`) || status[1].LastSuccess == nil {
			t.Fatal(status)
		}
	})
}
