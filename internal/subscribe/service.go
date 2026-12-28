package subscribe

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
)

type Deps struct {
	Store    *store.Store
	Settings core.SettingsReader
	Mailer   core.Mailer
	Box      *secretbox.Box
	Clock    clock.Clock
	Log      *slog.Logger
	// StatusURL is where Firstline answers subscribers.
	StatusURL *url.URL
	// PublishedURL is the copy of the status page that visitors use, if there is one.
	PublishedURL *url.URL
	// Client names whoever sent a request, whatever proxies it came through.
	Client func(*http.Request) string
}

type Service struct {
	Deps
	client  *http.Client
	workers chan struct{}
	sending sync.WaitGroup
}

var _ core.Ticker = (*Service)(nil)

func New(d Deps) *Service {
	if d.Log == nil {
		d.Log = slog.Default()
	}
	return &Service{Deps: d, client: outbound.Client(outbound.Options{NoRedirects: true}), workers: make(chan struct{}, 8)}
}

func (*Service) Name() string { return "subscribers" }
func (*Service) Wakes() []string {
	return []string{core.EventIncidentOpened, core.EventIncidentUpdated, core.EventIncidentResolved, core.EventIncidentMerged, core.EventIncidentReopened, core.EventUpdatePosted, core.EventMaintenance}
}

// Wait returns once every message being sent has its result written down. Call it when
// Tick won't run again.
func (s *Service) Wait() { s.sending.Wait() }

func (s *Service) List(ctx context.Context) ([]domain.Subscription, error) {
	return s.Store.Subscriptions(ctx)
}

func (s *Service) Delete(ctx context.Context, by domain.Actor, key string) error {
	return s.Store.Tx(ctx, func(ctx context.Context) error {
		if err := s.Store.DeleteSubscription(ctx, key); err != nil {
			return err
		}
		return s.Store.AppendAudit(ctx, by, "subscription.delete", "subscription", key, "", nil)
	})
}

const maxTarget = 8192

func validURL(raw string) bool {
	if len(raw) > maxTarget || strings.ContainsAny(raw, " \t\r\n#\\") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if u.Port() != "" {
		p, err := strconv.Atoi(u.Port())
		return err == nil && p > 0 && p <= 65535
	}
	return true
}

func (s *Service) AddWebhook(ctx context.Context, by domain.Actor, raw string, components []string, internal bool) (*domain.Subscription, string, error) {
	if !validURL(raw) {
		return nil, "", domain.Invalid("url", "Use an HTTP or HTTPS address of at most 8192 bytes without credentials or a fragment")
	}
	now := s.Clock.Now()
	secret := id.Token("whsec_")
	sub := domain.Subscription{
		ID:          id.New("sub"),
		Kind:        domain.SubscribeWebhook,
		Target:      raw,
		TokenHash:   id.Hash(secret),
		Components:  components,
		Internal:    internal,
		CreatedAt:   now,
		ConfirmedAt: &now,
	}
	sub.SecretEnc = s.Box.Seal(sub.ID, secret)
	err := s.Store.Tx(ctx, func(ctx context.Context) error {
		if err := s.validateComponents(ctx, components, internal); err != nil {
			return err
		}
		ok, err := s.Store.CreateSubscription(ctx, sub)
		if err != nil {
			return err
		}
		if !ok {
			return domain.Conflict("A webhook already sends updates to this address.")
		}
		return s.Store.AppendAudit(ctx, by, "subscription.create", "subscription", sub.ID, "", nil)
	})
	if err != nil {
		return nil, "", err
	}
	return &sub, secret, nil
}

func (s *Service) validateComponents(ctx context.Context, ids []string, internal bool) error {
	for _, key := range ids {
		c, err := s.Store.Component(ctx, key)
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			return err
		}
		if err != nil || (!internal && !c.Public) {
			return domain.Invalid("components", "Unknown component")
		}
	}
	return nil
}

// The links can be regenerated for retries without persisting a bearer token.
func (s *Service) token(sub string, confirmed bool) string {
	purpose := "confirm"
	if confirmed {
		purpose = "unsubscribe"
	}
	mac := hmac.New(sha256.New, s.Box.Derive("subscriptions/"+purpose))
	mac.Write([]byte(sub))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
