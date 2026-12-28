package claudecode

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/responder/engines"
)

func (f *fixture) search(model string, limitUSD float64) (engines.Found, error) {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return f.engine.Search(ctx, "Harbour Hosting restart Photos web interface", model, limitUSD)
}

func TestSearch(t *testing.T) {
	f := newFixture(t, script{First: "search.jsonl"})
	found, err := f.search("sonnet", 0.05)
	must(t, err)
	// The model also put forward a mirror, which only stands in text next to the results.
	want := []engines.Result{
		{Title: "Choose language", URL: "https://docs.harbour-hosting.example/apps/photos", Says: "The provider's own page: the web interface can't be started by hand, and it says what to do instead."},
		{Title: "How to restart a program", URL: "https://docs.harbour-hosting.example/apps/restart", Says: "The provider's general page on restarting a program from the control panel."},
		{Title: "Photos FAQ", URL: "https://photos.example.org/faq", Says: "Photos's own answers about its web interface."},
		{Title: "community.example.net", URL: "https://community.example.net/t/photos-web-ui-down/4182", Says: "Somebody asks why the web interface stays down."},
	}
	if !slices.Equal(found.Results, want) {
		t.Errorf("got  %+v\nwant %+v", found.Results, want)
	}
	if u := found.Used; math.Abs(u.CostUSD-0.01308143) > 1e-9 || u.InputTokens != 13195+2453+2952 || u.OutputTokens != 2294 {
		t.Errorf("used %+v", u)
	}

	c := f.calls("--print")[0]
	args := []string{
		"--print", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--replay-user-messages",
		"--session-id", after(c.Args, "--session-id"),
		"--tools", "WebSearch", "--allowedTools", "WebSearch", "--strict-mcp-config", "--no-session-persistence",
		"--permission-mode", "dontAsk", "--setting-sources", "", "--disable-slash-commands",
		"--system-prompt-file", c.Dir + "/prompt.md", "--model", "claude-haiku-5-5", "--max-budget-usd", "0.0501", "EXITED",
	}
	if !slices.Equal(c.Args, args) {
		t.Errorf("got  %q\nwant %q", c.Args, args)
	}
	if heard := f.heard(); len(heard) != 1 || heard[0] != "Search for this:\nHarbour Hosting restart Photos web interface" {
		t.Errorf("it read %q", heard)
	}
	if left, err := os.ReadDir(f.engine.paths().runs); err != nil || len(left) != 0 {
		t.Errorf("left %v behind, %v", left, err)
	}
}

func TestSearchWithTheCheapModelOnly(t *testing.T) {
	f := newFixture(t, script{First: "search.jsonl"})
	_, err := f.search("haiku", 0)
	must(t, err)
	// It refuses to start when the two are the same.
	if args := f.calls("--print")[0].Args; slices.Contains(args, "--fallback-model") || after(args, "--max-budget-usd") != "0.0501" {
		t.Errorf("got %q", args)
	}
}

func TestSearchThatGoesWrong(t *testing.T) {
	const (
		start = `{"type":"system","subtype":"init","tools":["WebSearch"]}
{"type":"user","isReplay":true,"uuid":"x","message":{"role":"user","content":"x"}}
`
		call = `{"type":"assistant","message":{"id":"one","model":"claude-haiku-5-5","usage":{"input_tokens":1000},"content":[{"type":"tool_use","id":"t1","name":"WebSearch"}]}}
`
		end = `{"type":"result","subtype":"success","total_cost_usd":0.002}
{"type":"system","subtype":"session_state_changed","state":"idle"}
`
		overBudget = `{"type":"result","subtype":"error_max_budget_usd","is_error":true,"total_cost_usd":0.06}
`
	)
	result := func(data string) string {
		return `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"Links: [{\"title\":\"x\",\"url\":\"https://x.example/\"}]"}]},"tool_use_result":` + data + "}\n"
	}
	const page = `{"results":[{"tool_use_id":"s1","content":[{"title":"Restart","url":"https://docs.example.com/restart"}]}]}`
	for name, c := range map[string]struct {
		recording string
		exit      int
		found     int
		says      string // empty when it works
		cost      float64
	}{
		"nothing to find":                   {recording: start + call + result(`{"results":[{"tool_use_id":"s1","content":[]}]}`) + end, cost: 0.002},
		"the search failed":                 {recording: start + call + result(`{"results":["Web search error: unavailable","I couldn't search."]}`) + end, says: "couldn't search the web: Web search error: unavailable", cost: 0.002},
		"the call failed":                   {recording: start + call + result(`"Error: no search for token=abcdefghijklmnop"`) + end, says: "no search for token=[redacted]", cost: 0.002},
		"no search":                         {recording: start + `{"type":"assistant","message":{"content":[{"type":"text","text":"https://made-up.example/ The steps."}]}}` + "\n" + end, says: "without searching", cost: 0.002},
		"the limit came after the results":  {recording: start + call + result(page) + overBudget, found: 1, cost: 0.06},
		"it stopped after the results":      {recording: start + call + result(page), exit: 1, found: 1, cost: 0.0001 + 0.0135},
		"it stopped while it was searching": {recording: start + call, exit: 1, says: "stopped unexpectedly", cost: 0.0001 + 0.0135},
		"it stopped before it searched":     {recording: start, exit: 1, says: "stopped unexpectedly"},
		"signed out":                        {recording: "signed_out.jsonl", says: "Not logged in"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := script{First: c.recording, SignedIn: true, Exit: c.exit}
			if strings.Contains(c.recording, "\n") {
				s.First = filepath.Join(t.TempDir(), "recording.jsonl")
				must(t, os.WriteFile(s.First, []byte(c.recording), 0o600))
			}
			f := newFixture(t, s)
			found, err := f.search("sonnet", 0)
			if c.says == "" {
				must(t, err)
			} else if _, ok := errors.AsType[*engines.EngineError](err); !ok || !strings.Contains(err.Error(), c.says) {
				t.Errorf("got %v, want it to say %q", err, c.says)
			}
			if len(found.Results) != c.found || math.Abs(found.Used.CostUSD-c.cost) > 1e-9 {
				t.Errorf("got %+v, want %d results for $%v", found, c.found, c.cost)
			}
			// Another model did this, so it says nothing about the next turn.
			if st := f.engine.Status(context.Background()); st.Problem != "" {
				t.Errorf("the status says %q", st.Problem)
			}
		})
	}
}

func TestSearchWithoutEnoughLeft(t *testing.T) {
	f := newFixture(t, script{First: "search.jsonl"})
	if _, err := f.search("sonnet", 0.001); err == nil || !strings.Contains(err.Error(), "cost limit") || len(f.calls("--print")) > 0 {
		t.Errorf("got %v after %d calls", err, len(f.calls("--print")))
	}
}

func TestCancellingASearchKillsTheTool(t *testing.T) {
	f := newFixture(t, script{First: "search.jsonl", Hang: true})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for len(f.calls("--print")) == 0 {
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
	}()
	if _, err := f.engine.Search(ctx, "x", "sonnet", 0); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	c := f.calls("--print")[0]
	gone(t, c.PID)
	gone(t, c.Child)
}

func TestSearchFallback(t *testing.T) {
	for _, why := range []string{
		`{"type":"assistant","error":"model_not_found","message":{"content":[]}}` + "\n" + `{"type":"result","is_error":true,"total_cost_usd":0.001}`,
		`{"type":"result","is_error":true,"api_error_status":403,"total_cost_usd":0.001}`,
	} {
		file := filepath.Join(t.TempDir(), "refused.jsonl")
		data := `{"type":"user","isReplay":true,"uuid":"x","message":{"role":"user","content":"x"}}` + "\n" + why + "\n"
		must(t, os.WriteFile(file, []byte(data), 0600))
		f := newFixture(t, script{First: "search.jsonl", HaikuRefusal: file})
		got, err := f.search("sonnet", 0.20)
		must(t, err)
		if len(f.calls("--print")) != 2 || len(got.Results) == 0 || math.Abs(got.Used.CostUSD-0.01408143) > 1e-9 {
			t.Errorf("%+v", got)
		}
	}
}

func TestSearchLinksOnlyInToolResult(t *testing.T) {
	var ev event
	must(t, json.Unmarshal([]byte(`{"type":"user","message":{"content":[{"type":"tool_result","content":"Links: [{\"title\":\"Guide\",\"url\":\"https://example.org/\"}]\n\nLinks: [{\"title\":\"No\",\"url\":\"https://mirror.example/\"}]"}]}}`), &ev))
	var h hits
	h.hear(ev)
	if len(h.results) != 1 || h.results[0].URL != "https://example.org/" {
		t.Error(h.results)
	}
}
