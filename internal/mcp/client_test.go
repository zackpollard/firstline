package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zackpollard/firstline/internal/api"
	"github.com/zackpollard/firstline/internal/bus"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

var _ api.MCPAdmin = (*Admin)(nil)

var admin = domain.UserActor("usr_1")

type clientEnv struct {
	*Client
	t   *testing.T
	s   *store.Store
	clk *clock.Fake
	// The far end.
	srv      *httptest.Server
	requests atomic.Int64
	header   atomic.Value // the last X-Key it was sent
	before   func(w http.ResponseWriter, r *http.Request) (handled bool)
	result   *mcp.CallToolResult
	called   atomic.Value
}

func eachClient(t *testing.T, fn func(t *testing.T, e *clientEnv)) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		box, err := secretbox.New(strings.Repeat("k", 32))
		if err != nil {
			t.Fatal(err)
		}
		e := &clientEnv{t: t, s: s, clk: clk, result: &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "42"}}}}
		e.Client = NewClient(ClientDeps{Store: s, Publisher: bus.New(s, quiet), Box: box, Clock: clk, Log: quiet})
		far := mcp.NewServer(&mcp.Implementation{Name: "far", Version: "1"}, nil)
		for _, name := range []string{"get_dashboard", "delete_dashboard", "dotted.name"} {
			far.AddTool(&mcp.Tool{Name: name, Description: "About " + name, InputSchema: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`)}, e.answer)
		}
		far.AddTool(&mcp.Tool{Name: "odd_argument", InputSchema: json.RawMessage(`{"type":"object","properties":{"a b":{"type":"string"}}}`)}, e.answer)
		handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return far }, &mcp.StreamableHTTPOptions{Stateless: true})
		e.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			e.requests.Add(1)
			e.header.Store(r.Header.Get("X-Key"))
			if e.before != nil && e.before(w, r) {
				return
			}
			handler.ServeHTTP(w, r)
		}))
		t.Cleanup(e.srv.Close)
		fn(t, e)
	})
}

func (e *clientEnv) answer(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	e.called.Store(req.Params.Name + " " + string(req.Params.Arguments))
	return e.result, nil
}

func (e *clientEnv) server() domain.MCPServer {
	return domain.MCPServer{Slug: "grafana", Name: "Grafana", URL: e.srv.URL + "/mcp", Class: domain.ClassWrite, ReadTools: []string{"get_*"}, Enabled: true}
}

func (e *clientEnv) connect() *domain.MCPServer {
	e.t.Helper()
	s, err := e.Admin().Put(context.Background(), admin, e.server(), &map[string]string{"X-Key": "topsecretvalue"})
	if err != nil {
		e.t.Fatal(err)
	}
	return s
}

func (e *clientEnv) tools() map[string]domain.ToolSpec {
	e.t.Helper()
	specs, err := e.Tools(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	byName := map[string]domain.ToolSpec{}
	for _, s := range specs {
		byName[s.Name] = s
	}
	return byName
}

func (e *clientEnv) lastError(serverID string) string {
	e.t.Helper()
	s, err := e.s.MCPServer(context.Background(), serverID)
	if err != nil {
		e.t.Fatal(err)
	}
	return s.LastError
}

func TestListingAServersTools(t *testing.T) {
	eachClient(t, func(t *testing.T, e *clientEnv) {
		e.connect()
		tools := e.tools()
		if len(tools) != 2 || tools["grafana__get_dashboard"].Class != domain.ClassRead || tools["grafana__delete_dashboard"].Class != domain.ClassWrite {
			t.Fatalf("%+v", tools)
		}
		spec := tools["grafana__get_dashboard"]
		if spec.Description != "About get_dashboard" || !strings.Contains(string(spec.Schema), `"q"`) {
			t.Fatalf("%+v", spec)
		}
		if e.header.Load() != "topsecretvalue" {
			t.Fatal("the headers weren't sent")
		}
	})
}

func TestToolListsAreCachedBriefly(t *testing.T) {
	eachClient(t, func(t *testing.T, e *clientEnv) {
		s := e.connect()
		e.tools()
		n := e.requests.Load()
		e.clk.Advance(listFresh - time.Second)
		e.tools()
		if e.requests.Load() != n {
			t.Fatal("asked again too soon")
		}
		e.clk.Advance(time.Second)
		e.tools()
		if e.requests.Load() == n {
			t.Fatal("never asked again")
		}
		// Another replica changes the settings: the row's time tells this one.
		row, err := e.s.MCPServer(context.Background(), s.ID)
		if err != nil {
			t.Fatal(err)
		}
		e.clk.Advance(time.Second)
		row.ReadTools = nil
		if err := e.s.PutMCPServer(context.Background(), &row); err != nil {
			t.Fatal(err)
		}
		if c := e.tools()["grafana__get_dashboard"].Class; c != domain.ClassWrite {
			t.Fatalf("still %s after the settings changed", c)
		}
	})
}

func TestAServerThatIsDownIsLeftAloneForAWhile(t *testing.T) {
	eachClient(t, func(t *testing.T, e *clientEnv) {
		s := e.connect()
		e.before = func(w http.ResponseWriter, _ *http.Request) bool {
			http.Error(w, "secret internal detail", http.StatusInternalServerError)
			return true
		}
		if len(e.tools()) != 0 {
			t.Fatal("tools from nowhere")
		}
		if got := e.lastError(s.ID); got != "it answered 500" {
			t.Fatalf("%q", got)
		}
		n := e.requests.Load()
		e.tools()
		if e.requests.Load() != n {
			t.Fatal("asked again at once")
		}
		e.before = nil
		e.clk.Advance(retryAfter)
		if len(e.tools()) != 2 || e.lastError(s.ID) != "" {
			t.Fatalf("it's back, but the error stays: %q", e.lastError(s.ID))
		}
	})
}

func TestLastErrorHoldsNoCredentials(t *testing.T) {
	for name, tc := range map[string]struct {
		before func(e *clientEnv, w http.ResponseWriter, r *http.Request)
		want   string
	}{
		"rejected": {func(_ *clientEnv, w http.ResponseWriter, r *http.Request) {
			http.Error(w, "bad key "+r.Header.Get("X-Key"), http.StatusUnauthorized)
		}, "it answered 401, so its headers need a valid credential"},
		"not MCP": {func(_ *clientEnv, w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"key":%q}`, r.Header.Get("X-Key"))
		}, "it didn't answer the way an MCP server should"},
		"sends it elsewhere": {func(_ *clientEnv, w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://localhost:1/?key="+r.Header.Get("X-Key"), http.StatusTemporaryRedirect)
		}, "the connection failed: it redirected to another host, localhost:1"},
		"hangs up": {func(_ *clientEnv, _ http.ResponseWriter, _ *http.Request) { panic(http.ErrAbortHandler) }, "the connection failed: EOF"},
		"never stops": {func(_ *clientEnv, w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			chunk := strings.Repeat("x", 1<<20)
			for range 8 {
				if _, err := w.Write([]byte(chunk)); err != nil {
					return
				}
			}
		}, "the answer was too big"},
	} {
		t.Run(name, func(t *testing.T) {
			eachClient(t, func(t *testing.T, e *clientEnv) {
				srv := e.server()
				srv.URL += "?token=inthequery"
				s, err := e.Admin().Put(context.Background(), admin, srv, &map[string]string{"X-Key": "topsecretvalue"})
				if err != nil {
					t.Fatal(err)
				}
				e.before = func(w http.ResponseWriter, r *http.Request) bool { tc.before(e, w, r); return true }
				e.tools()
				if got := e.lastError(s.ID); got != tc.want {
					t.Fatalf("got %q, want %q", got, tc.want)
				}
				_, err = e.Call(context.Background(), "grafana__get_dashboard", json.RawMessage(`{}`))
				if err == nil || strings.Contains(err.Error(), "topsecret") || strings.Contains(err.Error(), "inthequery") {
					t.Fatalf("%v", err)
				}
			})
		})
	}
}

func TestUnreachableServer(t *testing.T) {
	eachClient(t, func(t *testing.T, e *clientEnv) {
		s := e.connect()
		e.srv.Close()
		e.tools()
		if got := e.lastError(s.ID); !strings.HasPrefix(got, "can't connect to it: ") || strings.Contains(got, "127.0.0.1") {
			t.Fatalf("%q", got)
		}
	})
}

func TestAServerThatNeverAnswers(t *testing.T) {
	eachClient(t, func(t *testing.T, e *clientEnv) {
		s := e.connect()
		e.before = func(_ http.ResponseWriter, r *http.Request) bool {
			_, _ = io.Copy(io.Discard, r.Body) // only then does the server notice a client leaving
			<-r.Context().Done()
			return true
		}
		row, err := e.s.MCPServer(context.Background(), s.ID)
		if err != nil {
			t.Fatal(err)
		}
		err = e.with(context.Background(), row, 100*time.Millisecond, func(context.Context, *mcp.ClientSession) error { return nil })
		if err == nil || err.Error() != "it didn't answer within 100ms" {
			t.Fatalf("%v", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		if _, err := e.toolsOf(ctx, row); !errors.Is(err, context.DeadlineExceeded) || e.lastError(s.ID) != "" {
			t.Fatalf("a caller that left was blamed on the server: %v, %q", err, e.lastError(s.ID))
		}
	})
}

func TestCallingATool(t *testing.T) {
	eachClient(t, func(t *testing.T, e *clientEnv) {
		e.connect()
		ctx := context.Background()
		res, err := e.Call(ctx, "grafana__get_dashboard", json.RawMessage(`{"q":"<up>"}`))
		if err != nil || res.Output != "42" || res.IsError {
			t.Fatalf("%+v %v", res, err)
		}
		var args map[string]string
		name, raw, _ := strings.Cut(e.called.Load().(string), " ")
		if json.Unmarshal([]byte(raw), &args) != nil || name != "get_dashboard" || args["q"] != "<up>" {
			t.Fatalf("%s", e.called.Load())
		}
		e.result = &mcp.CallToolResult{IsError: true, Content: []mcp.Content{
			&mcp.TextContent{Text: "token=abcdefgh12345678"}, &mcp.ImageContent{Data: []byte("x"), MIMEType: "image/png"}, &mcp.TextContent{Text: strings.Repeat("é", 40<<10)},
		}}
		res, err = e.Call(ctx, "grafana__get_dashboard", json.RawMessage(`{}`))
		if err != nil || !res.IsError || !res.Truncated || len(res.Output) > maxOutput || !strings.HasPrefix(res.Output, "token=[redacted]\n[a picture, left out]\né") {
			t.Fatalf("%.80s %v", res.Output, err)
		}
		for _, name := range []string{"grafana", "nope__get_dashboard", "grafana__dotted.name"} {
			if result, err := e.Call(ctx, name, json.RawMessage(`{}`)); err == nil || !result.NotSent {
				t.Errorf("%s was called", name)
			}
		}
	})
}

func TestAFailedCallIsNotRepeated(t *testing.T) {
	eachClient(t, func(t *testing.T, e *clientEnv) {
		e.connect()
		var calls atomic.Int64
		e.before = func(_ http.ResponseWriter, r *http.Request) bool {
			body := make([]byte, 4096)
			n, _ := r.Body.Read(body)
			if strings.Contains(string(body[:n]), "tools/call") {
				calls.Add(1)
				panic(http.ErrAbortHandler)
			}
			r.Body = http.NoBody
			replay, _ := http.NewRequest(r.Method, r.URL.String(), strings.NewReader(string(body[:n])))
			r.Body, r.ContentLength = replay.Body, replay.ContentLength
			return false
		}
		if _, err := e.Call(context.Background(), "grafana__delete_dashboard", json.RawMessage(`{}`)); err == nil {
			t.Fatal("no error")
		}
		if calls.Load() != 1 {
			t.Fatalf("sent %d times", calls.Load())
		}
	})
}

func TestDisabledServer(t *testing.T) {
	eachClient(t, func(t *testing.T, e *clientEnv) {
		s := e.connect()
		e.tools()
		s.Enabled = false
		if _, err := e.Admin().Put(context.Background(), admin, *s, nil); err != nil {
			t.Fatal(err)
		}
		if len(e.tools()) != 0 {
			t.Error("its tools are still listed")
		}
		if _, err := e.Call(context.Background(), "grafana__get_dashboard", nil); err == nil {
			t.Error("it can still be called")
		}
	})
}

func TestSavingAServer(t *testing.T) {
	eachClient(t, func(t *testing.T, e *clientEnv) {
		ctx := context.Background()
		s := e.connect()
		if strings.Contains(s.HeadersEnc, "topsecret") || s.HeadersEnc == "" {
			t.Fatal("headers aren't sealed")
		}
		edit := *s
		edit.Name, edit.HeadersEnc = "Dashboards", "forged"
		saved, err := e.Admin().Put(ctx, admin, edit, nil)
		if err != nil || saved.HeadersEnc != s.HeadersEnc {
			t.Fatalf("headers weren't kept: %v", err)
		}
		edit.URL = "https://elsewhere.example.com/mcp"
		if _, err := e.Admin().Put(ctx, admin, edit, nil); err == nil || !strings.Contains(err.Error(), "enter them again") {
			t.Fatalf("stored headers would go to another host: %v", err)
		}
		if saved, err = e.Admin().Put(ctx, admin, edit, &map[string]string{}); err != nil || saved.HeadersEnc != "" {
			t.Fatalf("headers weren't removed: %v", err)
		}
		if specs, err := e.Admin().Tools(ctx, s.ID); err == nil {
			t.Fatalf("%v", specs)
		}
		entries, err := e.s.Audit(ctx, 0, 10)
		if err != nil || len(entries) != 3 || entries[0].Action != "mcp.put" || entries[0].Actor != admin {
			t.Fatalf("%+v %v", entries, err)
		}
		if err := e.Admin().Delete(ctx, admin, s.ID); err != nil {
			t.Fatal(err)
		}
		if err := e.Admin().Delete(ctx, admin, s.ID); !errors.Is(err, domain.ErrNotFound) {
			t.Fatal(err)
		}
	})
}

func TestManagedServersAreLeftAlone(t *testing.T) {
	eachClient(t, func(t *testing.T, e *clientEnv) {
		ctx := context.Background()
		managed := e.server()
		managed.Managed = true
		if err := e.s.PutMCPServer(ctx, &managed); err != nil {
			t.Fatal(err)
		}
		edit := managed
		edit.Managed = false
		if _, err := e.Admin().Put(ctx, admin, edit, nil); !errors.Is(err, domain.ErrManaged) {
			t.Error(err)
		}
		if err := e.Admin().Delete(ctx, admin, managed.ID); !errors.Is(err, domain.ErrManaged) {
			t.Error(err)
		}
	})
}

func TestServersThatCannotBeSaved(t *testing.T) {
	eachClient(t, func(t *testing.T, e *clientEnv) {
		for field, changes := range map[string][]func(*domain.MCPServer){
			"slug": {
				func(s *domain.MCPServer) { s.Slug = "" }, func(s *domain.MCPServer) { s.Slug = "a__b" }, func(s *domain.MCPServer) { s.Slug = "Grafana" },
				func(s *domain.MCPServer) { s.Slug = "script" }, func(s *domain.MCPServer) { s.Slug = "script_x" }, func(s *domain.MCPServer) { s.Slug = strings.Repeat("a", 33) },
			},
			"name":      {func(s *domain.MCPServer) { s.Name = " " }},
			"url":       {func(s *domain.MCPServer) { s.URL = "file:///etc/passwd" }, func(s *domain.MCPServer) { s.URL = "https://a:b@example.com" }, func(s *domain.MCPServer) { s.URL = "/mcp" }},
			"class":     {func(s *domain.MCPServer) { s.Class = domain.ClassPlatform }, func(s *domain.MCPServer) { s.Class = "" }},
			"readTools": {func(s *domain.MCPServer) { s.ReadTools = []string{"["} }, func(s *domain.MCPServer) { s.ReadTools = []string{""} }},
		} {
			for _, change := range changes {
				s := e.server()
				change(&s)
				_, err := e.Admin().Put(context.Background(), admin, s, nil)
				var invalid *domain.InvalidError
				if !errors.As(err, &invalid) || invalid.Field != field {
					t.Errorf("%s: %+v: %v", field, s, err)
				}
			}
		}
		for _, headers := range []map[string]string{{"X Key": "x"}, {"X-Key": "a\r\nX-Other: b"}, {"": "x"}} {
			if _, err := e.Admin().Put(context.Background(), admin, e.server(), &headers); err == nil {
				t.Errorf("%q was saved", headers)
			}
		}
	})
}
