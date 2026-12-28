package claudecode

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/responder/engines"
	"github.com/zackpollard/firstline/internal/responder/engines/internal/models"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

// server is what our MCP server is called in the tool's names, mcp__firstline__*.
const server = "firstline"

const (
	exitLimit  = 10 * time.Second
	drainLimit = 2 * time.Second

	// toolLimit is how long it waits for one of our tools, each of which has a limit of its
	// own. Unless told, it gives up after 5 minutes and leaves a script running.
	toolLimit = runnerproto.MaxScriptTimeout + time.Minute
)

// errNoSession means the tool can't find the session it was asked to resume.
var errNoSession = errors.New("session not found")

// Turn runs the tool once. It resumes the session when its file is on this machine,
// and otherwise starts a new one with the recap.
func (e *Engine) Turn(ctx context.Context, s engines.Session, inbox <-chan domain.Message, sink engines.Sink) (engines.TurnResult, error) {
	p := e.paths()
	bin, ok := p.find()
	if !ok {
		return engines.TurnResult{SessionID: s.SessionID}, engines.Failed(engines.FailureNotInstalled, "Claude Code isn't installed.")
	}
	key, err := e.c.Secrets.Secret(ctx, core.SecretAnthropicAPIKey)
	if err != nil {
		return engines.TurnResult{SessionID: s.SessionID}, err
	}
	t := &turn{e: e, p: p, bin: bin, key: key, s: s, inbox: inbox, sink: sink, resume: p.hasSession(s.SessionID)}
	if !t.resume && s.Recap != "" {
		// Another machine may still hold the old session under its ID.
		t.s.SessionID = uuid.NewString()
	}
	select {
	case m := <-inbox:
		t.take(m)
	case <-ctx.Done():
		return engines.TurnResult{SessionID: s.SessionID}, ctx.Err()
	}
	err = t.run(ctx)
	if errors.Is(err, errNoSession) {
		t.resume, t.s.SessionID = false, uuid.NewString()
		for _, b := range t.written {
			t.unsent = append(t.unsent, b.messages...)
		}
		t.written = nil
		err = t.run(ctx)
	}
	t.addEstimates()
	t.res.SessionID = t.s.SessionID
	if ctx.Err() == nil {
		e.status.refusal.Learn(err, e.clock.Now(), t.troubles.resetsAt)
	}
	return t.res, err
}

// addEstimates counts what the tool never reported, because it was stopped.
func (t *turn) addEstimates() {
	for _, estimate := range t.estimates {
		t.res.InputTokens += estimate.InputTokens
		t.res.OutputTokens += estimate.OutputTokens
		t.res.CostUSD += estimate.CostUSD
	}
}

// report says what the turn has used so far, with estimates for what the tool hasn't reported yet.
func (t *turn) report(ctx context.Context) error {
	meter, ok := t.sink.(engines.Meter)
	if !ok {
		return nil
	}
	so := turn{res: t.res, estimates: t.estimates}
	so.addEstimates()
	return meter.Used(ctx, so.res)
}

func (p paths) hasSession(id string) bool {
	found, err := filepath.Glob(filepath.Join(p.config, "projects", "*", id+".jsonl"))
	return err == nil && len(found) > 0
}

type turn struct {
	e      *Engine
	p      paths
	bin    string
	key    string
	s      engines.Session
	inbox  <-chan domain.Message
	sink   engines.Sink
	resume bool
	hits   *hits // only for a search of the web

	unsent    []domain.Message // taken from the inbox
	written   []batch          // and those the agent hasn't read yet
	inTools   int              // tool calls without a result
	troubles  troubles
	res       engines.TurnResult
	estimates map[string]engines.TurnResult
}

// batch is messages written together. The tool echoes the UUID when the agent reads them.
type batch struct {
	uuid     string
	messages []domain.Message
}

// take picks up a message and everything behind it.
func (t *turn) take(first domain.Message) {
	t.unsent = append(t.unsent, first)
	for {
		select {
		case m := <-t.inbox:
			t.unsent = append(t.unsent, m)
		default:
			return
		}
	}
}

func (t *turn) run(ctx context.Context) error {
	dir, err := t.prepare()
	if err != nil {
		return err
	}
	defer t.tidy(dir)
	ctx, kill := context.WithCancel(ctx)
	defer kill()
	proc, err := t.start(ctx, dir)
	if err != nil {
		return fmt.Errorf("start Claude Code: %w", err)
	}
	exit, err := t.follow(ctx, proc, kill)
	if errors.Is(err, errExited) {
		return engines.Failed(engines.FailureOther, fmt.Sprintf("Claude Code stopped unexpectedly (%v). %s", exit, redact.Secrets(strings.TrimSpace(proc.stderr.String()))))
	}
	return err
}

// follow converses with the tool and leaves nothing of it running, even if the sink
// panics. exit says how the process ended.
func (t *turn) follow(ctx context.Context, proc *process, kill func()) (exit, err error) {
	finished := false
	defer func() {
		close(proc.input)
		// After a good turn it exits by itself once its input ends. That gives it time to
		// save the session.
		if finished && !proc.ends(exitLimit) {
			t.e.c.Log.Warn("Claude Code didn't exit after its turn, so it was stopped", "run", t.s.RunID)
		}
		kill()
		// Waiting closes the output, and why it failed may still be in there. Something it
		// started can hold the output open for as long as it likes, though.
		proc.ends(drainLimit)
		exit = proc.cmd.Wait()
	}()
	err = t.converse(ctx, proc)
	finished = err == nil
	return nil, err
}

// prepare writes the run's private directory. The token goes in a file there, never
// on the command line, which other users of the machine can read. The path is the
// same for every turn of a run because the tool files sessions by directory.
func (t *turn) prepare() (string, error) {
	if err := os.MkdirAll(t.p.runs, 0o700); err != nil {
		return "", err
	}
	dir := filepath.Join(t.p.runs, t.s.RunID)
	if t.s.RunID == "" {
		var err error
		if dir, err = os.MkdirTemp(t.p.runs, "test-"); err != nil {
			return "", err
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "prompt.md"), []byte(t.s.SystemPrompt), 0o600); err != nil {
		return "", err
	}
	if t.s.MCPURL == "" {
		return dir, nil
	}
	config, err := json.Marshal(map[string]any{"mcpServers": map[string]any{server: map[string]any{
		"type": "http", "url": t.s.MCPURL, "headers": map[string]string{"Authorization": "Bearer " + t.s.Token}, "timeout": toolLimit.Milliseconds(),
	}}})
	if err != nil {
		return "", err
	}
	return dir, os.WriteFile(filepath.Join(dir, "mcp.json"), config, 0o600)
}

func (t *turn) tidy(dir string) {
	if err := os.RemoveAll(dir); err != nil {
		t.e.c.Log.Warn("can't remove a run's directory", "dir", dir, "error", err)
	}
}

func (t *turn) args(dir string) []string {
	args := []string{"--print", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--replay-user-messages"}
	if t.resume {
		args = append(args, "--resume", t.s.SessionID)
	} else {
		args = append(args, "--session-id", t.s.SessionID)
	}
	if t.hits != nil {
		args = append(args, "--tools", "WebSearch", "--allowedTools", "WebSearch")
	} else {
		args = append(args, "--tools", "")
	}
	args = append(args, "--strict-mcp-config")
	if t.s.MCPURL != "" {
		args = append(args, "--mcp-config", filepath.Join(dir, "mcp.json"), "--allowedTools", "mcp__"+server+"__*")
	} else {
		args = append(args, "--no-session-persistence")
	}
	args = append(args, "--permission-mode", "dontAsk", "--setting-sources", "", "--disable-slash-commands",
		"--system-prompt-file", filepath.Join(dir, "prompt.md"), "--model", t.s.Model)
	if t.s.CostLeftUSD > 0 {
		// It counts this process only, whatever the session cost before. Rounded up, so
		// that the run has reached its limit when the tool says so.
		args = append(args, "--max-budget-usd", fmt.Sprintf("%.4f", t.s.CostLeftUSD+0.0001))
	}
	return args
}

// process is a running tool. Cancelling its context kills its whole process group.
type process struct {
	cmd    *exec.Cmd
	input  chan []byte // lines to write; closing it ends the tool's input
	events chan event
	stderr tail
}

// feed writes the input from a goroutine, so a tool that has stopped reading can't
// keep us from noticing.
func (p *process) feed(stdin io.WriteCloser) {
	defer stdin.Close()
	for line := range p.input {
		if _, err := stdin.Write(line); err != nil {
			break // it exited, and the output says why
		}
	}
	for range p.input { // nobody is left to read the rest
	}
}

func (t *turn) start(ctx context.Context, dir string) (*process, error) {
	cmd := exec.CommandContext(ctx, t.bin, t.args(dir)...) //nolint:gosec // the operator's or the installed Claude Code
	proc := &process{cmd: cmd, input: make(chan []byte, 16), events: make(chan event), stderr: tail{max: 2 << 10}}
	cmd.Dir = dir
	cmd.Env = t.p.env(append(keyEnv(t.key), "CLAUDE_CODE_EMIT_SESSION_STATE_EVENTS=1")...)
	cmd.Stderr = &proc.stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	go proc.feed(stdin)
	go func() {
		defer close(proc.events)
		lines := bufio.NewReader(stdout)
		for {
			line, err := lines.ReadBytes('\n')
			var ev event
			// A field of an unexpected type is skipped, not a reason to lose the event.
			_ = json.Unmarshal(line, &ev)
			if ev.Type != "" {
				select {
				case proc.events <- ev:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	return proc, nil
}

// ends waits for the output to finish, and reports false if it takes too long.
func (p *process) ends(within time.Duration) bool {
	timer := time.NewTimer(within)
	defer timer.Stop()
	for {
		select {
		case _, open := <-p.events:
			if !open {
				return true
			}
		case <-timer.C:
			return false
		}
	}
}

var errHung = engines.Failed(engines.FailureHung, "Claude Code stopped responding, so it was shut down.")

// errExited means the tool went away in the middle of a turn.
var errExited = errors.New("exited")

// converse writes messages and follows the stream until the agent is idle with
// nothing left to read.
func (t *turn) converse(ctx context.Context, proc *process) error {
	t.inTools, t.troubles = 0, troubles{continued: t.resume}
	recap := ""
	if !t.resume {
		recap = t.s.Recap
	}
	if err := t.write(proc, recap); err != nil {
		return err
	}
	quiet := time.NewTimer(t.e.quiet)
	defer quiet.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case m := <-t.inbox:
			t.take(m)
			if err := t.write(proc, ""); err != nil {
				return err
			}
		case ev, open := <-proc.events:
			if !open {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return errExited
			}
			idle, err := t.handle(ctx, ev)
			if err != nil {
				return err
			}
			if idle && len(t.written) == 0 && len(t.inbox) == 0 {
				return nil
			}
			wait := t.e.quiet
			if t.inTools > 0 {
				wait = t.e.quietInTool
			}
			quiet.Reset(wait)
		case <-quiet.C:
			return errHung
		}
	}
}

// write sends everything unsent as one message.
func (t *turn) write(proc *process, recap string) error {
	var texts []string
	if recap != "" {
		texts = append(texts, recap)
	}
	for _, m := range t.unsent {
		texts = append(texts, m.Body)
	}
	b := batch{uuid: uuid.NewString(), messages: t.unsent}
	line, err := userMessage(b.uuid, texts)
	if err != nil {
		return err
	}
	t.written, t.unsent = append(t.written, b), nil
	select {
	case proc.input <- line:
		return nil
	default: // it has left so many messages unread that it can't be working
		return errHung
	}
}

// read marks a batch as read by the agent.
func (t *turn) read(id string) {
	i := slices.IndexFunc(t.written, func(b batch) bool { return b.uuid == id })
	if i < 0 {
		return
	}
	for _, m := range t.written[i].messages {
		t.res.Consumed = append(t.res.Consumed, m.ID)
	}
	t.written = slices.Delete(t.written, i, i+1)
}

// handle takes in one event and reports whether the agent is idle.
func (t *turn) handle(ctx context.Context, ev event) (idle bool, err error) {
	switch ev.Type {
	case "system":
		if ev.Subtype == "init" {
			return false, t.checkTools(ev)
		}
		return ev.Subtype == "session_state_changed" && ev.State == "idle", nil
	case "user":
		if ev.IsReplay {
			t.read(ev.UUID)
		}
		if t.hits != nil {
			t.hits.hear(ev)
		}
		t.inTools = max(0, t.inTools-ev.Message.Content.count("tool_result"))
	case "assistant":
		t.estimate(ev)
		if ev.Error != "" {
			t.troubles.apiError = ev.Error
			return false, nil
		}
		t.inTools += ev.Message.Content.count("tool_use")
		for _, b := range ev.Message.Content {
			if b.Type == "text" && ev.ParentToolUseID == nil {
				if err := t.sink.Text(ctx, b.Text); err != nil {
					return false, err
				}
			}
		}
		if ev.Message.Content.count("tool_use") > 0 {
			return false, t.report(ctx) // a tool may spend from the same limit
		}
	case "rate_limit_event":
		if t.troubles.limited = ev.RateLimit.Status == "rejected"; t.troubles.limited && ev.RateLimit.ResetsAt > 0 {
			t.troubles.resetsAt = time.Unix(ev.RateLimit.ResetsAt, 0).UTC()
		}
	case "result":
		clear(t.estimates)
		t.count(ev)
		if err := t.report(ctx); err != nil {
			return false, err
		}
		if ev.StartupFailureReason == "resume_target_not_found" {
			return false, errNoSession
		}
		if ev.IsError {
			if t.hits != nil && (ev.APIErrorStatus == http.StatusNotFound || ev.APIErrorStatus == http.StatusForbidden) {
				return false, engines.Failed(engines.FailureModel, "Claude Code can't use this model for search.")
			}
			t.troubles.plan = t.e.plan(t.key)
			return false, explain(ev, t.troubles)
		}
	}
	return false, nil
}

// checkTools fails the turn when the agent would have no tools to work with. A server
// that can't list them still counts as connected.
func (t *turn) checkTools(ev event) error {
	if t.s.MCPURL == "" {
		return nil
	}
	if slices.ContainsFunc(ev.Tools, func(tool string) bool { return strings.HasPrefix(tool, "mcp__"+server+"__") }) {
		return nil
	}
	return engines.Failed(engines.FailureOther, "Claude Code couldn't connect to Firstline's tools at "+t.s.MCPURL+".")
}

// count adds what a result used. The totals beside it start from what earlier turns
// of a resumed session cost, so they're only for versions that print nothing better.
func (t *turn) count(ev event) {
	used := ev.UsageSinceLast
	if used == nil {
		used = ev.ModelUsage
		t.res.CostUSD, t.res.InputTokens, t.res.OutputTokens = ev.TotalCostUSD, 0, 0
	}
	for _, u := range used {
		if ev.UsageSinceLast != nil {
			t.res.CostUSD += u.CostUSD
		}
		t.res.InputTokens += u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens
		t.res.OutputTokens += u.OutputTokens
	}
}

// Claude Code emits several blocks for one message. Each reports usage for
// that message so far. A result supersedes all estimates up to that point.
func (t *turn) estimate(ev event) {
	u := ev.Message.Usage
	if u == nil || ev.IsReplay {
		return
	}
	if t.estimates == nil {
		t.estimates = make(map[string]engines.TurnResult)
	}
	id := cmp.Or(ev.Message.ID, ev.UUID)
	if id == "" {
		id = fmt.Sprintf("anonymous-%d", len(t.estimates))
	}
	t.estimates[id] = engines.TurnResult{
		InputTokens:  u.InputTokens + u.CacheCreationInputTokens + u.CacheReadInputTokens,
		OutputTokens: u.OutputTokens,
		CostUSD:      models.Cost(cmp.Or(ev.Message.Model, t.s.Model), *u),
	}
}
