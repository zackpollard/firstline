// Package anthropic drives the responder through the Anthropic API, with a tool
// loop of its own over the same tools and policy as Claude Code.
package anthropic

import (
	"context"
	"log/slog"
	"sync"

	sdk "github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/responder"
	"github.com/zackpollard/firstline/internal/responder/internal/models"
	"github.com/zackpollard/firstline/internal/store"
)

type Config struct {
	Store   *store.Store
	Tools   core.Tools
	Secrets core.Secrets
	Log     *slog.Logger
	BaseURL string // empty uses Anthropic's
}

type Engine struct {
	c     Config
	clock clock.Clock

	refusal responder.Refusal
	mu      sync.Mutex
	key     string // the one the refusal is about
}

var _ responder.Engine = (*Engine)(nil)

func New(c Config) *Engine { return &Engine{c: c, clock: clock.System} }

func (e *Engine) Name() string { return "anthropic" }

func (e *Engine) Status(ctx context.Context) core.EngineStatus {
	st := core.EngineStatus{Name: e.Name(), Title: "The Anthropic API", Installed: true, Models: []string{"sonnet", "opus", "haiku", "fable"}}
	key, err := e.apiKey(ctx)
	if err != nil {
		e.c.Log.Error("can't read the Anthropic API key", "error", err)
		st.Problem = "The stored API key can't be read."
		return st
	}
	if key != "" {
		st.SignedIn, st.SignInMethod = true, "api_key"
		st.Problem = e.refusal.Problem(e.clock.Now())
	}
	return st
}

// apiKey reads the key. A new one clears what was learnt about the old one.
func (e *Engine) apiKey(ctx context.Context) (string, error) {
	key, err := e.c.Secrets.Secret(ctx, core.SecretAnthropicAPIKey)
	if err != nil {
		return "", err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if key != e.key {
		e.key = key
		e.refusal.Forget()
	}
	return key, nil
}

func (e *Engine) client(key string) sdk.Client {
	// Nothing comes from the environment: the key is the operator's stored secret.
	opts := []option.RequestOption{option.WithoutEnvironmentDefaults(), option.WithAPIKey(key)}
	if e.c.BaseURL != "" {
		opts = append(opts, option.WithBaseURL(e.c.BaseURL))
	}
	return sdk.NewClient(opts...)
}

func (e *Engine) Turn(ctx context.Context, s responder.Session, inbox <-chan domain.Message, sink responder.Sink) (responder.TurnResult, error) {
	key, err := e.apiKey(ctx)
	if err != nil {
		return responder.TurnResult{SessionID: s.SessionID}, err
	}
	if key == "" {
		return responder.TurnResult{SessionID: s.SessionID}, responder.Failed(responder.FailureSignedOut, "There's no Anthropic API key.")
	}
	c := &conversation{e: e, client: e.client(key), model: models.ID(s.Model), system: s.SystemPrompt, sink: sink, res: responder.TurnResult{SessionID: s.SessionID}}
	if s.MCPURL != "" {
		if err := c.load(ctx, s); err != nil {
			return c.res, err
		}
	}
	err = c.run(ctx, inbox)
	if ctx.Err() == nil {
		e.refusal.Learn(err, e.clock.Now(), e.clock.Now())
	}
	return c.res, err
}
