package auth

import (
	"context"
	"log/slog"
	"net/http"
	"sync"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/config"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/store"
)

type Deps struct {
	Store   *store.Store
	Config  *config.Config
	Secrets core.Secrets
	Clock   clock.Clock
	Log     *slog.Logger
}

type Service struct {
	deps      Deps
	store     *store.Store
	limit     loginLimit
	client    *http.Client
	discovery sync.Mutex
	provider  *provider
}

func New(d Deps) *Service {
	return &Service{deps: d, store: d.Store, client: outbound.Client(outbound.Options{})}
}

// An explicit actor comes from the caller. If this is an HTTP request, it
// must also agree with the authenticated person, even for admin tokens.
func isPerson(ctx context.Context, userID string) bool {
	p := From(ctx)
	return userID != "" && (p == nil || p.Token == nil && p.User != nil && p.User.ID == userID)
}

func (s *Service) authorize(ctx context.Context, by domain.Actor, self string) error {
	// The command line acts as the system. Every request has a principal, if only nobody.
	if by.Kind == domain.ActorSystem && ctx.Value(principalKey{}) == nil {
		return nil
	}
	if by.Kind != domain.ActorUser || !isPerson(ctx, by.ID) {
		return domain.ErrForbidden
	}
	u, err := s.store.User(ctx, by.ID)
	if err != nil {
		return err
	}
	if u.Disabled || (u.ID != self && u.Role != domain.RoleAdmin) {
		return domain.ErrForbidden
	}
	return nil
}

func (s *Service) adminTx(ctx context.Context, by domain.Actor, fn func(context.Context) error) error {
	return s.store.AuthTx(ctx, func(ctx context.Context) error {
		if err := s.authorize(ctx, by, ""); err != nil {
			return err
		}
		return fn(ctx)
	})
}
