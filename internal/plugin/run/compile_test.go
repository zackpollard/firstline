package run

import (
	"context"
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
	made "github.com/zackpollard/firstline/internal/plugin/module/moduletest"
)

var aTool = api.Opening{Family: "tools", Kind: "x"}

// little is a module that answers with its number. It compiles in no time.
func little(n int) []byte {
	return made.Pack(made.Module{Says: [][2]string{{`{"op":"done"}`, fmt.Sprint(n)}}}.Bytes())
}

// roles notes what a host starts, one after the other.
type roles struct {
	mu  sync.Mutex
	all []string
}

func (r *roles) of(h *Host) {
	start := h.start
	h.start = func(role string) *exec.Cmd {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.all = append(r.all, role)
		return start(role)
	}
}

func (r *roles) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.all, " ")
}

// lying starts the attacker in the place of whatever compiles, and a real child for the rest.
func lying(t testing.TB, h *Host, how string) {
	real, liar := h.start, build(t, "attacker", attackerEnv)
	h.start = func(role string) *exec.Cmd {
		if cmd := real(role); !strings.HasPrefix(role, "compile") {
			return cmd
		}
		return exec.Command(liar, "lie", how, role)
	}
}

// compiling waits until a module is being compiled, and returns the process.
func compiling(t testing.TB, h *Host) *process {
	t.Helper()
	for range 500 {
		h.mu.Lock()
		at := slices.IndexFunc(h.awake, func(pr *process) bool { return compiles(pr.role) })
		if at >= 0 {
			pr := h.awake[at]
			h.mu.Unlock()
			pr.mu.Lock()
			pid := pr.pid
			pr.mu.Unlock()
			if pid != 0 {
				return pr
			}
		} else {
			h.mu.Unlock()
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("nothing is compiled")
	return nil
}

// The quick ones go first, one that nobody knows goes last, equal ones keep their order, and each stands
// in the queue once.
func TestTheQueueForCompiling(t *testing.T) {
	h := host(t)
	h.most = 0 // nothing gets a place
	var all []*Plugin
	took := []time.Duration{time.Hour, 0, 9 * time.Second, 80 * time.Millisecond, time.Second, time.Second, 0}
	for range 2 {
		for i, d := range took {
			if len(all) < len(took) {
				all = append(all, h.Module(little(i), d))
			}
			if all[i].Ready() {
				t.Fatal("it can't be ready")
			}
		}
	}
	var order []int
	for _, p := range h.queue {
		order = append(order, slices.Index(all, p))
	}
	if want := []int{3, 4, 5, 2, 1, 6}; !slices.Equal(order, want) { // the first one waits for its place already
		t.Error(order, "and not", want)
	}
	if len(h.waiting) != 1 || h.waiting[0].plugin != all[0] {
		t.Errorf("%d wait for a place", len(h.waiting))
	}
	// Whoever waits hears that it's over.
	done := make(chan error, 3)
	for _, p := range all[:3] {
		go func() { _, err := p.Compile(context.Background()); done <- err }()
	}
	time.Sleep(50 * time.Millisecond)
	all[2].Close()
	if err := <-done; !errors.Is(err, ErrClosed) {
		t.Error(err)
	}
	h.Close()
	for range 2 {
		if err := <-done; !errors.Is(err, ErrClosed) {
			t.Error(err)
		}
	}
}

// In little memory compiling takes the only place. Whoever waited for one before the second module gets
// it before that.
func TestATurnBetweenTwoModules(t *testing.T) {
	h := host(t)
	h.most = 1
	started := &roles{}
	started.of(h)
	c := caller{t, newGate(t)}
	busy := c.start(h.Script([]byte(both)), false, "busy")
	c.arrives("busy")
	one, two := h.Module(little(1), 0), h.Module(little(2), 0)
	if one.Ready() || two.Ready() {
		t.Error("they aren't compiled yet")
	}
	next := c.start(h.Script([]byte(both)), false, "next")
	c.nobody()
	c.g.let("next")
	c.g.let("busy")
	c.ends(busy)
	c.ends(next)
	for n, p := range []*Plugin{one, two} {
		if out, err := once(limit(t, soon), p, aTool, Call{Fn: "check"}); out != fmt.Sprint(n+1) {
			t.Error(out, says(err))
		}
	}
	if got := started.String(); !strings.HasPrefix(got, "script compile-new script compile-new module") {
		t.Error(got)
	}
}

// A page doesn't wait until somebody else's module is compiled, and hears at once that its own isn't.
func TestAPageBesideCompiling(t *testing.T) {
	h := host(t)
	h.most = 1
	lying(t, h, "compiles-slowly")
	p := h.Module(little(1), 0)
	if p.Ready() {
		t.Fatal("it can't be ready")
	}
	pr := compiling(t, h)
	c := caller{t, newGate(t)}
	c.g.let("page")
	c.ends(c.start(h.Script([]byte(both)), true, "page"))
	if p.Ready() {
		t.Error("it can't be ready yet")
	}
	// Whoever wants it all the same waits on their own time, and hears why it was for nothing.
	at := time.Now()
	_, err := once(limit(t, 300*time.Millisecond), p, api.Opening{Family: "channel", Kind: "x"}, Call{Fn: "send"})
	if !errors.Is(err, ErrCompiling) || !errors.Is(err, context.DeadlineExceeded) || time.Since(at) > soon {
		t.Errorf("%v after %v", err, time.Since(at))
	}
	// Removing the plugin ends the work.
	p.Close()
	select {
	case <-pr.gone:
	case <-time.After(soon):
		t.Error("it's still being compiled")
	}
}

// Something ends the process from outside, as a container without memory does. The module isn't at
// fault, so it's tried again, and whoever waits goes on waiting. Each time that takes twice as long, and
// others get their turn meanwhile.
func TestCompilingThatSomethingEnds(t *testing.T) {
	h := host(t)
	var mu sync.Mutex
	var starts []time.Time
	start := h.start
	h.start = func(role string) *exec.Cmd {
		mu.Lock()
		defer mu.Unlock()
		starts = append(starts, time.Now())
		return start(role)
	}
	p := h.Module(wasm(t, "hostile", hostileEnv), time.Second)
	ctx, cancel := context.WithCancel(t.Context())
	first := make(chan error, 1)
	go func() { _, err := p.Compile(ctx); first <- err }()
	var ends []time.Time
	for n := range 2 {
		pr := compiling(t, h)
		ends = append(ends, time.Now())
		pr.end()
		endings(t, p, n+1)
	}
	if _, err := h.Module(little(1), 0).Compile(t.Context()); err != nil { // the third to start
		t.Error(says(err))
	}
	cancel()
	if err := <-first; !errors.Is(err, ErrCompiling) || !strings.Contains(err.Error(), "ended the process 2 times. Usually this computer has too little memory") {
		t.Error(err)
	}
	if out, err := once(limit(t, time.Minute), p, aTool, tool("good")); out != "7" {
		t.Error(out, says(err))
	}
	if p.ended != 0 || len(p.ends) > 0 {
		t.Errorf("%d and %d ends count against it", p.ended, len(p.ends))
	}
	mu.Lock()
	defer mu.Unlock()
	if len(starts) != 5 || starts[1].Sub(ends[0]) < h.pause || starts[3].Sub(ends[1]) < 2*h.pause {
		t.Errorf("%d children started, at %v, and two ended at %v", len(starts), starts, ends)
	}
}

// endings waits until a module's process was ended that often.
func endings(t testing.TB, p *Plugin, n int) {
	t.Helper()
	for range 500 {
		p.host.mu.Lock()
		got := p.ended
		p.host.mu.Unlock()
		if got >= n {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("nothing ends it")
}

// One that does nothing at all doesn't keep the others from their turn for ever.
func TestCompilingThatStandsStill(t *testing.T) {
	h := host(t)
	lying(t, h, "compiles-slowly")
	h.slow = 300 * time.Millisecond
	p := h.Module(little(1), 0)
	if p.Ready() {
		t.Error("it's compiled")
	}
	endings(t, p, 2)
}

// Whatever a module does to whoever compiles it, that's said once and never tried again. The text is for
// its author.
func TestModulesThatAreRefused(t *testing.T) {
	section := func(id byte, content string) string {
		return "\x00asm\x01\x00\x00\x00" + string(id) + string(rune(len(content))) + content
	}
	const huge = "\xff\xff\xff\xff\x0f"
	files := map[string][2]string{
		"nothing":           {"", "it isn't a module"},
		"a script":          {"exports.x = {}", "it isn't a module"},
		"a component":       {"\x00asm\x0d\x00\x01\x00", "it isn't a module"},
		"no exports":        {"\x00asm\x01\x00\x00\x00", "doesn't export firstline"},
		"4 GB at the start": {string(made.Module{Pages: 65536}.Bytes()), ""},
		"65 MB, too":        {string(made.Module{Pages: 1040}.Bytes()), "over limit of 1024 pages"},
		"a newer import":    {string(made.Module{Imports: [][]byte{made.Function("firstline_1", "rows", made.Call)}}.Bytes()), "A newer one may"},
		"a section of 4 GB": {"\x00asm\x01\x00\x00\x00\x01" + huge, ""},
	}
	for name, id := range map[string]byte{"types": 1, "imports": 2, "functions": 3, "tables": 4, "memories": 5, "globals": 6, "exports": 7, "elements": 9, "code": 10, "data": 11} {
		files["claims 4 billion "+name] = [2]string{section(id, huge), ""}
	}
	for name, c := range files {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := host(t)
			p := h.Module(made.Pack([]byte(c[0])), 0)
			at := time.Now()
			_, err := p.Compile(t.Context())
			t.Logf("%s after %v", says(err), time.Since(at).Round(time.Millisecond))
			if !strings.HasPrefix(says(err), "crash: ") || !strings.Contains(says(err), c[1]) {
				t.Error(says(err))
			}
			for range 2 {
				if _, again := once(t.Context(), p, aTool, Call{Fn: "check"}); says(again) != says(err) {
					t.Error(says(again))
				}
			}
			if _, again := p.Compile(t.Context()); says(again) != says(err) || startsOf(h) != 1 || !p.Ready() {
				t.Errorf("%s, with %d children", says(again), startsOf(h))
			}
		})
	}
	// Whoever compiles does the unpacking, so the server never holds a bomb.
	h := host(t)
	bomb := made.Pack(make([]byte, 200<<20))
	if grew := peak(func() {
		if _, err := h.Module(bomb, 0).Compile(t.Context()); !strings.Contains(says(err), "up to 20 MB") {
			t.Error(says(err))
		}
	}); grew > 20 {
		t.Errorf("the server took %d MB", grew)
	}
}

// Go gives up in the same way when it gets no thread, which passes. So then the module isn't refused.
func TestCompilingWithoutThreads(t *testing.T) {
	h := host(t)
	lying(t, h, "without-threads")
	p := h.Module(little(1), 0)
	if p.Ready() {
		t.Error("it's compiled")
	}
	endings(t, p, 2)
	h.mu.Lock()
	defer h.mu.Unlock()
	if p.broken != nil {
		t.Error(says(p.broken))
	}
}

// Whoever compiles a plugin that's removed meanwhile hears of it at once, and nothing holds its code.
func TestClosingWhileItsCompiled(t *testing.T) {
	h := host(t)
	h.pause = time.Minute
	lying(t, h, "compiles-slowly")
	p := h.Module(little(1), 0)
	done := make(chan error, 1)
	go func() { _, err := p.Compile(context.Background()); done <- err }()
	compiling(t, h)
	p.Close()
	select {
	case err := <-done:
		if !errors.Is(err, ErrClosed) {
			t.Error(says(err))
		}
	case <-time.After(soon):
		t.Error("it still waits")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.queue) > 0 {
		t.Error("it stands in the queue")
	}
}

// A module that was let in close to the limits mustn't be refused after a restart.
func TestTheLimitsOfWhoWasLetIn(t *testing.T) {
	for took, want := range map[time.Duration]string{0: "compile-new", time.Second: "compile-known"} {
		h := host(t)
		started := &roles{}
		started.of(h)
		if _, err := h.Module(little(1), took).Compile(t.Context()); err != nil || started.String() != want {
			t.Errorf("%s: %s", started, says(err))
		}
	}
}

// Calls that overlap would keep the only place for ever. Whoever has waited long enough gets it, and
// then the calls go on.
func TestAPlaceBehindABusyPlugin(t *testing.T) {
	h := host(t)
	h.most = 1
	scope, svc := serving(t, func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(100 * time.Millisecond)
		fmt.Fprint(w, "{}")
	})
	busy := h.Script([]byte(both))
	ctx, cancel := context.WithCancel(t.Context())
	var calls atomic.Int64
	var all sync.WaitGroup
	for range 6 {
		all.Go(func() {
			for ctx.Err() == nil {
				if _, err := once(ctx, busy, with(aStore, svc.URL), Call{Fn: "fetch", In: "x", Scope: fresh(scope)}); err == nil {
					calls.Add(1)
				} else if ctx.Err() == nil {
					t.Error(says(err))
				}
			}
		})
	}
	defer all.Wait()
	defer cancel()
	time.Sleep(300 * time.Millisecond)
	p := h.Module(little(1), 10*time.Millisecond) // compiling it needs the place, and then running it
	if out, err := once(limit(t, 15*time.Second), p, aTool, Call{Fn: "check"}); out != "1" {
		t.Errorf("%q %s, beside %d calls", out, says(err), calls.Load())
	}
	before := calls.Load()
	time.Sleep(3 * time.Second)
	if calls.Load() < before+10 {
		t.Errorf("the busy one did %d calls and then %d", before, calls.Load())
	}
}

// The kernel ends a process that takes more of a processor than it may, and then the module is refused.
func TestCompilingThatTakesTooLong(t *testing.T) {
	t.Parallel()
	h := host(t)
	lying(t, h, "compiles-for-ever")
	at := time.Now()
	_, err := h.Module(little(1), 0).Compile(t.Context())
	t.Log("after", time.Since(at))
	if says(err) != "crash: it takes a processor of this computer more than 20 s to compile" {
		t.Error(says(err))
	}
}

// These say something wrong instead of machine code. None of it is an answer, and none is tried again.
func TestLiesAboutMachineCode(t *testing.T) {
	const none, broken = "crash: it isn't a module that Firstline can run", "crash: the machine code that was made of it can't be used"
	for how, want := range map[string]string{
		"keeps-too-much": none, "keeps-nothing": none, "keeps-without-a-digest": none, "keeps-garbage": none, "loads-instead": none, "keeps-words-as-a-digest": none,
		"without-memory":       "crash: it needs too much memory to compile",
		"keeps-something-else": broken,
	} {
		t.Run(how, func(t *testing.T) {
			h := host(t)
			lying(t, h, how)
			started := &roles{}
			started.of(h)
			p := h.Module(little(1), 0)
			for range 3 {
				if grew := peak(func() {
					if _, err := once(limit(t, 2*soon), p, aTool, Call{Fn: "check"}); says(err) != want {
						t.Error(says(err))
					}
				}); grew > 40 {
					t.Errorf("the server took %d MB", grew)
				}
			}
			if got := started.String(); strings.Count(got, "compile") != 1 || strings.Count(got, "module") > 1 {
				t.Error(got)
			}
		})
	}
}

// Machine code that worked and is damaged now is made again, and the call that found out doesn't notice.
func TestMachineCodeThatIsDamaged(t *testing.T) {
	h := host(t)
	p := h.Module(little(5), 0)
	for n := range 3 {
		if out, err := once(t.Context(), p, aTool, Call{Fn: "check"}); out != "5" {
			t.Fatal(out, says(err))
		}
		letGo(p)
		h.mu.Lock()
		p.kept = slices.Clone(p.kept)
		p.kept[len(p.kept)*n/3] ^= 1
		h.mu.Unlock()
	}
	if n := startsOf(h); n != 1+1+2*3 {
		t.Errorf("%d children started", n)
	}
}

// The lock has a second step for a module. Without that nothing of it runs.
func TestAModuleWithoutTheSecondLock(t *testing.T) {
	got := filepath.Join(t.TempDir(), "call")
	h := attacker(t, "lie", "unsealed="+got)
	p := compiled(t, h, little(1))
	if _, err := once(t.Context(), p, aTool, Call{Fn: "check"}); !errors.Is(err, ErrUnlocked) {
		t.Error(says(err))
	}
	if b, err := os.ReadFile(got); err == nil {
		t.Errorf("the process got a frame of kind %d", b)
	}
	h.AllowUnlocked(true)
	_, _ = once(limit(t, soon), p, aTool, Call{Fn: "check"})
	if b, _ := os.ReadFile(got); string(b) != string([]byte{byte(kOpen)}) {
		t.Errorf("it got %v", b)
	}
}

// Compile finds a mistake in a script as well, before anybody calls it.
func TestCompilingAScript(t *testing.T) {
	if _, err := plugin(t, "exports.x = {").Compile(t.Context()); !strings.HasPrefix(says(err), "crash: SyntaxError") {
		t.Error(says(err))
	}
	p := plugin(t, both)
	if c, err := p.Compile(t.Context()); err != nil || c != (Compiled{}) || !p.Ready() {
		t.Errorf("%+v %s", c, says(err))
	}
	if p.calls != 0 || p.now.calls != 0 {
		t.Error("it keeps its place")
	}
}
