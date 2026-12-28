package anthropic

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/responder/engines"
)

// searched is a reply as Anthropic's documentation shows it, with a sentence in pieces around
// what it cites.
const searched = `{"id":"msg_x","type":"message","role":"assistant","model":"claude-haiku-5-5","stop_reason":"end_turn","content":[
	{"type":"thinking","thinking":"","signature":"c2ln"},
	{"type":"text","text":"I'll search for that."},
	{"type":"server_tool_use","id":"srvtoolu_1","name":"web_search","input":{"query":"Harbour Hosting restart Photos"},"caller":{"type":"direct"}},
	{"type":"web_search_tool_result","tool_use_id":"srvtoolu_1","caller":{"type":"direct"},"content":[
		{"type":"web_search_result","url":"https://community.example.net/t/4182","title":"Web UI down?","encrypted_content":"ZW5j","page_age":"April 30, 2025"},
		{"type":"web_search_result","url":"https://docs.harbour-hosting.example/apps/photos","title":"Photos","encrypted_content":"ZW5j","page_age":null}]},
	{"type":"text","text":"https://docs.harbour-hosting.example/apps/photos The provider says that "},
	{"type":"text","text":"the web interface can't be started by hand","citations":[{"type":"web_search_result_location","url":"https://docs.harbour-hosting.example/apps/photos","title":"Photos","encrypted_index":"ZW5j","cited_text":"The web interface can't be started by hand."}]},
	{"type":"text","text":".\nhttps://made-up.example/photos A better page.\nhttps://community.example.net/t/4182 Somebody asks why it stays down."}],
	"usage":{"input_tokens":14000,"output_tokens":1000,"server_tool_use":{"web_search_requests":1}}}`

func newSearch(t *testing.T, replies ...string) (*Engine, *fakeAPI) {
	api := &fakeAPI{t: t, replies: replies}
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	return New(Config{Secrets: secrets{core.SecretAnthropicAPIKey: "sk-ant-key"}, Log: slog.New(slog.DiscardHandler), BaseURL: srv.URL}), api
}

func TestSearch(t *testing.T) {
	e, api := newSearch(t, searched)
	found, err := e.Search(t.Context(), "Harbour Hosting restart Photos", "sonnet", 0.05)
	must(t, err)
	want := []engines.Result{
		{Title: "Photos", URL: "https://docs.harbour-hosting.example/apps/photos", Says: "The provider says that the web interface can't be started by hand."},
		{Title: "Web UI down?", URL: "https://community.example.net/t/4182", Says: "Somebody asks why it stays down."},
	}
	if !slices.Equal(found.Results, want) {
		t.Errorf("got  %+v\nwant %+v", found.Results, want)
	}
	if u := found.Used; u.InputTokens != 14000 || u.OutputTokens != 1000 || math.Abs(u.CostUSD-(0.0014+0.0005+0.01)) > 1e-9 {
		t.Errorf("used %+v", u)
	}
	req := api.requests[0]
	if req.Model != "claude-haiku-5-5" || len(req.Tools) != 1 || !strings.Contains(req.last(), `Search for this:\nHarbour Hosting restart Photos`) {
		t.Errorf("asked %+v", req)
	}
	wantContains(t, api.raw[0], `"tools":[{"max_uses":1,"name":"web_search","type":"web_search_20250305"}]`)
}

// A key can be kept to some models.
func TestSearchWithTheRespondersOwnModel(t *testing.T) {
	for _, refused := range []string{"404 not_found_error", "403 permission_error"} {
		e, api := newSearch(t, refused, searched)
		found, err := e.Search(t.Context(), "x", "sonnet", 0)
		must(t, err)
		if len(found.Results) != 2 || len(api.requests) != 2 || api.requests[1].Model != "claude-sonnet-5-5" {
			t.Errorf("got %+v after %d requests", found, len(api.requests))
		}
	}
}

func TestSearchThatGoesWrong(t *testing.T) {
	block := func(content string) string {
		return `{"type":"web_search_tool_result","tool_use_id":"srvtoolu_1","content":` + content + `}`
	}
	for name, c := range map[string]struct {
		model   string
		limit   float64
		replies []string
		says    string // empty when it works
	}{
		"nothing to find":     {replies: []string{message("end_turn", block(`[]`), text("Nothing."))}},
		"cut off":             {replies: []string{message("max_tokens", block(`[]`))}},
		"the search failed":   {replies: []string{message("end_turn", block(`{"type":"web_search_tool_result_error","error_code":"unavailable"}`), text("I couldn't."))}, says: "couldn't search the web: unavailable"},
		"no search":           {replies: []string{message("end_turn", text("https://made-up.example/ The steps."))}, says: "without searching"},
		"refusal":             {replies: []string{message("refusal")}, says: "declined"},
		"bad key":             {replies: []string{"401 authentication_error"}, says: "refused the API key"},
		"switched off":        {replies: []string{"400 invalid_request_error"}, says: "refused the request: The API said no."},
		"no other model":      {model: "haiku", replies: []string{"404 not_found_error"}, says: `no model called "claude-haiku-5-5"`},
		"neither model":       {replies: []string{"404 not_found_error", "404 not_found_error"}, says: `no model called "claude-sonnet-5-5"`},
		"not enough left":     {limit: 0.001, says: "cost limit"},
		"not enough for both": {limit: 0.05, replies: []string{"404 not_found_error"}, says: "cost limit"},
	} {
		t.Run(name, func(t *testing.T) {
			e, api := newSearch(t, c.replies...)
			model := c.model
			if model == "" {
				model = "sonnet"
			}
			found, err := e.Search(t.Context(), "x", model, c.limit)
			if c.says == "" {
				must(t, err)
			} else if _, ok := errors.AsType[*engines.EngineError](err); !ok || !strings.Contains(err.Error(), c.says) {
				t.Errorf("got %v, want it to say %q", err, c.says)
			}
			if len(found.Results) > 0 || len(api.replies) > 0 {
				t.Errorf("got %+v with %d replies left", found, len(api.replies))
			}
			if strings.HasPrefix(strings.Join(c.replies, ""), "{") && found.Used.CostUSD == 0 {
				t.Error("what it cost is lost")
			}
			// Another model did this, so it says nothing about the next turn.
			if st := e.Status(t.Context()); st.Problem != "" {
				t.Errorf("the status says %q", st.Problem)
			}
		})
	}
}

func TestSearchWithoutAKey(t *testing.T) {
	e := New(Config{Secrets: secrets{}, Log: slog.New(slog.DiscardHandler)})
	_, err := e.Search(t.Context(), "x", "sonnet", 0)
	if failed, ok := errors.AsType[*engines.EngineError](err); !ok || failed.Kind != engines.FailureSignedOut {
		t.Errorf("got %v", err)
	}
}

func TestSearchDoesntOutliveItsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // until then the server doesn't notice that the client is gone
		cancel()
		<-r.Context().Done()
	}))
	defer srv.Close()
	e := New(Config{Secrets: secrets{core.SecretAnthropicAPIKey: "sk-ant-key"}, Log: slog.New(slog.DiscardHandler), BaseURL: srv.URL})
	began := time.Now()
	if _, err := e.Search(ctx, "x", "sonnet", 0); !errors.Is(err, context.Canceled) || time.Since(began) > 5*time.Second {
		t.Errorf("got %v after %s", err, time.Since(began))
	}
}
