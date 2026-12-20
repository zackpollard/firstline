package subscribe

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

type news struct {
	Type       string    `json:"type"`
	At         time.Time `json:"at"`
	Number     int64     `json:"number,omitempty"`
	Title      string    `json:"title"`
	Status     string    `json:"status"`
	Components []string  `json:"components"`
	Update     string    `json:"update,omitempty"`
}

func (s *Service) queue(ctx context.Context) error {
	latest, err := s.Store.LastEventSeq(ctx)
	if err != nil {
		return err
	}
	for more := true; more; {
		more = false
		err = s.Store.Tx(ctx, func(ctx context.Context) error {
			cur, ok, err := s.Store.Cursor(ctx, s.Name())
			if err != nil {
				return err
			}
			if !ok {
				return s.Store.AdvanceCursor(ctx, s.Name(), latest)
			}
			if cur.Seq >= latest {
				return nil
			}
			const batchSize = 100
			events, err := s.Store.NotificationEvents(ctx, cur.Seq, latest, s.Wakes(), batchSize)
			if err != nil {
				return err
			}
			if len(events) == 0 {
				return s.Store.AdvanceCursor(ctx, s.Name(), latest)
			}
			subs, err := s.List(ctx)
			if err != nil {
				return err
			}
			components, err := s.componentMap(ctx)
			if err != nil {
				return err
			}
			for _, e := range events {
				if err := s.enqueue(ctx, e, subs, components); err != nil {
					return err
				}
			}
			seq := latest
			if len(events) == batchSize {
				seq = events[len(events)-1].Seq
				more = seq < latest
			}
			return s.Store.AdvanceCursor(ctx, s.Name(), seq)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) enqueue(ctx context.Context, e domain.Event, subs []domain.Subscription, components map[string]domain.Component) error {
	// Re-read public fields at delivery in case a post was withdrawn.
	e.Data = nil
	payload, err := json.Marshal(e)
	if err != nil {
		return err
	}
	for _, internal := range []bool{false, true} {
		_, ids, visible, err := s.project(ctx, e, components, internal)
		if err != nil {
			return err
		}
		if !visible {
			continue
		}
		for _, sub := range subs {
			if sub.Internal != internal || sub.ConfirmedAt == nil || sub.ConfirmedAt.After(e.CreatedAt) || !matches(sub, ids) {
				continue
			}
			if err := s.Store.QueueNotification(ctx, sub.ID, strconv.FormatInt(e.Seq, 10), payload); err != nil {
				return err
			}
		}
	}
	return nil
}

func matches(sub domain.Subscription, ids []string) bool {
	return len(sub.Components) == 0 || slices.ContainsFunc(ids, func(key string) bool { return slices.Contains(sub.Components, key) })
}

func (s *Service) componentMap(ctx context.Context) (map[string]domain.Component, error) {
	list, err := s.Store.Components(ctx)
	out := map[string]domain.Component{}
	for _, c := range list {
		out[c.ID] = c
	}
	return out, err
}

func (s *Service) project(ctx context.Context, e domain.Event, components map[string]domain.Component, internal bool) (news, []string, bool, error) {
	n := news{Type: e.Type, At: e.CreatedAt, Components: []string{}}
	missing := func(err error) (news, []string, bool, error) {
		if errors.Is(err, domain.ErrNotFound) {
			err = nil
		}
		return news{}, nil, false, err
	}
	incident := e.IncidentID
	var maintenance string
	switch e.Type {
	case core.EventUpdatePosted:
		u, err := s.Store.Update(ctx, e.ObjectID)
		if err != nil {
			return missing(err)
		}
		n.Update = u.Body
		if u.IncidentID != nil {
			incident = *u.IncidentID
		}
		if u.MaintenanceID != nil {
			maintenance = *u.MaintenanceID
		}
	case core.EventMaintenance:
		maintenance = e.ObjectID
	default:
		if incident == "" {
			incident = e.ObjectID
		}
	}
	var ids []string
	add := func(key string) {
		if c, ok := components[key]; ok && (c.Public || internal) {
			ids = append(ids, key)
			n.Components = append(n.Components, c.Name)
		}
	}
	if maintenance != "" {
		m, err := s.Store.Maintenance(ctx, maintenance)
		if err != nil {
			return missing(err)
		}
		if !m.Public && !internal {
			return missing(nil)
		}
		n.Title, n.Status = m.Title, string(m.Status)
		for _, key := range m.ComponentIDs {
			add(key)
		}
	} else {
		i, err := s.Store.Incident(ctx, incident)
		if err != nil {
			return missing(err)
		}
		if !i.Public && !internal {
			return missing(nil)
		}
		n.Title, n.Status, n.Number = domain.PublicTitle(i, components), string(i.Status.Public()), i.Number
		if internal {
			n.Title, n.Status = i.Title, string(i.Status)
		}
		for _, ic := range i.Components {
			if ic.Impact != domain.ImpactNone {
				add(ic.ComponentID)
			}
		}
	}
	return n, ids, true, nil
}
