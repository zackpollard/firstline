// Package incident owns the incident timeline, public updates and maintenance windows.
package incident

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
)

type Deps struct {
	Store        *store.Store
	Publisher    core.Publisher
	Projector    core.Projector
	Settings     core.SettingsReader
	Clock        clock.Clock
	Log          *slog.Logger
	AllowedHosts []string
}

type Service struct{ d Deps }

func New(d Deps) *Service { return &Service{d: d} }

var _ core.Incidents = (*Service)(nil)

// Prepare changes in memory. A nested Tx has no savepoint, so a version
// retry must happen before writing links, notes, updates or events.
type change struct {
	domain.Incident
	by                  domain.Actor
	now                 time.Time
	event               string
	entries             []pendingEntry
	join, clear, forget []string
	update              *domain.Update
	editUpdate          bool
}

type pendingEntry struct {
	*domain.TimelineEntry
	data map[string]any
}

func (s *Service) change(ctx context.Context, by domain.Actor, id string, version int64, prepare func(context.Context, *change) error) (*domain.Incident, error) {
	var result *domain.Incident
	err := s.d.Store.Tx(ctx, func(ctx context.Context) error {
		for range 4 {
			i, err := s.d.Store.Incident(ctx, id)
			if err != nil {
				return err
			}
			if version != 0 && version != i.Version {
				return domain.ErrConflict
			}
			c := &change{Incident: i, by: by, now: s.d.Clock.Now(), event: core.EventIncidentUpdated}
			if err := prepare(ctx, c); err != nil {
				return err
			}
			result = &c.Incident
			if len(c.entries) == 0 && c.update == nil {
				return nil
			}
			err = s.d.Store.UpdateIncident(ctx, result)
			if version == 0 && errors.Is(err, domain.ErrConflict) {
				continue
			}
			if err != nil {
				return err
			}
			return s.finish(ctx, c)
		}
		return domain.ErrConflict
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *Service) finish(ctx context.Context, c *change) error {
	if err := s.saveChecks(ctx, c); err != nil {
		return err
	}
	if err := s.d.Publisher.Publish(ctx, c.event, c.ID, c.ID, map[string]any{"version": c.Version, "status": c.Status}); err != nil {
		return err
	}
	if c.update != nil {
		if err := s.saveUpdate(ctx, c); err != nil {
			return err
		}
	}
	for _, pending := range c.entries {
		e := pending.TimelineEntry
		if pending.data != nil {
			data, err := json.Marshal(pending.data)
			if err != nil {
				return err
			}
			e.Data = data
		}
		e.IncidentID = c.ID
		if err := s.d.Store.AppendTimeline(ctx, e); err != nil {
			return err
		}
		if err := s.d.Publisher.Publish(ctx, core.EventTimelineAppended, c.ID, e.ID, map[string]any{"seq": e.Seq, "kind": e.Kind}); err != nil {
			return err
		}
	}
	ids := make([]string, 0, len(c.Components))
	for _, ic := range c.Components {
		ids = append(ids, ic.ComponentID)
	}
	if len(ids) == 0 {
		return nil
	}
	return s.d.Projector.Recompute(ctx, ids...)
}

func (c *change) record(kind domain.TimelineKind, title, body string, data map[string]any) {
	e := &domain.TimelineEntry{Kind: kind, Actor: c.by, Title: title, Body: body}
	c.entries = append(c.entries, pendingEntry{e, data})
}

func transition(from, to any) map[string]any { return map[string]any{"from": from, "to": to} }

func (s *Service) Note(ctx context.Context, by domain.Actor, id string, n core.TimelineNote) (*domain.TimelineEntry, error) {
	e := &domain.TimelineEntry{Kind: n.Kind, Title: n.Title, Body: n.Body, Actor: by}
	_, err := s.change(ctx, by, id, 0, func(_ context.Context, c *change) error {
		c.entries = append(c.entries, pendingEntry{e, n.Data})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return e, nil
}
