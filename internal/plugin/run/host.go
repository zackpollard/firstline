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

	mu      sync.Mutex
	awake   []*process // also the ones that are starting or ending
	waiting []*waiter  // pages first, and then in the order they came
	closed  bool
	running sync.WaitGroup // a goroutine for each child that's awake
	// unlocked lets code run without the lock. Until cannot a child isn't even tried, because the last
	// one had no lock.
	unlocked bool
	cannot   time.Time
}

// NewHost returns a host that starts this same binary.
func NewHost() *Host {
	return &Host{start: itself, most: awake(memory()), idle: idleTime, pause: endsWait}
}

// AllowUnlocked lets code run on a computer that can't lock it, where only the language holds it. An
// author's own computer may do that, and a server only if an admin says so.
func (h *Host) AllowUnlocked() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.unlocked, h.cannot = true, time.Time{}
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
	now    *process
	calls  int
	ends   []time.Time // of the last few children that nobody wanted to end
	again  bool        // somebody looks again when the wait after them is over
	closed bool
	broken error // the code doesn't compile, and never will
}

// Plugin adds a plugin's code. Nothing starts yet.
func (h *Host) Plugin(role cage.Role, code []byte) *Plugin {
	return &Plugin{host: h, role: role, code: code}
}

// Close lets the calls that run end and takes no more.
func (p *Plugin) Close() {
	p.host.mu.Lock()
	defer p.host.mu.Unlock()
	p.closed = true
	if p.now != nil && p.now.calls == 0 {
		p.host.end(p.now)
	}
	p.host.schedule()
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

// waiter is a call that needs a child.
type waiter struct {
	plugin *Plugin
	page   bool // it goes first, and may use the extra child
	alone  bool // no other call of its plugin runs beside it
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
	w.got = make(chan struct{})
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
		h.mu.Unlock()
		if w.pr != nil {
			h.release(w)
		}
		return nil, context.Cause(ctx)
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
	full := false // somebody earlier waits for a child to end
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
			close(w.got)
			return true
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
				h.makeRoom(w.page)
				full = true
				return false
			}
			h.wake(p)
		} else if !w.page && p.now.ordinary == 0 && h.ordinary() >= h.most {
			return false // the extra child stays free for pages
		}
		w.pr = p.now
		p.calls += w.weight()
		w.pr.calls++
		if !w.page {
			w.pr.ordinary++
		}
		if w.pr.rest != nil {
			w.pr.rest.Stop()
		}
		close(w.got)
		return true
	})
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
	pr := &process{plugin: p, ready: make(chan struct{}), gone: make(chan struct{}), turns: map[uint32]*turn{}}
	p.now = pr
	h.awake = append(h.awake, pr)
	unlocked := h.unlocked
	h.running.Go(func() {
		pr.err = pr.begin(h.start, p.role.String(), p.code, unlocked)
		if pr.pipe == nil {
			close(pr.gone) // it never ran
		}
		if pr.err != nil {
			h.mu.Lock()
			if crash, ok := errors.AsType[*api.Crash](pr.err); ok {
				p.broken = crash
				h.end(pr)
			} else if errors.Is(pr.err, ErrUnlocked) {
				if !h.unlocked { // somebody may have allowed it meanwhile
					h.cannot = time.Now().Add(lockAgain)
				}
				h.end(pr)
			}
			h.mu.Unlock()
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
	if pr.plugin.now == pr {
		pr.plugin.now = nil
	}
	pr.end()
}
