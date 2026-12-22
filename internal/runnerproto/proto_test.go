package runnerproto

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
)

func TestSignatures(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	now := clock.NewFake(time.Unix(200, 0)).Now()
	call := Call{ID: "call", Tool: "shell", Class: domain.ClassDangerous, Args: []byte(`{ "command":"echo <hello>" }`), Deadline: now.Add(time.Minute)}
	call.Sign(priv, "host")
	b, _ := json.Marshal(call)
	var got Call
	if json.Unmarshal(b, &got) != nil || !got.Verify(pub, "host", now) {
		t.Fatal("signed bytes changed")
	}
	if got.Verify(pub, "wrong", now) || got.Verify(pub, "host", got.Deadline) || got.Verify(pub, "host", got.Deadline.Add(time.Millisecond)) {
		t.Fatal("wrong host or deadline accepted")
	}
	for _, mutate := range []func(*Call){
		func(c *Call) { c.ID += "x" }, func(c *Call) { c.Tool += "x" }, func(c *Call) { c.Class = domain.ClassRead },
		func(c *Call) { c.Args = append(c.Args, ' ') }, func(c *Call) { c.Deadline = c.Deadline.Add(time.Millisecond) },
		func(c *Call) { c.Signature = ed25519.Sign(priv, Auth("nonce", "host")) },
	} {
		c := got
		mutate(&c)
		if c.Verify(pub, "host", now) {
			t.Error("accepted a modified call")
		}
	}
	sig := ed25519.Sign(priv, Auth("a", "bc"))
	if ed25519.Verify(pub, Auth("ab", "c"), sig) || ed25519.Verify(pub, Auth("b", "bc"), sig) || ed25519.Verify(pub, Auth("a", "b"), sig) {
		t.Fatal("nonce or identity not bound")
	}
}

func TestTable(t *testing.T) {
	counts := map[domain.ToolClass]int{}
	for name, tool := range Builtins {
		counts[tool.Class]++
		if name != tool.Name || tool.Description == "" || Timeout(name) <= 0 || !json.Valid(tool.Schema) {
			t.Fatal(name)
		}
		if _, err := tool.Arguments([]byte(`{"bogus":true}`)); err == nil {
			t.Fatal(name)
		}
		if _, err := tool.Arguments([]byte(`{}`)); (err == nil) != (tool.TargetArg == "") {
			t.Fatal(name)
		}
	}
	if len(Builtins) != 29 || counts[domain.ClassRead] != 19 || counts[domain.ClassOperate] != 5 || counts[domain.ClassWrite] != 3 || counts[domain.ClassDangerous] != 2 {
		t.Fatal(counts)
	}
	for _, name := range []string{"", "UPPER", "a b", "a/b", strings.Repeat("x", 41)} {
		if _, ok := Script(name, domain.ClassOperate); ok {
			t.Fatal(name)
		}
	}
	for _, class := range []domain.ToolClass{domain.ClassPlatform, "unknown"} {
		if _, ok := Script("rerun-backup", class); ok {
			t.Fatal(class)
		}
	}
	s, ok := Script("rerun-backup", domain.ClassOperate)
	if !ok || s.Name != "script_rerun-backup" || s.Class != domain.ClassOperate {
		t.Fatal(s)
	}
	if _, err := s.Arguments([]byte(`{"arg":1}`)); err == nil {
		t.Fatal("script took arguments")
	}
	if a, err := Builtins["docker_logs"].Arguments([]byte(`{"container":"a","tail":50.0}`)); err != nil || a.Int("tail", 0) != 50 {
		t.Error("a whole number that JSON Schema accepts:", err)
	}
	for _, raw := range []string{`null`, `[]`, `{"container":"-n"}`, `{"container":"a/.."}`, `{"container":"a","since":null}`, `{"container":"a","tail":-1}`, `{"container":"a","tail":5001}`, `{"container":"a","tail":2.1}`} {
		if _, err := Builtins["docker_logs"].Arguments([]byte(raw)); err == nil {
			t.Error(raw)
		}
	}
}

func TestSanitize(t *testing.T) {
	r := Result{Output: "first password=hidden\n" + strings.Repeat("中", 20000) + "\ntoken=secret\x00\nlast"}
	r.Sanitize()
	if !r.Truncated || !utf8.ValidString(r.Output) || len(r.Output) > MaxOutput || !strings.HasPrefix(r.Output, "first") || !strings.HasSuffix(r.Output, "last") || !strings.Contains(r.Output, "truncated") || strings.Contains(r.Output, "hidden") || strings.Contains(r.Output, "secret") {
		t.Fatal(len(r.Output))
	}
	s := r.Output
	r.Sanitize()
	if !r.Truncated || s != r.Output {
		t.Fatal("not idempotent")
	}
}

func TestOnlyScriptsUseTheLongDeadline(t *testing.T) {
	script, ok := Script("job", domain.ClassRead)
	if !ok || script.Timeout != 5*time.Minute || Timeout(script.Name) != 15*time.Minute || Timeout("docker_restart") != time.Minute || Timeout("host_info") != 5*time.Second {
		t.Fatal(script)
	}
}

func TestCommandSignature(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	call := Call{ID: "one", Tool: "run_command", Reason: "restore service", Revision: strings.Repeat("a", 64), Class: domain.ClassDangerous, Args: []byte(`{"command":"echo ready","expected":"ready","seconds":5}`), Deadline: time.Now().Add(time.Minute)}
	call.Values = map[string]string{"TOKEN": "first-value"}
	call.Sign(priv, "runner")
	if !call.Authentic(pub, "runner") {
		t.Fatal("valid signature rejected")
	}
	for _, change := range []func(*Call){
		func(c *Call) { c.Values = map[string]string{"TOKEN": "second-value"} },
		func(c *Call) { c.Values = nil },
		func(c *Call) { c.ID = "other" },
		func(c *Call) { c.Reason += "!" },
		func(c *Call) { c.Revision += "a" },
		func(c *Call) { c.Args = []byte("{}") },
	} {
		other := call
		change(&other)
		if other.Authentic(pub, "runner") {
			t.Fatal("accepted a changed command")
		}
	}
}
