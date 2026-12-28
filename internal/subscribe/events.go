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
	URL        string    `json:"url,omitempty"`
	HistoryURL string    `json:"historyUrl,omitempty"`
	StatusURL  string    `json:"statusUrl,omitempty"`
	Type       string    `json:"type"`
	At         time.Time `json:"at"`
	Number     int64     `json:"number,omitempty"`
	Title      string    `json:"title"`
	Status     string    `json:"status"`
	Components []string  `json:"components"`
	Update     string    `json:"update,omitempty"`
	// Only on incident.merged, for internal webhooks.
	MergedInto *domain.IncidentRef `json:"mergedInto,omitempty"`
	// When a maintenance window runs.
	StartsAt *time.Time `json:"startsAt,omitempty"`
	EndsAt   *time.Time `json:"endsAt,omitempty"`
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
			events, err := s.Store.NotificationEvents(ctx, cur.Seq, latest, s.Wakes(), batchSize+1)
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
			seq := latest
			for i, e := range events {
				if i == batchSize {
					seq, more = events[i-1].Seq, true
					break
				}
				explained := i+1 < len(events) && explains(events[i+1], e)
				if err := s.enqueue(ctx, e, explained, subs, components); err != nil {
					return err
				}
			}
			return s.Store.AdvanceCursor(ctx, s.Name(), seq)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// enqueue queues an event for everyone who should hear about it. explained means
// the next event is the public update that goes with this one.
func (s *Service) enqueue(ctx context.Context, e domain.Event, explained bool, subs []domain.Subscription, components map[string]domain.Component) error {
	edited := details(e).Edited
	// Re-read public fields at delivery in case a post was withdrawn.
	if e.Type != core.EventIncidentMerged { // keep the destination even if someone separates them before delivery
		e.Data = nil
	}
	payload, err := json.Marshal(e)
	if err != nil {
		return err
	}
	for _, internal := range []bool{false, true} {
		// Every note on the internal timeline is an incident.updated. What outsiders
		// should know about such a change is posted as an update.
		if !internal && (e.Type == core.EventIncidentUpdated || e.Type == core.EventIncidentMerged) {
			continue
		}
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
			// People get one email for each piece of news. Programs want every event.
			if sub.Kind == domain.SubscribeEmail && (explained || edited) {
				continue
			}
			if err := s.Store.QueueNotification(ctx, sub.ID, strconv.FormatInt(e.Seq, 10), payload); err != nil {
				return err
			}
		}
	}
	return nil
}

// explains reports whether update was posted together with the change e. The two are
// written side by side in one transaction.
func explains(update, e domain.Event) bool {
	if update.Type != core.EventUpdatePosted || e.Type == core.EventUpdatePosted || update.Seq != e.Seq+1 {
		return false
	}
	data := details(update)
	if data.Edited {
		return false
	}
	if e.Type != core.EventMaintenance {
		return update.IncidentID == e.IncidentID
	}
	return data.MaintenanceID == e.ObjectID
}

type eventDetails struct {
	MergedInto    *domain.IncidentRef `json:"mergedInto"`
	MaintenanceID string              `json:"maintenanceId"`
	Edited        bool                `json:"edited"`
}

// details reads just the fields needed for notifications.
func details(e domain.Event) (d eventDetails) {
	if e.Type == core.EventUpdatePosted || e.Type == core.EventIncidentMerged {
		_ = json.Unmarshal(e.Data, &d) // without it, the update counts as a new one
	}
	return d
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
		n.Update, n.Status = u.Body, u.Status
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
		if m.Public && s.PublishedURL != nil {
			n.URL = s.PublishedURL.JoinPath("maintenance", m.ID).String()
		}
		n.Title, n.StartsAt, n.EndsAt = m.Title, &m.StartsAt, &m.EndsAt
		if e.Type != core.EventUpdatePosted {
			n.Status = string(m.Status)
		}
		for _, key := range m.ComponentIDs {
			add(key)
		}
	} else {
		i, err := s.Store.Incident(ctx, incident)
		if err != nil {
			return missing(err)
		}
		if !internal && (!i.Public || i.MergedInto != nil) {
			return missing(nil)
		}
		if i.Public && s.PublishedURL != nil {
			n.URL = s.PublishedURL.JoinPath("incidents", strconv.FormatInt(i.Number, 10)).String()
		}
		n.Title, n.Number = domain.PublicTitle(i, components), i.Number
		status := i.Status.Public()
		if internal {
			n.Title, status = i.Title, i.Status
		}
		if e.Type != core.EventUpdatePosted {
			n.Status = string(status)
			if internal && e.Type == core.EventIncidentMerged {
				n.Status, n.MergedInto = "merged", details(e).MergedInto
			} else if i.MergedInto != nil {
				n.Status = "merged"
			}
		}
		for _, ic := range i.Components {
			if ic.ImpactSoFar() != domain.ImpactNone {
				add(ic.ComponentID)
			}
		}
		// Whoever was told about one of these has to hear how it ends.
		corrected, err := s.Store.CorrectedComponents(ctx, i.ID)
		if err != nil {
			return missing(err)
		}
		for _, key := range corrected {
			if c, ok := components[key]; ok && (c.Public || internal) {
				ids = append(ids, key)
			}
		}
	}
	if n.URL != "" {
		n.HistoryURL = s.PublishedURL.JoinPath("history").String()
		n.StatusURL = s.PublishedURL.JoinPath("/").String()
	}
	return n, ids, true, nil
}
