// Package paging brings a human into an incident and keeps trying until someone responds.
package paging

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/limit"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
)

type Deps struct {
	ChatReader     bool
	Store          *store.Store
	Publisher      core.Publisher
	Incidents      core.Incidents
	Conversation   core.Conversation
	Settings       core.SettingsReader
	Secrets        core.Secrets
	Box            *secretbox.Box
	Mailer         core.Mailer
	Clock          clock.Clock
	Log            *slog.Logger
	PublicURL      *url.URL
	OutboundAllow  []string
	ResponderReady func(context.Context) bool
	// Client names who sent a request, for limits on guessing.
	Client func(*http.Request) string
}

type Service struct {
	pace                  channels.Pacer
	d                     Deps
	admin, public         *http.Client
	pollAdmin, pollPublic *http.Client
	cancelling            atomic.Bool
	polls                 pace
	working               sync.WaitGroup // providers being called, beside or after the tick
	// patience is how long a tick waits for providers before leaving them to finish.
	patience time.Duration
	// asked counts what apps try, by the minute. By the hour, moved counts their new addresses, and
	// warned the tries to tell somebody that a sign-in ends.
	asked, moved, warned limit.Counter
}

var (
	_ core.Pager  = (*Service)(nil)
	_ core.Ticker = (*Service)(nil)
)

func New(d Deps) *Service {
	if d.Log == nil {
		d.Log = slog.Default()
	}
	return &Service{d: d, pollAdmin: outbound.Client(outbound.Options{Timeout: 60 * time.Second}), pollPublic: outbound.Client(outbound.Options{Timeout: 60 * time.Second, PublicOnly: true, Allow: d.OutboundAllow}), patience: 2 * time.Second, asked: limit.Counter{Every: time.Minute}, moved: limit.Counter{Every: time.Hour}, warned: limit.Counter{Every: time.Hour}, admin: outbound.Client(outbound.Options{Timeout: 10 * time.Second}),
		public: outbound.Client(outbound.Options{Timeout: 10 * time.Second, PublicOnly: true, Allow: d.OutboundAllow})}
}

func (s *Service) Name() string { return "paging" }
func (s *Service) Wakes() []string {
	return []string{core.EventIncidentOpened, core.EventIncidentUpdated, core.EventIncidentResolved, core.EventIncidentMerged, core.EventIncidentReopened, core.EventPageChanged, core.EventRunChanged, core.EventSettingsChanged, core.EventComponentsChanged, core.EventQuestionChanged, core.EventToolCallChanged}
}

// Wait returns once every message being sent has its result written down. Call it when
// Tick won't run again.
func (s *Service) Wait() { s.working.Wait() }

func (s *Service) Failing(ctx context.Context) (bool, error) { return s.d.Store.PagingFailing(ctx) }
func (s *Service) changed(ctx context.Context, p domain.Page) error {
	return s.d.Publisher.Publish(ctx, core.EventPageChanged, p.IncidentID, p.ID, map[string]any{"status": p.Status})
}

func (s *Service) note(ctx context.Context, by domain.Actor, p domain.Page, title, body string) error {
	_, err := s.d.Incidents.Note(ctx, by, p.IncidentID, core.TimelineNote{Kind: domain.TimelinePage, Title: title, Body: body, Data: map[string]any{"pageId": p.ID}})
	return err
}

func earlier(a, b time.Time) time.Time {
	if a.IsZero() || !b.IsZero() && b.Before(a) {
		return b
	}
	return a
}
