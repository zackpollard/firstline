package run

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"weak"

	"github.com/zackpollard/firstline/internal/plugin/api"
)

// gate is a service that answers a name only once somebody lets it, and says who's waiting there.
type gate struct {
	scope *Scope
	came  chan string
	mu    sync.Mutex
	open  map[string]chan struct{}
}

func newGate(t *testing.T) *gate {
	g := &gate{came: make(chan string, 100), open: map[string]chan struct{}{}}
	g.scope, _ = serving(t, func(w http.ResponseWriter, r *http.Request) {
		name := r.URL.Path[1:]
		g.came <- name
		select {
		case <-g.door(name):
		case <-r.Context().Done():
		}
		fmt.Fprint(w, "{}")
	})
	return g
}

func (g *gate) door(name string) chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.open[name] == nil {
		g.open[name] = make(chan struct{})
	}
	return g.open[name]
}

func (g *gate) let(name string) { close(g.door(name)) }

// wait returns who came next, or nothing if nobody does.
func (g *gate) next(d time.Duration) string {
	select {
	case name := <-g.came:
		return name
	case <-time.After(d):
		return ""
	}
}

const (
	soon  = 5 * time.Second
	never = 300 * time.Millisecond
)

// both can be a store and a channel, so that one plugin gets pages and other calls.
const both = `const go=(c,name)=>{fetch(c.settings.address+"/"+name)};
exports.x={check(c){go(c,"check")},list(){return []},fetch(c,name){go(c,name);return name}};
exports.page={send(c,p){go(c,p.id);return {}}};`

var (
	aStore   = api.Opening{Family: "secretStore", Kind: "x", Kinds: []string{"x", "page"}}
	aChannel = api.Opening{Family: "channel", Kind: "page", Kinds: []string{"x", "page"}}
)

// with is one of them with the address of a service.
func with(o api.Opening, address string) api.Opening {
	o.Settings = map[string]any{"address": address}
	return o
}

type caller struct {
	t *testing.T
	g *gate
}

// run starts a call that waits at the gate under its name, and returns how it ended.
func (c caller) run(ctx context.Context, p *Plugin, page bool, name string) chan error {
	o, call := aStore, Call{Fn: "fetch", In: name, Scope: fresh(c.g.scope)}
	if page {
		o, call.Fn, call.In = aChannel, "send", api.Page{ID: name}
	}
	out := make(chan error, 1)
	go func() { _, err := once(ctx, p, with(o, c.g.scope.Settings["address"]), call); out <- err }()
	return out
}

func (c caller) start(p *Plugin, page bool, name string) chan error {
	return c.run(c.t.Context(), p, page, name)
}

func (c caller) arrives(name string) {
	c.t.Helper()
	if got := c.g.next(soon); got != name {
		c.t.Fatalf("%q came, want %q", got, name)
	}
}

func (c caller) nobody() {
	c.t.Helper()
	if got := c.g.next(never); got != "" {
		c.t.Fatalf("%q came, and nobody should", got)
	}
}

func (c caller) ends(done chan error) {
	c.t.Helper()
	select {
	case err := <-done:
		if err != nil {
			c.t.Fatal(says(err))
		}
	case <-time.After(soon):
		c.t.Fatal("it didn't end")
	}
}

// In little memory one child is awake at once, and one more only for pages.
func TestOneMoreForPages(t *testing.T) {
	h := host(t)
	h.most = 1
	var p [5]*Plugin
	for i := range p {
		p[i] = h.Script([]byte(both))
	}
	c := caller{t, newGate(t)}
	first := c.start(p[0], false, "first")
	c.arrives("first")
	second := c.start(p[1], false, "second")
	c.nobody() // there's no room, although there is for a page
	page := c.start(p[2], true, "page")
	c.arrives("page")
	other := c.start(p[3], true, "other-page")
	c.nobody() // no memory is left at all
	c.g.let("page")
	c.ends(page)
	c.arrives("other-page") // it came later than the second call, and pages go first
	c.g.let("other-page")
	c.ends(other)
	// The child from the page is still awake, and waits for the next page and not for another call.
	third := c.start(p[3], false, "third")
	c.nobody()
	last := c.start(p[4], true, "last-page")
	c.arrives("last-page")
	c.g.let("last-page")
	c.ends(last)
	for _, name := range []string{"second", "third"} {
		c.g.let(name)
	}
	c.g.let("first")
	c.ends(first)
	c.arrives("second")
	c.ends(second)
	c.arrives("third")
	c.ends(third)
}

// A child that was killed a moment ago isn't given out again.
func TestTheNextCallAfterADeath(t *testing.T) {
	p := plugin(t, both)
	var last *process
	for range 20 {
		w := &waiter{plugin: p}
		pr, err := p.host.acquire(t.Context(), w)
		if err != nil || pr == last {
			t.Fatal("it got the dead one", err)
		}
		last = pr
		pr.end()
		p.host.release(w)
		p.host.mu.Lock()
		p.ends = nil // otherwise it would have to wait
		p.host.mu.Unlock()
	}
}

// Whoever gives up at the moment when they get their place gives it back.
func TestGivingUpAtTheLastMoment(t *testing.T) {
	p := plugin(t, both)
	if _, err := once(t.Context(), p, aStore, Call{Fn: "list"}); err != nil {
		t.Fatal(says(err))
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for range 200 {
		w := &waiter{plugin: p}
		if _, err := p.host.acquire(ctx, w); err == nil {
			p.host.release(w)
		}
	}
	p.host.mu.Lock()
	defer p.host.mu.Unlock()
	if p.calls != 0 || p.now.calls != 0 || p.now.ordinary != 0 {
		t.Errorf("%d calls still run, %d of them in the child", p.calls, p.now.calls)
	}
}

// The child that has been idle longest makes room, and nobody waits for the idle time.
func TestTheLongestIdleMakesRoom(t *testing.T) {
	h := host(t)
	h.most = 2
	c := caller{t, newGate(t)}
	var p [3]*Plugin
	for i := range p {
		p[i] = h.Script([]byte(both))
	}
	for i, name := range []string{"a", "b"} {
		c.g.let(name)
		c.ends(c.start(p[i], false, name))
		c.arrives(name)
	}
	kept := pid(t, p[1])
	c.g.let("c")
	at := time.Now()
	c.ends(c.start(p[2], false, "c"))
	c.arrives("c")
	h.mu.Lock()
	defer h.mu.Unlock()
	if p[0].now != nil || p[1].now == nil || p[1].now.pid != kept || len(p[0].ends) > 0 {
		t.Error("another child had to go, or it counts as a crash")
	}
	t.Log("after", time.Since(at))
}

// Four calls of one plugin run at once, whatever they are.
func TestFourAtOnce(t *testing.T) {
	c := caller{t, newGate(t)}
	p := plugin(t, both)
	var all []chan error
	for i := range 4 {
		all = append(all, c.start(p, false, fmt.Sprint(i)))
		c.arrives(fmt.Sprint(i))
	}
	late := c.start(p, false, "late")
	c.nobody()
	page := c.start(p, true, "page")
	c.nobody()
	c.g.let("2")
	c.arrives("page")
	c.g.let("page")
	c.arrives("late")
	for _, name := range []string{"0", "1", "3", "late"} {
		c.g.let(name)
	}
	for _, done := range append(all, late, page) {
		c.ends(done)
	}
	if n := started(p); n != 1 {
		t.Errorf("%d children started", n)
	}
}

// Whoever waits for a place goes home when their own time is over, and holds nobody up.
func TestWaitingOnOnesOwnTime(t *testing.T) {
	h := host(t)
	h.most = 1
	c := caller{t, newGate(t)}
	a, b := h.Script([]byte(both)), h.Script([]byte(both))
	busy := c.start(a, false, "busy")
	c.arrives("busy")
	at := time.Now()
	if err := <-c.run(limit(t, 200*time.Millisecond), b, false, "short"); !errors.Is(err, context.DeadlineExceeded) || time.Since(at) > soon {
		t.Errorf("%v after %v", err, time.Since(at))
	}
	ctx, cancel := context.WithCancel(t.Context())
	left := c.run(ctx, b, false, "left")
	c.nobody()
	cancel()
	if err := <-left; !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	c.g.let("busy")
	c.ends(busy)
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.waiting) > 0 || a.calls > 0 || b.calls > 0 {
		t.Errorf("%d are waiting still, %d and %d run", len(h.waiting), a.calls, b.calls)
	}
}

func TestAnIdleChildEnds(t *testing.T) {
	h := host(t)
	h.idle = time.Second
	p := h.Script([]byte(both))
	s := p.Open(aStore) // a session that stays open doesn't keep it awake
	list := func() {
		t.Helper()
		if _, err := s.Do(t.Context(), Call{Fn: "list"}); err != nil {
			t.Fatal(says(err))
		}
	}
	for range 5 { // each call starts the time again
		list()
		time.Sleep(250 * time.Millisecond)
	}
	if n := started(p); n != 1 {
		t.Fatalf("%d children started", n)
	}
	if !asleep(h) {
		t.Fatal("it's still awake")
	}
	list()
	if n := started(p); n != 2 {
		t.Errorf("%d children started", n)
	}
	if n := crashes(p); n > 0 {
		t.Error("an end that was wanted counts as a crash")
	}
}

// asleep waits until no child is awake.
func asleep(h *Host) bool {
	for range 500 {
		h.mu.Lock()
		n := len(h.awake)
		h.mu.Unlock()
		if n == 0 {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

func lastEnd(p *Plugin) time.Time {
	p.host.mu.Lock()
	defer p.host.mu.Unlock()
	return p.ends[len(p.ends)-1]
}

// crashes is how many of its children ended although nobody wanted it, as far as the host remembers.
func crashes(p *Plugin) int {
	p.host.mu.Lock()
	defer p.host.mu.Unlock()
	return len(p.ends)
}

// letGo ends a plugin's child as the host does when it's idle.
func letGo(p *Plugin) {
	p.host.mu.Lock()
	defer p.host.mu.Unlock()
	p.host.end(p.now)
}

// After five crashes a plugin starts at most once in a while, and its pages don't wait for that.
func TestTheWaitAfterCrashes(t *testing.T) {
	h := host(t)
	h.pause = 3 * time.Second
	p := h.Script([]byte(`const die=()=>{let a=[];for(;;)a.push(new Uint8Array(5e7))};
exports.x={check(){die()},list(){return []},fetch(){}};exports.page={send(){return {}}}`))
	for range 3 { // each call tries twice
		if _, err := once(t.Context(), p, aStore, Call{Fn: "check"}); !errors.Is(err, ErrGone) {
			t.Fatal(says(err))
		}
	}
	last := lastEnd(p)
	if _, err := once(t.Context(), p, aChannel, Call{Fn: "send", In: api.Page{}}); err != nil || time.Since(last) >= h.pause {
		t.Errorf("the page: %s after %v", says(err), time.Since(last))
	}
	letGo(p)
	if _, err := once(t.Context(), p, aStore, Call{Fn: "list"}); err != nil || time.Since(last) < h.pause {
		t.Errorf("another call: %s after %v", says(err), time.Since(last))
	}
}

// Only five ends in ten minutes are too many, and only for a while after the last.
func TestWhenAPluginPauses(t *testing.T) {
	const ago = -time.Minute
	h := &Host{pause: 5 * time.Second}
	for name, c := range map[string]struct {
		ends []time.Duration
		want bool
	}{
		"none":                       {nil, false},
		"four":                       {[]time.Duration{ago, ago, ago, 0}, false},
		"five":                       {[]time.Duration{ago, ago, ago, ago, 0}, true},
		"five, and then a while":     {[]time.Duration{ago, ago, ago, ago, -6 * time.Second}, false},
		"five in almost ten minutes": {[]time.Duration{ago - endsTime + 2*time.Minute, ago, ago, ago, 0}, true},
		"five in more than that":     {[]time.Duration{-endsTime - time.Second, ago, ago, ago, 0}, false},
	} {
		p := h.Script(nil)
		for _, d := range c.ends {
			p.ends = append(p.ends, time.Now().Add(d))
		}
		h.mu.Lock()
		if got := h.paused(p); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
		h.mu.Unlock()
	}
	// The host remembers no more than it needs for that.
	p := h.Script(nil)
	for range 3 * manyEnds {
		h.lost(&process{plugin: p})
	}
	if len(p.ends) != manyEnds {
		t.Errorf("it remembers %d ends", len(p.ends))
	}
}

// However many calls wait for a plugin that pauses, one timer looks after them all. If each had its
// own and made new ones, they'd double again and again.
func TestManyWaitForOnePause(t *testing.T) {
	h := host(t)
	h.pause = time.Second
	p := h.Script([]byte(both))
	p.ends = slices.Repeat([]time.Time{time.Now()}, manyEnds)
	const many = 100
	var all sync.WaitGroup
	for range many {
		all.Go(func() {
			if _, err := once(t.Context(), p, aStore, Call{Fn: "list"}); err != nil {
				t.Error(says(err))
			}
		})
	}
	for until := time.Now().Add(soon); ; time.Sleep(time.Millisecond) {
		h.mu.Lock()
		if len(h.waiting) == many {
			break // with the lock, so whatever a timer starts now has to wait and can be counted
		}
		h.mu.Unlock()
		if time.Now().After(until) {
			t.Fatal("they don't wait")
		}
	}
	before := runtime.NumGoroutine()
	time.Sleep(time.Until(p.ends[0].Add(h.pause + 200*time.Millisecond)))
	if more := runtime.NumGoroutine() - before; more > 5 {
		t.Errorf("%d timers went off", more)
	}
	h.mu.Unlock()
	all.Wait()
}

// A call that runs once more after a crash waits until it's alone, and whoever comes after it waits
// too. Otherwise a plugin with many calls would never get to it.
func TestWaitingToBeAlone(t *testing.T) {
	p := plugin(t, both)
	h := p.host
	get := func(alone bool) (*waiter, chan struct{}) {
		w, got := &waiter{plugin: p, alone: alone}, make(chan struct{})
		h.mu.Lock()
		waiting := len(h.waiting)
		h.mu.Unlock()
		go func() {
			if _, err := h.acquire(t.Context(), w); err != nil {
				t.Error(err)
			}
			close(got)
		}()
		for range 1000 { // until it has its place or stands in the queue
			h.mu.Lock()
			n := len(h.waiting)
			h.mu.Unlock()
			select {
			case <-got:
				return w, got
			default:
			}
			if n > waiting {
				break
			}
			time.Sleep(time.Millisecond)
		}
		return w, got
	}
	has := func(got chan struct{}) bool {
		select {
		case <-got:
			return true
		case <-time.After(never):
			return false
		}
	}
	first, got := get(false)
	<-got
	alone, gotAlone := get(true)
	later, gotLater := get(false)
	if has(gotAlone) || has(gotLater) {
		t.Fatal("somebody runs beside the first one, or got ahead of the one that wants to be alone")
	}
	h.release(first)
	if !has(gotAlone) || has(gotLater) {
		t.Fatal("it isn't alone")
	}
	h.release(alone)
	if !has(gotLater) {
		t.Fatal("the last one didn't get its place")
	}
	h.release(later)
}

// An update takes the plugin away while it works. What runs may end, and nothing new begins.
func TestClosing(t *testing.T) {
	h := host(t)
	c := caller{t, newGate(t)}
	p := h.Script([]byte(both))
	runs := c.start(p, false, "runs")
	c.arrives("runs")
	p.Close()
	if err := <-c.start(p, true, "late"); !errors.Is(err, ErrClosed) {
		t.Error(err)
	}
	c.g.let("runs")
	c.ends(runs)
	if !asleep(h) {
		t.Error("the process outlives the last call of a plugin that's gone")
	}
	idle := h.Script([]byte(both))
	if _, err := once(t.Context(), idle, aStore, Call{Fn: "list"}); err != nil {
		t.Fatal(says(err))
	}
	if idle.Close(); !asleep(h) {
		t.Error("the idle process of a plugin that's gone is still there")
	}
	other := h.Script([]byte(both))
	stuck := c.start(other, false, "stuck")
	c.arrives("stuck")
	c.g.let("stuck") // the server's own request ends with its service, and Close doesn't wait for that
	at := time.Now()
	h.Close()
	if time.Since(at) > soon {
		t.Errorf("it took %v", time.Since(at))
	}
	// When Close is back there's no process and no goroutine left, and none counts as a crash.
	h.mu.Lock()
	if len(h.awake) > 0 || len(other.ends) > 0 {
		t.Errorf("%d are still awake, %d crashed", len(h.awake), len(other.ends))
	}
	h.mu.Unlock()
	<-stuck
	if err := <-c.start(other, true, "late"); !errors.Is(err, ErrClosed) {
		t.Error(err)
	}
}

// When Close is back the host has taken note of every end too, and not only the process is gone.
func TestCloseWaitsForAll(t *testing.T) {
	let, closed := make(chan struct{}), make(chan struct{})
	h := &Host{most: 1, idle: idleTime, start: func(string) *exec.Cmd { <-let; return exec.Command("/nowhere/at/all") }}
	h.mu.Lock()
	h.wake(h.Script(nil))
	h.mu.Unlock()
	go func() { h.Close(); close(closed) }()
	for h.mu.Lock(); !h.closed; h.mu.Lock() {
		h.mu.Unlock()
		time.Sleep(time.Millisecond)
	}
	close(let) // and while this test has the lock, nobody can note anything
	select {
	case <-closed:
		t.Errorf("it came back with %d awake", len(h.awake))
	case <-time.After(never):
	}
	h.mu.Unlock()
	<-closed
	if len(h.awake) > 0 {
		t.Error("something is still awake")
	}
}

// A module and its machine code are megabytes, and an update leaves the old ones behind.
func TestNothingHoldsAClosedPlugin(t *testing.T) {
	h := host(t)
	left := func() weak.Pointer[Plugin] {
		p := h.Script([]byte(both))
		defer p.Close()
		if _, err := once(t.Context(), p, aStore, Call{Fn: "list"}); err != nil {
			t.Fatal(says(err))
		}
		return weak.Make(p)
	}()
	if !asleep(h) {
		t.Fatal("its process is still there")
	}
	for range 100 {
		if runtime.GC(); left.Value() == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("something still holds it")
}

// NewHost starts this binary again. A build with cgo can't lock itself, and says so. It's also what
// runs on macOS and Windows, where the computer's zone is within reach.
func TestItselfAgain(t *testing.T) {
	h := NewHost()
	t.Cleanup(h.Close)
	h.AllowUnlocked(true)
	out, err := once(t.Context(), h.Script([]byte(`exports.x={parse(){return [new Date(2026,6,1).toISOString()]}}`)), api.Opening{Family: "source", Kind: "x"}, Call{Fn: "parse"})
	if out != `["2026-07-01T00:00:00.000Z"]` {
		t.Error(out, says(err))
	}
}

// Somebody's tests of something else, without a TestMain, would start each other without an end.
func TestAChildStartsNoOther(t *testing.T) {
	said, err := exec.Command(os.Args[0], Command, forgets).Output()
	if err != nil || !strings.Contains(string(said), "run.Child") {
		t.Errorf("%s %v", said, err)
	}
}

func TestHowManyFit(t *testing.T) {
	for memory, want := range map[uint64]int{0: 4, 256 << 20: 1, 512 << 20: 1, 1000 * 1000 * 1000: 2, 1 << 30: 2, 2 << 30: 4, 64 << 30: 4} {
		if got := awake(memory); got != want {
			t.Errorf("%d in %d MB, want %d", got, memory>>20, want)
		}
	}
}

// Many calls of many plugins at once, some of which end their process. Each gets its own answer.
func TestManyAtOnce(t *testing.T) {
	h := host(t)
	h.most, h.idle = 2, 5*time.Millisecond
	h.pause = 0
	var plugins []*Plugin
	for range 5 {
		plugins = append(plugins, h.Script([]byte(`exports.x={check(){let a=[];for(;;)a.push(new Uint8Array(5e7))},list(){return []},fetch(_,n){return n}};exports.page={send(_,{id}){return {ref:id}}}`)))
	}
	var wg sync.WaitGroup
	for n := range 200 {
		wg.Go(func() {
			p, name := plugins[n%5], fmt.Sprint(n)
			switch {
			case n%40 == 7:
				_, _ = once(t.Context(), p, aStore, Call{Fn: "check"})
			case n%3 == 0:
				if out, err := once(t.Context(), p, aChannel, Call{Fn: "send", In: api.Page{ID: name}}); out != `{"ref":"`+name+`"}` && !errors.Is(err, ErrGone) {
					t.Errorf("page %s: %s %s", name, out, says(err))
				}
			default:
				if out, err := once(t.Context(), p, aStore, Call{Fn: "fetch", In: name}); out != `"`+name+`"` && !errors.Is(err, ErrGone) && !errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("%s: %s %s", name, out, says(err))
				}
			}
		})
	}
	wg.Wait()
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.waiting) > 0 || len(h.awake) > h.most+1 {
		t.Errorf("%d are waiting and %d awake", len(h.waiting), len(h.awake))
	}
	t.Log(startsOf(h), "children started")
}
