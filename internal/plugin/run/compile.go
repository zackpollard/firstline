package run

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/zackpollard/firstline/internal/plugin/api"
	"github.com/zackpollard/firstline/internal/plugin/cage"
)

// A module becomes machine code in a process of its own, which runs nothing of it and ends. That takes
// more memory than anything else here, so one module is compiled at a time, for all plugins together, and
// it takes the place of a child that's awake. The quick ones go first, and each stands in the queue once.
// Somebody else's page may wait behind it, so there's an end to the time as well.
//
// The machine code is kept in the server's memory and nowhere else, so nobody who can write to a disk or
// to the database can plant any. After a restart it's made again.

// longestCompile is for a computer that doesn't get to it. What a module may take of a processor is in the
// role, and the kernel counts that.
const longestCompile = 5 * time.Minute

// ErrCompiling means that a call's time was over before its module was compiled. Later it can work.
var ErrCompiling = errors.New("the plugin's module wasn't compiled in time")

// machine is what the host knows about a module's machine code. All of it belongs to the host's lock.
type machine struct {
	kept   []byte
	digest string
	took   time.Duration // of a processor, the last time or at the install
	worked bool          // a child could load kept
	// done is closed when it's compiled or refused. It's there while somebody wants that.
	done chan struct{}
	// ended is how often in a row something from outside ended the process, and after is when the next
	// try may begin.
	ended int
	after time.Time
}

// Compiled is what's worth knowing about a module.
type Compiled struct {
	// Digest is the SHA-256 of the module as its author built it, in hex.
	Digest string
	// Took is how much of a processor compiling it took. The next start of the server gives it to Module.
	Took time.Duration
}

// compiled says whether a child can start with the plugin's code.
func (p *Plugin) compiled() bool { return p.role != cage.Module || p.kept != nil }

// Ready says whether a call can begin without waiting until the code is compiled. If it can't, that
// begins now, or has begun already.
func (p *Plugin) Ready() bool {
	h := p.host
	h.mu.Lock()
	defer h.mu.Unlock()
	if p.compiled() || p.broken != nil || p.closed || h.closed {
		return true
	}
	h.want(p)
	h.schedule()
	return false
}

// Compile finds out whether the code compiles, and runs nothing of it. For a module it waits until there's
// machine code. An error is an *api.Crash if the code will never do. A computer that has too little
// memory for a moment isn't the code's fault, so then this goes on trying until ctx ends.
func (p *Plugin) Compile(ctx context.Context) (Compiled, error) {
	h := p.host
	if p.role != cage.Module {
		w := &waiter{plugin: p}
		_, err := h.acquire(ctx, w)
		if err == nil {
			h.release(w)
		}
		return Compiled{}, err
	}
	for {
		h.mu.Lock()
		out, err, done := Compiled{p.digest, p.took}, p.broken, p.done
		if p.kept == nil && err == nil {
			switch {
			case h.closed || p.closed:
				err = ErrClosed
			case time.Now().Before(h.cannot):
				err = ErrUnlocked
			default:
				h.want(p)
				done = p.done
				h.schedule()
			}
		}
		finished := p.kept != nil
		h.mu.Unlock()
		if finished || err != nil {
			return out, err
		}
		select {
		case <-done:
		case <-ctx.Done():
			h.mu.Lock()
			defer h.mu.Unlock()
			return Compiled{}, p.late(context.Cause(ctx))
		}
	}
}

// late is what somebody hears whose time was over while the module wasn't compiled yet.
func (p *Plugin) late(cause error) error {
	switch {
	case p.compiled() || p.broken != nil:
		return cause
	case p.ended > 0:
		return fmt.Errorf("%w, because something ended the process %d times. Usually this computer has too little memory: %w", ErrCompiling, p.ended, cause)
	}
	return fmt.Errorf("%w: %w", ErrCompiling, cause)
}

// want puts a module into the queue, unless it's there or being compiled.
func (h *Host) want(p *Plugin) {
	if p.done == nil {
		p.done = make(chan struct{})
		h.line(p)
	}
}

// line gives a module its place: the quick ones first, and one that nobody knows yet last.
func (h *Host) line(p *Plugin) {
	at := len(h.queue)
	if p.took > 0 {
		at = slices.IndexFunc(h.queue, func(other *Plugin) bool { return other.took == 0 || other.took > p.took })
	}
	if at < 0 {
		at = len(h.queue)
	}
	h.queue = slices.Insert(h.queue, at, p)
}

// next lets the first module of the queue wait for a child's place, if none does yet. It goes behind
// everybody who waits already, so whoever needs a child gets a turn between two modules.
func (h *Host) next() bool {
	now := time.Now()
	at := slices.IndexFunc(h.queue, func(p *Plugin) bool { return h.closed || !now.Before(p.after) })
	if h.making || at < 0 {
		return false
	}
	h.making = true
	h.waiting = append(h.waiting, &waiter{plugin: h.queue[at], makes: true, since: now, got: make(chan struct{})})
	h.queue = slices.Delete(h.queue, at, at+1)
	return true
}

// compile starts the process. It counts as one that's busy with something ordinary.
func (h *Host) compile(p *Plugin) {
	pr := &process{role: cage.CompileNew, plugin: p, calls: 1, ordinary: 1, gone: make(chan struct{})}
	if p.took > 0 {
		pr.role = cage.CompileKnown
	}
	h.awake = append(h.awake, pr)
	unlocked := h.unlocked
	h.running.Go(func() {
		at := time.Now()
		kept, digest, err := pr.compile(h.start, p.code, unlocked, h.slow)
		pr.end()
		if pr.pipe == nil {
			close(pr.gone) // it never ran
		}
		<-pr.gone
		if errors.Is(err, ErrGone) {
			if text := pr.verdict(); text != "" {
				err = &api.Crash{Text: text}
			}
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		h.awake = slices.DeleteFunc(h.awake, func(other *process) bool { return other == pr })
		h.making = false
		_, broken := errors.AsType[*api.Crash](err)
		switch {
		case err == nil:
			p.kept, p.digest, p.took, p.worked, p.ended = kept, digest, max(pr.worked(), time.Millisecond), false, 0
			p.made()
		case broken || errors.Is(err, ErrUnlocked):
			h.learn(p, err)
			p.made()
		case p.closed: // which ended it
			p.made()
		default:
			h.later(p, time.Since(at))
		}
		h.schedule()
	})
}

// made tells everybody who waits for a module that something is known about it.
func (p *Plugin) made() {
	if p.done != nil {
		close(p.done)
		p.done = nil
	}
}

// later tries a module again that isn't at fault. It waits as long as the last try took, but a few seconds
// at least, and twice as long each time after that. So one that this computer can't compile doesn't take
// everybody's time.
func (h *Host) later(p *Plugin, took time.Duration) {
	wait := min(max(h.pause, took)<<min(p.ended, 10), longestCompile)
	p.ended++
	p.after = time.Now().Add(wait)
	h.line(p)
	time.AfterFunc(wait, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.schedule()
	})
}

// stale forgets machine code that a child couldn't load. If it never worked, making it again wouldn't
// help either.
func (p *Plugin) stale() {
	if !p.worked {
		p.broken = &api.Crash{Text: "the machine code that was made of it can't be used"}
	}
	p.kept = nil
}

// verdict is what it says about a module if its process ended without a word, or nothing if something
// ended it from outside.
func (p *process) verdict() string {
	if p.strange {
		return "it isn't a module that Firstline can run"
	}
	if p.ended == nil {
		return ""
	}
	seconds := p.role.Seconds()
	switch {
	case p.ended.ExitCode() == 2 && !bytes.Contains(p.fatal, []byte("create new OS thread")): // how Go ends without memory, and without threads
		return "it needs too much memory to compile"
	case p.worked() > time.Duration(seconds)*time.Second*95/100:
		return fmt.Sprintf("it takes a processor of this computer more than %d s to compile", seconds)
	}
	return ""
}

// worked is how much of a processor a process took that has ended.
func (p *process) worked() time.Duration {
	if p.ended == nil {
		return 0
	}
	return p.ended.UserTime() + p.ended.SystemTime()
}
