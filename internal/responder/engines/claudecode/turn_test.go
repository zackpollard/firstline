package claudecode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/responder/engines"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

// The recording is of a turn in which two more messages arrived while the agent was
// reading logs.
func TestATurnWithMessagesArrivingMeanwhile(t *testing.T) {
	f := newFixture(t, script{First: "first.jsonl"})
	f.onText = func(string) {
		if len(f.said) == 2 {
			f.send("msg_2", "I upgraded it ten minutes ago.")
			f.send("msg_3", "Don't touch the database.")
		}
	}
	f.send("msg_1", "Photos is down.")
	res, err := f.turn()
	must(t, err)
	if want := []string{"msg_1", "msg_2", "msg_3"}; !slices.Equal(res.Consumed, want) {
		t.Errorf("consumed %v, want %v", res.Consumed, want)
	}
	if len(f.said) != 4 || !strings.HasPrefix(f.said[0], "I'll confirm the outage") || !strings.HasPrefix(f.said[3], "Status so far") {
		t.Errorf("said %q", f.said)
	}
	if res.SessionID != f.session.SessionID || res.InputTokens != 8+13251+5685 || res.OutputTokens != 1469 || fmt.Sprintf("%.8f", res.CostUSD) != "0.00200481" {
		t.Errorf("got %+v", res)
	}
}

func TestTheCommandLine(t *testing.T) {
	f := newFixture(t, script{First: "resumed.jsonl"})
	f.engine.c.Secrets = secrets{"anthropic_api_key": "sk-ant-the-key"}
	t.Setenv("FIRSTLINE_SECRET_KEY", "must not leak")
	f.session.CostLeftUSD = 1.25
	f.send("msg_1", "Photos is down.")
	_, err := f.turn()
	must(t, err)
	c := f.calls("--print")[0]
	run := filepath.Join(f.engine.c.DataDir, "claude", "runs", "run_1")
	want := []string{
		"--print", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--replay-user-messages",
		"--session-id", f.session.SessionID,
		"--tools", "", "--strict-mcp-config", "--mcp-config", run + "/mcp.json", "--allowedTools", "mcp__firstline__*",
		"--permission-mode", "dontAsk", "--setting-sources", "", "--disable-slash-commands",
		"--system-prompt-file", run + "/prompt.md", "--model", "sonnet", "--max-budget-usd", "1.2501", "EXITED",
	}
	if !slices.Equal(c.Args, want) {
		t.Errorf("got  %q\nwant %q", c.Args, want)
	}
	if c.Dir != run {
		t.Errorf("it ran in %s", c.Dir)
	}

	if got := c.Files["prompt.md"]; got.Text != "Be calm." {
		t.Errorf("got prompt %+v", got)
	}
	config := c.Files["mcp.json"]
	var parsed struct {
		MCPServers map[string]struct {
			Type, URL string
			Headers   map[string]string
			Timeout   int64
		}
	}
	must(t, json.Unmarshal([]byte(config.Text), &parsed))
	if ms := parsed.MCPServers["firstline"].Timeout; ms <= runnerproto.MaxScriptTimeout.Milliseconds() {
		t.Errorf("it gives up on a tool after %d ms, while a script may still be running", ms)
	}
	if s := parsed.MCPServers["firstline"]; s.Type != "http" || s.URL != f.session.MCPURL || s.Headers["Authorization"] != "Bearer flr_secret" {
		t.Errorf("got MCP config %s", config.Text)
	}
	if config.Mode != "-rw-------" {
		t.Errorf("the token's file is %s", config.Mode)
	}
	if strings.Contains(strings.Join(c.Args, " "), "flr_secret") {
		t.Error("the token is on the command line")
	}
	if _, err := os.Stat(run); !os.IsNotExist(err) {
		t.Errorf("the run's directory is still there: %v", err)
	}

	home := filepath.Join(f.engine.c.DataDir, "claude")
	for _, want := range []string{"HOME=" + home, "CLAUDE_CONFIG_DIR=" + home + "/.claude", "ANTHROPIC_API_KEY=sk-ant-the-key", "CLAUDE_CODE_EMIT_SESSION_STATE_EVENTS=1"} {
		if !slices.Contains(c.Env, want) {
			t.Errorf("its environment lacks %s", want)
		}
	}
	for _, e := range c.Env {
		if strings.HasPrefix(e, "FIRSTLINE_") {
			t.Errorf("our own settings reached it: %s", e)
		}
	}
}

func TestTheOperatorsOwnClaudeKeepsItsHome(t *testing.T) {
	f := newFixture(t, script{First: "resumed.jsonl"})
	bin := filepath.Join(t.TempDir(), "my-claude")
	f.install(bin)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	must(t, os.Unsetenv("CLAUDE_CONFIG_DIR"))
	f.engine.c.Bin = bin
	f.send("msg_1", "hello")
	_, err := f.turn()
	must(t, err)
	env := f.calls("--print")[0].Env
	if !slices.Contains(env, "HOME="+home) {
		t.Errorf("HOME was changed: %q", env)
	}
	for _, e := range env {
		if strings.HasPrefix(e, "CLAUDE_CONFIG_DIR=") || strings.HasPrefix(e, "ANTHROPIC_API_KEY=") {
			t.Errorf("it was given %s", e)
		}
	}
}

func (f *fixture) saveSession(id string) {
	dir := filepath.Join(f.engine.paths().config, "projects", "-data-claude-runs-run-1")
	must(f.t, os.MkdirAll(dir, 0o700))
	must(f.t, os.WriteFile(filepath.Join(dir, id+".jsonl"), nil, 0o600))
}

func TestASessionOnThisMachineIsResumed(t *testing.T) {
	f := newFixture(t, script{Resumed: "resumed.jsonl"})
	f.saveSession(f.session.SessionID)
	f.session.Recap = "What happened so far."
	f.send("msg_1", "Approved.")
	res, err := f.turn()
	must(t, err)
	if input := f.heard(); len(input) != 1 || input[0] != "Approved." {
		t.Errorf("it read %q, want no recap", input)
	}
	args := f.calls("--print")[0].Args
	if after(args, "--resume") != f.session.SessionID || slices.Contains(args, "--session-id") || res.SessionID != f.session.SessionID {
		t.Errorf("got %q and session %s", args, res.SessionID)
	}
	// The totals in a resumed session include its earlier turns. A turn reports its own.
	if fmt.Sprintf("%.8f", res.CostUSD) != "0.00118167" || res.OutputTokens != 1190 || res.InputTokens != 8+25487+1655 {
		t.Errorf("got %+v, which counts earlier turns again", res)
	}
}

func TestUsageFromAVersionThatPrintsOnlyTotals(t *testing.T) {
	turn := &turn{}
	turn.count(event{TotalCostUSD: 0.5, ModelUsage: map[string]usage{"m": {InputTokens: 10, OutputTokens: 1, CostUSD: 0.5}}})
	turn.count(event{TotalCostUSD: 0.7, ModelUsage: map[string]usage{"m": {InputTokens: 15, OutputTokens: 3, CostUSD: 0.7}}})
	if r := turn.res; r.CostUSD != 0.7 || r.InputTokens != 15 || r.OutputTokens != 3 {
		t.Errorf("got %+v, want the last totals", r)
	}
	turn.res = engines.TurnResult{}
	turn.count(event{TotalCostUSD: 0.7})
	if turn.res.CostUSD != 0.7 {
		t.Errorf("got %+v without usage by model", turn.res)
	}
}

// Its writer is stuck, so waiting for room would keep us from noticing anything else.
func TestAToolThatReadsNothingIsHung(t *testing.T) {
	turn, proc := &turn{}, &process{input: make(chan []byte, 2)}
	for i := range 3 {
		turn.unsent = []domain.Message{{ID: "msg", Body: "hello"}}
		err := turn.write(proc, "")
		if hung := errors.Is(err, errHung); hung != (i == 2) {
			t.Errorf("message %d: %v", i+1, err)
		}
	}
}

func TestASessionElsewhereStartsFreshWithTheRecap(t *testing.T) {
	f := newFixture(t, script{First: "resumed.jsonl"})
	f.session.Recap = "What happened so far."
	f.send("msg_1", "Approved.")
	res, err := f.turn()
	must(t, err)
	args := f.calls("--print")[0].Args
	// The other machine may still have the old session, so the new one needs its own ID.
	if id := after(args, "--session-id"); id == f.session.SessionID || id != res.SessionID || id == "" {
		t.Errorf("started session %q and reported %q", id, res.SessionID)
	}
	if !slices.Equal(res.Consumed, []string{"msg_1"}) {
		t.Errorf("consumed %v", res.Consumed)
	}
	if input := f.heard(); len(input) != 1 || input[0] != "What happened so far.\nApproved." {
		t.Errorf("it read %q, want the recap first", input)
	}
}

func TestASessionTheToolCantFindStartsFresh(t *testing.T) {
	f := newFixture(t, script{Resumed: "no_session.jsonl", First: "resumed.jsonl", Exit: 0})
	f.saveSession(f.session.SessionID)
	f.session.Recap = "What happened so far."
	f.send("msg_1", "Approved.")
	res, err := f.turn()
	must(t, err)
	if len(f.calls("--print")) != 2 || res.SessionID == f.session.SessionID {
		t.Errorf("got %d starts and session %s", len(f.calls("--print")), res.SessionID)
	}
	if !slices.Equal(res.Consumed, []string{"msg_1"}) {
		t.Errorf("consumed %v", res.Consumed)
	}
}

func TestWhatGoesWrong(t *testing.T) {
	result := func(fields string) string {
		return `{"type":"system","subtype":"session_state_changed","state":"running"}
{"type":"system","subtype":"init","tools":["mcp__firstline__docker_ps"],"mcp_servers":[{"name":"firstline","status":"connected"}]}
{"type":"user","isReplay":true,"uuid":"x","message":{"role":"user","content":"x"}}
` + fields + "\n"
	}
	const failed = `{"type":"result","subtype":"success","is_error":true,"result":"It said so."`
	cases := map[string]struct {
		recording string // a file in testdata, or its text
		signedIn  bool   // to an account, not with a key
		kind      engines.FailureKind
		says      string
	}{
		"signed out": {recording: "signed_out.jsonl", kind: engines.FailureSignedOut, says: "Not logged in"},
		"bad key":    {recording: "bad_key.jsonl", kind: engines.FailureSignedOut, says: "Invalid API key"},
		"plan limit": {
			recording: result(`{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","resetsAt":1798275600}}
{"type":"assistant","error":"rate_limit","message":{"content":[{"type":"text","text":"You've hit your limit"}]}}
` + failed + `,"api_error_status":429}`),
			kind: engines.FailurePlanLimit, says: "resets on 26 December at 09:00 UTC",
		},
		"plan limit without the event": {
			recording: result(`{"type":"assistant","error":"rate_limit","message":{"content":[]}}
` + failed + `,"api_error_status":429}`),
			signedIn: true, kind: engines.FailurePlanLimit, says: "usage limit",
		},
		"rate limit on a key": {
			recording: result(`{"type":"assistant","error":"rate_limit","message":{"content":[]}}
` + failed + `,"api_error_status":429}`),
			kind: engines.FailureOverloaded, says: "limiting requests",
		},
		"billing": {
			recording: result(`{"type":"assistant","error":"billing_error","message":{"content":[]}}
` + failed + `}`),
			kind: engines.FailurePlanLimit, says: "billing",
		},
		"overloaded": {
			recording: result(`{"type":"assistant","error":"overloaded","message":{"content":[]}}
` + failed + `,"api_error_status":529}`),
			kind: engines.FailureOverloaded, says: "having problems",
		},
		"server error without a name": {recording: result(failed + `,"api_error_status":500}`), kind: engines.FailureOverloaded, says: "having problems"},
		"bad model": {
			recording: result(`{"type":"assistant","error":"model_not_found","message":{"content":[]}}
` + failed + `,"api_error_status":404}`),
			kind: engines.FailureModel, says: "chosen model",
		},
		"too long": {recording: result(failed + `,"terminal_reason":"prompt_too_long"}`), kind: engines.FailureContext, says: "too long"},
		"no tools": {
			recording: `{"type":"system","subtype":"init","mcp_servers":[{"name":"firstline","status":"failed"}]}` + "\n",
			kind:      engines.FailureOther, says: "couldn't connect to Firstline's tools",
		},
		// What it prints when the server answers but can't list its tools.
		"an empty list of tools": {
			recording: `{"type":"system","subtype":"init","tools":[],"mcp_servers":[{"name":"firstline","status":"connected","source":"dynamic"}]}` + "\n",
			kind:      engines.FailureOther, says: "couldn't connect to Firstline's tools",
		},
		"out of budget": {
			recording: result(`{"type":"result","subtype":"error_max_budget_usd","is_error":true,"terminal_reason":"budget_exhausted","errors":["Reached maximum budget ($1.5)"]}`),
			kind:      engines.FailureOther, says: "cost limit",
		},
		"anything else": {
			recording: result(`{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["It fell over: password=hunter2000"]}`),
			kind:      engines.FailureOther, says: "It fell over: password=[redacted]",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := script{First: c.recording, SignedIn: true, AuthMethod: "api_key"}
			if c.signedIn {
				s.AuthMethod = "claude.ai"
			}
			if strings.Contains(c.recording, "\n") {
				s.First = filepath.Join(t.TempDir(), "recording.jsonl")
				must(t, os.WriteFile(s.First, []byte(c.recording), 0o600))
			}
			f := newFixture(t, s)
			if c.kind == engines.FailureSignedOut {
				f.session.MCPURL = "" // these two were recorded without our server
			}
			f.engine.Status(context.Background())
			f.send("msg_1", "hello")
			_, err := f.turn()
			failed, ok := errors.AsType[*engines.EngineError](err)
			if !ok || failed.Kind != c.kind || !strings.Contains(failed.Message, c.says) {
				t.Errorf("got %#v, want %s saying %q", err, c.kind, c.says)
			}
			if len(f.said) != 0 {
				t.Errorf("the error was passed on as the agent's words: %q", f.said)
			}
		})
	}
}

// Asking for the status can fail or come later than the turn, and then nobody has said how the
// tool is signed in.
func TestAPlanLimitBeforeTheSignInIsKnown(t *testing.T) {
	recording := filepath.Join(t.TempDir(), "r.jsonl")
	must(t, os.WriteFile(recording, []byte(`{"type":"system","subtype":"init","tools":["mcp__firstline__docker_ps"],"mcp_servers":[{"name":"firstline","status":"connected"}]}
{"type":"assistant","error":"rate_limit","message":{"content":[]}}
{"type":"result","subtype":"success","is_error":true,"result":"It said so.","api_error_status":429}
`), 0o600))
	for key, want := range map[string]engines.FailureKind{"": engines.FailurePlanLimit, "sk-ant-the-key": engines.FailureOverloaded} {
		f := newFixture(t, script{First: recording})
		f.engine.c.Secrets = secrets{"anthropic_api_key": key}
		f.send("msg_1", "hello")
		_, err := f.turn()
		if failed, ok := errors.AsType[*engines.EngineError](err); !ok || failed.Kind != want {
			t.Errorf("with key %q got %v, want %s", key, err, want)
		}
	}
}

func TestAnExitMidTurnIsAFailure(t *testing.T) {
	recording := filepath.Join(t.TempDir(), "r.jsonl")
	must(t, os.WriteFile(recording, []byte(`{"type":"system","subtype":"session_state_changed","state":"running"}`+"\nnot json\n"), 0o600))
	f := newFixture(t, script{First: recording, Exit: 3})
	f.send("msg_1", "hello")
	res, err := f.turn()
	failed, ok := errors.AsType[*engines.EngineError](err)
	if !ok || failed.Kind != engines.FailureOther || !strings.Contains(failed.Message, "exit status 3") || !strings.Contains(failed.Message, "fatal: token=[redacted]") {
		t.Errorf("got %v", err)
	}
	if len(res.Consumed) != 0 {
		t.Errorf("consumed %v without an echo", res.Consumed)
	}
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

func gone(t *testing.T, pid int) {
	t.Helper()
	for range 400 {
		// A killed child of a killed parent may stay a zombie until it's reaped.
		state, _ := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if !alive(pid) || strings.Contains(string(state), ") Z ") {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Errorf("process %d is still running", pid)
}

// hangsAfter plays a tool that hears the message, says one thing and then nothing more. It may
// be quiet for as long as given, but only from what it said: starting a process can take
// seconds on a busy computer, and that isn't what the tests with this are about.
func hangsAfter(t *testing.T, content string, s script, quiet time.Duration) (f *fixture, said func() time.Time) {
	t.Helper()
	s.First, s.Hang = filepath.Join(t.TempDir(), "r.jsonl"), true
	must(t, os.WriteFile(s.First, []byte(`{"type":"user","isReplay":true,"uuid":"x"}
{"type":"assistant","message":{"content":[`+content+`]}}
`), 0o600))
	f = newFixture(t, s)
	var at time.Time
	f.onText = func(string) { at, f.engine.quiet = time.Now(), quiet }
	f.send("msg_1", "hello")
	return f, func() time.Time { return at }
}

const saysSomething = `{"type":"text","text":"Working on it."}`

func TestAHungToolIsKilledWithItsChildren(t *testing.T) {
	f, _ := hangsAfter(t, saysSomething, script{}, 300*time.Millisecond)
	_, err := f.turn()
	if failed, ok := errors.AsType[*engines.EngineError](err); !ok || failed.Kind != engines.FailureHung {
		t.Errorf("got %v", err)
	}
	c := f.calls("--print")[0]
	gone(t, c.PID)
	gone(t, c.Child)
}

// Something the tool started may outlive it and keep its output open.
func TestWhatTheToolStartedCantHoldTheTurnUp(t *testing.T) {
	f, _ := hangsAfter(t, saysSomething, script{Escape: true}, 300*time.Millisecond)
	ended := make(chan error, 1)
	go func() { _, err := f.turn(); ended <- err }()
	defer func() { _ = syscall.Kill(f.calls("--print")[0].Child, syscall.SIGKILL) }()
	select {
	case err := <-ended:
		if failed, ok := errors.AsType[*engines.EngineError](err); !ok || failed.Kind != engines.FailureHung {
			t.Errorf("got %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Error("the turn is still waiting")
	}
	gone(t, f.calls("--print")[0].PID)
}

// The orchestrator turns a panic into a failed turn. The process mustn't go on working.
func TestAPanicStopsTheTool(t *testing.T) {
	recording := filepath.Join(t.TempDir(), "r.jsonl")
	must(t, os.WriteFile(recording, []byte(`{"type":"user","isReplay":true,"uuid":"x"}
{"type":"assistant","message":{"content":[{"type":"text","text":"Working on it."}]}}
`), 0o600))
	f := newFixture(t, script{First: recording, Hang: true})
	f.onText = func(string) { panic("broken sink") }
	f.send("msg_1", "hello")
	func() {
		defer func() {
			if recover() == nil {
				t.Error("the panic was swallowed")
			}
		}()
		_, _ = f.engine.Turn(t.Context(), f.session, f.inbox, f)
	}()
	c := f.calls("--print")[0]
	if alive(c.PID) {
		t.Error("the tool is still there, or was never reaped")
	}
	gone(t, c.PID)
	gone(t, c.Child)
}

func TestAToolCallMayTakeLonger(t *testing.T) {
	f, said := hangsAfter(t, saysSomething+`,{"type":"tool_use","id":"t"}`, script{}, 200*time.Millisecond)
	f.engine.quietInTool = time.Second
	_, err := f.turn()
	if failed, ok := errors.AsType[*engines.EngineError](err); !ok || failed.Kind != engines.FailureHung {
		t.Errorf("got %v", err)
	}
	if took := time.Since(said()); said().IsZero() || took < time.Second {
		t.Errorf("gave up after %s while a tool was running", took)
	}
}

func TestCancellingTheTurnKillsTheTool(t *testing.T) {
	recording := filepath.Join(t.TempDir(), "r.jsonl")
	must(t, os.WriteFile(recording, []byte(`{"type":"user","isReplay":true,"uuid":"x"}
{"type":"assistant","message":{"content":[{"type":"text","text":"Working on it."}]}}
`), 0o600))
	f := newFixture(t, script{First: recording, Hang: true})
	ctx, cancel := context.WithCancel(context.Background())
	f.onText = func(string) { cancel() }
	f.send("msg_1", "hello")
	_, err := f.engine.Turn(ctx, f.session, f.inbox, f)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	c := f.calls("--print")[0]
	gone(t, c.PID)
	gone(t, c.Child)
	if _, err := os.Stat(filepath.Join(f.engine.paths().runs, "run_1")); !os.IsNotExist(err) {
		t.Error("the directory with the token is still there")
	}
}

func TestWithoutToolsNothingIsKept(t *testing.T) {
	f := newFixture(t, script{First: "resumed.jsonl"})
	f.session.RunID, f.session.MCPURL, f.session.Token = "", "", ""
	f.send("test", "Say something.")
	_, err := f.turn()
	must(t, err)
	args := f.calls("--print")[0].Args
	if slices.Contains(args, "--mcp-config") || slices.Contains(args, "--allowedTools") || !slices.Contains(args, "--no-session-persistence") || after(args, "--tools") != "" {
		t.Errorf("got %q", args)
	}
	left, err := os.ReadDir(f.engine.paths().runs)
	must(t, err)
	if len(left) != 0 {
		t.Errorf("left %v behind", left)
	}
}

func TestNotInstalled(t *testing.T) {
	f := newFixture(t, script{})
	must(t, os.Remove(f.engine.paths().bin))
	f.send("msg_1", "hello")
	_, err := f.turn()
	if failed, ok := errors.AsType[*engines.EngineError](err); !ok || failed.Kind != engines.FailureNotInstalled {
		t.Errorf("got %v", err)
	}
	if st := f.engine.Status(context.Background()); st.Installed || st.SignedIn {
		t.Errorf("got %+v", st)
	}
}

var _ engines.Sink = (*fixture)(nil)

func TestInterruptedTurnPaysForUnreportedMessages(t *testing.T) {
	for _, tc := range []struct {
		name, result, final string
		want                float64
		input, output       int64
	}{
		{"no result", "", "", 0.00426, 1600, 100},
		{"previous result", `{"type":"result","total_cost_usd":1,"modelUsage":{"other":{"inputTokens":4}}}`, "", 1.00426, 1604, 100},
		{"reported", "", `{"type":"result","total_cost_usd":1,"modelUsage":{"other":{"inputTokens":4}}}`, 1, 4, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "interrupted.jsonl")
			line := `{"type":"assistant","message":{"id":"one","model":"claude-sonnet-5-5","usage":{"input_tokens":500,"cache_read_input_tokens":100,"cache_creation_input_tokens":500,"output_tokens":100}}}`
			raw := strings.Join([]string{tc.result, line, line, `{"type":"assistant","message":{"id":"two","usage":{"input_tokens":500}}}`, tc.final, ""}, "\n")
			must(t, os.WriteFile(path, []byte(raw), 0600))
			f := newFixture(t, script{First: path, Exit: 1})
			f.send("msg_1", "Check again.")
			res, err := f.turn()
			if err == nil || res.InputTokens != tc.input || res.OutputTokens != tc.output || math.Abs(res.CostUSD-tc.want) > 1e-9 {
				t.Fatal(res, err)
			}
		})
	}
}

type metered struct {
	*fixture
	totals []float64
	most   float64
}

func (m *metered) Used(_ context.Context, total engines.TurnResult) error {
	m.totals = append(m.totals, total.CostUSD)
	if m.most > 0 && total.CostUSD > m.most {
		return errors.New("over the limit")
	}
	return nil
}

// A search of the web spends from the same limit in the middle of a turn.
func TestATurnSaysWhatItUsedBeforeATool(t *testing.T) {
	recording := filepath.Join(t.TempDir(), "r.jsonl")
	must(t, os.WriteFile(recording, []byte(`{"type":"system","subtype":"init","tools":["mcp__firstline__search_web"]}
{"type":"user","isReplay":true,"uuid":"x"}
{"type":"assistant","message":{"id":"one","model":"claude-haiku-5-5","usage":{"input_tokens":20000},"content":[{"type":"text","text":"Let me look."}]}}
{"type":"assistant","message":{"id":"one","model":"claude-haiku-5-5","usage":{"input_tokens":20000},"content":[{"type":"tool_use","id":"t1","name":"mcp__firstline__search_web"}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1"}]}}
{"type":"result","subtype":"success","total_cost_usd":0.0021}
{"type":"system","subtype":"session_state_changed","state":"idle"}
`), 0o600))
	for _, most := range []float64{0, 0.001} {
		f := newFixture(t, script{First: recording})
		f.send("msg_1", "hello")
		m := &metered{fixture: f, most: most}
		used, err := f.engine.Turn(t.Context(), f.session, f.inbox, m)
		want := []float64{0.002, 0.0021}
		if most > 0 {
			want = want[:1]
		}
		if len(m.totals) != len(want) || math.Abs(m.totals[0]-0.002) > 1e-9 || (err != nil) != (most > 0) {
			t.Errorf("reported %v, want %v, %v", m.totals, want, err)
		}
		if most == 0 && math.Abs(used.CostUSD-0.0021) > 1e-9 {
			t.Errorf("used %v", used.CostUSD)
		}
	}
}
