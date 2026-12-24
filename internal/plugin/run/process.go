package run

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zackpollard/firstline/internal/plugin/api"
)

const (
	// startTime is how long a process may take until it can do the first call.
	startTime = 5 * time.Second
	// lastWords is how long what a process said before its end is read. After that somebody else
	// may hold its output open.
	lastWords = 100 * time.Millisecond
)

// ErrGone means that the plugin's process ended during the call.
var ErrGone = errors.New("the plugin's process ended. Usually it took more memory than it gets")

// ErrUnlocked means that this computer can't lock a plugin's process.
var ErrUnlocked = errors.New("this computer can't lock a plugin's process, so its code doesn't run here")

// process is one child and what the server knows about it.
type process struct {
	*pipe // once it runs
	// ready is closed when the first call can go, or when err says why none can.
	ready chan struct{}
	err   error
	// gone is closed after the last frame has been read and the process has ended.
	gone chan struct{}

	sessions atomic.Uint32

	mu     sync.Mutex
	turns  map[uint32]*turn // by session
	killer func()
	doomed bool // end was called, maybe before there was anything to kill
	pid    int

	// What follows belongs to the host's lock.
	plugin   *Plugin
	calls    int // that run in it, or wait for it to start
	ordinary int // of these, the ones that aren't pages
	idle     time.Time
	rest     *time.Timer // ends it after a while without a call
	ending   bool        // the host wanted it to go
}

// end kills it. Whoever waits for its calls hears of it through gone.
func (p *process) end() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.doomed = true
	if p.killer != nil {
		p.killer()
	}
}

// over says that a child had started and is no good any more.
func (p *process) over() bool {
	select {
	case <-p.ready:
	default:
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.doomed
}

// turn is one call of a session, and how many frames the child may still send about it. After the call
// and after each answer that's one, an ask or the end. The word to stop can cross an ask on its way, and
// the end is due after that too, so it's two at most. in has room for both, whether anybody reads them
// or not.
type turn struct {
	call uint32
	due  int
	in   chan frame
}

func newTurn(call uint32) *turn { return &turn{call: call, in: make(chan frame, 2)} }

// starter is how a child is started, which the tests do in their own way.
type starter func(role string) *exec.Cmd

// itself starts this binary again. On Linux that's the one that runs, also after an update has put
// another one in its place.
func itself(role string) *exec.Cmd {
	path := "/proc/self/exe"
	if runtime.GOOS != "linux" {
		path, _ = os.Executable()
	}
	cmd := exec.Command(path, Command, role) //nolint:gosec,noctx // this binary itself, and it belongs to the host and not to a call
	cmd.Args[0] = "firstline"
	return cmd
}

// spawn starts a child. Its first two frames come through the channel, which closes if it ends.
func (p *process) spawn(start starter, role string) (<-chan frame, error) {
	cmd := start(role)
	// Nothing of the server's own environment, where its settings and secrets are.
	cmd.Env = []string{"GOMAXPROCS=2", "GOMEMLIMIT=96MiB", "GOTRACEBACK=none"}
	if runtime.GOOS != "windows" {
		cmd.Dir = "/"
	}
	detach(cmd)
	in, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	r, out, err := os.Pipe()
	if err != nil {
		in.Close()
		w.Close()
		return nil, err
	}
	cmd.Stdin, cmd.Stdout = in, out
	started := make(chan error)
	ended := make(chan struct{})
	go func() {
		// On Linux the child ends when the thread that started it does, so the thread waits here.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		err := cmd.Start()
		in.Close()
		out.Close()
		started <- err
		if err == nil {
			_ = cmd.Wait()
		}
		close(ended)
	}()
	if err := <-started; err != nil {
		r.Close()
		w.Close()
		return nil, err
	}
	p.pipe = newPipe(r, w, p.end)
	p.mu.Lock()
	p.pid, p.killer = cmd.Process.Pid, func() { _ = cmd.Process.Kill() }
	if p.doomed {
		p.killer()
	}
	p.mu.Unlock()
	listening := make(chan struct{})
	go func() {
		<-ended
		if r.SetReadDeadline(time.Now().Add(lastWords)) != nil {
			r.Close()
		}
		<-listening
		r.Close()
		w.Close()
		close(p.gone)
	}()
	first := make(chan frame, 1)
	go func() {
		defer close(listening)
		defer close(first)
		_ = p.listen(first)
		p.end()
	}()
	return first, nil
}

// begin starts the child and gives it the code. The child is locked before it gets any.
func (p *process) begin(start starter, role string, code []byte, unlocked bool) error {
	first, err := p.spawn(start, role)
	if err != nil {
		return err
	}
	defer time.AfterFunc(startTime, p.end).Stop()
	var hello ready
	if f, ok := <-first; !ok || json.Unmarshal(f.head, &hello) != nil {
		return ErrGone
	}
	if !hello.Locked && !unlocked {
		return ErrUnlocked
	}
	if p.send(writeTime, kLoad, 0, 0, nil, code) != nil {
		return ErrGone
	}
	var made loaded
	if f, ok := <-first; !ok || json.Unmarshal(f.head, &made) != nil {
		return ErrGone
	}
	if made.Crash != "" {
		return &api.Crash{Text: tidy(made.Crash, mostCrash)}
	}
	return nil
}

// listen reads what the child sends. Anything that isn't due ends the child, before it's read.
func (p *process) listen(first chan<- frame) error {
	for _, want := range []kind{kReady, kLoaded} {
		s, err := p.next()
		if err != nil {
			return err
		}
		if s.kind != want || s.body > 0 || s.head > mostHead {
			return errStrange
		}
		f, err := p.read(s)
		if err != nil {
			return err
		}
		first <- f
	}
	for {
		s, err := p.next()
		if err != nil {
			return err
		}
		p.mu.Lock()
		t := p.turns[s.session]
		due := t != nil && t.due > 0 && t.call == s.call
		if due {
			t.due--
		}
		p.mu.Unlock()
		most := int64(0)
		switch s.kind {
		case kAsk:
			most = api.RequestBody
		case kDone:
			most = api.ReturnSize
		default:
			return errStrange
		}
		if !due || s.head > mostHead || s.body > most {
			return errStrange
		}
		f, err := p.read(s)
		if err != nil {
			return err
		}
		t.in <- f
	}
}
