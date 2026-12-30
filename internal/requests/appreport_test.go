package requests

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/appreport"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/requests/exchange"
	"github.com/zackpollard/firstline/internal/runnerproto"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/vault"
)

// appMonitor makes an app monitor that names the request and reads id/message entries.
func appMonitor(name, request string) domain.Monitor {
	return domain.Monitor{
		Name: name, Kind: domain.MonitorApp, Enabled: true, IntervalSeconds: 3600, TimeoutSeconds: 30,
		Config: domain.MonitorConfig{
			Request: request,
			Read:    &domain.AppRead{ID: []string{"id"}, Text: []string{"message"}},
		},
	}
}

// saveCatalog saves a catalog with one request, for the tests that need one.
func saveCatalog(t *testing.T, ctx context.Context, s *Service, r Request) Settings {
	t.Helper()
	old, err := s.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	next := old.Catalog
	next.Requests = []Request{r}
	if _, err := s.Save(ctx, domain.System, old, next); err != nil {
		t.Fatal(err)
	}
	v, err := s.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestAskFromServer(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `[{"id":"1","message":"Disk full"},{"id":"2","message":"Cert soon"}]`)
		}))
		defer server.Close()
		s := &Service{DB: db, Secrets: vault.New(db, nil, nil), Clock: clk}
		saveCatalog(t, ctx, s, Request{
			Name: "status", Description: "What is wrong", Method: "GET",
			URL: server.URL, Class: domain.ClassRead,
		})
		answer, err := s.Ask(ctx, appMonitor("Library", "status"))
		if err != nil {
			t.Fatal(err)
		}
		if answer.NotAsked != "" || answer.Problem != "" {
			t.Fatalf("answer: %+v", answer)
		}
		if answer.Report == nil || len(answer.Report.Problems) != 2 {
			t.Fatalf("report: %+v", answer.Report)
		}
		if answer.Report.Problems[0].Text != "Disk full" {
			t.Errorf("problem: %+v", answer.Report.Problems[0])
		}
	})
}

// Rule 4: nobody could ask is NotAsked, never a Problem.
func TestAskNotAsked(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `[]`)
		}))
		defer server.Close()
		s := &Service{DB: db, Secrets: vault.New(db, nil, nil), Clock: clk}

		for _, tc := range []struct {
			name    string
			request Request
			monitor domain.Monitor
			want    string
		}{
			{
				name:    "no request of that name",
				monitor: appMonitor("Library", "gone"),
				want:    "there's no request called gone",
			},
			{
				name: "class write",
				request: Request{
					Name: "status", Description: "What is wrong", Method: "GET",
					URL: server.URL, Class: domain.ClassWrite,
				},
				monitor: appMonitor("Library", "status"),
				want:    "the request status has the class write, and a monitor only reads",
			},
			{
				name: "has arguments",
				request: Request{
					Name: "status", Description: "What is wrong", Method: "GET",
					URL: server.URL, Class: domain.ClassRead,
					Args: map[string]Argument{"queue": {Description: "Queue", Values: []string{"a"}}},
				},
				monitor: appMonitor("Library", "status"),
				want:    "the request status has arguments, and a monitor can't fill them in",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				if tc.request.Name != "" {
					saveCatalog(t, ctx, s, tc.request)
				}
				answer, err := s.Ask(ctx, tc.monitor)
				if err != nil {
					t.Fatal(err)
				}
				if answer.NotAsked != tc.want {
					t.Errorf("NotAsked %q, want %q", answer.NotAsked, tc.want)
				}
				if answer.Problem != "" {
					t.Errorf("Problem %q, want empty", answer.Problem)
				}
				if answer.Report != nil {
					t.Errorf("Report %+v, want nil", answer.Report)
				}
			})
		}
	})
}

// A request whose plugin is switched off isn't sent, and its secrets aren't read for nothing.
func TestAskNotAskedWhileThePluginIsOff(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		var calls atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			fmt.Fprint(w, `[]`)
		}))
		defer server.Close()
		s := &Service{DB: db, Secrets: vault.New(db, nil, nil), Clock: clk}
		saveCatalog(t, ctx, s, Request{Name: "status", Description: "What is wrong", Method: "GET", URL: server.URL, Class: domain.ClassRead})
		p := domain.Plugin{ID: "acme"}
		if err := db.PutPlugin(ctx, &p); err != nil {
			t.Fatal(err)
		}
		if err := db.PutPluginItem(ctx, domain.PluginItem{PluginID: "acme", Kind: "request", Name: "status", ItemID: "status"}); err != nil {
			t.Fatal(err)
		}
		m := appMonitor("Library", "status")
		if answer, err := s.Ask(ctx, m); err != nil || answer.NotAsked != "the plugin that brought its request is switched off" || calls.Load() != 0 {
			t.Fatalf("%+v %v, after %d calls", answer, err, calls.Load())
		}
		if err := s.Usable(ctx, m); err != nil {
			t.Fatal("the monitor couldn't be saved:", err)
		}
		p.Enabled = true
		if err := db.PutPlugin(ctx, &p); err != nil {
			t.Fatal(err)
		}
		if answer, err := s.Ask(ctx, m); err != nil || answer.NotAsked != "" || calls.Load() != 1 {
			t.Fatalf("%+v %v, after %d calls", answer, err, calls.Load())
		}
	})
}

// Rule 4: a secret that can't be read is NotAsked.
func TestAskSecretUnreadable(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `[]`)
		}))
		defer server.Close()
		// No secret stored under this name.
		s := &Service{DB: db, Secrets: vault.New(db, nil, nil), Clock: clk}
		old, err := s.Load(ctx)
		if err != nil {
			t.Fatal(err)
		}
		next := old.Catalog
		next.Secrets = []RequestSecret{{Name: "key", Hosts: []string{strings.TrimPrefix(server.URL, "http://")}}}
		next.Requests = []Request{{
			Name: "status", Description: "What is wrong", Method: "GET",
			URL: server.URL, Class: domain.ClassRead,
			Headers: map[string]string{"X-Key": "{{secret.key}}"},
		}}
		if _, err := s.Save(ctx, domain.System, old, next); err != nil {
			t.Fatal(err)
		}
		answer, err := s.Ask(ctx, appMonitor("Library", "status"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(answer.NotAsked, "could not read secret key") {
			t.Errorf("NotAsked %q", answer.NotAsked)
		}
		if answer.Problem != "" {
			t.Errorf("Problem %q, want empty", answer.Problem)
		}
	})
}

// watchSecrets observes the deadline the read of the secrets gets, and can block the read
// until the wait ends.
type watchSecrets struct {
	deadline time.Time
	value    string
	block    bool
}

func (w *watchSecrets) Secret(ctx context.Context, name string) (string, error) {
	if dl, ok := ctx.Deadline(); ok {
		w.deadline = dl
	}
	if w.block {
		<-ctx.Done()
		return "", ctx.Err()
	}
	return w.value, nil
}

func (w *watchSecrets) Ensure(ctx context.Context, name string, generate func() (string, error)) (string, error) {
	return w.Secret(ctx, name)
}

// The caller's own context ending comes back as its own error, not read as a refusal of
// the request: whoever asked knows their own wait ended.
func TestAskReturnsTheCallersOwnError(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		arrived := make(chan struct{}, 1)
		release := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			arrived <- struct{}{}
			<-release
		}))
		defer server.Close()
		defer close(release)
		s := &Service{DB: db, Secrets: vault.New(db, nil, nil), Clock: clk}
		saveCatalog(t, ctx, s, Request{
			Name: "status", Description: "What is wrong", Method: "GET",
			URL: server.URL, Class: domain.ClassRead,
		})
		askCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		type result struct {
			answer core.AppAnswer
			err    error
		}
		answerCh := make(chan result, 1)
		go func() {
			answer, err := s.Ask(askCtx, appMonitor("Library", "status"))
			answerCh <- result{answer, err}
		}()
		<-arrived
		cancel()
		got := <-answerCh
		if !errors.Is(got.err, context.Canceled) {
			t.Errorf("error %v, want the caller's own context.Canceled", got.err)
		}
		if got.answer.NotAsked != "" || got.answer.Problem != "" || got.answer.Report != nil {
			t.Errorf("answer: %+v, want nothing", got.answer)
		}
	})
}

// Settings that can't be loaded are NotAsked, in words that say what happened, not a bare
// error, while the caller's own context is still alive.
func TestAskNotAskedWhenTheSettingsCannotBeLoaded(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := &Service{DB: db, Secrets: vault.New(db, nil, nil), Clock: clk}
		// A settings row that isn't what Load expects.
		if err := db.PutSetting(ctx, setting, "not the settings", false); err != nil {
			t.Fatal(err)
		}
		answer, err := s.Ask(ctx, appMonitor("Library", "status"))
		if err != nil {
			t.Fatalf("bare error: %v", err)
		}
		if answer.NotAsked != "could not load the request" {
			t.Errorf("NotAsked %q, want %q", answer.NotAsked, "could not load the request")
		}
		if answer.Problem != "" || answer.Report != nil {
			t.Errorf("answer: %+v, want only NotAsked", answer)
		}
	})
}

// Rule 7: reading the secrets gets 20 seconds in all, and more is NotAsked. The ask mustn't
// outlast the claim of the run that waits for it.
func TestAskGivesReadingSecretsTwentySeconds(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `[]`)
		}))
		defer server.Close()
		watch := &watchSecrets{value: "hunter2hunter2"}
		s := &Service{DB: db, Secrets: watch, Clock: clk}
		old, err := s.Load(ctx)
		if err != nil {
			t.Fatal(err)
		}
		next := old.Catalog
		next.Secrets = []RequestSecret{{Name: "key", Hosts: []string{strings.TrimPrefix(server.URL, "http://")}}}
		next.Requests = []Request{{
			Name: "status", Description: "What is wrong", Method: "GET",
			URL: server.URL, Class: domain.ClassRead,
			Headers: map[string]string{"X-Key": "{{secret.key}}"},
		}}
		if _, err := s.Save(ctx, domain.System, old, next); err != nil {
			t.Fatal(err)
		}

		before := time.Now()
		answer, err := s.Ask(ctx, appMonitor("Library", "status"))
		if err != nil {
			t.Fatal(err)
		}
		if answer.NotAsked != "" || answer.Problem != "" {
			t.Fatalf("answer: %+v", answer)
		}
		if watch.deadline.IsZero() {
			t.Fatal("the read of the secrets got no deadline")
		}
		if budget := watch.deadline.Sub(before); budget < 20*time.Second || budget > 21*time.Second {
			t.Errorf("the read of the secrets gets %s, want 20 seconds in all", budget)
		}

		// A read that outlasts its wait is NotAsked, in words that say what happened,
		// never a bare error. The read's own wait is shortened to a second here, so the
		// test doesn't wait out the whole budget, and the caller's context stays alive.
		watch.block = true
		s.SecretReadTime = time.Second
		started := time.Now()
		answer, err = s.Ask(ctx, appMonitor("Library", "status"))
		if err != nil {
			t.Fatalf("bare error: %v", err)
		}
		if took := time.Since(started); took > 5*time.Second {
			t.Errorf("the ask took %s; the read of the secrets was not cut to its wait", took)
		}
		if answer.NotAsked != "reading the secrets took too long" {
			t.Errorf("NotAsked %q", answer.NotAsked)
		}
		if answer.Problem != "" {
			t.Errorf("Problem %q, want empty", answer.Problem)
		}
	})
}

// Rule 4: the settings changed at the last moment is NotAsked.
func TestAskSettingsChanged(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `[]`)
		}))
		defer server.Close()
		s := &Service{DB: db, Secrets: vault.New(db, nil, nil), Clock: clk}
		// The secret first, then the request that uses it.
		old, err := s.Load(ctx)
		if err != nil {
			t.Fatal(err)
		}
		next := old.Catalog
		next.Secrets = []RequestSecret{{Name: "key", Hosts: []string{strings.TrimPrefix(server.URL, "http://")}}}
		next.Requests = []Request{{
			Name: "status", Description: "What is wrong", Method: "GET",
			URL: server.URL, Class: domain.ClassRead,
			Headers: map[string]string{"X-Key": "{{secret.key}}"},
		}}
		if _, err := s.Save(ctx, domain.System, old, next); err != nil {
			t.Fatal(err)
		}
		// The secret exists now; change the request's URL so the version changes.
		// We simulate the change happening during the secret read by using a Secrets
		// implementation that edits the catalog on read.
		changing := &changingSecrets{
			Secrets: vault.New(db, nil, map[string]string{"key": "hunter2hunter2"}),
			onRead: func() {
				v, _ := s.Load(ctx)
				n := v.Catalog
				n.Requests[0].URL = server.URL + "/changed"
				_, _ = s.Save(ctx, domain.System, v, n)
			},
		}
		s.Secrets = changing
		answer, err := s.Ask(ctx, appMonitor("Library", "status"))
		if err != nil {
			t.Fatal(err)
		}
		if answer.NotAsked != ErrChanged.Error() {
			t.Errorf("NotAsked %q, want %q", answer.NotAsked, ErrChanged.Error())
		}
	})
}

// changingSecrets edits the catalog when a secret is read, to simulate settings
// that change while the ask is under way.
type changingSecrets struct {
	core.Secrets
	onRead func()
	read   bool
}

func (c *changingSecrets) Secret(ctx context.Context, name string) (string, error) {
	v, err := c.Secrets.Secret(ctx, name)
	if !c.read {
		c.read = true
		c.onRead()
	}
	return v, err
}

// Rule 10: Usable refuses a monitor whose request is missing, write or has arguments.
func TestUsable(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := &Service{DB: db, Secrets: vault.New(db, nil, nil), Clock: clk}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		defer server.Close()

		// No request at all: refused.
		if err := s.Usable(ctx, appMonitor("Library", "gone")); err == nil {
			t.Error("no request: not refused")
		} else if !strings.Contains(err.Error(), "there's no request called gone") {
			t.Errorf("no request: %v", err)
		}

		// A read request: usable.
		saveCatalog(t, ctx, s, Request{
			Name: "status", Description: "What is wrong", Method: "GET",
			URL: server.URL, Class: domain.ClassRead,
		})
		if err := s.Usable(ctx, appMonitor("Library", "status")); err != nil {
			t.Errorf("read request: %v", err)
		}

		// An operate request: usable too.
		saveCatalog(t, ctx, s, Request{
			Name: "status", Description: "What is wrong", Method: "GET",
			URL: server.URL, Class: domain.ClassOperate,
		})
		if err := s.Usable(ctx, appMonitor("Library", "status")); err != nil {
			t.Errorf("operate request: %v", err)
		}

		// A write request: refused.
		saveCatalog(t, ctx, s, Request{
			Name: "status", Description: "What is wrong", Method: "GET",
			URL: server.URL, Class: domain.ClassWrite,
		})
		if err := s.Usable(ctx, appMonitor("Library", "status")); err == nil {
			t.Error("write request: not refused")
		}

		// A request with arguments: refused.
		saveCatalog(t, ctx, s, Request{
			Name: "status", Description: "What is wrong", Method: "GET",
			URL: server.URL, Class: domain.ClassRead,
			Args: map[string]Argument{"q": {Description: "Query", Values: []string{"a"}}},
		})
		if err := s.Usable(ctx, appMonitor("Library", "status")); err == nil {
			t.Error("request with arguments: not refused")
		} else if !strings.Contains(err.Error(), "has arguments, and a monitor can't fill them in") {
			t.Errorf("arguments: %v", err)
		}

		// A monitor that's switched off is checked too.
		off := appMonitor("Library", "status")
		off.Enabled = false
		if err := s.Usable(ctx, off); err == nil {
			t.Error("switched off: not refused")
		}

		// A monitor of another kind is not checked.
		http := domain.Monitor{Name: "Web", Kind: domain.MonitorHTTP, Config: domain.MonitorConfig{URL: server.URL}}
		if err := s.Usable(ctx, http); err != nil {
			t.Errorf("http monitor: %v", err)
		}
	})
}

// Rule 11: saving the catalog is refused if an app monitor would lose its request,
// or if that request would become write or get arguments.
func TestSaveRefusesToBreakAMonitor(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		if err := db.EnsureBuiltinSource(ctx); err != nil {
			t.Fatal(err)
		}
		s := &Service{DB: db, Secrets: vault.New(db, nil, nil), Clock: clk}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		defer server.Close()

		// A monitor that uses the request. It's stored directly, as a config file would.
		m := appMonitor("Library health", "library-health")
		m.ID = "mon_library"
		m.CheckID = "chk_library"
		if err := db.CreateCheck(ctx, &domain.Check{ID: m.CheckID, SourceID: domain.BuiltinSourceID, ExternalKey: m.ID, Name: m.Name}); err != nil {
			t.Fatal(err)
		}
		if err := db.CreateMonitor(ctx, m, nil); err != nil {
			t.Fatal(err)
		}

		old := saveCatalog(t, ctx, s, Request{
			Name: "library-health", Description: "What is wrong", Method: "GET",
			URL: server.URL, Class: domain.ClassRead,
		})

		// Removing the request: refused, and the monitor is named.
		next := old.Catalog
		next.Requests = nil
		if _, err := s.SaveChecked(ctx, domain.System, old, next); err == nil {
			t.Error("removing the request: not refused")
		} else if !strings.Contains(err.Error(), "Library health uses the request library-health") {
			t.Errorf("removing: %v", err)
		}

		// Making it write: refused.
		next = old.Catalog
		next.Requests = []Request{{
			Name: "library-health", Description: "What is wrong", Method: "GET",
			URL: server.URL, Class: domain.ClassWrite,
		}}
		if _, err := s.SaveChecked(ctx, domain.System, old, next); err == nil {
			t.Error("making it write: not refused")
		} else if !strings.Contains(err.Error(), "Library health uses the request library-health: it has the class write, and a monitor only reads") {
			t.Errorf("write: %v", err)
		}

		// Giving it arguments: refused.
		next = old.Catalog
		next.Requests = []Request{{
			Name: "library-health", Description: "What is wrong", Method: "GET",
			URL: server.URL, Class: domain.ClassRead,
			Args: map[string]Argument{"q": {Description: "Query", Values: []string{"a"}}},
		}}
		if _, err := s.SaveChecked(ctx, domain.System, old, next); err == nil {
			t.Error("adding arguments: not refused")
		} else if !strings.Contains(err.Error(), "Library health uses the request library-health: it has arguments, and a monitor can't fill them in") {
			t.Errorf("arguments: %v", err)
		}

		// Changing something else: fine.
		next = old.Catalog
		next.Requests = []Request{{
			Name: "library-health", Description: "What is wrong now", Method: "GET",
			URL: server.URL, Class: domain.ClassRead,
		}}
		if _, err := s.SaveChecked(ctx, domain.System, old, next); err != nil {
			t.Errorf("changing the description: %v", err)
		}
	})
}

// Rule 9: a monitor's scheduled calls write no secret.use entry; a trial still does.
func TestAskWritesNoSecretUse(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Key") != "hunter2hunter2" {
				t.Error("wrong key", r.Header.Get("X-Key"))
			}
			fmt.Fprint(w, `[]`)
		}))
		defer server.Close()
		s := &Service{DB: db, Secrets: vault.New(db, nil, map[string]string{"key": "hunter2hunter2"}), Clock: clk}
		old, err := s.Load(ctx)
		if err != nil {
			t.Fatal(err)
		}
		next := old.Catalog
		next.Secrets = []RequestSecret{{Name: "key", Hosts: []string{strings.TrimPrefix(server.URL, "http://")}}}
		next.Requests = []Request{{
			Name: "status", Description: "What is wrong", Method: "GET",
			URL: server.URL, Class: domain.ClassRead,
			Headers: map[string]string{"X-Key": "{{secret.key}}"},
		}}
		if _, err := s.Save(ctx, domain.System, old, next); err != nil {
			t.Fatal(err)
		}

		countSecretUse := func() int {
			t.Helper()
			entries, err := db.Audit(ctx, 0, 1000)
			if err != nil {
				t.Fatal(err)
			}
			n := 0
			for _, e := range entries {
				if e.Action == "secret.use" {
					n++
				}
			}
			return n
		}

		before := countSecretUse()
		answer, err := s.Ask(ctx, appMonitor("Library", "status"))
		if err != nil {
			t.Fatal(err)
		}
		if answer.Report == nil {
			t.Fatalf("answer: %+v", answer)
		}
		if n := countSecretUse(); n != before {
			t.Errorf("a monitor's ask wrote %d secret.use entries, want 0", n-before)
		}

		// A trial still writes one.
		v, err := s.Load(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Try(ctx, domain.UserActor("admin"), "try-1", "status", v.Revision, nil); err != nil {
			t.Fatal(err)
		}
		if n := countSecretUse(); n != before+1 {
			t.Errorf("a trial wrote %d secret.use entries, want 1", n-before)
		}
	})
}

// A try before the monitor is saved uses the request's secrets as trying a request does:
// each use is recorded in the audit log by who tries, where a scheduled ask records none.
func TestTryAskWritesSecretUse(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Key") != "hunter2hunter2" {
				t.Error("wrong key", r.Header.Get("X-Key"))
			}
			fmt.Fprint(w, `[{"id":"1","message":"Disk full"}]`)
		}))
		defer server.Close()
		s := &Service{DB: db, Secrets: vault.New(db, nil, map[string]string{"key": "hunter2hunter2"}), Clock: clk}
		old, err := s.Load(ctx)
		if err != nil {
			t.Fatal(err)
		}
		next := old.Catalog
		next.Secrets = []RequestSecret{{Name: "key", Hosts: []string{strings.TrimPrefix(server.URL, "http://")}}}
		next.Requests = []Request{{
			Name: "status", Description: "What is wrong", Method: "GET",
			URL: server.URL, Class: domain.ClassRead,
			Headers: map[string]string{"X-Key": "{{secret.key}}"},
		}}
		if _, err := s.Save(ctx, domain.System, old, next); err != nil {
			t.Fatal(err)
		}

		answer, err := s.TryAsk(ctx, domain.UserActor("ada"), "try-1", appMonitor("Library", "status"))
		if err != nil {
			t.Fatal(err)
		}
		if answer.NotAsked != "" || answer.Problem != "" || answer.Report == nil || len(answer.Report.Problems) != 1 {
			t.Fatalf("answer: %+v", answer)
		}
		entries, err := db.Audit(ctx, 0, 1000)
		if err != nil {
			t.Fatal(err)
		}
		var uses []domain.AuditEntry
		for _, e := range entries {
			if e.Action == "secret.use" {
				uses = append(uses, e)
			}
		}
		if len(uses) != 1 {
			t.Fatalf("got %d secret.use entries, want 1", len(uses))
		}
		if uses[0].Actor != domain.UserActor("ada") || uses[0].ObjectKind != "secret" || uses[0].ObjectID != "key" {
			t.Errorf("entry: %+v", uses[0])
		}
		var data map[string]string
		if err := json.Unmarshal(uses[0].Data, &data); err != nil || data["call"] != "try-1" || data["request"] != "status" {
			t.Errorf("data: %s", uses[0].Data)
		}

		// A scheduled ask of the same monitor still records none.
		if _, err := s.Ask(ctx, appMonitor("Library", "status")); err != nil {
			t.Fatal(err)
		}
		entries, err = db.Audit(ctx, 0, 1000)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, e := range entries {
			if e.Action == "secret.use" {
				n++
			}
		}
		if n != 1 {
			t.Errorf("a scheduled ask wrote secret.use entries: %d in all", n)
		}
	})
}

// A try gives the reading of the secrets the same time a saved monitor's ask gives them,
// and the same words when they take longer: before, a try could succeed where the saved
// monitor said the reading took too long.
func TestTryAskGivesReadingSecretsTheSameTime(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `[]`)
		}))
		defer server.Close()
		watch := &watchSecrets{value: "hunter2hunter2", block: true}
		s := &Service{DB: db, Secrets: watch, Clock: clk, SecretReadTime: time.Second}
		old, err := s.Load(ctx)
		if err != nil {
			t.Fatal(err)
		}
		next := old.Catalog
		next.Secrets = []RequestSecret{{Name: "key", Hosts: []string{strings.TrimPrefix(server.URL, "http://")}}}
		next.Requests = []Request{{
			Name: "status", Description: "What is wrong", Method: "GET",
			URL: server.URL, Class: domain.ClassRead,
			Headers: map[string]string{"X-Key": "{{secret.key}}"},
		}}
		if _, err := s.Save(ctx, domain.System, old, next); err != nil {
			t.Fatal(err)
		}

		// The caller's own wait is longer than the read's budget, so the budget is what
		// cuts the read, not the caller.
		tryCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		started := time.Now()
		answer, err := s.TryAsk(tryCtx, domain.UserActor("ada"), "try-1", appMonitor("Library", "status"))
		if err != nil {
			t.Fatalf("bare error: %v", err)
		}
		if took := time.Since(started); took > 4*time.Second {
			t.Errorf("the try took %s; the read of the secrets was not cut to its budget", took)
		}
		if answer.NotAsked != "reading the secrets took too long" {
			t.Errorf("NotAsked %q", answer.NotAsked)
		}
		if answer.Problem != "" {
			t.Errorf("Problem %q, want empty", answer.Problem)
		}
	})
}

// The status codes of the monitor's config reach the request.
func TestAskPassesExpectStatus(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(400)
			fmt.Fprint(w, `[{"id":"1","message":"Disk full"}]`)
		}))
		defer server.Close()
		s := &Service{DB: db, Secrets: vault.New(db, nil, nil), Clock: clk}
		saveCatalog(t, ctx, s, Request{
			Name: "status", Description: "What is wrong", Method: "GET",
			URL: server.URL, Class: domain.ClassRead,
		})

		// Without expectStatus, a 400 is a Problem.
		answer, err := s.Ask(ctx, appMonitor("Library", "status"))
		if err != nil {
			t.Fatal(err)
		}
		if answer.Problem != "it answered HTTP 400" {
			t.Errorf("without expectStatus: %+v", answer)
		}

		// With expectStatus listing 400, the answer is read.
		m := appMonitor("Library", "status")
		m.Config.ExpectStatus = []string{"200-299", "400"}
		answer, err = s.Ask(ctx, m)
		if err != nil {
			t.Fatal(err)
		}
		if answer.Problem != "" || answer.Report == nil || len(answer.Report.Problems) != 1 {
			t.Errorf("with expectStatus: %+v", answer)
		}
	})
}

// The monitor's timeoutSeconds is how long the app has.
func TestAskPassesTimeout(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `[]`)
		}))
		defer server.Close()
		s := &Service{DB: db, Secrets: vault.New(db, nil, nil), Clock: clk}
		saveCatalog(t, ctx, s, Request{
			Name: "status", Description: "What is wrong", Method: "GET",
			URL: server.URL, Class: domain.ClassRead,
		})
		m := appMonitor("Library", "status")
		m.TimeoutSeconds = 120
		answer, err := s.Ask(ctx, m)
		if err != nil {
			t.Fatal(err)
		}
		if answer.NotAsked != "" || answer.Problem != "" {
			t.Errorf("answer: %+v", answer)
		}
	})
}

// A runner's answer that isn't a report or a refusal is NotAsked, never a bare error.
func TestFromRunnerReportUnreadable(t *testing.T) {
	for _, tc := range []struct {
		name   string
		output string
		want   string // the NotAsked words, or empty to want an error
	}{
		{"not JSON at all", "HTTP 200 in 3 ms", "can't be read"},
		{"empty", "", "can't be read"},
		{"refusal without because", runnerproto.DidNotRun + ". something happened", "something happened"},
		{"empty object", `{}`, "can't be read"},
		{"null", `null`, "can't be read"},
		{"both report and problem", `{"report":{"found":[]},"problem":"it answered HTTP 500"}`, "can't be read"},
		{"neither report nor problem", `{"ms":42}`, "can't be read"},
		{"unknown field", `{"report":{"found":[]},"extra":true}`, "can't be read"},
		{"too many problems", tooManyProblems(t), "can't be read"},
		{"bad key", `{"report":{"found":[{"key":"not-hex","text":"Disk full"}]}}`, "can't be read"},
		{"short key", `{"report":{"found":[{"key":"abc","text":"Disk full"}]}}`, "can't be read"},
		{"duplicate keys", `{"report":{"found":[{"key":"0123456789abcdef","text":"A"},{"key":"0123456789abcdef","text":"B"}]}}`, "can't be read"},
		{"negative leftOut", `{"report":{"found":[],"leftOut":-1}}`, "can't be read"},
		{"huge leftOut", `{"report":{"found":[],"leftOut":2000000}}`, "can't be read"},
		{"negative entries", `{"report":{"found":[],"entries":-1}}`, "can't be read"},
		{"entries over the limit", `{"report":{"found":[],"entries":501}}`, "can't be read"},
		{"negative latency", `{"report":{"found":[]},"ms":-1}`, "can't be read"},
		{"huge latency", `{"report":{"found":[]},"ms":301001}`, "can't be read"},
		{"multiline text", `{"report":{"found":[{"key":"0123456789abcdef","text":"line one\nline two"}]}}`, "can't be read"},
		{"text with a control character", `{"report":{"found":[{"key":"0123456789abcdef","text":"Disk\u0007full"}]}}`, "can't be read"},
		{"text with a line separator", `{"report":{"found":[{"key":"0123456789abcdef","text":"line\u2028one"}]}}`, "can't be read"},
		{"text with a paragraph separator", `{"report":{"found":[{"key":"0123456789abcdef","text":"line\u2029one"}]}}`, "can't be read"},
		{"problem with a control character", `{"problem":"bad\u0007news"}`, "can't be read"},
		{"problem with a line separator", `{"problem":"line\u2028one"}`, "can't be read"},
		{"key in uppercase", `{"report":{"found":[{"key":"0123456789ABCDEF","text":"Disk full"}]}}`, "can't be read"},
		{"problem of one nul byte", `{"problem":"\u0000"}`, "can't be read"},
		{"data after the json value", `{"report":{}}garbage`, "can't be read"},
		{"a second json value", `{"report":{}}{"problem":"failed"}`, "can't be read"},
		{"problem without a text", `{"report":{"found":[{"key":"0123456789abcdef"}]}}`, "can't be read"},
		{"text that masks to nothing", `{"report":{"found":[{"key":"0123456789abcdef","text":"\u0000"}]}}`, "can't be read"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			answer, err := fromRunnerReport(core.RunnerResult{Output: tc.output})
			if err != nil {
				t.Fatalf("bare error: %v", err)
			}
			if !strings.Contains(answer.NotAsked, tc.want) {
				t.Errorf("NotAsked %q, want it to contain %q", answer.NotAsked, tc.want)
			}
			if answer.Problem != "" {
				t.Errorf("Problem %q, want empty", answer.Problem)
			}
			if answer.Report != nil {
				t.Errorf("Report %+v, want nil", answer.Report)
			}
		})
	}
}

// A refusal goes one way, whichever form it takes: the front is cut off, the rest is put
// on one line, masked as it's stored, cut to MaxText and trimmed of spaces and the dot.
// One with nothing left says the runner didn't say why, so an empty refusal is never
// mistaken for a good look.
func TestFromRunnerReportRefusalWords(t *testing.T) {
	for _, tc := range []struct {
		name   string
		output string
		want   string
	}{
		{"because form", runnerproto.NotRun("the runner is away"), "the runner is away"},
		{"plain form", runnerproto.DidNotRun + ". something happened", "something happened"},
		{"nothing after", runnerproto.DidNotRun, "the runner didn't say why"},
		{"only a dot and a space", runnerproto.DidNotRun + ". ", "the runner didn't say why"},
		{"because of nothing", runnerproto.DidNotRun + ", because .", "the runner didn't say why"},
		{"put on one line", runnerproto.DidNotRun + ", because line one\nline two.", "line one line two"},
		{"masked as it's stored", runnerproto.NotRun("password: hunter2hunter2"), "password: [redacted]"},
		{"cut to the text limit", runnerproto.NotRun(strings.Repeat("x", appreport.MaxText+100)), strings.Repeat("x", appreport.MaxText-1) + "…"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			answer, err := fromRunnerReport(core.RunnerResult{Output: tc.output})
			if err != nil {
				t.Fatalf("bare error: %v", err)
			}
			if answer.NotAsked != tc.want {
				t.Errorf("NotAsked %q, want exactly %q", answer.NotAsked, tc.want)
			}
			if answer.Problem != "" || answer.Report != nil {
				t.Errorf("a refusal is NotAsked alone: %+v", answer)
			}
		})
	}
}

// A report from a runner whose latency is a millisecond over the app's whole 300
// seconds is still read: the runner's timer can be noticed a millisecond late, and
// SendReport never reports more than the timeout, so the server's bound is 301 seconds.
func TestFromRunnerReportLatencyBoundIs301Seconds(t *testing.T) {
	for _, tc := range []struct {
		ms   int64
		want string // the NotAsked words, or empty to want the report read
	}{
		{300000, ""},
		{300001, ""},
		{301000, ""},
		{301001, "can't be read"},
	} {
		raw, err := json.Marshal(exchange.ReportAnswer{Report: &appreport.Report{}, LatencyMS: tc.ms})
		if err != nil {
			t.Fatal(err)
		}
		answer, err := fromRunnerReport(core.RunnerResult{Output: string(raw)})
		if err != nil {
			t.Fatalf("bare error: %v", err)
		}
		if tc.want == "" {
			if answer.NotAsked != "" || answer.Report == nil {
				t.Errorf("ms %d: answer %+v, want the report read", tc.ms, answer)
			}
		} else if !strings.Contains(answer.NotAsked, tc.want) {
			t.Errorf("ms %d: NotAsked %q, want it to contain %q", tc.ms, answer.NotAsked, tc.want)
		}
	}
}

// A report that's too long in one place is cut, not refused.
func TestFromRunnerReportCutsWhatIsTooLong(t *testing.T) {
	long := strings.Repeat("x", appreport.MaxText+100)
	raw, err := json.Marshal(exchange.ReportAnswer{
		Report: &appreport.Report{
			Problems: []appreport.Problem{{Key: "0123456789abcdef", Text: long}},
		},
		LatencyMS: 42,
	})
	if err != nil {
		t.Fatal(err)
	}
	answer, err := fromRunnerReport(core.RunnerResult{Output: string(raw)})
	if err != nil {
		t.Fatal(err)
	}
	if answer.NotAsked != "" || answer.Problem != "" {
		t.Fatalf("answer: %+v", answer)
	}
	if answer.Report == nil || len(answer.Report.Problems) != 1 {
		t.Fatalf("report: %+v", answer.Report)
	}
	if got := len([]rune(answer.Report.Problems[0].Text)); got > appreport.MaxText {
		t.Errorf("text is %d characters, want at most %d", got, appreport.MaxText)
	}
}

// A reason or a text that's too long as it's stored is cut, not refused, and the mask
// comes before the cut: cut first, a credential that spans the cut leaves a part of
// itself that is no longer recognised.
func TestFromRunnerReportMasksBeforeCutting(t *testing.T) {
	t.Run("reason too long is cut, not refused", func(t *testing.T) {
		long := strings.Repeat("x", appreport.MaxText+100)
		raw, err := json.Marshal(exchange.ReportAnswer{Problem: long, LatencyMS: 10})
		if err != nil {
			t.Fatal(err)
		}
		answer, err := fromRunnerReport(core.RunnerResult{Output: string(raw)})
		if err != nil {
			t.Fatal(err)
		}
		if answer.NotAsked != "" {
			t.Fatalf("a long reason is refused: %q", answer.NotAsked)
		}
		if got := len([]rune(answer.Problem)); got > appreport.MaxText {
			t.Errorf("reason is %d characters, want at most %d", got, appreport.MaxText)
		}
		if !strings.HasSuffix(answer.Problem, "…") {
			t.Errorf("reason wasn't cut with an ellipsis: %q", answer.Problem[len(answer.Problem)-20:])
		}
	})

	t.Run("text too long after masking is cut, not refused", func(t *testing.T) {
		// Each credential is short, but its mask is longer, so the text grows over
		// MaxText only once it's masked.
		text := strings.Repeat("password=x ", 45)
		if len([]rune(text)) > appreport.MaxText {
			t.Fatal("the raw text is already too long")
		}
		raw, err := json.Marshal(exchange.ReportAnswer{
			Report: &appreport.Report{Problems: []appreport.Problem{{Key: "0123456789abcdef", Text: text}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		answer, err := fromRunnerReport(core.RunnerResult{Output: string(raw)})
		if err != nil {
			t.Fatal(err)
		}
		if answer.NotAsked != "" {
			t.Fatalf("a text that grows over the limit when masked is refused: %q", answer.NotAsked)
		}
		if answer.Report == nil || len(answer.Report.Problems) != 1 {
			t.Fatalf("report: %+v", answer.Report)
		}
		got := answer.Report.Problems[0].Text
		if len([]rune(got)) > appreport.MaxText {
			t.Errorf("text is %d characters, want at most %d", len([]rune(got)), appreport.MaxText)
		}
		if strings.Contains(got, "password=x") {
			t.Errorf("a credential was left unmasked: %q", got)
		}
	})

	t.Run("credential spanning the cut is masked whole", func(t *testing.T) {
		// The credential starts before the cut and ends after it. Cut first, the part
		// that's left is no longer recognised as a credential and leaks; mask first,
		// the whole of it is masked.
		const secret = "hunter2hunter2hunter2hunter2"
		text := strings.Repeat("x", 460) + ` password: "` + secret + `"`
		raw, err := json.Marshal(exchange.ReportAnswer{
			Report: &appreport.Report{Problems: []appreport.Problem{{Key: "0123456789abcdef", Text: text}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		answer, err := fromRunnerReport(core.RunnerResult{Output: string(raw)})
		if err != nil {
			t.Fatal(err)
		}
		if answer.NotAsked != "" {
			t.Fatalf("refused: %q", answer.NotAsked)
		}
		if answer.Report == nil || len(answer.Report.Problems) != 1 {
			t.Fatalf("report: %+v", answer.Report)
		}
		got := answer.Report.Problems[0].Text
		if strings.Contains(got, "hunter2") {
			t.Errorf("part of the credential leaked past the cut: %q", got[len(got)-60:])
		}
		if !strings.Contains(got, "[redacted]") {
			t.Errorf("the credential wasn't masked: %q", got[len(got)-60:])
		}
	})
}

// A good report from a runner is used as it is.
func TestFromRunnerReportGood(t *testing.T) {
	raw, err := json.Marshal(exchange.ReportAnswer{
		Report: &appreport.Report{
			Problems: []appreport.Problem{
				{Key: "0123456789abcdef", Text: "Disk full", Link: "https://example.org/x"},
				{Key: "fedcba9876543210", Text: "Cert soon"},
			},
			LeftOut: 3,
			Unread:  1,
			Entries: 12,
		},
		LatencyMS: 42,
	})
	if err != nil {
		t.Fatal(err)
	}
	answer, err := fromRunnerReport(core.RunnerResult{Output: string(raw)})
	if err != nil {
		t.Fatal(err)
	}
	if answer.NotAsked != "" || answer.Problem != "" {
		t.Fatalf("answer: %+v", answer)
	}
	if answer.Report == nil || len(answer.Report.Problems) != 2 {
		t.Fatalf("report: %+v", answer.Report)
	}
	if answer.Report.LeftOut != 3 || answer.Report.Unread != 1 || answer.Report.Entries != 12 {
		t.Errorf("counts: %+v", answer.Report)
	}
	if answer.LatencyMS != 42 {
		t.Errorf("latency: %d", answer.LatencyMS)
	}
}

// A link a runner sends that redact.StoredText would change, or that is over MaxLink
// characters, is no link: the answer is still read, and the same rule decides it here as
// where the report was read.
func TestFromRunnerReportDropsALinkThatCannotBeStored(t *testing.T) {
	for _, link := range []string{
		"https://example.org/?api_key=hunter2",
		"https://example.org/" + strings.Repeat("a", appreport.MaxLink), // over the limit
	} {
		raw, err := json.Marshal(exchange.ReportAnswer{Report: &appreport.Report{Problems: []appreport.Problem{
			{Key: "0123456789abcdef", Text: "Disk full", Link: link},
		}}})
		if err != nil {
			t.Fatal(err)
		}
		answer, err := fromRunnerReport(core.RunnerResult{Output: string(raw)})
		if err != nil {
			t.Fatal(err)
		}
		if answer.NotAsked != "" || answer.Problem != "" {
			t.Fatalf("answer: %+v", answer)
		}
		if answer.Report == nil || len(answer.Report.Problems) != 1 {
			t.Fatalf("report: %+v", answer.Report)
		}
		if got := answer.Report.Problems[0].Link; got != "" {
			t.Errorf("link %.40q kept, want none", got)
		}
	}
	// A clean link stays.
	raw, err := json.Marshal(exchange.ReportAnswer{Report: &appreport.Report{Problems: []appreport.Problem{
		{Key: "0123456789abcdef", Text: "Disk full", Link: "https://example.org/plain"},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	answer, err := fromRunnerReport(core.RunnerResult{Output: string(raw)})
	if err != nil {
		t.Fatal(err)
	}
	if answer.Report == nil || len(answer.Report.Problems) != 1 || answer.Report.Problems[0].Link != "https://example.org/plain" {
		t.Errorf("report: %+v", answer.Report)
	}
}

// A bad link from a runner is no link, not an unreadable answer: the report is read and
// the link is dropped, by the same rule that decides it where the report is read.
func TestFromRunnerReportABadLinkIsNoLink(t *testing.T) {
	raw, err := json.Marshal(exchange.ReportAnswer{Report: &appreport.Report{Problems: []appreport.Problem{
		{Key: "0123456789abcdef", Text: "Disk full", Link: "file:///etc/passwd"},
		{Key: "fedcba9876543210", Text: "Cert soon", Link: "https://example.org/plain"},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	answer, err := fromRunnerReport(core.RunnerResult{Output: string(raw)})
	if err != nil {
		t.Fatal(err)
	}
	if answer.NotAsked != "" || answer.Problem != "" {
		t.Fatalf("answer: %+v", answer)
	}
	if answer.Report == nil || len(answer.Report.Problems) != 2 {
		t.Fatalf("report: %+v", answer.Report)
	}
	if link := answer.Report.Problems[0].Link; link != "" {
		t.Errorf("bad link kept: %q", link)
	}
	if link := answer.Report.Problems[1].Link; link != "https://example.org/plain" {
		t.Errorf("clean link lost: %q", link)
	}
}

// A problem from a runner is used as it is.
func TestFromRunnerReportProblem(t *testing.T) {
	raw, err := json.Marshal(exchange.ReportAnswer{Problem: "it answered HTTP 500", LatencyMS: 10})
	if err != nil {
		t.Fatal(err)
	}
	answer, err := fromRunnerReport(core.RunnerResult{Output: string(raw)})
	if err != nil {
		t.Fatal(err)
	}
	if answer.NotAsked != "" {
		t.Errorf("NotAsked %q, want empty", answer.NotAsked)
	}
	if answer.Problem != "it answered HTTP 500" {
		t.Errorf("Problem %q", answer.Problem)
	}
	if answer.Report != nil {
		t.Errorf("Report %+v, want nil", answer.Report)
	}
}

func tooManyProblems(t *testing.T) string {
	t.Helper()
	problems := make([]appreport.Problem, appreport.MaxProblems+1)
	for i := range problems {
		problems[i] = appreport.Problem{Key: fmt.Sprintf("%016x", i), Text: "Disk full"}
	}
	raw, err := json.Marshal(exchange.ReportAnswer{Report: &appreport.Report{Problems: problems}})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
