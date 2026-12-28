package claudecode

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/responder/engines"
)

// The tests run this test binary again in place of Claude Code. It plays back
// recordings of the real tool (testdata/*.jsonl, with the account's details taken
// out), and waits for the input wherever the recording echoes a message.

const fakeDir = "FAKE_CLAUDE_DIR"

func TestMain(m *testing.M) {
	if dir := os.Getenv(fakeDir); dir != "" {
		fakeClaude(dir, os.Args[1:])
		return
	}
	os.Exit(m.Run())
}

// script says what the fake does. It lives in the fake's directory.
type script struct {
	SignedIn     bool
	AuthMethod   string
	HaikuRefusal string
	First        string // the recording to play for a new session
	Resumed      string // and for a resumed one
	Hang         bool   // print the recording, then nothing, and don't exit
	Escape       bool   // the child it starts when it hangs leaves the process group
	Exit         int
}

// call is one time the fake was started.
type call struct {
	Args  []string
	Env   []string
	Dir   string
	Files map[string]file
	PID   int
	Child int
}

type file struct {
	Mode string
	Text string
}

func fakeClaude(dir string, args []string) {
	var s script
	raw, err := os.ReadFile(filepath.Join(dir, "script.json"))
	if err != nil {
		panic(err)
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		panic(err)
	}
	cwd, _ := os.Getwd()
	c := call{Args: args, Env: os.Environ(), Dir: cwd, Files: map[string]file{}, PID: os.Getpid()}
	defer func() { record(dir, c) }()
	switch args[0] {
	case "--version":
		fmt.Println("2.1.353 (Claude Code)")
		return
	case "auth":
		fmt.Printf(`{"loggedIn": %v, "authMethod": %q, "email": "x"}`, s.SignedIn, s.AuthMethod)
		if !s.SignedIn {
			record(dir, c)
			os.Exit(1)
		}
		return
	}
	entries, _ := os.ReadDir(cwd)
	for _, e := range entries {
		info, _ := e.Info()
		text, _ := os.ReadFile(filepath.Join(cwd, e.Name()))
		c.Files[e.Name()] = file{Mode: info.Mode().Perm().String(), Text: string(text)}
	}
	recording := s.First
	if s.HaikuRefusal != "" && after(args, "--model") == "claude-haiku-5-5" {
		recording = s.HaikuRefusal
	}
	session := after(args, "--session-id")
	if id := after(args, "--resume"); id != "" {
		recording, session = s.Resumed, id
	}
	if s.Hang {
		child := exec.Command("sleep", "300")
		child.Stdout = os.Stdout // as a tool's own children would
		child.SysProcAttr = &syscall.SysProcAttr{Setsid: s.Escape}
		_ = child.Start()
		c.Child = child.Process.Pid
	}
	record(dir, c)
	stdin := bufio.NewReader(os.Stdin)
	play(recording, session, stdin)
	if s.Hang {
		select {}
	}
	if s.Exit == 0 {
		_, _ = io.Copy(io.Discard, stdin) // the real one waits for its input to end
	}
	c.Args = append(c.Args, "EXITED")
	record(dir, c)
	if s.Exit != 0 {
		fmt.Fprintln(os.Stderr, "fatal: token=abcdefghijklmnop went wrong")
		os.Exit(s.Exit)
	}
}

func record(dir string, c call) {
	raw, _ := json.Marshal(c)
	// In one step, because a test may look at any moment.
	path := filepath.Join(dir, fmt.Sprintf("call-%d.json", c.PID))
	_ = os.WriteFile(path+".new", raw, 0o600)
	_ = os.Rename(path+".new", path)
}

func play(recording, session string, stdin *bufio.Reader) {
	raw, err := os.ReadFile(recording)
	if err != nil {
		panic(err)
	}
	extra := 0 // messages that came in one line of input although they were recorded apart
	for line := range strings.Lines(strings.ReplaceAll(string(raw), "SESSION", session)) {
		var ev map[string]any
		_ = json.Unmarshal([]byte(line), &ev)
		if ev["isReplay"] == true {
			if extra > 0 {
				extra--
				continue
			}
			input, err := stdin.ReadBytes('\n')
			if err != nil {
				return
			}
			var sent struct {
				UUID    string
				Message struct{ Content []any }
			}
			if err := json.Unmarshal(input, &sent); err != nil {
				panic(err)
			}
			extra = len(sent.Message.Content) - 1
			hear(sent.Message.Content)
			ev["uuid"], ev["message"] = sent.UUID, sent.Message
			echo, _ := json.Marshal(ev)
			line = string(echo) + "\n"
		}
		fmt.Print(line)
	}
}

// hear notes what the fake read, one line of text per block.
func hear(content []any) {
	var texts []string
	for _, b := range content {
		texts = append(texts, b.(map[string]any)["text"].(string))
	}
	raw, _ := json.Marshal(strings.Join(texts, "\n"))
	log, _ := os.OpenFile(filepath.Join(os.Getenv(fakeDir), "heard"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	_, _ = log.Write(append(raw, '\n'))
	_ = log.Close()
}

func after(args []string, flag string) string {
	if i := slices.Index(args, flag); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}

// Test helpers ----------------------------------------------------------------

type secrets map[string]string

func (s secrets) Secret(_ context.Context, name string) (string, error) { return s[name], nil }
func (s secrets) Ensure(context.Context, string, func() (string, error)) (string, error) {
	panic("not used")
}

type fixture struct {
	t       *testing.T
	dir     string // the fake's
	engine  *Engine
	inbox   chan domain.Message
	said    []string
	onText  func(string)
	session engines.Session
}

func (f *fixture) Text(_ context.Context, text string) error {
	f.said = append(f.said, text)
	if f.onText != nil {
		f.onText(text)
	}
	return nil
}

// newFixture installs the fake where the real tool would be.
func newFixture(t *testing.T, s script) *fixture {
	t.Helper()
	data := t.TempDir()
	f := &fixture{t: t, dir: filepath.Join(data, "fake"), inbox: make(chan domain.Message, 16)}
	must(t, os.MkdirAll(f.dir, 0o700))
	f.script(s)
	f.engine = New(Config{Version: "2.1.353", DataDir: data, Secrets: secrets{}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	f.install(f.engine.paths().bin)
	f.session = engines.Session{
		RunID: "run_1", SessionID: "0b6f8c1e-5d0c-4b7e-9d5e-000000000001", MCPURL: "http://127.0.0.1:8080/mcp", Token: "flr_secret",
		Model: "sonnet", SystemPrompt: "Be calm.",
	}
	return f
}

func (f *fixture) script(s script) {
	if s.AuthMethod == "" {
		s.AuthMethod = "claude.ai"
	}
	for _, r := range []*string{&s.First, &s.Resumed} {
		if *r != "" && !filepath.IsAbs(*r) {
			abs, err := filepath.Abs(filepath.Join("testdata", *r))
			must(f.t, err)
			*r = abs
		}
	}
	raw, err := json.Marshal(s)
	must(f.t, err)
	must(f.t, os.WriteFile(filepath.Join(f.dir, "script.json"), raw, 0o600))
}

func (f *fixture) install(path string) {
	self, err := os.Executable()
	must(f.t, err)
	must(f.t, os.MkdirAll(filepath.Dir(path), 0o700))
	// A process that another test starts while this file is open for writing holds it open too
	// for a moment, and a program that's open for writing can't be started.
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	must(f.t, os.WriteFile(path, fmt.Appendf(nil, "#!/bin/sh\n%s='%s' exec '%s' \"$@\"\n", fakeDir, f.dir, self), 0o700))
}

// calls returns every start of the fake whose first argument is first.
func (f *fixture) calls(first string) []call {
	paths, err := filepath.Glob(filepath.Join(f.dir, "call-*.json"))
	must(f.t, err)
	var out []call
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		must(f.t, err)
		var c call
		must(f.t, json.Unmarshal(raw, &c))
		if c.Args[0] == first {
			out = append(out, c)
		}
	}
	return out
}

// heard returns each message the fake read.
func (f *fixture) heard() []string {
	raw, err := os.ReadFile(filepath.Join(f.dir, "heard"))
	must(f.t, err)
	var out []string
	for line := range strings.Lines(string(raw)) {
		var text string
		must(f.t, json.Unmarshal([]byte(line), &text))
		out = append(out, text)
	}
	return out
}

func (f *fixture) turn() (engines.TurnResult, error) {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return f.engine.Turn(ctx, f.session, f.inbox, f)
}

func (f *fixture) send(id, body string) { f.inbox <- domain.Message{ID: id, Body: body} }

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
