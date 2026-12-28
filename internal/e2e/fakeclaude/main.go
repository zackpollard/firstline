// Command fakeclaude stands in for Claude Code in end-to-end tests. It speaks the
// same stream-json protocol and calls the same MCP server, but follows play.json
// from its own directory instead of thinking.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Rule says what to do the first time a message matches.
type Rule struct {
	When string `json:"when"`
	Do   []Step `json:"do"`
}

type Step struct {
	Tool string         `json:"tool,omitempty"`
	Args map[string]any `json:"args,omitempty"`
	Say  string         `json:"say,omitempty"`
	Wait string         `json:"wait,omitempty"` // a duration
	Exit int            `json:"exit,omitempty"` // die without finishing the turn
}

type Play struct {
	SignedOut bool   `json:"signedOut"`
	Rules     []Rule `json:"rules"`
}

func main() {
	self, err := os.Executable()
	check(err)
	dir := filepath.Dir(self)
	var play Play
	data, err := os.ReadFile(filepath.Join(dir, "play.json"))
	check(err)
	check(json.Unmarshal(data, &play))

	args := os.Args[1:]
	switch {
	case slices.Contains(args, "--version"):
		fmt.Println("2.1.353 (Claude Code)")
		return
	case len(args) > 1 && args[0] == "auth" && args[1] == "status":
		if play.SignedOut {
			fmt.Println(`{"loggedIn": false, "authMethod": "none"}`)
			os.Exit(1)
		}
		fmt.Println(`{"loggedIn": true, "authMethod": "claude.ai"}`)
		return
	}
	note(dir, "start "+strings.Join(args, " "))
	run(dir, play, args)
}

func run(dir string, play Play, args []string) {
	session := option(args, "--session-id")
	if session == "" {
		session = option(args, "--resume")
	}
	check(keepSession(session))
	mcp := connect(option(args, "--mcp-config"))
	emit(map[string]any{"type": "system", "subtype": "init", "session_id": session, "model": "fake", "claude_code_version": "2.1.353",
		"mcp_servers": []any{map[string]any{"name": "firstline", "status": "connected"}}, "tools": mcp.tools()})

	// Rules already used survive a restart, like a resumed conversation.
	usedPath := filepath.Join(dir, "used-"+session)
	used := map[string]bool{}
	if data, err := os.ReadFile(usedPath); err == nil { //nolint:gosec // The game day supplies the session ID.
		for _, l := range strings.Fields(string(data)) {
			used[l] = true
		}
	}
	lines := make(chan string)
	go func() {
		defer close(lines)
		in := bufio.NewScanner(os.Stdin)
		in.Buffer(nil, 16<<20)
		for in.Scan() {
			lines <- in.Text()
		}
	}()
	cost := 0.0
	for line := range lines {
		state("running", session)
		queue := []string{line}
		for len(queue) > 0 {
			text := content(queue[0])
			echo := map[string]any{}
			check(json.Unmarshal([]byte(queue[0]), &echo))
			echo["isReplay"], echo["session_id"] = true, session
			emit(echo)
			queue = queue[1:]
			note(dir, "message "+text)
			for i, rule := range play.Rules {
				key := fmt.Sprint(i)
				if used[key] || !regexp.MustCompile(`(?is)`+rule.When).MatchString(text) {
					continue
				}
				used[key] = true
				for _, step := range rule.Do {
					perform(dir, mcp, session, step, func() { save(usedPath, used) })
				}
				break
			}
			save(usedPath, used)
			cost += 0.01
			emit(map[string]any{"type": "result", "subtype": "success", "is_error": false, "session_id": session, "result": "", "total_cost_usd": cost,
				"usage": map[string]any{"input_tokens": 100, "output_tokens": 50}})
			select { // anything that arrived while working
			case next, ok := <-lines:
				if ok {
					queue = append(queue, next)
				}
			case <-time.After(50 * time.Millisecond):
			}
		}
		state("idle", session)
	}
}

// keepSession leaves a file where Claude Code keeps its sessions.
func keepSession(session string) error {
	project := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "projects", "fake")
	if err := os.MkdirAll(project, 0o700); err != nil { //nolint:gosec // The test sets its own temporary directory.
		return err
	}
	return os.WriteFile(filepath.Join(project, session+".jsonl"), []byte("{}\n"), 0o600) //nolint:gosec // The test owns the project and session.
}

func perform(dir string, mcp *client, session string, s Step, saveUsed func()) {
	switch {
	case s.Wait != "":
		d, err := time.ParseDuration(s.Wait)
		check(err)
		time.Sleep(d)
	case s.Exit != 0:
		saveUsed()
		os.Exit(s.Exit)
	case s.Say != "":
		emit(map[string]any{"type": "assistant", "session_id": session, "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": s.Say}}}})
	case s.Tool != "":
		callID := fmt.Sprintf("toolu_%d", time.Now().UnixNano())
		emit(map[string]any{"type": "assistant", "session_id": session, "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "tool_use", "id": callID, "name": "mcp__firstline__" + s.Tool, "input": s.Args}}}})
		out := mcp.call(s.Tool, s.Args)
		note(dir, "tool "+s.Tool+" -> "+out)
		emit(map[string]any{"type": "user", "session_id": session, "message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": callID, "content": out}}}})
	}
}

type client struct {
	url     string
	headers map[string]string
	next    int
}

func connect(path string) *client {
	if path == "" {
		return nil // a review has no tools
	}
	data, err := os.ReadFile(path) //nolint:gosec // The test supplies the config file.
	if err != nil {
		data = []byte(path) // the flag also takes JSON itself
	}
	var config struct {
		MCPServers map[string]struct {
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	check(json.Unmarshal(data, &config))
	server := config.MCPServers["firstline"]
	c := &client{url: server.URL, headers: server.Headers}
	c.request("initialize", map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "fakeclaude", "version": "0"}})
	return c
}

func (c *client) tools() []string {
	if c == nil {
		return []string{}
	}
	var list struct{ Tools []struct{ Name string } }
	check(json.Unmarshal(c.request("tools/list", map[string]any{}), &list))
	names := []string{}
	for _, t := range list.Tools {
		names = append(names, "mcp__firstline__"+t.Name)
	}
	return names
}

func (c *client) call(tool string, args map[string]any) string {
	if args == nil {
		args = map[string]any{}
	}
	var result struct {
		Content []struct{ Text string }
		IsError bool
	}
	raw := c.request("tools/call", map[string]any{"name": tool, "arguments": args})
	if err := json.Unmarshal(raw, &result); err != nil {
		return "unreadable: " + string(raw)
	}
	var b strings.Builder
	if result.IsError {
		b.WriteString("ERROR ")
	}
	for _, p := range result.Content {
		b.WriteString(p.Text)
	}
	return b.String()
}

func (c *client) request(method string, params any) json.RawMessage {
	c.next++
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": c.next, "method": method, "params": params})
	check(err)
	req, err := http.NewRequest(http.MethodPost, c.url, bytes.NewReader(body)) //nolint:noctx // a test program
	check(err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range c.headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	check(err)
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	check(err)
	if _, after, ok := strings.Cut(string(data), "data: "); ok && strings.Contains(resp.Header.Get("Content-Type"), "event-stream") {
		data = []byte(strings.TrimSpace(after))
	}
	var reply struct {
		Result json.RawMessage
		Error  json.RawMessage
	}
	if err := json.Unmarshal(data, &reply); err != nil {
		check(fmt.Errorf("%s: %s %q", method, resp.Status, data))
	}
	if reply.Error != nil {
		out, _ := json.Marshal(map[string]any{"isError": true, "content": []any{map[string]any{"text": string(reply.Error)}}})
		return out
	}
	return reply.Result
}

func content(line string) string {
	var m struct {
		Message struct{ Content json.RawMessage }
	}
	check(json.Unmarshal([]byte(line), &m))
	var text string
	if json.Unmarshal(m.Message.Content, &text) == nil {
		return text
	}
	var blocks []struct{ Text string }
	check(json.Unmarshal(m.Message.Content, &blocks))
	parts := []string{}
	for _, b := range blocks {
		parts = append(parts, b.Text)
	}
	return strings.Join(parts, "\n")
}

func state(s, session string) {
	if os.Getenv("CLAUDE_CODE_EMIT_SESSION_STATE_EVENTS") != "" {
		emit(map[string]any{"type": "system", "subtype": "session_state_changed", "state": s, "session_id": session})
	}
}

func emit(v any) {
	data, err := json.Marshal(v)
	check(err)
	_, err = os.Stdout.Write(append(data, '\n'))
	check(err)
}

func save(path string, used map[string]bool) {
	var b strings.Builder
	for k := range used {
		b.WriteString(k + "\n")
	}
	check(os.WriteFile(path, []byte(b.String()), 0o600)) //nolint:gosec // The test owns the session file.
}

// note leaves a trace the test can read.
func note(dir, line string) {
	f, err := os.OpenFile(filepath.Join(dir, "trace.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	check(err)
	defer func() { check(f.Close()) }()
	_, err = fmt.Fprintln(f, strings.ReplaceAll(line, "\n", "⏎"))
	check(err)
}

func option(args []string, name string) string {
	for i, a := range args {
		if a == name && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakeclaude:", err)
		os.Exit(3)
	}
}
