package fit

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/integration/integrationtest"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/outbound/outboundtest"
	"github.com/zackpollard/firstline/internal/plugin/api"
	"github.com/zackpollard/firstline/internal/plugin/file"
	"github.com/zackpollard/firstline/internal/plugin/run"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
	"github.com/zackpollard/firstline/internal/requests/secretstores/secretstorestest"
)

func TestMain(m *testing.M) {
	// The host starts this binary again, as Firstline does with itself.
	if len(os.Args) > 1 && os.Args[1] == run.Command {
		os.Exit(run.Child(os.Args[2:]))
	}
	secretstores.Register(secretstores.Definition{
		Info: integration.Info{Kind: "safe", Name: "Safe", Description: "One that's built in.", Docs: "docs/integrations.md",
			Display: integration.Display{Key: &integration.Field{Name: "key", Label: "Drawer", Type: "text", Required: true}}},
		Build: func(integration.Runtime, map[string]string) (secretstores.Store, error) {
			return nil, errors.New("nobody opens this one")
		},
	})
	os.Exit(m.Run())
}

type object = map[string]any

// read is the example with some changes. code replaces its own, unless it's "".
func read(t testing.TB, code string, change func(file, store object)) *file.File {
	t.Helper()
	raw, err := os.ReadFile("../file/testdata/1/code/lockers-1.0.0.json")
	if err != nil {
		t.Fatal(err)
	}
	var all object
	if err = json.Unmarshal(raw, &all); err != nil {
		t.Fatal(err)
	}
	if code != "" {
		all["code"] = code
	}
	if change != nil {
		change(all, all["provides"].([]any)[0].(object))
	}
	if raw, err = json.Marshal(all); err != nil {
		t.Fatal(err)
	}
	f, err := file.Read(raw, "0.23.0")
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// lab is a plugin's code beside a service that it asks.
type lab struct {
	*Plugin
	clock   *clock.Fake
	service *httptest.Server
	mu      sync.Mutex
	runs    []Ran
	asked   []string
}

func newHost(t testing.TB) *run.Host {
	h := run.NewHost()
	h.AllowUnlocked(true) // a test binary with cgo can't lock itself
	t.Cleanup(h.Close)
	return h
}

func setUp(t testing.TB, f *file.File, o Options, answer http.HandlerFunc) *lab {
	t.Helper()
	l := &lab{clock: clock.NewFake(time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC))}
	l.service = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l.mu.Lock()
		l.asked = append(l.asked, r.Method+" "+r.URL.Path)
		l.mu.Unlock()
		answer(w, r)
	}))
	t.Cleanup(l.service.Close)
	o.Ran = func(r Ran) {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.runs = append(l.runs, r)
	}
	l.Plugin = New(newHost(t), f, o)
	return l
}

// runtime is what the requests of Firstline give a store.
func (l *lab) runtime() integration.Runtime {
	return integration.NewRuntime(outbound.Client(outbound.Options{NoRedirects: true, Once: true, Timeout: 10 * time.Second}), l.clock, slog.New(slog.DiscardHandler))
}

// open opens the plugin's first store.
func (l *lab) open(t testing.TB, more map[string]string) secretstores.Store {
	t.Helper()
	settings := map[string]string{"address": l.service.URL, "token": "open-sesame"}
	maps.Copy(settings, more)
	st, err := l.SecretStores()[0].Open(l.runtime(), settings)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.(io.Closer).Close() })
	return st
}

// took returns what happened since it was asked last.
func (l *lab) took() (asked []string, runs []Ran) {
	l.mu.Lock()
	defer l.mu.Unlock()
	asked, runs, l.asked, l.runs = l.asked, l.runs, nil, nil
	return asked, runs
}

func lockers(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Header.Get("Authorization") != "Bearer open-sesame":
		w.WriteHeader(401)
	case r.URL.Path == "/me":
		fmt.Fprint(w, "{}")
	case r.URL.Path == "/lockers":
		fmt.Fprint(w, `[{"number":"12","label":"Cellar\u202e door"},{"number":"13"}]`)
	case r.URL.Path == "/lockers/12":
		fmt.Fprint(w, `{"secret":"in the cellar"}`)
	default:
		w.WriteHeader(404)
	}
}

func says(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// A store from a plugin's file does everything that a built-in one does, through the same Definition.
func TestAStoreFromAFile(t *testing.T) {
	l := setUp(t, read(t, "", nil), Options{}, lockers)
	if err := l.Check(t.Context()); err != nil {
		t.Fatal(err)
	}
	if asked, runs := l.took(); len(asked) > 0 || len(runs) > 0 {
		t.Fatal("checking a plugin asked a service, or counted as a run of it", asked, runs)
	}
	if err := l.Provide(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = Withdraw("acme") })
	e, ok := secretstores.Providers.Lookup("acme.lockers")
	if !ok || e.Plugin.Version != "1.0.0" {
		t.Fatal("Firstline doesn't find it", e.Info)
	}
	d := e.Provider
	if err := d.CheckKey("012"); err == nil {
		t.Error("the pattern in the file doesn't count")
	}
	st, err := d.Open(l.runtime(), map[string]string{"address": l.service.URL + "/", "token": "open-sesame"})
	if err != nil {
		t.Fatal(err)
	}
	defer st.(io.Closer).Close()
	if err := st.Check(t.Context()); err != nil {
		t.Fatal(err)
	}
	if keys, err := st.List(t.Context()); err != nil || !slices.Equal(keys, []secretstores.StoreKey{{Key: "12", Name: `Cellar\u202e door`}, {Key: "13"}}) {
		t.Fatal(keys, err)
	}
	if value, err := st.Fetch(t.Context(), "12"); err != nil || value != "in the cellar" {
		t.Fatal(value, err)
	}
	if _, err := st.Fetch(t.Context(), "14"); says(err) != "Acme lockers: it has no locker with this number" {
		t.Fatal(err)
	}
	asked, runs := l.took()
	if !slices.Equal(asked, []string{"GET /me", "GET /lockers", "GET /lockers/12", "GET /lockers/14"}) {
		t.Error(asked)
	}
	if len(runs) != 4 || runs[0].Kind != "acme.lockers" || runs[0].Function != "check" || !runs[0].Report.Worked || runs[3].Report.Last != 404 || runs[3].Crash != "" {
		t.Errorf("%+v", runs)
	}
	st, err = d.Open(l.runtime(), map[string]string{"address": l.service.URL, "token": "wrong"})
	if err != nil {
		t.Fatal(err)
	}
	defer st.(io.Closer).Close()
	if err := st.Check(t.Context()); says(err) != "Acme lockers: it refused. Check the token" {
		t.Fatal(err)
	}
}

// Every kind of secret store keeps this contract.
func TestTheContract(t *testing.T) {
	var crashes []string
	p := New(newHost(t), read(t, "", nil), Options{Ran: func(r Ran) {
		if r.Crash != "" {
			crashes = append(crashes, r.Function+": "+r.Crash)
		}
	}})
	defer p.Close()
	for _, wrong := range secretstorestest.Problems(p.SecretStores()[0]) {
		t.Error(wrong)
	}
	if len(crashes) > 0 {
		t.Error(crashes)
	}
}

func TestComingAndGoing(t *testing.T) {
	l := setUp(t, read(t, "", nil), Options{}, lockers)
	t.Cleanup(func() { _ = Withdraw("acme") })
	if err := l.Provide(); err != nil {
		t.Fatal(err)
	}
	before := l.open(t, nil)
	if _, err := before.Fetch(t.Context(), "12"); err != nil {
		t.Fatal(err)
	}
	host := newHost(t)
	version := func(number, name string) *Plugin {
		return New(host, read(t, "", func(all, store object) { all["version"], store["name"] = number, name }), Options{})
	}
	// What looks like a built-in store isn't taken, and the version before it stays.
	posing := version("1.1.0", "safe")
	if a, b := posing.Check(t.Context()), posing.Provide(); a == nil || b == nil || !strings.Contains(a.Error(), "has the name of Safe") {
		t.Error("it poses as a built-in one", a, b)
	}
	if err := version("1.2.0", "Lockers").Provide(); err != nil {
		t.Fatal(err)
	}
	if e, _ := secretstores.Providers.Lookup("acme.lockers"); e.Plugin == nil || e.Plugin.Version != "1.2.0" || len(secretstores.Providers.Added()) != 1 {
		t.Error("the new version isn't there, or the old one still is", e.Plugin)
	}
	l.Close()
	if _, err := before.Fetch(t.Context(), "12"); says(err) != "Acme lockers was updated or switched off just now. Try again" || !errors.Is(err, run.ErrClosed) {
		t.Error(err)
	}
	if err := Withdraw("acme"); err != nil || secretstores.Providers.Known("acme.lockers") {
		t.Error("it's still there", err)
	}
}

// What an admin installs has to work here, and its mistakes are named before that.
func TestCheck(t *testing.T) {
	for name, c := range map[string]struct{ code, want string }{
		"doesn't compile":    {"exports.lockers = {", "Acme lockers has a mistake in it: SyntaxError"},
		"has another kind":   {`exports.chests = { check() {}, list() {}, fetch() {} }`, "Acme lockers has a mistake in it: "},
		"lacks a function":   {`exports.lockers = { check() {}, list() {} }`, "Acme lockers has a mistake in it: "},
		"doesn't load":       {`undefined.x`, "Acme lockers has a mistake in it: TypeError"},
		"hides a failure":    {`exports.lockers = { check({ settings }) { try { fetch(settings.address) } catch {} }, list() { return [] }, fetch() { return "" } }`, "Acme lockers has a mistake in it: check: it has to throw"},
		"stumbles over it":   {`exports.lockers = { check({ settings }) { let r; try { r = fetch(settings.address) } catch {}; r.json() }, list() { return [] }, fetch() { return "" } }`, "Acme lockers has a mistake in it: TypeError"},
		"asks elsewhere":     {`exports.lockers = { check() { fetch("https://elsewhere.example.com") }, list() { return [] }, fetch() { return "" } }`, "Acme lockers has a mistake in it: "},
		"says what it wants": {`exports.lockers = { check() { throw problem("it's Christmas") }, list() { return [] }, fetch() { return "" } }`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			p := New(newHost(t), read(t, c.code, nil), Options{Ran: func(r Ran) { t.Error("nobody runs it yet", r) }})
			err := p.Check(t.Context())
			if c.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			crash, ok := errors.AsType[*api.Crash](err)
			if !ok || !strings.HasPrefix(err.Error(), c.want) || crash.Text == "" {
				t.Fatal(err)
			}
			if strings.Contains(err.Error(), "\n") || len(err.Error()) > 400 {
				t.Error("that's too much for a sentence", err)
			}
		})
	}
}

// Checking a plugin asks nobody, and that goes for a server that its author chose as well.
func TestCheckAsksNobody(t *testing.T) {
	outboundtest.Names(t, map[string]string{"api.example.com": "127.0.0.1"})
	code := `exports.lockers = { check() { try { fetch("https://api.example.com/me") } catch (e) { if (e.kind === "unreachable") throw e; throw new Error(e.kind) } }, list: () => [], fetch: () => "" }`
	f := read(t, code, func(_, store object) {
		store["network"] = append(store["network"].([]any), object{"host": "api.example.com"})
	})
	if err := New(newHost(t), f, Options{}).Check(t.Context()); err != nil {
		t.Error("it looked for the server", err)
	}
}

// Two stores in one file: the code exports both, whichever of them somebody opens.
func TestTwoKinds(t *testing.T) {
	code := `const one = (n) => ({ check() {}, list: () => [], fetch: () => n }); exports.lockers = one("a"); exports.chests = one("b")`
	f := read(t, code, func(all, store object) {
		other := maps.Clone(store)
		other["kind"], other["name"] = "chests", "Acme chests"
		all["provides"] = []any{store, other}
	})
	l := setUp(t, f, Options{}, lockers)
	for i, want := range []string{"a", "b"} {
		st, err := l.SecretStores()[i].Open(l.runtime(), map[string]string{"address": l.service.URL, "token": "open-sesame"})
		if err != nil {
			t.Fatal(err)
		}
		defer st.(io.Closer).Close()
		if got, err := st.Fetch(t.Context(), "12"); err != nil || got != want {
			t.Error(got, err)
		}
	}
}

// Without the lock only the language holds the code, so an ordinary host doesn't run it.
func TestWithoutALock(t *testing.T) {
	h := run.NewHost()
	defer h.Close()
	p := New(h, read(t, "", nil), Options{Ran: func(r Ran) { t.Error("it ran", r) }})
	err := p.Check(t.Context())
	if err == nil {
		t.Skip("this binary can lock itself")
	}
	if !errors.Is(err, run.ErrUnlocked) || !strings.Contains(err.Error(), "can't lock a plugin's process") {
		t.Fatal(err)
	}
	server := &integrationtest.Server{Status: 200}
	st, err := p.SecretStores()[0].Open(server.Runtime(nil), p.file.Provides[0].Example)
	if err != nil {
		t.Fatal(err)
	}
	defer st.(io.Closer).Close()
	if err := st.Check(t.Context()); !errors.Is(err, run.ErrUnlocked) {
		t.Fatal(err)
	}
}
