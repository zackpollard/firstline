// Package tools is the only way anything is done on behalf of the responder: one
// registry of tools, one path that checks, decides, records and runs a call, and the
// approvals people give.
package tools

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/githubapp"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/responder/engines"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/web"
)

type Deps struct {
	Pages           *web.Reader
	SecretSpellings func(context.Context) (redact.Exact, error)
	Searchers       map[string]engines.Searcher

	Requests     *requests.Service
	Box          *secretbox.Box
	PublicURL    *url.URL
	OwnPages     []*url.URL // where Firstline answers, and where its status page is published
	Store        *store.Store
	Publisher    core.Publisher
	Policy       core.Policy
	Runners      core.Runners
	External     core.ToolSource
	Repositories core.Repositories
	Incidents    core.Incidents
	Pager        core.Pager
	Conversation core.Conversation
	Settings     core.SettingsReader
	Clock        clock.Clock
	Log          *slog.Logger
}

type Service struct {
	appTokens githubapp.Cache
	actions   *http.Client
	downloads *http.Client
	Deps
	platform []platformTool
}

var (
	_ core.Tools  = (*Service)(nil)
	_ core.Ticker = (*Service)(nil)
)

func New(d Deps) *Service {
	s := &Service{Deps: d, actions: outbound.Client(outbound.Options{NoRedirects: true}), downloads: outbound.Client(outbound.Options{PublicOnly: true, NoRedirects: true})}
	s.platform = s.platformTools()
	return s
}

// List returns the tools a caller may see, in an order that doesn't change between
// calls, so a model's prompt cache stays useful.
func (s *Service) List(ctx context.Context, caller core.ToolCaller) ([]domain.ToolSpec, error) {
	found, err := s.all(ctx, caller.RunID)
	if err != nil {
		return nil, err
	}
	specs := make([]domain.ToolSpec, 0, len(found))
	for _, t := range found {
		if (t.spec.Name == "update_my_runbook" || t.spec.Name == "withdraw_question") && caller.Actor.Kind != domain.ActorAgent {
			continue
		}
		if t.spec.Name == "record_change" && !canRecordChange(caller) {
			continue
		}
		if t.spec.Name == clearCheck && !clearsChecks(caller) {
			continue
		}
		if t.keys && !searchesKeys(caller) {
			continue
		}
		if t.spec.Name == domain.SuggestRule && !suggestsRules(caller) {
			continue
		}
		spec, err := t.shown(caller)
		if err != nil {
			s.Log.Warn("a tool is left out because its schema doesn't work", "tool", t.spec.Name, "error", err)
			continue
		}
		specs = append(specs, spec)
	}
	return specs, nil
}
