// Package statuspage serves the public status page: HTML, feeds, status.json, and
// the same pages as static files.
//
// Nothing here hands a domain type to a template or to JSON. Builders copy the
// fields outsiders may see into the view types in views.go, so a new internal field
// can't appear in public by itself.
package statuspage

import (
	"context"
	"log/slog"
	"net/url"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
)

type Deps struct {
	Store  *store.Store
	Uptime interface {
		Uptime(ctx context.Context, days int, componentIDs ...string) ([]domain.Uptime, error)
	}
	Settings core.SettingsReader
	Clock    clock.Clock
	Log      *slog.Logger
	// BaseURL is where Firstline serves the page.
	BaseURL *url.URL
	// PublishedURL is the copy that visitors use instead, if there is one. Feeds and other
	// absolute links lead there.
	PublishedURL *url.URL
	// SubscribeEnabled says whether /subscribe works. Nil means it doesn't.
	SubscribeEnabled func(ctx context.Context) bool
}

type Service struct {
	Deps
	cache *cache
}

var _ core.SnapshotRenderer = (*Service)(nil)

func New(d Deps) *Service { return &Service{Deps: d, cache: newCache(d.Clock, d.Log)} }

// base is what every page of one request is built from.
type base struct {
	location
	settings domain.StatusPageSettings
	site     site
	now      time.Time
	zone     *time.Location
	// byID holds every component, internal ones too, because that's how
	// domain.PublicTitle tells them apart. Only public ones are in listed.
	byID   map[string]domain.Component
	listed []domain.Component
	// needs maps every component to what it directly depends on.
	needs map[string][]string
}

func (s *Service) base(ctx context.Context) (base, error) {
	settings, err := s.Settings.Settings(ctx)
	if err != nil {
		return base{}, err
	}
	components, err := s.Store.Components(ctx)
	if err != nil {
		return base{}, err
	}
	b := base{
		location: live, settings: settings.StatusPage, now: s.Clock.Now(),
		zone: time.UTC, byID: make(map[string]domain.Component, len(components)), needs: make(map[string][]string, len(components)),
	}
	if zone, err := time.LoadLocation(b.settings.Timezone); err == nil {
		b.zone = zone
	}
	for _, c := range components {
		b.byID[c.ID], b.needs[c.ID] = c, c.DependsOn
		if c.Public {
			b.listed = append(b.listed, c)
		}
	}
	canSubscribe := b.settings.Subscriptions && s.SubscribeEnabled != nil && s.SubscribeEnabled(ctx)
	b.site = newSite(b.settings, canSubscribe)
	return b, nil
}
