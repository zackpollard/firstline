package fit

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/plugin/run"
)

// signing signs in with a POST and keeps what it gets. Locker 13 has to be opened with another one first.
const signing = `
const say = { 401: "sign in again", 403: "this login may not do that", 404: "it has none" }
const ask = ({ settings, state }, method, path) => {
  state.pass ??= fetch(settings.address + "/login", { method: "POST" }).expect(say).text()
  return fetch(settings.address + path, { method, headers: { "x-pass": state.pass } }).expect(say).text()
}
exports.lockers = {
  check(at) { ask(at, "GET", "/me") },
  list(at) { ask(at, "GET", "/me"); return [] },
  fetch(at, key) {
    if (key === "13") ask(at, "POST", "/open")
    if (key === "14") { at.state.pass = "nonsense"; undefined.x }
    if (key === "15") { delete at.state.pass; throw problem("start over") }
    return ask(at, "GET", "/lockers/" + key)
  },
}`

// front gives out passes. Only the ones in valid are good.
type front struct {
	mu     sync.Mutex
	given  int
	valid  map[string]bool
	closed int // the status for every locker, if it isn't 0
}

func (f *front) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch pass := r.Header.Get("X-Pass"); {
	case r.URL.Path == "/login":
		f.given++
		pass = fmt.Sprint("pass-", f.given)
		f.valid[pass] = true
		fmt.Fprint(w, pass)
	case r.URL.Path == "/open": // its door is open to anybody who ever had a pass
	case !f.valid[pass]:
		w.WriteHeader(401)
	case f.closed != 0:
		w.WriteHeader(f.closed)
	default:
		fmt.Fprint(w, "with "+pass)
	}
}

func (f *front) revoke() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.valid = map[string]bool{}
}

func signIn(t testing.TB, o Options) (*lab, *front) {
	f := &front{valid: map[string]bool{}}
	return setUp(t, read(t, signing, nil), o, f.ServeHTTP), f
}

// fetch is one request of Firstline with one secret from a store.
func (l *lab) fetch(t testing.TB, key string, more map[string]string) (string, error) {
	t.Helper()
	return l.open(t, more).Fetch(t.Context(), key)
}

func TestASignInIsKept(t *testing.T) {
	l, _ := signIn(t, Options{})
	want := func(value string, more map[string]string) {
		t.Helper()
		if got, err := l.fetch(t, "12", more); err != nil || got != value {
			t.Fatalf("got %q, want %q: %v", got, value, err)
		}
	}
	want("with pass-1", nil)
	l.clock.Advance(59 * time.Minute)
	want("with pass-1", nil)
	l.clock.Advance(59 * time.Minute) // an hour after the last call, and not after the first
	want("with pass-1", nil)
	// Somebody else's login has nothing to do with it, and neither has another server.
	want("with pass-2", map[string]string{"token": "another-one"})
	want("with pass-3", map[string]string{"address": strings.Replace(l.service.URL, "127.0.0.1", "localhost", 1)})
	want("with pass-1", nil)
	l.clock.Advance(time.Hour)
	want("with pass-4", nil)
	l.Forget()
	want("with pass-5", nil)
	if n := len(l.states.kept); n != 1 {
		t.Error("it holds on to old ones", n)
	}
}

// A sign-in can end at any time, and nobody should notice.
func TestASignInThatHasEnded(t *testing.T) {
	l, f := signIn(t, Options{})
	if _, err := l.fetch(t, "12", nil); err != nil {
		t.Fatal(err)
	}
	f.revoke()
	l.took()
	if got, err := l.fetch(t, "12", nil); err != nil || got != "with pass-2" {
		t.Fatal(got, err)
	}
	asked, runs := l.took()
	if !slices.Equal(asked, []string{"GET /lockers/12", "POST /login", "GET /lockers/12"}) || len(runs) != 2 || runs[0].Crash != "" {
		t.Error(asked, runs)
	}
	if got, err := l.fetch(t, "12", nil); err != nil || got != "with pass-2" {
		t.Error("the new one isn't kept", got, err)
	}

	// The same within one request that has several secrets.
	st := l.open(t, nil)
	for _, want := range []string{"with pass-2", "with pass-3"} {
		if got, err := st.Fetch(t.Context(), "12"); err != nil || got != want {
			t.Error(got, want, err)
		}
		f.revoke()
	}

	// One that's new and still refused won't get better, and the next request begins anew.
	f.closed = http.StatusForbidden
	l.took()
	if _, err := l.fetch(t, "12", nil); says(err) != "Acme lockers: this login may not do that" {
		t.Error(err)
	}
	if asked, _ := l.took(); !slices.Equal(asked, []string{"GET /lockers/12", "POST /login", "GET /lockers/12"}) {
		t.Error("it went on asking", asked)
	}
	if _, err := l.fetch(t, "12", nil); err == nil {
		t.Error("it's closed")
	}
	if asked, _ := l.took(); !slices.Equal(asked, []string{"POST /login", "GET /lockers/12"}) {
		t.Error("it kept what was refused, or tried twice with a new one", asked)
	}
	// Nothing is wrong with the login if it's something else that fails.
	f.closed = 0
	if _, err := l.fetch(t, "12", nil); err != nil {
		t.Fatal(err)
	}
	f.closed = http.StatusNotFound
	l.took()
	if _, err := l.fetch(t, "12", nil); says(err) != "Acme lockers: it has none" {
		t.Error(err)
	}
	f.closed = 0
	if _, err := l.fetch(t, "12", nil); err != nil {
		t.Error(err)
	}
	if asked, _ := l.took(); !slices.Equal(asked, []string{"GET /lockers/12", "GET /lockers/12"}) {
		t.Error("it signed in again, or tried again", asked)
	}
}

// Whatever has changed something isn't repeated by itself.
func TestNoSecondTryAfterAChange(t *testing.T) {
	l, f := signIn(t, Options{})
	if _, err := l.fetch(t, "12", nil); err != nil {
		t.Fatal(err)
	}
	f.revoke()
	l.took()
	if _, err := l.fetch(t, "13", nil); says(err) != "Acme lockers: sign in again" {
		t.Error(err)
	}
	if asked, _ := l.took(); !slices.Equal(asked, []string{"POST /open", "GET /lockers/13"}) {
		t.Error("it opened the door twice", asked)
	}
	if got, err := l.fetch(t, "12", nil); err != nil || got != "with pass-2" {
		t.Error("it kept what was refused", got, err)
	}
}

func TestStateOfACallThatFails(t *testing.T) {
	l, _ := signIn(t, Options{State: json.RawMessage(`{"pass":"from the test"}`)})
	if _, err := l.fetch(t, "12", nil); err != nil {
		t.Fatal(err)
	}
	if asked, _ := l.took(); !slices.Equal(asked, []string{"GET /lockers/12", "POST /login", "GET /lockers/12"}) {
		t.Error("the first call doesn't find the state from the options", asked)
	}
	l.Forget()
	if _, err := l.fetch(t, "12", nil); err != nil {
		t.Fatal(err)
	}
	if asked, _ := l.took(); len(asked) != 3 {
		t.Error("it doesn't begin again with the state from the options", asked)
	}
	// A crash leaves nothing behind.
	if _, err := l.fetch(t, "14", nil); says(err) != "Acme lockers has a mistake in it. Its page says more" {
		t.Error(err)
	}
	if got, err := l.fetch(t, "12", nil); err != nil || got != "with pass-2" {
		t.Error(got, err)
	}
	// Code that empties it has a reason, even if it fails then.
	if _, err := l.fetch(t, "15", nil); says(err) != "Acme lockers: start over" {
		t.Error(err)
	}
	if got, err := l.fetch(t, "12", nil); err != nil || got != "with pass-3" {
		t.Error(got, err)
	}
}

func TestTheLaterStateStays(t *testing.T) {
	var s states
	now := time.Now()
	a, b := json.RawMessage(`{"n":1}`), json.RawMessage(`{"n":2}`)
	key := keyOf("lockers", map[string]string{"address": "x"})
	s.keep(key, a, now)
	s.keep(key, b, now)
	s.drop(key, a) // a slower call hears only now that its own was refused
	if got := s.get(key, now); string(got) != string(b) {
		t.Error(string(got))
	}
	s.keep(key, json.RawMessage(`{}`), now)
	if len(s.kept) != 0 {
		t.Error("it keeps nothing at all as if it were something")
	}
	if keyOf("a", map[string]string{"b": "c"}) == keyOf("a", map[string]string{"b": "d"}) || keyOf("a", nil) == keyOf("b", nil) {
		t.Error("different settings share a state")
	}
}

// Many at once: the race detector and the counts say whether they get in each other's way.
func TestManyAtOnce(t *testing.T) {
	l, f := signIn(t, Options{})
	var wg sync.WaitGroup
	for n := range 12 {
		wg.Go(func() {
			if n%4 == 3 {
				f.revoke()
			}
			got, err := l.fetch(t, "12", nil)
			if err != nil && says(err) != "Acme lockers: sign in again" || err == nil && !strings.HasPrefix(got, "with pass-") {
				t.Error(got, err)
			}
		})
	}
	wg.Wait()
	l.Close()
	if _, err := l.fetch(t, "12", nil); !errors.Is(err, run.ErrClosed) {
		t.Error(err)
	}
}
