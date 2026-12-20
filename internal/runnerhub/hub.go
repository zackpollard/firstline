// Package runnerhub accepts authenticated, outbound runner connections.
package runnerhub

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/runnerproto"
	"github.com/zackpollard/firstline/internal/store"
)

type Deps struct {
	Store      *store.Store
	Publisher  core.Publisher
	Subscriber core.Subscriber
	Secrets    core.Secrets
	Clock      clock.Clock
	Log        *slog.Logger
	ReplicaID  string
}

type Hub struct {
	d           Deps
	mu          sync.Mutex
	connections map[string]*connection
}

var _ core.Runners = (*Hub)(nil)

func New(d Deps) *Hub { return &Hub{d: d, connections: make(map[string]*connection)} }

func (h *Hub) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /runner/enroll", h.enroll)
	mux.HandleFunc("GET /runner/ws", h.connect)
	return mux
}

func (h *Hub) key(ctx context.Context) (ed25519.PrivateKey, error) {
	value, err := h.d.Secrets.Ensure(ctx, core.SecretRunnerSigningKey, func() (string, error) {
		_, private, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return "", err
		}
		return base64.StdEncoding.EncodeToString(private.Seed()), nil
	})
	if err != nil {
		return nil, err
	}
	seed, err := base64.StdEncoding.DecodeString(value)
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("invalid runner signing key")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

func (h *Hub) CreateToken(ctx context.Context, by domain.Actor, name string, labels map[string]string, ttl time.Duration) (*domain.RunnerToken, string, error) {
	if !runnerproto.ValidID(name) {
		return nil, "", domain.Invalid("name", "use a short host name starting with a letter or digit")
	}
	if ttl <= 0 {
		return nil, "", domain.Invalid("ttl", "must be positive")
	}
	token := id.Token("flr_")
	t := &domain.RunnerToken{Name: name, Labels: labels, TokenHash: id.Hash(token), CreatedBy: by.ID, ExpiresAt: h.d.Clock.Now().Add(ttl).Truncate(time.Millisecond)}
	err := h.d.Store.Tx(ctx, func(ctx context.Context) error {
		if err := h.d.Store.InsertRunnerToken(ctx, t); err != nil {
			return err
		}
		return h.d.Store.AppendAudit(ctx, by, "runner.token", "runner_token", t.ID, nil)
	})
	if err != nil {
		return nil, "", err
	}
	return t, token, nil
}

func (h *Hub) List(ctx context.Context) ([]domain.Runner, error) {
	now := h.d.Clock.Now()
	replicas, err := h.d.Store.LiveReplicas(ctx, now.Add(-30*time.Second))
	if err != nil {
		return nil, err
	}
	rows, err := h.d.Store.Runners(ctx)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		r := &rows[i]
		r.Online = r.RevokedAt == nil && r.ReplicaID != nil && r.LastSeenAt != nil && !r.LastSeenAt.Before(now.Add(-time.Minute)) && slices.Contains(replicas, *r.ReplicaID)
	}
	return rows, nil
}

func (h *Hub) changed(ctx context.Context, runnerID string) error {
	return h.d.Publisher.Publish(ctx, core.EventRunnerChanged, "", runnerID, nil)
}

func (h *Hub) Revoke(ctx context.Context, by domain.Actor, runnerID string) error {
	return h.remove(ctx, by, runnerID, "runner.revoke", h.d.Store.RevokeRunner)
}

func (h *Hub) Delete(ctx context.Context, by domain.Actor, runnerID string) error {
	return h.remove(ctx, by, runnerID, "runner.delete", h.d.Store.DeleteRunner)
}

func (h *Hub) remove(ctx context.Context, by domain.Actor, runnerID, action string, apply func(context.Context, string) error) error {
	return h.d.Store.Tx(ctx, func(ctx context.Context) error {
		if err := apply(ctx, runnerID); err != nil {
			return err
		}
		if err := h.d.Store.AppendAudit(ctx, by, action, "runner", runnerID, nil); err != nil {
			return err
		}
		h.d.Store.AfterCommit(ctx, func() {
			h.mu.Lock()
			c := h.connections[runnerID]
			h.mu.Unlock()
			if c != nil {
				c.cancel()
			}
		})
		return h.changed(ctx, runnerID)
	})
}
