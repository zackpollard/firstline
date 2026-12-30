package api

import (
	"context"
	"net/http"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/ingest/sources"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/monitor/importers"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/publish/targets"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
)

// Integrations is what plugins add to each family that they can add to. The console's own files
// have those that are built in.
type Integrations struct {
	Sources   []integration.Provider `json:"sources"`
	Channels  []integration.Provider `json:"channels"`
	Stores    []integration.Provider `json:"stores"`
	Targets   []integration.Provider `json:"targets"`
	Importers []integration.Provider `json:"importers"`
}

func (a *API) registerIntegrations() {
	handle(a, domain.RoleViewer, tagAdmin, http.MethodGet, "/integrations", "listIntegrations", "The integrations that plugins add. What they say about themselves is text from outside", func(ctx context.Context, _ *None) (Integrations, error) {
		if err := a.followPlugins(ctx); err != nil {
			return Integrations{}, err
		}
		return Integrations{
			Sources: added(&sources.Providers), Channels: added(&channels.Providers), Stores: added(&secretstores.Providers),
			Targets: added(&targets.Providers), Importers: added(&importers.Providers),
		}, nil
	})
}

func added[T any](r *integration.Registry[T]) []integration.Provider {
	out := []integration.Provider{}
	for _, e := range r.Added() {
		out = append(out, e.Public())
	}
	return out
}
