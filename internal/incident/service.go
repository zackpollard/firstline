// Package incident owns the incident timeline, public updates and maintenance windows.
package incident

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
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

type Service struct {
	d Deps
	// OnMerge hands work to the responder and pager under the merge locks.
	// What it returns runs once the keeper has everything.
	OnMerge    func(context.Context, domain.Incident, domain.Incident, string) (func(context.Context) error, error)
	OnSeparate func(context.Context, domain.Incident, domain.Incident) error
}

func New(d Deps) *Service { return &Service{d: d} }

var _ core.Incidents = (*Service)(nil)

// change is one method's work on an incident. Methods only fill it in: nothing is
// written until the incident's row is saved, because there is no way back from a
// half-written change inside a caller's transaction.
type change struct {
	domain.Incident
	by                  domain.Actor
	now                 time.Time
	event               string
	checks              []domain.Check // only from changeWithChecks and Open
	entries             []pendingEntry
	corrections         []correction
	join, clear, forget []string
	update              *domain.Update
	editUpdate          bool
}

type pendingEntry struct {
	*domain.TimelineEntry
	data map[string]any
}

// change holds the incident, lets prepare decide what to do with it, and writes that.
// With a version, it's ErrConflict if the incident moved on since.
func (s *Service) change(ctx context.Context, by domain.Actor, id string, version int64, prepare func(context.Context, *change) error) (*domain.Incident, error) {
	c := &change{by: by, event: core.EventIncidentUpdated}
	err := s.d.Store.Tx(ctx, func(ctx context.Context) (err error) {
		if c.Incident, err = s.d.Store.IncidentForChange(ctx, id); err != nil {
			return err
		}
		if err := c.CheckMerged(); err != nil {
			return err
		}
		if version != 0 && version != c.Version {
			return domain.Conflict("the incident changed in the meantime")
		}
		c.now = s.d.Clock.Now()
		title := c.Title
		if err := prepare(ctx, c); err != nil {
			return err
		}
		if len(c.entries) == 0 && c.update == nil && c.Title == title {
			return nil
		}
		if err := s.d.Store.UpdateIncident(ctx, &c.Incident); err != nil {
			return err
		}
		return s.finish(ctx, c)
	})
	if err != nil {
		return nil, err
	}
	return &c.Incident, nil
}

var errChecksJoined = domain.Conflict("checks keep joining the incident; try again")

// changeWithChecks is change for decisions that rest on the state of checks: those
// attached to the incident, and any others given. They're in c.checks and stay as they
// are until the transaction ends.
//
// It locks checks before the incident, as the correlator does, because the other way
// round the two could deadlock. If more checks joined while it waited for the incident,
// it lets go of everything and starts again. Inside a caller's transaction it can't let
// go, and only looks again.
func (s *Service) changeWithChecks(ctx context.Context, by domain.Actor, id string, version int64, others []string, prepare func(context.Context, *change) error) (i *domain.Incident, err error) {
	for range 3 {
		err = s.d.Store.Tx(ctx, func(ctx context.Context) error {
			checks, err := s.d.Store.IncidentChecksForChange(ctx, id, others)
			if err != nil {
				return err
			}
			i, err = s.change(ctx, by, id, version, func(ctx context.Context, c *change) error {
				c.checks = checks
				attached, err := s.d.Store.Checks(ctx, store.CheckFilter{IncidentID: id})
				if err != nil {
					return err
				}
				for _, v := range attached {
					if !slices.ContainsFunc(checks, func(held domain.Check) bool { return held.ID == v.ID }) {
						return errChecksJoined
					}
				}
				return prepare(ctx, c)
			})
			return err
		})
		if err == nil {
			return i, nil
		}
		if !errors.Is(err, errChecksJoined) {
			break
		}
	}
	return nil, err
}

func (s *Service) finish(ctx context.Context, c *change) error {
	if err := s.saveChecks(ctx, c); err != nil {
		return err
	}
	data := map[string]any{"version": c.Version, "status": c.Status}
	if c.MergedInto != nil {
		data["mergedInto"] = c.MergedInto
	}
	if err := s.d.Publisher.Publish(ctx, c.event, c.ID, c.ID, data); err != nil {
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
	if len(c.Components) == 0 || !c.affectsStatus() {
		return nil
	}
	ids := make([]string, len(c.Components))
	for n, ic := range c.Components {
		ids[n] = ic.ComponentID
	}
	for _, m := range c.corrections {
		ids = append(ids, m.from)
	}
	if err := s.d.Projector.Recompute(ctx, ids...); err != nil {
		return err
	}
	for _, m := range c.corrections {
		if err := s.correctHistory(ctx, m); err != nil {
			return err
		}
	}
	return nil
}

// affectsStatus reports whether components may now show something else. Notes are
// most of what's written to an incident, and they can't.
func (c *change) affectsStatus() bool {
	return c.event != core.EventIncidentUpdated || len(c.join) > 0 || len(c.clear) > 0 ||
		slices.ContainsFunc(c.entries, func(e pendingEntry) bool { return e.Kind == domain.TimelineComponent })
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
