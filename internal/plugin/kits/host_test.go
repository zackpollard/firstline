// Package kits runs what the kits for plugin authors make: the example and a module that uses the rest,
// from Go, TinyGo and Rust. .github/scripts/kits.sh builds them.
package kits

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/zackpollard/firstline/internal/plugin/api"
	"github.com/zackpollard/firstline/internal/plugin/module/moduletest"
	"github.com/zackpollard/firstline/internal/plugin/run"
)

// host runs the modules the way Firstline does: compiled in one process, and called in another one that's
// locked. For each it starts this same binary.
var host *run.Host

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == run.Command {
		os.Exit(run.Child(os.Args[2:]))
	}
	host = run.NewHost()
	code := m.Run()
	host.Close()
	os.Exit(code)
}

type module struct{ *run.Plugin }

var modules sync.Map

// open returns a module that's ready for calls. Several tests use the same one.
func open(t *testing.T, name string) *module {
	t.Helper()
	dir := os.Getenv("FIRSTLINE_TEST_KITS")
	if dir == "" {
		t.Skip("FIRSTLINE_TEST_KITS isn't set. .github/scripts/kits.sh builds what this runs")
	}
	made, _ := modules.LoadOrStore(name, sync.OnceValues(func() (*module, error) {
		file, err := os.ReadFile(filepath.Join(dir, name+".wasm"))
		if err != nil {
			return nil, err
		}
		p := host.Module(moduletest.Pack(file), 0)
		_, err = p.Compile(context.Background())
		return &module{p}, err
	}))
	m, err := made.(func() (*module, error))()
	if errors.Is(err, run.ErrUnlocked) {
		t.Fatal("The lock needs Linux and a build with CGO_ENABLED=0 and without -race")
	}
	if err != nil {
		t.Fatal(is(err))
	}
	// A source has two seconds for a call, and on a busy computer the start of its process can take that.
	s := m.open(t, api.Opening{Family: "tools", Kind: "nothing"}, nil)
	if _, err := s.do("check", nil, nil); is(err) != "crash: the module doesn't provide nothing" {
		t.Fatal(is(err))
	}
	return m
}

type session struct {
	*run.Session
	t      *testing.T
	scope  *run.Scope
	logged []string
}

func (m *module) open(t *testing.T, o api.Opening, scope *run.Scope) *session {
	s := &session{Session: m.Open(o), t: t, scope: scope}
	t.Cleanup(s.Close)
	return s
}

func (s *session) do(fn string, in any, body []byte) (api.Raw, error) {
	out, err := s.Do(s.t.Context(), run.Call{Fn: fn, In: in, Text: body, Scope: s.scope})
	s.logged = nil
	if said := strings.TrimSuffix(s.Said(), "\n"); said != "" {
		s.logged = strings.Split(said, "\n")
	}
	return out, err
}

// is says what an error is, in one line.
func is(err error) string {
	if err == nil {
		return ""
	}
	if p, ok := errors.AsType[*api.Problem](err); ok {
		raw, _ := json.Marshal(p)
		return "problem: " + string(raw)
	}
	if c, ok := errors.AsType[*api.Crash](err); ok {
		return "crash: " + c.Text
	}
	return fmt.Sprint("error: ", err)
}

func fresh(s *run.Scope) *run.Scope {
	return &run.Scope{Entered: s.Entered, Network: s.Network, Settings: maps.Clone(s.Settings), Hidden: s.Hidden}
}
