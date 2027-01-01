package run

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"time"

	"github.com/zackpollard/firstline/internal/plugin/api"
	"github.com/zackpollard/firstline/internal/plugin/cage"
	"github.com/zackpollard/firstline/internal/plugin/module"
	"github.com/zackpollard/firstline/internal/plugin/script"
)

// Command is what Firstline is started with to be a plugin's process. The role follows.
const Command = "plugin-child"

// Child is the whole life of a plugin's process. It has no environment to speak of, and its input
// and output are the server's. Nothing of a plugin is read before the lock is on.
func Child(args []string) int {
	if len(args) != 1 {
		return 2
	}
	role, ok := cage.Named(args[0])
	if !ok {
		return 2
	}
	// The language has no zones, and without this it would go by the computer's.
	time.Local = time.UTC
	locked := cage.Lock(role) == nil
	c := &child{pipe: newPipe(os.Stdin, os.Stdout, nil), role: role, locked: locked, open: map[uint32]*talk{}}
	if c.send(writeTime, kReady, 0, 0, ready{Locked: locked}, nil) != nil {
		return 0
	}
	for {
		s, err := c.next()
		if err != nil {
			return 0 // the server is gone, or wants this one to go
		}
		f, err := c.read(s)
		if err != nil {
			return 0
		}
		if !c.take(f) {
			return 2
		}
	}
}

// session runs one kind of a plugin's code, one call at a time.
type session interface {
	Do(ctx context.Context, fn string, in json.RawMessage, body []byte) (api.Raw, error)
	Said() string
	State() json.RawMessage
}

type (
	// program is code that's ready to run, as often as somebody opens it.
	program func(api.Opening, asking) session
	asking  = func(context.Context, api.Ask, []byte) (api.Answer, []byte)
)

type child struct {
	*pipe
	role   cage.Role
	locked bool
	kept   []byte // the machine code, if it's for a module
	code   program
	open   map[uint32]*talk
}

// load gets the code ready for what this process is, and runs nothing of it. Then the lock closes for
// good.
func (c *child) load(code []byte) (out loaded) {
	var err error
	if c.role == cage.Module {
		c.code, err = c.module(code)
	} else {
		c.code, err = c.script(code)
	}
	switch {
	case errors.Is(err, module.ErrNotKept):
		out.Stale = true
	case err != nil:
		out.Crash = crashText(err)
	default:
		out.Locked = cage.Seal(c.role) == nil && c.locked
	}
	return out
}

func (c *child) script(code []byte) (program, error) {
	p, err := script.Compile(string(code))
	if err != nil {
		return nil, err
	}
	return func(o api.Opening, ask asking) session { return p.Open(o, ask) }, nil
}

func (c *child) module(packed []byte) (program, error) {
	file, err := module.Unpack(packed)
	if err != nil {
		return nil, err
	}
	p, err := module.Load(file, c.kept)
	if err != nil {
		return nil, err
	}
	c.kept = nil
	p.Share(atOnce)
	return func(o api.Opening, ask asking) session { return p.Open(o, ask) }, nil
}

// compile makes machine code of a module and runs nothing of it.
func compile(packed []byte) (out keep, machine []byte) {
	file, err := module.Unpack(packed)
	if err == nil {
		sum := sha256.Sum256(file)
		out.Digest = hex.EncodeToString(sum[:])
		machine, err = module.Compile(file)
	}
	if err == nil && len(machine) > mostKept {
		err = errors.New("its machine code has more than 24 MB, packed")
	}
	if err != nil {
		return keep{Crash: crashText(err)}, nil
	}
	return out, machine
}

// take does what one frame says. Only the server sends any, and it keeps to the order.
func (c *child) take(f frame) bool {
	t := c.open[f.session]
	switch f.kind {
	case kKept:
		c.kept = f.body
	case kLoad:
		if compiles(c.role) {
			out, machine := compile(f.body)
			return c.send(writeTime, kKeep, 0, 0, out, machine) == nil
		}
		return c.send(writeTime, kLoaded, 0, 0, c.load(f.body), nil) == nil
	case kOpen:
		var o api.Opening
		if json.Unmarshal(f.head, &o) != nil || c.code == nil {
			return false
		}
		t = &talk{pipe: c.pipe, id: f.session}
		t.session = c.code(o, t.ask)
		c.open[f.session] = t
	case kCall:
		var in calling
		if t == nil || json.Unmarshal(f.head, &in) != nil {
			return false
		}
		ctx, cancel := context.WithCancelCause(context.Background())
		t.mu.Lock()
		// An answer that came together with the end of the last call isn't for this one.
		t.call, t.cancel, t.answers = f.call, cancel, make(chan frame, 1)
		t.mu.Unlock()
		go t.run(ctx, f, in)
	case kAnswer:
		if t == nil || t.call != f.call {
			return false
		}
		t.answers <- f
	case kStop:
		if t == nil {
			return false
		}
		t.mu.Lock()
		if t.call == f.call {
			t.cancel(errStopped)
		}
		t.mu.Unlock()
	case kClose:
		delete(c.open, f.session)
	default:
		return false
	}
	return true
}

var errStopped = errors.New("the server stopped it")

// talk is one session's side of the conversation.
type talk struct {
	*pipe
	id      uint32
	session session

	mu      sync.Mutex
	call    uint32
	cancel  context.CancelCauseFunc
	answers chan frame // for the running call
}

func (t *talk) ask(ctx context.Context, a api.Ask, body []byte) (api.Answer, []byte) {
	t.mu.Lock()
	call, answers := t.call, t.answers
	t.mu.Unlock()
	if t.send(writeTime, kAsk, t.id, call, a, body) != nil {
		os.Exit(0)
	}
	select {
	case f := <-answers:
		var got api.Answer
		_ = json.Unmarshal(f.head, &got)
		return got, f.body
	case <-ctx.Done():
		return api.Answer{}, nil
	}
}

func (t *talk) run(ctx context.Context, f frame, in calling) {
	body := f.body
	if in.Text && body == nil {
		body = []byte{}
	} else if !in.Text {
		body = nil
	}
	out, err := t.session.Do(ctx, in.Fn, in.In, body)
	d := done{Said: t.session.Said(), State: t.session.State()}
	_, d.Short = errors.AsType[*module.Short](err)
	if problem, ok := errors.AsType[*api.Problem](err); ok {
		d.Problem = problem
	} else if err != nil {
		d.Crash = crashText(err)
	}
	if t.send(writeTime, kDone, t.id, f.call, d, out) != nil {
		os.Exit(0)
	}
}

func crashText(err error) *string {
	text := err.Error()
	if c, ok := errors.AsType[*api.Crash](err); ok {
		text = c.Text
	}
	return &text
}
