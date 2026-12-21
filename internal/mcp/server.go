// Package mcp speaks the Model Context Protocol in both directions: it offers
// Firstline's tools to agents, and uses the tools of servers an operator connects.
package mcp

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/store"
)

const (
	runTokenPrefix = "flr_"
	maxRequest     = 1 << 20
)

type ServerDeps struct {
	Store   *store.Store
	Tools   core.Tools
	Log     *slog.Logger
	Version string
}

type server struct {
	ServerDeps
	stream http.Handler
}

// NewServer serves /mcp. Nothing is kept between requests, so any replica can answer
// any of them.
func NewServer(d ServerDeps) http.Handler {
	s := &server{ServerDeps: d}
	s.stream = mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server { return s.forCaller(callerFrom(r.Context())) }, &mcp.StreamableHTTPOptions{
		Stateless:           true,
		MaxRequestBodyBytes: maxRequest,
		// This guards servers without sign-in against web pages. Here every request
		// needs a bearer token, and a proxy on the same host sends its own Host header.
		DisableLocalhostProtection: true,
	})
	return s
}

type callerKey struct{}

func callerFrom(ctx context.Context) core.ToolCaller {
	caller, _ := ctx.Value(callerKey{}).(core.ToolCaller)
	return caller
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	caller, err := s.identify(r)
	switch {
	case errors.Is(err, domain.ErrForbidden):
		http.Error(w, "this needs a run's token, or an API token with the agent or admin scope", http.StatusForbidden)
		return
	case errors.Is(err, domain.ErrNotFound):
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "a valid bearer token is required", http.StatusUnauthorized)
		return
	case err != nil:
		s.Log.Error("can't check who is calling /mcp", "error", err)
		http.Error(w, "something went wrong", http.StatusInternalServerError)
		return
	}
	s.stream.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), callerKey{}, caller)))
}

// identify works out who is calling. ErrNotFound means nobody known, ErrForbidden
// someone who may not be here.
func (s *server) identify(r *http.Request) (core.ToolCaller, error) {
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	token = strings.TrimSpace(token)
	if strings.EqualFold(scheme, "Bearer") && strings.HasPrefix(token, runTokenPrefix) {
		hash := id.Hash(token)
		run, err := s.Store.RunByTokenHash(r.Context(), hash)
		if err != nil {
			return core.ToolCaller{}, err
		}
		return core.ToolCaller{Actor: domain.AgentActor(run.ID), IncidentID: run.IncidentID, RunID: run.ID, TokenHash: hash, Mode: run.Mode}, nil
	}
	p := auth.From(r.Context())
	if p == nil {
		return core.ToolCaller{}, domain.ErrNotFound
	}
	// A browser session is refused, so no web page can use a signed-in person's cookie here.
	if p.Token == nil || p.Token.Scope != domain.ScopeAgent && p.Token.Scope != domain.ScopeAdmin {
		return core.ToolCaller{}, domain.ErrForbidden
	}
	return core.ToolCaller{Actor: p.Actor()}, nil
}

// forCaller makes the server for one request. It holds no tools itself: listing and
// calling go straight to the registry, which knows what this caller may use.
func (s *server) forCaller(caller core.ToolCaller) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: "firstline", Title: "Firstline", Version: s.Version}, &mcp.ServerOptions{
		Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}},
	})
	srv.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (_ mcp.Result, err error) {
			// The SDK calls this outside the HTTP server's own protection.
			defer func() {
				if r := recover(); r != nil {
					s.Log.Error("a request to /mcp panicked", "method", method, "panic", r, "stack", string(debug.Stack()))
					err = errors.New("something went wrong in Firstline")
				}
			}()
			switch params := req.GetParams().(type) {
			case *mcp.ListToolsParams:
				return s.list(ctx, caller)
			case *mcp.CallToolParamsRaw:
				return s.call(ctx, caller, params), nil
			default:
				return next(ctx, method, req)
			}
		}
	})
	return srv
}

func (s *server) list(ctx context.Context, caller core.ToolCaller) (mcp.Result, error) {
	specs, err := s.Tools.List(ctx, caller)
	if err != nil {
		s.Log.Error("can't list tools", "error", err)
		return nil, errors.New("Firstline can't list its tools right now") //nolint:staticcheck // the model reads this sentence
	}
	out := &mcp.ListToolsResult{Tools: make([]*mcp.Tool, 0, len(specs)), Cacheable: mcp.Cacheable{CacheScope: "private"}}
	for _, spec := range specs {
		out.Tools = append(out.Tools, &mcp.Tool{Name: spec.Name, Description: spec.Description, InputSchema: spec.Schema})
	}
	return out, nil
}

func (s *server) call(ctx context.Context, caller core.ToolCaller, params *mcp.CallToolParamsRaw) *mcp.CallToolResult {
	out, err := s.Tools.Invoke(ctx, caller, params.Name, params.Arguments)
	if err != nil {
		return textResult(s.explain(err), true)
	}
	text := out.Output
	if out.Untrusted {
		text = redact.Untrusted("tool "+params.Name, text)
		if out.Status == domain.CallFailed {
			text = out.Ran.FailureNotice() + "\n" + text
		}
	}
	return textResult(text, out.IsError)
}

func textResult(text string, isError bool) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}, IsError: isError}
}

// explain turns an error into something the model can act on, and keeps the rest in the log.
func (s *server) explain(err error) string {
	var invalid *domain.InvalidError
	var conflict *domain.ConflictError
	switch {
	case errors.As(err, &invalid):
		return "This wasn't run: " + invalid.Error()
	case errors.As(err, &conflict): // It can quote what somebody else wrote.
		return "This wasn't run.\n" + redact.Untrusted("reason", conflict.Error())
	case errors.Is(err, domain.ErrNotFound):
		return "This wasn't run: what it's about doesn't exist."
	case errors.Is(err, domain.ErrForbidden):
		return "This wasn't run: you aren't allowed to use Firstline's tools any more. End your turn."
	}
	s.Log.Error("a tool call failed", "error", err)
	return "Something went wrong in Firstline. If this was an action, check whether it happened before trying again."
}
