package module

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/tetratelabs/wazero"
	wasm "github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/sys"

	"github.com/zackpollard/firstline/internal/plugin/api"
)

// Ask is the way out. It waits for the answer, and returns without one when the call is over.
type Ask func(context.Context, api.Ask, []byte) (api.Answer, []byte)

// Session is one provider with its settings. It does one call at a time.
//
// Every call has a module of its own with an empty memory, which goes away with the call. So nothing
// that isn't in state is there again, and a session that waits holds no memory that others need.
type Session struct {
	program *Program
	opening api.Opening
	family  *api.Family
	ask     Ask
	state   json.RawMessage
	said    strings.Builder
}

// Open makes a session. Nothing of the module runs before the first call.
func (p *Program) Open(o api.Opening, ask Ask) *Session {
	s := &Session{program: p, opening: o, ask: ask, family: api.FamilyOf(o.Family), state: o.State}
	if s.opening.Settings == nil {
		s.opening.Settings = map[string]any{}
	}
	if !s.family.State {
		s.state = nil
	}
	return s
}

// State is what the code wants to find at its next call.
func (s *Session) State() json.RawMessage { return s.state }

// Said returns what the last call wrote to its log and its output.
func (s *Session) Said() string { return strings.ToValidUTF8(s.said.String(), "") }

func (s *Session) log(text []byte) {
	if room := api.LogSize - s.said.Len(); room > 0 {
		s.said.Write(text[:min(len(text), room)])
	}
}

// Short is a crash of a call that got too little memory because others had it. Alone it may well work.
type Short struct{ *api.Crash }

func (s *Short) Unwrap() error { return s.Crash }

// call is one call with its module.
type call struct {
	*Session
	ctx   context.Context
	fn    string
	ready bool  // the module is loaded, and may ask
	short bool  // it went without memory that others had
	ended error // what ended it, whatever the code would like to do about that
	// head and body are what take copies.
	head, body []byte
	done       *api.ModuleDone
	answer     []byte
	// printed is the beginning and the end of its output, where Go and Rust say why they crash.
	printed []byte
}

type key struct{}

// Do calls one function. In is JSON, and body the bytes beside it. It returns JSON, an *api.Problem, an
// *api.Crash, a *Short or why ctx ended.
func (s *Session) Do(ctx context.Context, fn string, in json.RawMessage, body []byte) (api.Raw, error) {
	s.said.Reset()
	if body != nil {
		in = without(in, "body")
	}
	head, err := json.Marshal(api.ModuleTask{Kind: s.opening.Kind, Fn: fn, Kinds: s.opening.Kinds, Tools: s.opening.Tools, Settings: s.opening.Settings, Unread: s.opening.Unread, State: s.state, In: in})
	if err != nil {
		return nil, err
	}
	c := &call{Session: s, ctx: ctx, fn: fn}
	s.program.quiet.begin()
	defer s.program.quiet.end()
	err = c.run(head, body)
	switch {
	case ctx.Err() != nil:
		return nil, context.Cause(ctx)
	case c.ended != nil:
		return nil, c.ended
	case err != nil:
		return nil, c.crash(err)
	case c.done == nil:
		return nil, crash("%s ended without an answer", fn)
	case c.done.Crash != nil:
		return nil, c.crashed(*c.done.Crash)
	}
	if c.done.State != nil {
		s.state = c.done.State
	}
	if c.done.Problem != nil {
		return nil, problemOf(c.done.Problem)
	}
	return c.answer, nil
}

// without takes out a key. A message has its text in one, which here is beside it.
func without(in json.RawMessage, key string) json.RawMessage {
	var all map[string]json.RawMessage
	if json.Unmarshal(in, &all) != nil {
		return in
	}
	delete(all, key)
	out, err := json.Marshal(all)
	if err != nil {
		return in
	}
	return out
}

// run loads the module, calls it once and gives everything back that it had.
func (c *call) run(head, body []byte) (err error) {
	ctx := context.WithValue(c.ctx, key{}, c)
	config := wazero.NewModuleConfig().WithName("").WithStartFunctions("_initialize").
		WithSysWalltime().WithSysNanotime().WithRandSource(rand.Reader).WithNanosleep(c.sleep).
		WithStdout(output{c}).WithStderr(output{c})
	if now := c.opening.Now; !now.IsZero() {
		config = config.WithWalltime(func() (int64, int32) { return now.Unix(), int32(now.Nanosecond()) }, 1) //nolint:gosec // less than a billion
	}
	ctx, free := c.program.room.with(ctx, &c.short)
	defer free()
	var m wasm.Module
	defer func() {
		if r := recover(); r != nil { // its first memory is more than there is
			err = errors.New("it needs too much memory to start")
		}
		if m != nil {
			_ = m.Close(ctx)
		}
	}()
	m, err = c.program.engine.InstantiateModule(ctx, c.program.code, config)
	if err != nil {
		return err
	}
	c.ready, c.head, c.body = true, head, body
	_, err = m.ExportedFunction(api.ModuleExport).Call(ctx, uint64(len(head)), uint64(len(body)))
	return err
}

const (
	mostCrash   = 4 << 10
	mostPrinted = mostCrash - 256 // which leaves room for the engine's own words
)

// crash is for a call that the engine ended. A language that ends itself has printed why, and otherwise
// only the engine knows. Nobody can tell a language's words from a line that the author printed to find
// the mistake, so both are there, and the one that probably says more comes first.
func (c *call) crash(err error) error {
	why, itself := err.Error(), strings.HasPrefix(err.Error(), "wasm error: unreachable") // as Rust and TinyGo do it
	if exit, ok := errors.AsType[*sys.ExitError](err); ok {
		why = "it ended itself with code " + strconv.FormatUint(uint64(exit.ExitCode()), 10)
		itself = exit.ExitCode() == 2 // as Go does it
	}
	printed := strings.TrimSpace(string(c.printed))
	if printed == "" {
		return c.crashed(why)
	}
	why, _, _ = strings.Cut(why, "\n") // the engine only has numbers of functions behind it
	if itself {
		return c.crashed(printed + "\n\n" + why)
	}
	return c.crashed(why + "\n\nIt printed:\n" + printed)
}

func (c *call) crashed(text string) error {
	out := &api.Crash{Text: strings.ToValidUTF8(text[:min(len(text), mostCrash)], "")}
	if c.short {
		return &Short{out}
	}
	return out
}

// output takes what a module prints. That goes where its log goes.
type output struct{ *call }

func (o output) Write(b []byte) (int, error) {
	o.goOn()
	o.log(b)
	if o.printed = append(o.printed, b...); len(o.printed) > mostPrinted {
		const half = mostPrinted / 2
		o.printed = append(o.printed[:half:half], o.printed[len(o.printed)-half:]...)
	}
	return len(b), nil
}

// sleep ends with the call, unlike the engine's own.
func (c *call) sleep(ns int64) {
	t := time.NewTimer(time.Duration(ns))
	defer t.Stop()
	select {
	case <-t.C:
	case <-c.ctx.Done():
	}
	c.goOn()
}

var errOver = errors.New("the call is over")

// goOn ends a call that's over. Nothing can interrupt a module while it calculates, but whenever it wants
// something it's here.
func (c *call) goOn() {
	if c.ctx.Err() != nil || c.ended != nil {
		panic(errOver)
	}
}

// end is for what only a mistake can cause. The code doesn't get to see it.
func (c *call) end(format string, a ...any) {
	c.ended = crash(format, a...)
	panic(errOver)
}

// ours are the functions in api.Imports.
var ours = map[string]wasm.GoModuleFunc{
	"call": func(ctx context.Context, m wasm.Module, stack []uint64) {
		c := of(ctx)
		c.head, c.body = c.hear(c.memory(m, stack[0], stack[1]), c.memory(m, stack[2], stack[3]))
		stack[0] = uint64(len(c.head))<<32 | uint64(len(c.body))
	},
	"take": func(ctx context.Context, m wasm.Module, stack []uint64) {
		c := of(ctx)
		copy(c.memory(m, stack[0], uint64(len(c.head))), c.head)
		copy(c.memory(m, stack[1], uint64(len(c.body))), c.body)
		c.head, c.body = nil, nil
	},
}

func of(ctx context.Context) *call {
	c := ctx.Value(key{}).(*call)
	c.goOn()
	return c
}

func (c *call) memory(m wasm.Module, at, length uint64) []byte {
	b, ok := m.Memory().Read(uint32(at), uint32(length)) //nolint:gosec // both are an i32
	if !ok {
		c.end("it named a place outside of its memory")
	}
	return b
}

// mostHead is more than any head needs: 64 KB of anything, where JSON can need six bytes for one.
const mostHead = 1 << 20

// mostDelivers is far more than anybody compares, and too little to be nested so deep that it matters.
const mostDelivers = 4 << 10

// hear does what a module says, and returns the answer.
func (c *call) hear(head, body []byte) ([]byte, []byte) {
	if len(head) > mostHead { // before anything reads it, because that takes several times as much
		c.end("what the module said has a head with more than 1 MB. It begins with %.60q", head[:60])
	}
	op := opOf(head)
	switch {
	case !c.ready && op != "log":
		c.end("it asked for something while it was being loaded. That's only possible during a call")
	case c.done != nil:
		c.end("it went on after it had said that it's done")
	}
	switch op {
	case "http":
		var r api.ModuleRequest
		c.read(op, head, &r)
		return c.fetch(r, body)
	case "log":
		var l api.ModuleLine
		c.read(op, head, &l)
		if len(body) > 0 {
			c.end("a line for the log is text, and has no body")
		}
		c.log([]byte(l.Text + "\n"))
	case "done":
		var d api.ModuleDone
		c.read(op, head, &d)
		if len(body) > api.ReturnSize {
			c.end("%s returned more than 2 MB", c.fn)
		}
		if err := check(&d, body); err != nil {
			c.end("%s", err)
		}
		if d.State != nil && !c.family.State {
			c.end("the family %s has no state", c.family.Name)
		}
		c.done, c.answer = &d, append(c.answer, body...)
	default:
		c.end("Firstline doesn't know what %.60q is. It takes http, log and done", op)
	}
	return nil, nil
}

func (c *call) read(op string, head []byte, to any) {
	if err := strict(head, to); err != nil {
		c.end("what the module said (%s) isn't in the format: %s", op, err)
	}
}

// fetch asks for a request. What's checked here is what the server would take for a broken process, and
// end it with everybody in it. The rest is up to the server.
func (c *call) fetch(r api.ModuleRequest, body []byte) ([]byte, []byte) {
	ask := api.Ask{HTTP: &api.Request{Method: r.Method, URL: r.URL, Headers: r.Headers}}
	if len(r.Delivers) > mostDelivers { // before anything reads it, because each level of it is copied
		c.end("fetch: delivers has more than 4 KB")
	}
	if r.Delivers != nil {
		yes, err := yes(r.Delivers)
		if err != nil {
			c.end("%s", err)
		}
		ask.HTTP.Delivers = yes
	}
	switch {
	case ask.HTTP.Size() > api.RequestHeaders:
		c.end("fetch: the address and the headers have more than 64 KB")
	case len(body) > api.RequestBody:
		c.end("fetch: the body has more than 2 MB")
	}
	a, got := c.ask(c.ctx, ask, body)
	c.goOn() // without an answer it mustn't carry on as if
	out := api.ModuleAnswer{Status: a.Status, Headers: a.Headers, Cookies: a.Cookies, After: a.After}
	if a.Problem != nil {
		p := *a.Problem
		p.Ours = true
		out.Problem = &p
	}
	head, err := json.Marshal(out)
	if err != nil {
		c.end("%s", err)
	}
	return head, got
}
