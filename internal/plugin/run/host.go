package run

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/zackpollard/firstline/internal/plugin/api"
	"github.com/zackpollard/firstline/internal/plugin/cage"
)

const (
	// atOnce is how many calls of one plugin run beside each other.
	atOnce = 4
	// idleTime is how long a child stays without a call.
	idleTime = time.Minute
	// A plugin whose child ends this often in this time waits before each new one.
	manyEnds = 5
	endsTime = 10 * time.Minute
	endsWait = 5 * time.Second
	// longWait is how long somebody waits for a place before others who have one leave it.
	longWait = time.Second
	// lockAgain is how long nothing starts after a child couldn't lock itself. Usually the computer
	// never can, but a container that's short of memory for a moment fails in the same way.
	lockAgain = time.Minute
)

// ErrClosed means that the plugin was removed or replaced, or that Firstline is stopping.
var ErrClosed = errors.New("the plugin isn't installed any more")

// Host starts the processes of every plugin on this computer. They share its memory with the
// server, so only a few are awake at once.
type Host struct {
	start starter
	most  int // awake at once, and one more for pages
	idle  time.Duration
	pause time.Duration
	slow  time.Duration // what one module may take to compile, by the clock

	mu      sync.Mutex
	awake   []*process // also the ones that are starting or ending
	waiting []*waiter  // pages first, and then in the order they came
	queue   []*Plugin  // modules that want to be compiled, see compile.go
	making  bool       // one of them is, or has its place in waiting
	closed  bool
	running sync.WaitGroup // a goroutine for each child that's awake
	// unlocked lets code run without the lock. Until cannot a child isn't even tried, because the last
	// one had no lock.
	unlocked bool
	cannot   time.Time
}

// NewHost returns a host that starts this same binary, with Command and a role behind it. So a program that
// has a host gives those to Child before it does anything else, and so does TestMain of a package whose
// tests have one.
func NewHost() *Host {
	return &Host{start: itself, most: awake(memory()), idle: idleTime, pause: endsWait, slow: longestCompile}
}

// AllowUnlocked says whether code may run on a computer that can't lock it, where only the language holds
// it. An author's own computer may do that, and a server only as long as an admin says so. A no ends what
// runs without the lock at once, calls included. Saying the same again changes nothing.
func (h *Host) AllowUnlocked(yes bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.unlocked == yes {
		return
	}
	h.unlocked, h.cannot = yes, time.Time{}
	for _, pr := range h.awake {
		if !yes && !pr.locked.Load() { // one that hasn't said it yet too. Whoever waits for that gets another one
			h.end(pr)
		}
	}
	h.schedule()
}

// awake is how many children fit beside the server into this much memory, 0 for no limit.
func awake(memory uint64) int {
	switch {
	case memory == 0 || memory >= 2e9:
		return 4
	case memory >= 1e9:
		return 2
	}
	return 1
}

// Plugin is one installed plugin's code. Its child starts with the first call.
type Plugin struct {
	host *Host
	role cage.Role
	code []byte

	// What follows belongs to the host's lock.
	machine
	now    *process
	calls  int
	ends   []time.Time // of the last few children that nobody wanted to end
	again  bool        // somebody looks again when the wait after them is over
	closed bool
	broken error // the code doesn't compile, and never will
}

// Script adds a plugin whose code is JavaScript. Nothing starts yet.
func (h *Host) Script(code []byte) *Plugin {
	return &Plugin{host: h, role: cage.Script, code: code}
}

// Module adds a plugin whose code is a WebAssembly module, packed as it is in the plugin's file. Took is
// what Compile said when it was installed, or 0 if this is the install.
func (h *Host) Module(packed []byte, took time.Duration) *Plugin {
	return &Plugin{host: h, role: cage.Module, code: packed, machine: machine{took: took}}
}

// Close lets the calls that run end and takes no more.
func (p *Plugin) Close() {
	h := p.host
	h.mu.Lock()
	defer h.mu.Unlock()
	p.closed = true
	for _, pr := range h.awake {
		if pr.plugin == p && !pr.ending && (pr.calls == 0 || compiles(pr.role)) {
			h.end(pr)
		}
	}
	if at := slices.Index(h.queue, p); at >= 0 {
		h.queue = slices.Delete(h.queue, at, at+1)
		p.made()
	}
	h.schedule()
}

// Close ends every child, and with it whatever still runs. Nothing is left of any when it's back.
func (h *Host) Close() {
	h.mu.Lock()
	h.closed = true
	for _, pr := range h.awake {
		h.end(pr)
	}
	h.schedule()
	h.mu.Unlock()
	h.running.Wait()
}

// waiter is a call that needs a child, or a module that has to be compiled in one.
type waiter struct {
	plugin *Plugin
	page   bool // it goes first, and may use the extra child
	alone  bool // no other call of its plugin runs beside it
	makes  bool // it's the module's turn to be compiled, and nobody waits for got
	since  time.Time
	got    chan struct{}
	pr     *process
	err    error
}

func (w *waiter) weight() int {
	if w.alone {
		return atOnce
	}
	return 1
}

// acquire waits for a child that's ready, in the time of the caller. Each one that it returns has to
// be released.
func (h *Host) acquire(ctx context.Context, w *waiter) (*process, error) {
	w.got, w.since = make(chan struct{}), time.Now()
	h.mu.Lock()
	at := len(h.waiting)
	if w.page {
		if n := slices.IndexFunc(h.waiting, func(other *waiter) bool { return !other.page }); n >= 0 {
			at = n
		}
	}
	h.waiting = slices.Insert(h.waiting, at, w)
	h.schedule()
	h.mu.Unlock()
	select {
	case <-w.got:
	case <-ctx.Done():
		h.mu.Lock()
		h.waiting = slices.DeleteFunc(h.waiting, func(other *waiter) bool { return other == w })
		h.schedule() // those behind it may go now
		late := w.plugin.late(context.Cause(ctx))
		h.mu.Unlock()
		if w.pr != nil {
			h.release(w)
		}
		return nil, late
	}
	if w.err != nil {
		return nil, w.err
	}
	select {
	case <-w.pr.ready:
		if w.pr.err != nil {
			h.release(w)
			return nil, w.pr.err
		}
		return w.pr, nil
	case <-ctx.Done():
		h.release(w)
		return nil, context.Cause(ctx)
	}
}

func (h *Host) release(w *waiter) {
	h.mu.Lock()
	defer h.mu.Unlock()
	w.plugin.calls -= w.weight()
	pr := w.pr
	pr.calls--
	if !w.page {
		pr.ordinary--
	}
	if pr.calls == 0 && !pr.ending {
		pr.idle = time.Now()
		if w.plugin.closed {
			h.end(pr)
		} else {
			pr.rest = time.AfterFunc(h.idle, func() {
				h.mu.Lock()
				defer h.mu.Unlock()
				if pr.calls == 0 && time.Since(pr.idle) >= h.idle {
					h.end(pr)
				}
			})
		}
	}
	h.schedule()
}

// schedule gives out what's free, in order. It's called whenever something changed.
func (h *Host) schedule() {
	for _, pr := range h.awake {
		if pr.over() {
			h.lost(pr) // whoever's call ended with it may try again before it's gone
		}
	}
	full := false  // somebody earlier waits for a child to end
	leave := false // and has done so for too long. Calls that overlap would keep a child awake for ever
	wait := func(w *waiter) {
		h.makeRoom(w.page)
		full, leave = true, leave || time.Since(w.since) > longWait
	}
	held := map[*Plugin]bool{}
	h.waiting = slices.DeleteFunc(h.waiting, func(w *waiter) bool {
		p := w.plugin
		switch {
		case h.closed || p.closed:
			w.err = ErrClosed
		case p.broken != nil:
			w.err = p.broken
		case time.Now().Before(h.cannot):
			w.err = ErrUnlocked
		}
		if w.err != nil {
			if w.makes {
				h.making = false
				p.made()
			}
			close(w.got)
			return true
		}
		if w.makes {
			if full {
				return false
			}
			if !h.room(false, 0) {
				wait(w)
				return false
			}
			h.compile(p)
			return true
		}
		if !p.compiled() {
			h.want(p)
			return false
		}
		if held[p] || p.calls+w.weight() > atOnce {
			held[p] = true // whoever wants to be alone would wait for ever otherwise
			return false
		}
		if p.now == nil {
			if full || !w.page && h.paused(p) {
				return false
			}
			if !h.room(w.page, 0) {
				wait(w)
				return false
			}
			h.wake(p)
		} else if !w.page && (leave || p.now.ordinary == 0 && h.ordinary() >= h.most) {
			return false // the extra child stays free for pages, and a place goes to whoever waited for it
		}
		w.pr = p.now
		p.calls += w.weight()
		w.pr.calls++
		w.pr.ever++
		if !w.page {
			w.pr.ordinary++
		}
		if w.pr.rest != nil {
			w.pr.rest.Stop()
		}
		close(w.got)
		return true
	})
	if h.next() {
		h.schedule()
	}
}

// ordinary counts the children that something other than a page keeps busy.
func (h *Host) ordinary() (n int) {
	for _, pr := range h.awake {
		if pr.ordinary > 0 {
			n++
		}
	}
	return n
}

// room says whether another child may start once fewer others are awake. The extra one is only for
// pages, so something else gets a child beyond the usual number only while a page has one.
func (h *Host) room(page bool, fewer int) bool {
	most := h.most
	if page || slices.ContainsFunc(h.awake, func(pr *process) bool { return pr.calls > 0 && pr.ordinary == 0 }) {
		most++
	}
	return len(h.awake)-fewer < most
}

// makeRoom ends the children that have been idle longest, as many as it takes, if that's enough.
func (h *Host) makeRoom(page bool) {
	var idle []*process
	ending := 0
	for _, pr := range h.awake {
		if pr.ending {
			ending++
		} else if pr.calls == 0 {
			idle = append(idle, pr)
		}
	}
	slices.SortFunc(idle, func(a, b *process) int { return a.idle.Compare(b.idle) })
	for n := range len(idle) + 1 {
		if h.room(page, ending+n) {
			for _, pr := range idle[:n] {
				h.end(pr)
			}
			return
		}
	}
}

// paused says whether a plugin's children ended too often, and looks again when that's over. However
// many calls wait for it, they need only one timer: each one runs schedule, which asks for them all.
func (h *Host) paused(p *Plugin) bool {
	now := time.Now()
	if len(p.ends) < manyEnds || now.Sub(p.ends[0]) > endsTime {
		return false
	}
	left := h.pause - now.Sub(p.ends[manyEnds-1])
	if left <= 0 {
		return false
	}
	if !p.again {
		p.again = true
		time.AfterFunc(left, func() {
			h.mu.Lock()
			defer h.mu.Unlock()
			p.again = false
			h.schedule()
		})
	}
	return true
}

// wake starts a plugin's child. Whoever gets it waits until it's ready.
func (h *Host) wake(p *Plugin) {
	pr := &process{role: p.role, plugin: p, ready: make(chan struct{}), gone: make(chan struct{}), turns: map[uint32]*turn{}}
	p.now = pr
	h.awake = append(h.awake, pr)
	unlocked, kept := h.unlocked, p.kept
	h.running.Go(func() {
		pr.err = pr.begin(h.start, p.code, kept, unlocked)
		if pr.pipe == nil {
			close(pr.gone) // it never ran
		}
		h.mu.Lock()
		h.learn(p, pr.err)
		if _, crash := errors.AsType[*api.Crash](pr.err); crash || errors.Is(pr.err, ErrUnlocked) || errors.Is(pr.err, errStale) {
			h.end(pr) // and it doesn't count as one that ended by itself
		}
		h.mu.Unlock()
		if errors.Is(pr.err, errStale) {
			pr.err = ErrGone
		}
		if pr.err != nil {
			pr.end()
		}
		close(pr.ready)
		<-pr.gone
		h.mu.Lock()
		defer h.mu.Unlock()
		h.lost(pr)
		h.awake = slices.DeleteFunc(h.awake, func(other *process) bool { return other == pr })
		h.schedule()
	})
}

// learn remembers what the start of a child says about its plugin, or about this computer.
func (h *Host) learn(p *Plugin, err error) {
	crash, broken := errors.AsType[*api.Crash](err)
	switch {
	case err == nil:
		p.worked = true
	case broken:
		p.broken = crash
	case errors.Is(err, errStale):
		p.stale()
	case errors.Is(err, ErrUnlocked) && !h.unlocked: // somebody may have allowed it meanwhile
		h.cannot = time.Now().Add(lockAgain)
	}
}

// lost is for a child that has ended, or will in a moment. It counts if nobody wanted that.
func (h *Host) lost(pr *process) {
	if !pr.ending {
		p := pr.plugin
		if p.ends = append(p.ends, time.Now()); len(p.ends) > manyEnds {
			p.ends = slices.Delete(p.ends, 0, 1)
		}
		h.end(pr)
	}
}

// end lets a child go. Its plugin can have another one from now on, once there's room.
func (h *Host) end(pr *process) {
	pr.ending = true
	if pr.rest != nil {
		pr.rest.Stop() // or it would hold the plugin and its code until the minute is over
	}
	if pr.plugin.now == pr {
		pr.plugin.now = nil
	}
	pr.end()
}
