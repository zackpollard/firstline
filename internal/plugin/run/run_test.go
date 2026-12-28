package run

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/plugin/api"
	"github.com/zackpollard/firstline/internal/plugin/cage"
)

const lockers = `
const ask = ({ address }, path) =>
  fetch(address + path).expect({ 401: "it refused. Check the token", 404: "it has no locker with this number" }).json()

exports.lockers = {
  check({ settings }) { ask(settings, "/me") },
  list({ settings }) { return ask(settings, "/lockers").map((l) => ({ key: l.number, name: l.label })) },
  fetch({ settings }, number) { return ask(settings, "/lockers/" + number).secret },
}`

// A whole plugin, from the first call to the last.
func TestASecretStore(t *testing.T) {
	scope, service := serving(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Header.Get("Authorization") != "Bearer private-value":
			w.WriteHeader(401)
		case r.URL.Path == "/me":
			fmt.Fprint(w, "{}")
		case r.URL.Path == "/lockers":
			fmt.Fprint(w, `[{"number":"12","label":"Cellar"},{"number":"13"}]`)
		case r.URL.Path == "/lockers/12":
			fmt.Fprint(w, `{"secret":"open sesame"}`)
		default:
			w.WriteHeader(404)
		}
	})
	scope.Network[0].Headers = map[string]string{"Authorization": "Bearer {token}"}
	scope.Settings["token"] = "private-value"
	s := plugin(t, lockers).Open(api.Opening{Family: "secretStore", Kind: "lockers", Settings: map[string]any{"address": service.URL}, Unread: []string{"token"}})
	defer s.Close()
	call := func(fn string, in any) (api.Raw, Report, error) {
		c := fresh(scope)
		out, err := s.Do(t.Context(), Call{Fn: fn, In: in, Scope: c})
		return out, c.Report(), err
	}
	out, did, err := call("check", nil)
	if err != nil || api.ReadNothing(out) != nil || !did.Worked || did.Last != 200 || did.Changed != "" {
		t.Fatal(says(err), string(out), did)
	}
	out, _, err = call("list", nil)
	if keys, e := api.ReadStoreKeys(out); err != nil || e != nil || len(keys) != 2 || keys[0] != (api.StoreKey{Key: "12", Name: "Cellar"}) {
		t.Fatal(says(err), says(e), keys)
	}
	out, _, err = call("fetch", "12")
	if text, e := api.ReadText(out); err != nil || e != nil || text != "open sesame" {
		t.Fatal(says(err), says(e), text)
	}
	if _, did, err = call("fetch", "14"); says(err) != `problem: {"kind":"status","text":"it has no locker with this number","code":404,"ours":true}` || did.Last != 404 {
		t.Fatal(says(err), did)
	}
	scope.Settings["token"] = "another"
	if _, did, err = call("check", nil); !strings.Contains(says(err), "Check the token") || did.Worked || did.Last != 401 {
		t.Fatal(says(err), did)
	}
}

func TestASourceAndItsWrongEntries(t *testing.T) {
	p := plugin(t, `exports.home={parse(_,{headers,body}){const m=JSON.parse(body);if(!m.alerts)throw problem("this isn't from Home",{kind:"invalid",field:"body"});return m.alerts.map(a=>({key:a.id,state:a.on?"firing":"ok",labels:{room:headers["x-room"]}}))}}`)
	o := api.Opening{Family: "source", Kind: "home"}
	parse := func(body string) (api.Raw, error) {
		return p.Open(o).Do(t.Context(), Call{Fn: "parse", In: map[string]any{"headers": map[string]string{"x-room": "cellar"}}, Text: []byte(body)})
	}
	out, err := parse(`{"alerts":[{"id":"a","on":true},{"id":7},{"id":"b"}]}`)
	got, wrong, e := api.ReadSignals(out)
	if err != nil || e != nil || len(got) != 2 || got[0].State != "firing" || got[1].Labels["room"] != "cellar" || wrong == nil || wrong.Count != 1 {
		t.Fatal(says(err), says(e), got, wrong)
	}
	if _, err = parse(`{}`); says(err) != `problem: {"kind":"invalid","field":"body","text":"this isn't from Home"}` {
		t.Fatal(says(err))
	}
	if _, err = parse(``); !strings.HasPrefix(says(err), "crash: SyntaxError") {
		t.Fatal(says(err))
	}
}

func TestStateGoesFromSessionToSession(t *testing.T) {
	p, o := tools(t, map[string]string{"count": `state.n=(state.n??0)+1;return state.n`, "die": `state.n=9;undefined.x`})
	for want := 1; want < 4; want++ {
		s := p.Open(o)
		out, err := s.Do(t.Context(), Call{Fn: "tools.count"})
		if err != nil || string(out) != fmt.Sprint(want) || string(s.State()) != fmt.Sprintf(`{"n":%d}`, want) {
			t.Fatal(string(out), says(err), string(s.State()))
		}
		if _, err := s.Do(t.Context(), Call{Fn: "tools.die"}); !strings.HasPrefix(says(err), "crash: ") {
			t.Fatal(says(err))
		}
		o.State = s.State()
		s.Close()
	}
	// A session outlives its process.
	s := p.Open(o)
	for want := 4; want < 6; want++ {
		if out, err := s.Do(t.Context(), Call{Fn: "tools.count"}); string(out) != fmt.Sprint(want) {
			t.Fatal(string(out), says(err))
		}
		letGo(p)
	}
	// Nothing else is left of a session: not even another one of the same plugin sees it.
	p, o = tools(t, map[string]string{"set": `globalThis.left=(globalThis.left??0)+1;Array.prototype.map=null;return left`})
	for range 2 {
		if out, err := once(t.Context(), p, o, Call{Fn: "tools.set"}); out != "1" {
			t.Fatal(out, says(err))
		}
	}
}

func TestWhatItSaysStaysOutOfErrors(t *testing.T) {
	p, o := tools(t, map[string]string{"a": `console.log("line one");throw new Error("private-value")`, "b": `throw problem("private-value")`, "c": `return 1`})
	s := p.Open(o)
	defer s.Close()
	for _, fn := range []string{"tools.a", "tools.b"} {
		_, err := s.Do(t.Context(), Call{Fn: fn})
		if err == nil || strings.Contains(err.Error(), "private") || strings.Contains(fmt.Sprintf("%v %+v %s", err, err, err), "private") {
			t.Errorf("%v", err)
		}
		if fn == "tools.a" && s.Said() != "line one\n" {
			t.Errorf("%q", s.Said())
		}
	}
	if _, err := s.Do(t.Context(), Call{Fn: "tools.c"}); err != nil || s.Said() != "" {
		t.Error(says(err), s.Said())
	}
}

// A child gets nothing that isn't meant for it: no environment, no file, and no place to look from.
func TestWhatAChildInherits(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("there's no /proc here")
	}
	t.Setenv("FIRSTLINE_SECRET", "private-value")
	open, err := os.CreateTemp(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer open.Close()
	// This one isn't locked, so it can look.
	out, err := once(t.Context(), attacker(t, "lie", "inherits").Plugin(cage.Script, nil), api.Opening{Family: "tools", Kind: "x"}, Call{Fn: "check", Scope: &Scope{}})
	if err != nil || strings.Contains(out, "private-value") || strings.Contains(out, filepath.Dir(open.Name())) || !strings.Contains(out, `"folder":"/"`) {
		t.Error(out, says(err))
	}
	p, o := tools(t, map[string]string{"a": `return new Date(2026,6,1).toISOString()`})
	if out, err := once(t.Context(), p, o, Call{Fn: "tools.a"}); out != `"2026-07-01T00:00:00.000Z"` { // and no zone
		t.Fatal(out, says(err))
	}
	proc := fmt.Sprintf("/proc/%d/", pid(t, p))
	status, _ := os.ReadFile(proc + "status")
	for _, want := range []string{"NoNewPrivs:\t1", "Seccomp:\t2"} {
		if !strings.Contains(string(status), want) {
			t.Errorf("%s isn't in %s", want, status)
		}
	}
	// It isn't dumpable, so nobody with the same user can look into it. Root can.
	for _, name := range []string{"environ", "mem", "maps"} {
		if f, err := os.Open(proc + name); err == nil {
			b, _ := io.ReadAll(io.LimitReader(f, 1<<16))
			f.Close()
			if os.Getuid() != 0 || strings.Contains(string(b), "private-value") {
				t.Errorf("%s can be read", name)
			}
		}
	}
	limits, _ := os.ReadFile(proc + "limits")
	for name, want := range map[string]string{"core file size": "0", "open files": "0", "file size": "0", "locked memory": "0", "stack size": "8388608", "data size": "201326592", "address space": "4294967296"} {
		_, rest, _ := strings.Cut(string(limits), "\nMax "+name+" ")
		if got := strings.Fields(rest); len(got) < 2 || got[0] != want || got[1] != want {
			t.Errorf("the limit for %s isn't %s in\n%s", name, want, limits)
		}
	}
	if score, _ := os.ReadFile(proc + "oom_score_adj"); strings.TrimSpace(string(score)) != "1000" {
		t.Errorf("oom_score_adj is %s", score)
	}
	threads, _ := os.ReadDir(proc + "task")
	if len(threads) < 2 {
		t.Error("it has no other threads")
	}
	for _, thread := range threads {
		if status, _ := os.ReadFile(proc + "task/" + thread.Name() + "/status"); !strings.Contains(string(status), "Seccomp:\t2") {
			t.Errorf("thread %s doesn't have the filter", thread.Name())
		}
		stat, _ := os.ReadFile(proc + "task/" + thread.Name() + "/stat")
		if _, rest, ok := strings.Cut(string(stat), ") "); ok && strings.Fields(rest)[16] != "10" {
			t.Errorf("thread %s has the priority %s", thread.Name(), strings.Fields(rest)[16])
		}
	}
}

func pid(t testing.TB, p *Plugin) int {
	t.Helper()
	p.host.mu.Lock()
	defer p.host.mu.Unlock()
	if p.now == nil {
		t.Fatal("it doesn't run")
	}
	return p.now.pid
}
