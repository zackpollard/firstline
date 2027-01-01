package run

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zackpollard/firstline/internal/plugin/api"
	"github.com/zackpollard/firstline/internal/plugin/cage"
)

const (
	// startTime is how long a process may take until it can do the first call. A module has megabytes of
	// machine code to read, which on a busy computer takes a while.
	startTime       = 5 * time.Second
	startTimeModule = 20 * time.Second
	// lastWords is how long what a process said before its end is read. After that somebody else
	// may hold its output open.
	lastWords = 100 * time.Millisecond
)

// ErrGone means that the plugin's process ended during the call.
var ErrGone = errors.New("the plugin's process ended. Usually it took more memory than it gets")

// errStale means that a module's machine code is no good, and has to be made again.
var errStale = errors.New("the machine code of this module can't be used")

// ErrUnlocked means that this computer can't lock a plugin's process.
var ErrUnlocked = errors.New("this computer can't lock a plugin's process, so its code doesn't run here")

// process is one child and what the server knows about it.
type process struct {
	role  cage.Role
	*pipe // once it runs
	// ready is closed when the first call can go, or when err says why none can.
	ready chan struct{}
	err   error
	// gone is closed after the last frame has been read and the process has ended. What follows says how,
	// and is there from then on.
	gone    chan struct{}
	strange bool // it sent something that wasn't due
	ended   *os.ProcessState
	fatal   beginning   // what Go wrote when it gave up, of one that compiles
	locked  atomic.Bool // it said so when it had the code, and one that compiles never does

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
	ever     int // calls that it got so far
	idle     time.Time
	rest     *time.Timer // ends it after a while without a call
	ending   bool        // the host wanted it to go
}

// beginning keeps the first 4 KB of what's written to it.
type beginning []byte

func (b *beginning) Write(text []byte) (int, error) {
	*b = append(*b, text[:min(len(text), 4<<10-len(*b))]...)
	return len(text), nil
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

// compiles says whether a process makes machine code. Any other runs code, and then calls come.
func compiles(r cage.Role) bool { return r == cage.CompileNew || r == cage.CompileKnown }

// settings are all of a child's environment, and nothing of the server's own, where its settings and
// secrets are. Go collects garbage more often when it has that much memory. For compiling that's twice
// what remains in use, so it costs little and takes a fifth off the peak.
func settings(r cage.Role) []string {
	memory := "96MiB"
	if compiles(r) {
		memory = "160MiB"
	}
	return []string{"GOMAXPROCS=2", "GOMEMLIMIT=" + memory, "GOTRACEBACK=none"}
}

// spawn starts a child. Its first two frames come through the channel, which closes if it ends.
func (p *process) spawn(start starter) (<-chan frame, error) {
	// A program that forgot about Child would be all of itself once more, with a host that starts the next one.
	if len(os.Args) > 1 && os.Args[1] == Command {
		return nil, errors.New("a plugin's process starts no other one. This program has to call run.Child first")
	}
	cmd := start(p.role.String())
	cmd.Env = settings(p.role)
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
	if compiles(p.role) {
		cmd.Stderr, cmd.WaitDelay = &p.fatal, lastWords
	}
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
			p.ended = cmd.ProcessState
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
		p.strange = errors.Is(p.listen(first), errStrange)
		p.end()
	}()
	return first, nil
}

// hello starts the child, and returns when it's locked. Before that it's given nothing of a plugin.
func (p *process) hello(start starter, unlocked bool) (<-chan frame, error) {
	first, err := p.spawn(start)
	if err != nil {
		return nil, err
	}
	defer time.AfterFunc(startTime, p.end).Stop()
	var hello ready
	if f, ok := <-first; !ok || json.Unmarshal(f.head, &hello) != nil {
		return nil, ErrGone
	}
	if !hello.Locked && !unlocked {
		return nil, ErrUnlocked
	}
	return first, nil
}

// begin starts the child and gives it the code, and before that the machine code if there is some.
func (p *process) begin(start starter, code, kept []byte, unlocked bool) error {
	most := startTime
	if p.role == cage.Module {
		most = startTimeModule
	}
	defer time.AfterFunc(most, p.end).Stop()
	first, err := p.hello(start, unlocked)
	if err != nil {
		return err
	}
	if kept != nil && p.send(most, kKept, 0, 0, nil, kept) != nil {
		return ErrGone
	}
	if p.send(most, kLoad, 0, 0, nil, code) != nil {
		return ErrGone
	}
	var made loaded
	f, ok := <-first
	switch {
	case !ok || json.Unmarshal(f.head, &made) != nil:
		return ErrGone
	case made.Crash != nil:
		return crashed(*made.Crash)
	case made.Stale:
		return errStale
	case !made.Locked && !unlocked:
		return ErrUnlocked
	}
	p.locked.Store(made.Locked)
	return nil
}

// compile starts a child that makes machine code of a module, and returns that with the module's digest.
func (p *process) compile(start starter, code []byte, unlocked bool, most time.Duration) ([]byte, string, error) {
	defer time.AfterFunc(most, p.end).Stop()
	first, err := p.hello(start, unlocked)
	if err != nil {
		return nil, "", err
	}
	if p.send(startTimeModule, kLoad, 0, 0, nil, code) != nil {
		return nil, "", ErrGone
	}
	var made keep
	f, ok := <-first
	switch {
	case !ok:
		return nil, "", ErrGone
	case json.Unmarshal(f.head, &made) != nil || made.Crash == nil && (len(f.body) == 0 || !isDigest(made.Digest)):
		return nil, "", crashed("it isn't a module that Firstline can run")
	case made.Crash != nil:
		return nil, "", crashed(*made.Crash)
	}
	return f.body, made.Digest, nil
}

// isDigest says whether it can be a SHA-256 in hex. Whether it's the module's own nobody here can tell,
// because only the process unpacks the module.
func isDigest(text string) bool {
	b, err := hex.DecodeString(text)
	return err == nil && len(b) == sha256.Size && hex.EncodeToString(b) == text
}

// crashed is a crash as a child tells it, which may be anybody's by now.
func crashed(text string) *api.Crash {
	if text = tidy(text, mostCrash); text == "" {
		text = "it crashed without saying why"
	}
	return &api.Crash{Text: text}
}

// listen reads what the child sends. Anything that isn't due ends the child, before it's read.
func (p *process) listen(first chan<- frame) error {
	most := map[kind]int64{kReady: 0, kLoaded: 0}
	second := kLoaded
	if compiles(p.role) {
		second, most[kKeep] = kKeep, mostKept
	}
	for _, want := range []kind{kReady, second} {
		s, err := p.next()
		if err != nil {
			return err
		}
		if s.kind != want || s.body > most[want] || s.head > mostHead {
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
