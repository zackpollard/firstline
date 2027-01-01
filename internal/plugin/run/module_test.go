package run

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/plugin/api"
	"github.com/zackpollard/firstline/internal/plugin/module"
	made "github.com/zackpollard/firstline/internal/plugin/module/moduletest"
)

// These name modules that are there already, packed or not.
const (
	hostileEnv = "FIRSTLINE_TEST_MODULE"
	awsEnv     = "FIRSTLINE_TEST_AWS"
)

// wasm is one of the modules in testdata, packed.
func wasm(t testing.TB, name, env string) []byte {
	t.Helper()
	path := os.Getenv(env)
	if path == "" {
		out, _ := built.LoadOrStore("module "+name, sync.OnceValues(func() (string, error) {
			sources, _ := filepath.Glob("testdata/modules/*/*")
			for _, path := range sources { // see build
				_, _ = os.ReadFile(path)
			}
			dir, err := os.MkdirTemp("", "firstline-plugin-")
			if err != nil {
				return "", err
			}
			temporary = append(temporary, dir)
			out := filepath.Join(dir, name+".wasm")
			cmd := exec.Command("go", "build", "-buildmode=c-shared", "-trimpath", "-ldflags=-s -w", "-o", out, "./"+name)
			cmd.Dir = "testdata/modules"
			cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm", "CGO_ENABLED=0")
			if said, err := cmd.CombinedOutput(); err != nil {
				return "", fmt.Errorf("%w: %s", err, said)
			}
			return out, nil
		}))
		var err error
		if path, err = out.(func() (string, error))(); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return made.Pack(b)
}

var compiledBefore sync.Map

// compiled adds a plugin whose module needn't be compiled any more, because another test has done that.
func compiled(t testing.TB, h *Host, packed []byte) *Plugin {
	t.Helper()
	type result struct {
		machine
		err error
	}
	first, _ := compiledBefore.LoadOrStore(sha256.Sum256(packed), sync.OnceValue(func() result {
		p := host(t).Module(packed, 0)
		_, err := p.Compile(context.Background())
		return result{p.machine, err}
	}))
	r := first.(func() result)()
	if r.err != nil {
		t.Fatal(says(r.err))
	}
	p := h.Module(packed, r.took)
	p.machine = r.machine
	return p
}

// hostile is the module that can do everything, and is a plugin with tools.
func hostile(t testing.TB) (*Plugin, api.Opening) {
	return compiled(t, host(t), wasm(t, "hostile", hostileEnv)), api.Opening{Family: "tools", Kind: "x"}
}

func tool(name string) Call { return Call{Fn: "tools." + name} }

// From the packed file to an answer, in the way that a caller sees it.
func TestAModule(t *testing.T) {
	packed := wasm(t, "hostile", hostileEnv)
	h := host(t)
	p := h.Module(packed, 0)
	if startsOf(h) != 0 || p.Ready() {
		t.Error("it's compiled before anybody wanted that")
	}
	c, err := p.Compile(t.Context())
	if err != nil {
		t.Fatal(says(err))
	}
	if again, err := p.Compile(t.Context()); again != c || err != nil || !p.Ready() || startsOf(h) != 1 {
		t.Errorf("%+v, and then %+v %v, with %d children", c, again, err, startsOf(h))
	}
	file, _ := module.Unpack(packed)
	if sum := sha256.Sum256(file); c.Digest != hex.EncodeToString(sum[:]) || c.Took < 100*time.Millisecond || c.Took > 20*time.Second {
		t.Errorf("%+v", c)
	}

	scope, _ := serving(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Set-Cookie", "a=1")
		w.Header().Add("Set-Cookie", "b=2")
		fmt.Fprintf(w, "%s %s", r.Method, r.Header.Get("X-Test"))
	})
	o := api.Opening{Family: "tools", Kind: "x", Settings: map[string]any{"n": 1, "off": nil}, Unread: []string{"token"}}
	for _, c := range []struct {
		name string
		in   any
		want string
	}{
		{"good", nil, "7"},
		{"echo", map[string]int{"door": 7}, `{"body":"","in":{"door":7},"kind":"x","settings":{"n":1,"off":null},"unread":["token"]}`},
		{"asks", scope.Settings["address"], `{"body":"GET yes","cookies":["a=1","b=2"],"problem":null,"status":200}`},
	} {
		if out, err := once(t.Context(), p, o, Call{Fn: "tools." + c.name, In: c.in, Scope: fresh(scope)}); out != c.want {
			t.Errorf("%s: %s %s", c.name, out, says(err))
		}
	}
	if out, err := once(t.Context(), p, o, Call{Fn: "check"}); out != "" || err != nil {
		t.Errorf("%q %s", out, says(err))
	}
	// A source gets its message beside the rest.
	out, err := once(t.Context(), p, api.Opening{Family: "source", Kind: "x"}, Call{Fn: "echo", In: api.Message{Headers: map[string]string{"a": "b"}}, Text: []byte("a message")})
	if !strings.Contains(out, `"body":"a message"`) || !strings.Contains(out, `"in":{"headers":{"a":"b"}}`) {
		t.Error(out, says(err))
	}
	if n := startsOf(h); n != 2 {
		t.Errorf("%d children started", n)
	}

	// What it keeps is there at the next call, also after its process has ended.
	s := p.Open(o)
	defer s.Close()
	for n, name := range []string{"counts", "counts", "says no", "counts", "counts"} {
		out, err := s.Do(t.Context(), tool(name))
		want := []string{"0", "1", `problem: {"kind":"refused","text":"no"}`, "40", "41"}[n]
		if string(out)+says(err) != want {
			t.Errorf("%d: %s%s, want %s", n, out, says(err), want)
		}
		letGo(p)
	}
}

// These get no further than their own call. Whoever calls next hears nothing of it. What doesn't end by
// itself has a second, and may need another one to be stopped, and one more because its process has to be
// killed. The rest has the time that it takes to get there on a busy computer.
func TestHostileModules(t *testing.T) {
	for name, want := range map[string]string{
		"a loop":                    "deadline",
		"all memory":                "crash: ",
		"a string that doubles":     "crash: ",
		"a buffer beyond the limit": "crash: ",
		"calling itself":            "",
		"collecting garbage":        "deadline",
		"a thousand goroutines":     "deadline",
		"a large answer":            "crash: tools.a large answer returned more than 2 MB",
		"a large crash":             "",
		"a flood of lines":          "deadline",
		"a flood of output":         "deadline",
		"an hour of sleep":          "deadline",
		"a deadlock":                "crash: ",
		"an exit":                   "crash: it ended itself with code 0",
		"a panic":                   "crash: panic: on purpose",
		"asking for ever":           "crash: fetch: ",
		"a wild pointer":            "crash: ",
		"words from nowhere":        "crash: it named a place outside of its memory",
		"words without end":         "crash: it named a place outside of its memory",
		"an answer to nowhere":      "crash: ",
		"half a sentence":           "crash: ",
		"two ends":                  "crash: it went on after it had said that it's done",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p, o := hostile(t)
			good := func() {
				t.Helper()
				if out, err := once(limit(t, 10*time.Second), p, o, tool("good")); out != "7" {
					t.Fatalf("%s %s", out, says(err))
				}
			}
			good()
			most := time.Second
			if strings.HasPrefix(want, "crash: ") {
				most = 20 * time.Second
			}
			at := time.Now()
			s := p.Open(o)
			out, err := s.Do(limit(t, most), tool(name))
			took := time.Since(at)
			t.Logf("%v: %.60s %.150s, and it wrote %d bytes", took.Round(time.Millisecond), out, says(err), len(s.Said()))
			if took > most+grace+1500*time.Millisecond {
				t.Errorf("it had %v", most)
			}
			if err == nil || !strings.Contains(says(err), want) || len(says(err)) > 10<<10 || len(s.Said()) > api.LogSize {
				t.Errorf("%.300s, and %d bytes written", says(err), len(s.Said()))
			}
			good()
		})
	}
}

// WASI has names for all of this, and there's nothing behind them.
func TestWhatAModuleFinds(t *testing.T) {
	p, o := hostile(t)
	out, err := once(t.Context(), p, o, tool("looks around"))
	var found map[string]string
	if json.Unmarshal([]byte(out), &found) != nil || len(found) != 7 || found["the environment"] != "0 0" {
		t.Fatal(out, says(err))
	}
	for what, said := range found {
		if said == "<nil>" {
			t.Errorf("%s worked", what)
		}
	}
}

// A module can't be interrupted, so whoever comes meanwhile runs beside it. Neither a collection of
// garbage nor a missing processor may hold them up, and its end is theirs only if they were in there.
func TestCallsBesideAModuleThatCalculates(t *testing.T) {
	p, o := hostile(t)
	if _, err := once(t.Context(), p, o, tool("good")); err != nil {
		t.Fatal(says(err))
	}
	spins := make(chan error, 1)
	go func() {
		_, err := once(limit(t, 1500*time.Millisecond), p, o, tool("a loop"))
		spins <- err
	}()
	time.Sleep(100 * time.Millisecond)
	var took []time.Duration
	for {
		select {
		case err := <-spins:
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Error(says(err))
			}
			slices.Sort(took)
			t.Logf("%d calls beside it, half of them within %v and the slowest after %v", len(took), took[len(took)/2], took[len(took)-1])
			if len(took) < 5 || took[len(took)/2] > 200*time.Millisecond {
				t.Error("they waited for it")
			}
			return
		default:
			at := time.Now()
			if out, err := once(t.Context(), p, o, Call{Fn: "tools.echo", In: strings.Repeat("x", 10_000)}); err != nil {
				t.Errorf("%.100s %s", out, says(err))
			}
			took = append(took, time.Since(at))
		}
	}
}

// The two seconds are counted for a whole process, so with others in it nobody knows whose they were.
// Then a call runs once more, alone, unless it has changed something.
func TestWhoCalculatedForTooLong(t *testing.T) {
	scope, _ := serving(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "{}") })
	in := scope.Settings["address"]
	p, o := hostile(t)
	do := func(name string) (string, error) {
		return once(t.Context(), p, o, Call{Fn: "tools." + name, In: in, Scope: fresh(scope)})
	}
	if _, err := do("a loop"); says(err) != "crash: it calculated for more than 2 seconds" {
		t.Error("alone:", says(err))
	}
	// One sleeps while the other works honestly, with a request before its two seconds are over.
	var wg sync.WaitGroup
	for _, name := range []string{"works", "naps"} {
		wg.Go(func() {
			if out, err := do(name); out != "7" {
				t.Error(name, out, says(err))
			}
		})
	}
	wg.Wait()
	// This one has changed something, so it isn't repeated. It hears that it may have been somebody else.
	changed := make(chan error, 1)
	go func() { _, err := do("changes"); changed <- err }()
	wg.Go(func() {
		if out, err := do("works"); out != "7" {
			t.Error("beside a loop:", out, says(err))
		}
	})
	if err := <-changed; says(err) != "crash: it calculated for more than 2 seconds, or another call beside it did" {
		t.Error("changes:", says(err))
	}
	wg.Wait()
}

// Eight want 40 MB each, where three fit at most. One that goes without runs once more, alone, and nobody
// loses the process.
func TestModulesThatShareTheMemory(t *testing.T) {
	p, o := hostile(t)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if out, err := once(limit(t, time.Minute), p, o, tool("hungry")); out != "41943040" {
				t.Error(out, says(err))
			}
		})
	}
	wg.Wait()
	if started(p) != 1 || crashes(p) != 0 {
		t.Errorf("%d children started, %d crashed", started(p), crashes(p))
	}
}

// Large answers from four at once are garbage quickly, and that has to stay below the limit too.
func TestLargeAnswersFromModules(t *testing.T) {
	large := strings.Repeat("y", 2<<20)
	scope, _ := serving(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, large) })
	scope.Settings["address"] += "/"
	p, o := hostile(t)
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			for range 10 {
				if out, err := once(t.Context(), p, o, tool("large")); len(out) != 2<<20 {
					t.Errorf("%d bytes, %s", len(out), says(err))
				}
				if _, err := once(t.Context(), p, o, Call{Fn: "tools.asks", In: scope.Settings["address"], Scope: fresh(scope)}); err != nil && !strings.Contains(says(err), "more than 2 MB") {
					t.Error(says(err))
				}
			}
		})
	}
	wg.Wait()
	if started(p) != 1 {
		t.Errorf("%d children started", started(p))
	}
}

// The worst that modules can do together: one takes all the memory it can get, others are compiled the
// whole time, and pages have to go out through a third. In 512 MB only one of the first two is awake.
func TestGreedyModules(t *testing.T) {
	h := host(t)
	name, env := "hostile", hostileEnv
	if os.Getenv(awsEnv) != "" {
		name, env = "aws", awsEnv
	}
	large := wasm(t, name, env)
	greedy, pages := compiled(t, h, wasm(t, "hostile", hostileEnv)), compiled(t, h, wasm(t, "hostile", hostileEnv))
	ctx, enough := context.WithTimeout(t.Context(), 2*time.Minute)
	defer enough()
	var all sync.WaitGroup
	made, one := 0, make(chan bool, 1)
	all.Go(func() {
		defer close(one)
		for ctx.Err() == nil {
			p := h.Module(large, time.Second)
			if _, err := p.Compile(ctx); err == nil {
				if made++; made == 1 {
					one <- true
				}
			} else if !errors.Is(err, ErrCompiling) {
				t.Error(says(err))
			}
			p.Close()
		}
	})
	for range 4 {
		all.Go(func() {
			for ctx.Err() == nil {
				_, _ = once(ctx, greedy, api.Opening{Family: "tools", Kind: "x"}, tool("all memory"))
			}
		})
	}
	for n := range 10 {
		at := time.Now()
		if out, err := once(limit(t, 10*time.Second), pages, api.Opening{Family: "channel", Kind: "x"}, Call{Fn: "good"}); out != "7" {
			t.Errorf("page %d after %v: %s", n, time.Since(at), says(err))
		}
		time.Sleep(500 * time.Millisecond)
	}
	<-one
	enough()
	all.Wait()
	if made == 0 {
		t.Error("nothing was compiled beside them")
	}
	t.Logf("with %d awake at once, %d children started, and %d modules were compiled", h.most, startsOf(h), made)
}

// What a call had is back before the next one gets its turn. With 64 MB each two fit, and a third one
// would go without.
func TestAModulesMemoryIsBackAtOnce(t *testing.T) {
	p := compiled(t, host(t), made.Pack(made.Module{Pages: 1024, Says: [][2]string{{`{"op":"done"}`, "7"}}}.Bytes()))
	o := api.Opening{Family: "tools", Kind: "x"}
	var wg sync.WaitGroup
	var short atomic.Int64
	for range 2 {
		wg.Go(func() {
			for range 300 {
				s := p.Open(o)
				ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
				now := time.Now()
				_, err := s.try(ctx, ctx, calling{Fn: "check"}, Call{}, false)
				if err != nil {
					short.Add(1)
					t.Logf("%v after %v", err, time.Since(now))
				}
				cancel()
				s.Close()
			}
		})
	}
	wg.Wait()
	if short.Load() > 0 || started(p) != 1 {
		t.Errorf("of 600 calls %d went without memory, with %d children", short.Load(), started(p))
	}
}
