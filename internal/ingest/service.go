// Package ingest translates source notifications into alerts and check state.
package ingest

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/ingest/sources"
	"github.com/zackpollard/firstline/internal/store"
)

type Deps struct {
	Store     *store.Store
	Publisher core.Publisher
	Projector core.Projector
	Settings  core.SettingsReader
	Clock     clock.Clock
	Log       *slog.Logger
	PublicURL *url.URL
}

type Service struct{ Deps }

var _ core.SignalSink = (*Service)(nil)

func New(d Deps) *Service { return &Service{d} }

func (s *Service) EnsureBuiltin(ctx context.Context) error { return s.Store.EnsureBuiltinSource(ctx) }

func validateName(src domain.Source) error {
	if strings.TrimSpace(src.Name) == "" {
		return domain.Invalid("name", "is required")
	}
	return nil
}

func validateSource(src domain.Source) error {
	if err := validateName(src); err != nil {
		return err
	}
	if len(src.Config) == 0 {
		src.Config = json.RawMessage(`{}`) // as the store writes it
	}
	if !json.Valid(src.Config) || !strings.HasPrefix(strings.TrimSpace(string(src.Config)), "{") {
		return domain.Invalid("config", "must be a JSON object")
	}
	e, ok := sources.Providers.Lookup(string(src.Kind))
	if !ok {
		return domain.UnknownKind("alert source", string(src.Kind), sources.Providers.Kinds())
	}
	if e.Provider.Validate != nil {
		return e.Provider.Validate(src.Config)
	}
	return nil
}

func (s *Service) Create(ctx context.Context, by domain.Actor, kind domain.SourceKind, name string, config json.RawMessage) (*domain.Source, string, error) {
	token := id.Token("fli_")
	src := domain.Source{Kind: kind, Name: name, Config: config, Enabled: true, TokenHint: id.Hint(token)}
	if err := validateSource(src); err != nil {
		return nil, "", err
	}
	err := s.Store.Tx(ctx, func(ctx context.Context) error {
		if err := s.Store.CreateSource(ctx, &src, id.Hash(token)); err != nil {
			return err
		}
		return s.Store.AppendAudit(ctx, by, "source.create", "source", src.ID, src.Name, nil)
	})
	if err != nil {
		return nil, "", err
	}
	return &src, s.PublicURL.JoinPath("ingest", token).String(), nil
}

func (s *Service) edit(ctx context.Context, by domain.Actor, sourceID, action string, fn func(context.Context, *domain.Source) error) error {
	return s.Store.Tx(ctx, func(ctx context.Context) error {
		lock := s.Store.LockSource
		if action == "delete" {
			lock = s.Store.LockSourceToDelete
		}
		src, err := lock(ctx, sourceID)
		if err != nil {
			return err
		}
		if src.Kind == domain.SourceBuiltin {
			return domain.ErrForbidden
		}
		if src.Managed {
			return domain.ErrManaged
		}
		if err := fn(ctx, &src); err != nil {
			return err
		}
		return s.Store.AppendAudit(ctx, by, "source."+action, "source", sourceID, src.Name, nil)
	})
}

func (s *Service) Update(ctx context.Context, by domain.Actor, sourceID string, name *string, config json.RawMessage, enabled *bool) (*domain.Source, error) {
	var result *domain.Source
	err := s.edit(ctx, by, sourceID, "update", func(ctx context.Context, src *domain.Source) error {
		if name != nil {
			src.Name = *name
		}
		if len(config) > 0 {
			src.Config = config
		}
		check := validateSource
		if _, known := sources.Providers.Lookup(string(src.Kind)); !known && len(config) == 0 {
			// One from another version can still be renamed and switched off.
			check = validateName
		}
		if err := check(*src); err != nil {
			return err
		}
		disable := enabled != nil && !*enabled && src.Enabled
		if enabled != nil {
			src.Enabled = *enabled
		}
		if err := s.Store.UpdateSource(ctx, src); err != nil {
			return err
		}
		result = src
		if disable {
			return s.retire(ctx, sourceID, false)
		}
		return nil
	})
	return result, err
}

func (s *Service) Rotate(ctx context.Context, by domain.Actor, sourceID string) (string, error) {
	token := id.Token("fli_")
	err := s.edit(ctx, by, sourceID, "rotate", func(ctx context.Context, src *domain.Source) error {
		return s.Store.RotateSourceToken(ctx, src.ID, id.Hash(token), id.Hint(token))
	})
	if err != nil {
		return "", err
	}
	return s.PublicURL.JoinPath("ingest", token).String(), nil
}

func (s *Service) Delete(ctx context.Context, by domain.Actor, sourceID string) error {
	return s.edit(ctx, by, sourceID, "delete", func(ctx context.Context, src *domain.Source) error {
		return s.retire(ctx, src.ID, true)
	})
}

func (s *Service) retire(ctx context.Context, sourceID string, remove bool) error {
	checks, err := s.Store.LockSourceChecks(ctx, sourceID)
	if err != nil {
		return err
	}
	if remove {
		if err := s.Store.DeleteSource(ctx, sourceID); err != nil {
			return err
		}
	}
	for _, c := range checks {
		if !remove {
			if err := s.Store.MarkCheckUnknown(ctx, c.ID, s.Clock.Now()); err != nil {
				return err
			}
		}
		if err := s.changed(ctx, c); err != nil {
			return err
		}
	}
	return s.Projector.Recompute(ctx)
}

func (s *Service) changed(ctx context.Context, c domain.Check) error {
	var incident string
	if c.IncidentID != nil {
		incident = *c.IncidentID
	}
	return s.Publisher.Publish(ctx, core.EventCheckChanged, incident, c.ID, nil)
}

func (s *Service) touch(ctx context.Context, src domain.Source) error {
	now := s.Clock.Now()
	if src.LastSeenAt != nil && now.Sub(*src.LastSeenAt) < 10*time.Second {
		return nil
	}
	if err := s.Store.TouchSource(ctx, src.ID, now); err != nil {
		return err
	}
	if src.LastSeenAt == nil {
		return s.Publisher.Publish(ctx, core.EventSettingsChanged, "", src.ID, nil)
	}
	return nil
}
