// Package script runs a plugin's JavaScript. A script can calculate and ask, and nothing else:
// there's no file, no connection, no timer and no module to load. Whatever it wants from outside
// goes through Ask, and the server decides.
package script

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/dop251/goja"
	"github.com/dop251/goja/ast"
	"github.com/dop251/goja/parser"

	"github.com/zackpollard/firstline/internal/plugin/api"
)

// Ask is the way out. It waits for the answer, and returns without one when the call is over.
type Ask func(context.Context, api.Ask, []byte) (api.Answer, []byte)

// File is what the code is called in the lines that a crash names.
const File = "main.js"

// Program is a script that can run, in as many sessions as somebody opens.
type Program struct{ code *goja.Program }

// modules finds what belongs into a file with modules.
var modules = regexp.MustCompile(`(?m)(^|;|\bawait)\s*(import|export)\b`)

// Compile checks a script. It runs nothing of it.
func Compile(source string) (*Program, error) {
	// By itself the parser would open whatever file the last line of the script names.
	inline := parser.WithSourceMapLoader(func(string) ([]byte, error) { return nil, nil })
	tree, err := goja.Parse(File, source, inline)
	if err != nil {
		text := err.Error()
		if strings.Contains(text, "reserved word") && modules.MatchString(source) {
			text += "\nThere are no modules here. What Firstline calls is written as exports.name = { … }, and a bundler such as esbuild puts other files into this one"
		}
		return nil, &api.Crash{Text: text}
	}
	// The script runs as the inside of a function. That one is made apart, because written around the
	// text it would move the first line, which is all of a file that was minified.
	around, err := goja.Parse(File, "(function(exports,module){})")
	if err != nil {
		return nil, err
	}
	f := around.Body[0].(*ast.ExpressionStatement).Expression.(*ast.FunctionLiteral)
	f.Body.List, f.DeclarationList = tree.Body, tree.DeclarationList
	tree.Body, tree.DeclarationList = around.Body, nil
	code, err := goja.CompileAST(tree, true)
	if err != nil {
		return nil, &api.Crash{Text: err.Error()}
	}
	return &Program{code}, nil
}

// Session runs one kind of a script, in an engine that nobody else has. It does one call at a time.
type Session struct {
	program *Program
	opening api.Opening
	ask     Ask
	family  *api.Family
	state   json.RawMessage
	said    strings.Builder
	now     context.Context // of the running call
	loaded  *loaded
}

// Open makes a session. The script itself first runs with the first call, inside its limits.
func (p *Program) Open(o api.Opening, ask Ask) *Session {
	return &Session{program: p, opening: o, ask: ask, family: api.FamilyOf(o.Family), state: o.State}
}

// State is what the code wants to find at its next call.
func (s *Session) State() json.RawMessage { return s.state }

// Said returns what the last call wrote with console.log.
func (s *Session) Said() string { return strings.ToValidUTF8(s.said.String(), "") }

// loaded is a script that has run once and has its functions.
type loaded struct {
	vm       *goja.Runtime
	kind     *goja.Object
	context  *goja.Object
	parse    goja.Callable
	returned goja.Callable
	told     goja.Callable
	kept     goja.Callable
	// failed are the promises that ended with an error nobody has looked at yet.
	failed []*goja.Promise
	ready  bool
}

// Do calls one function. In is JSON, and body, if there is one, becomes the text called body in it.
// It returns JSON, an *api.Problem, an *api.Crash or why ctx ended.
func (s *Session) Do(ctx context.Context, fn string, in json.RawMessage, body []byte) (out api.Raw, err error) {
	s.now = ctx
	s.said.Reset()
	l := s.loaded
	if l == nil {
		l = &loaded{vm: goja.New()}
	}
	// Interrupting is the only thing that a loop or a catch can't get around.
	stop := context.AfterFunc(ctx, func() { l.vm.Interrupt(context.Cause(ctx)) })
	defer func() {
		if r := recover(); r != nil {
			out, err = nil, s.crash(fmt.Errorf("the engine: %v", r))
		}
		// After anything but an answer or a problem nobody knows what the script left behind, and
		// an interrupt that comes late would hit the next call.
		s.loaded = l
		if _, problem := errors.AsType[*api.Problem](err); !stop() || err != nil && !problem {
			s.loaded = nil
		}
	}()
	if !l.ready {
		if err := s.load(l); err != nil {
			return nil, s.crash(err)
		}
	}
	f, on, err := s.function(l, fn)
	if err != nil {
		return nil, err
	}
	args := []goja.Value{l.context}
	if len(in) > 0 {
		v, err := l.parse(nil, l.vm.ToValue(string(in)))
		if err != nil {
			return nil, s.crash(err)
		}
		if o, ok := v.(*goja.Object); ok && body != nil {
			_ = o.Set("body", string(body))
		}
		args = append(args, v)
	}
	l.failed = nil
	v, err := f(on, args...)
	if err != nil {
		return nil, s.failed(l, err)
	}
	return s.answer(l, fn, v)
}

// answer waits for nothing: when a function is back, everything that it started has run.
func (s *Session) answer(l *loaded, fn string, v goja.Value) (api.Raw, error) {
	if p, ok := v.Export().(*goja.Promise); ok {
		l.failed = slices.DeleteFunc(l.failed, func(other *goja.Promise) bool { return other == p })
		switch p.State() {
		case goja.PromiseStateFulfilled:
			v = p.Result()
		case goja.PromiseStateRejected:
			return nil, s.thrown(l, p.Result())
		default:
			return nil, &api.Crash{Text: fn + " waits for something that never comes"}
		}
	}
	if len(l.failed) > 0 { // somebody forgot to wait for it
		return nil, s.thrown(l, l.failed[0].Result())
	}
	if err := s.keep(l); err != nil {
		return nil, err
	}
	if goja.IsUndefined(v) {
		return nil, nil
	}
	text, err := l.returned(nil, v, l.vm.ToValue(fn))
	switch {
	case err != nil:
		return nil, s.crash(err)
	case len(text.String()) > api.ReturnSize:
		return nil, &api.Crash{Text: fn + " returned more than 2 MB"}
	}
	return api.Raw(text.String()), nil
}

func (s *Session) keep(l *loaded) error {
	if !s.family.State {
		return nil
	}
	v, err := l.kept(nil)
	if err != nil {
		return s.crash(err)
	}
	state := json.RawMessage(v.String())
	if len(state) > api.StateSize {
		return &api.Crash{Text: "state can hold up to 64 KB"}
	}
	s.state = state
	return nil
}

// failed tells what the script wanted to say from a mistake in it.
func (s *Session) failed(l *loaded, err error) error {
	if thrown, ok := errors.AsType[*goja.Exception](err); ok {
		return s.thrown(l, thrown.Value())
	}
	return s.crash(err)
}

func (s *Session) thrown(l *loaded, v goja.Value) error {
	text, err := l.told(nil, v)
	if err != nil {
		return s.crash(err)
	}
	var told struct {
		Problem *api.Problem
		Crash   string
	}
	if err := json.Unmarshal([]byte(text.String()), &told); err != nil {
		return s.crash(err)
	}
	if told.Problem == nil {
		return s.crash(errors.New(told.Crash))
	}
	// A token from this call still works for the next one. If there's a mistake in what's kept,
	// the problem is more important.
	_ = s.keep(l)
	// Some authors put a whole answer into the text.
	told.Problem.Text, told.Problem.Field = cut(told.Problem.Text, longestText), cut(told.Problem.Field, longestField)
	return told.Problem
}

// position is how the engine writes a place: name:line:column, and then its own counter.
var position = regexp.MustCompile(`(:\d+:\d+)\(\d+\)`)

const (
	longestCrash = 4 << 10
	mostLines    = 20
	longestText  = 2 << 10 // people see 300 characters of a problem
	longestField = 64
)

// crash makes what somebody can read on the plugin's page. If the call was stopped, that's why.
func (s *Session) crash(err error) error {
	if s.now.Err() != nil {
		return context.Cause(s.now)
	}
	text := err.Error()
	if deep, ok := errors.AsType[*goja.StackOverflowError](err); ok {
		text = "it calls itself too often\n" + strings.TrimRight(deep.String(), "\n")
	} else if thrown, ok := errors.AsType[*goja.Exception](err); ok {
		text = thrown.String()
	} else if stopped, ok := errors.AsType[*goja.InterruptedError](err); ok {
		text = stopped.String()
	}
	var lines []string
	for line := range strings.Lines(text) {
		if len(lines) == mostLines { // code that calls itself has thousands
			break
		}
		// Places in the library and in the engine help nobody.
		if line = strings.TrimRight(line, "\n"); !strings.Contains(line, libraryFile+":") && !strings.HasSuffix(line, "(native)") {
			lines = append(lines, line)
		}
	}
	text = position.ReplaceAllString(strings.Join(lines, "\n"), "$1")
	return &api.Crash{Text: strings.ToValidUTF8(cut(text, longestCrash), "")}
}

// cut shortens a text without leaving half a character.
func cut(text string, most int) string {
	if len(text) <= most {
		return text
	}
	for most > 0 && !utf8.RuneStart(text[most]) {
		most--
	}
	return text[:most]
}

// function finds one that the script exports.
func (s *Session) function(l *loaded, name string) (goja.Callable, goja.Value, error) {
	on := l.kind
	if tool, ok := strings.CutPrefix(name, "tools."); ok && s.family.Tools != nil {
		name, on = tool, l.kind.Get("tools").(*goja.Object)
	}
	if slices.Contains(on.Keys(), name) {
		if f, ok := goja.AssertFunction(on.Get(name)); ok {
			return f, on, nil
		}
	}
	return nil, nil, &api.Crash{Text: fmt.Sprintf("%s has no function %s", File, name)}
}

// load runs the script once and looks at what it exports.
func (s *Session) load(l *loaded) error {
	vm := l.vm
	// Go's own stack grows with the script's, and that much fits into the process.
	vm.SetMaxCallStackSize(4000)
	// This is for eval and new Function, which could have a file opened as well.
	vm.SetParserOptions(parser.WithDisableSourceMaps)
	vm.SetRandSource(random)
	vm.SetPromiseRejectionTracker(func(p *goja.Promise, op goja.PromiseRejectionOperation) {
		if op == goja.PromiseRejectionReject {
			l.failed = append(l.failed, p)
			return
		}
		l.failed = slices.DeleteFunc(l.failed, func(other *goja.Promise) bool { return other == p })
	})
	// The script can replace this one, and gets no other JSON from here by that.
	l.parse, _ = goja.AssertFunction(vm.Get("JSON").ToObject(vm).Get("parse"))
	if err := s.library(l); err != nil {
		return err
	}
	wrapped, err := vm.RunProgram(s.program.code)
	if err != nil {
		return err
	}
	run, _ := goja.AssertFunction(wrapped)
	module, exports := vm.NewObject(), vm.NewObject()
	_ = module.Set("exports", exports)
	if _, err := run(goja.Undefined(), exports, module); err != nil {
		return err
	}
	if len(l.failed) > 0 {
		return errors.New(l.failed[0].Result().String())
	}
	all, ok := module.Get("exports").(*goja.Object)
	if !ok {
		return fmt.Errorf("%s has to export an object with %s", File, s.opening.Kind)
	}
	kinds := s.opening.Kinds
	if len(kinds) == 0 {
		kinds = []string{s.opening.Kind}
	}
	if err := same(all.Keys(), kinds, "exports", "this plugin's file"); err != nil {
		return err
	}
	// The functions of a class aren't its instance's own, so none would be found there.
	if l.kind, ok = all.Get(s.opening.Kind).(*goja.Object); !ok || l.kind.Prototype() != nil && !l.kind.Prototype().SameAs(vm.NewObject().Prototype()) {
		return fmt.Errorf("exports.%s has to be a plain object with the functions of the family %s", s.opening.Kind, s.family.Name)
	}
	l.ready = true
	return s.shape(l.kind)
}

// shape checks that a kind has the functions of its family and no others.
func (s *Session) shape(kind *goja.Object) error {
	what := "exports." + s.opening.Kind
	var names []string
	for _, f := range s.family.Functions {
		names = append(names, f.Name)
	}
	if s.family.Tools != nil {
		names = append(names, "tools")
	}
	if err := same(kind.Keys(), names, what, "the family "+s.family.Name); err != nil {
		return err
	}
	if s.family.Tools == nil {
		return nil
	}
	tools, ok := kind.Get("tools").(*goja.Object)
	if !ok {
		return fmt.Errorf("%s.tools has to be an object with a function for each tool", what)
	}
	return same(tools.Keys(), s.opening.Tools, what+".tools", "this plugin's file")
}

func same(got, want []string, what, of string) error {
	for _, name := range got {
		if !slices.Contains(want, name) {
			return fmt.Errorf("%s has %s, and %s has %s. Put helpers outside of it", what, name, of, strings.Join(want, ", "))
		}
	}
	for _, name := range want {
		if !slices.Contains(got, name) {
			return fmt.Errorf("%s has no %s, and %s has %s", what, name, of, strings.Join(want, ", "))
		}
	}
	return nil
}
