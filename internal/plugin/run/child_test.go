package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/plugin/api"
)

// These name binaries that are there already. CI sets them, to test what it's about to release in a
// container without Go.
const (
	childEnv    = "FIRSTLINE_TEST_CHILD"
	attackerEnv = "FIRSTLINE_TEST_ATTACKER"
	serverEnv   = "FIRSTLINE_TEST_SERVER"
)

var built sync.Map

// build returns one of the test programs, built without cgo and without the race detector.
func build(t testing.TB, name, env string) string {
	t.Helper()
	if path := os.Getenv(env); path != "" {
		return path
	}
	made, _ := built.LoadOrStore(name, sync.OnceValues(func() (string, error) {
		// "go test" shows an old result again if no file has changed that it saw a test read. It
		// doesn't see what a build reads.
		sources, _ := filepath.Glob("../*/*")
		for _, path := range sources {
			_, _ = os.ReadFile(path)
		}
		dir, err := os.MkdirTemp("", "firstline-plugin-")
		if err != nil {
			return "", err
		}
		temporary = append(temporary, dir)
		out := filepath.Join(dir, name)
		cmd := exec.Command("go", "build", "-o", out, "./testdata/"+name)
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		if said, err := cmd.CombinedOutput(); err != nil {
			return "", fmt.Errorf("%w: %s", err, said)
		}
		return out, nil
	}))
	path, err := made.(func() (string, error))()
	if err != nil {
		t.Fatal(err)
	}
	return path
}

var temporary []string

// forgets is the role in which this binary is a program that has a host and never heard of Child.
const forgets = "forgets"

func TestMain(m *testing.M) {
	// The tests start this binary again, like Firstline does with itself.
	if len(os.Args) > 1 && os.Args[1] == Command {
		if os.Args[2] == forgets {
			_, err := NewHost().Script(nil).Compile(context.Background())
			fmt.Print(err)
			os.Exit(0)
		}
		os.Exit(Child(os.Args[2:]))
	}
	if path := os.Getenv(serverEnv); path != "" {
		serve(path)
	}
	code := m.Run()
	for _, dir := range temporary {
		os.RemoveAll(dir)
	}
	os.Exit(code)
}

// host starts real children, as many at once as fit here.
func host(t testing.TB) *Host {
	t.Helper()
	return hostOf(t, build(t, "child", childEnv), Command)
}

// attacker starts a program that got out of the language in the place of each child.
func attacker(t testing.TB, args ...string) *Host {
	return hostOf(t, build(t, "attacker", attackerEnv), args...)
}

func hostOf(t testing.TB, path string, args ...string) *Host {
	h := &Host{most: awake(memory()), idle: idleTime, pause: 200 * time.Millisecond, slow: longestCompile}
	starts := &atomic.Int64{}
	h.start = func(role string) *exec.Cmd {
		starts.Add(1)
		return exec.Command(path, append(slices.Clone(args), role)...)
	}
	counts.Store(h, starts)
	t.Cleanup(h.Close)
	return h
}

var counts sync.Map

func startsOf(h *Host) int64  { n, _ := counts.Load(h); return n.(*atomic.Int64).Load() }
func started(p *Plugin) int64 { return startsOf(p.host) }

func plugin(t testing.TB, code string) *Plugin { return host(t).Script([]byte(code)) }

// tools is a plugin whose only tools are these, each with the body of a function.
func tools(t testing.TB, bodies map[string]string) (*Plugin, api.Opening) {
	code, names := &strings.Builder{}, []string{}
	code.WriteString("exports.x={check(){},tools:{")
	for name, body := range bodies {
		fmt.Fprintf(code, "%s({settings,state},input){%s},\n", name, body)
		names = append(names, name)
	}
	code.WriteString("}}")
	return plugin(t, code.String()), api.Opening{Family: "tools", Kind: "x", Tools: names}
}

// once runs one function in a session of its own.
func once(ctx context.Context, p *Plugin, o api.Opening, c Call) (string, error) {
	s := p.Open(o)
	defer s.Close()
	out, err := s.Do(ctx, c)
	return string(out), err
}

func limit(t testing.TB, d time.Duration) context.Context {
	ctx, cancel := context.WithTimeout(t.Context(), d)
	t.Cleanup(cancel)
	return ctx
}

// says is what's wrong, in the words for the plugin's page.
func says(err error) string {
	if c, ok := errors.AsType[*api.Crash](err); ok {
		return "crash: " + c.Text
	}
	if p, ok := errors.AsType[*api.Problem](err); ok {
		b, _ := json.Marshal(p)
		return "problem: " + string(b)
	}
	if err != nil {
		return "error: " + err.Error()
	}
	return ""
}

// entered is how a provider reaches an address that somebody entered.
var entered = outbound.Client(outbound.Options{Timeout: api.RequestTime}).Transport

// serving is a service, with a scope that reaches it as such an address.
func serving(t testing.TB, h http.HandlerFunc) (*Scope, *httptest.Server) {
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return &Scope{Entered: entered, Network: []Reach{{Setting: "address"}}, Settings: map[string]string{"address": s.URL}}, s
}

// fresh is a scope with the same rules for another call.
func fresh(s *Scope) *Scope {
	return &Scope{Entered: s.Entered, Written: s.Written, Network: s.Network, Settings: s.Settings, Hidden: s.Hidden, Rows: s.Rows, File: s.File}
}

func quoted(v any) string { b, _ := json.Marshal(v); return string(b) }
