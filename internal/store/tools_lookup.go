package store

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

const (
	replicaAlive = 30 * time.Second
	runnerAlive  = 60 * time.Second
)

// OnlineRunners returns the runners a tool could reach now, by name: not revoked,
// seen lately, and connected to a replica that is itself alive.
func (s *Store) OnlineRunners(ctx context.Context) ([]domain.Runner, error) {
	now := s.clock.Now()
	replicas, err := s.LiveReplicas(ctx, now.Add(-replicaAlive))
	if err != nil {
		return nil, err
	}
	runners, err := s.Runners(ctx)
	if err != nil {
		return nil, err
	}
	online := []domain.Runner{}
	for _, r := range runners {
		if r.RevokedAt != nil || r.ReplicaID == nil || r.LastSeenAt == nil {
			continue
		}
		if slices.Contains(replicas, *r.ReplicaID) && !r.LastSeenAt.Before(now.Add(-runnerAlive)) {
			r.Online = true
			online = append(online, r)
		}
	}
	return online, nil
}

// RunnersWithStatus includes disconnected runners too, with Online set for those we can reach.
func (s *Store) RunnersWithStatus(ctx context.Context) ([]domain.Runner, error) {
	online, err := s.OnlineRunners(ctx)
	if err != nil {
		return nil, err
	}
	connected := make(map[string]bool, len(online))
	for _, r := range online {
		connected[r.ID] = true
	}
	rows, err := s.Runners(ctx)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		rows[i].Online = connected[rows[i].ID]
	}
	return rows, nil
}

// TimelineTail returns the newest entries of an incident's timeline, oldest first.
func (s *Store) TimelineTail(ctx context.Context, incidentID string, limit int) ([]domain.TimelineEntry, error) {
	entries, err := all(ctx, s, func(r scanner) (e domain.TimelineEntry, err error) {
		var data string
		err = r.Scan(&e.Seq, &e.ID, &e.IncidentID, &e.Kind, &e.Actor.Kind, &e.Actor.ID, &e.Title, &e.Body, &data, timeCol{&e.CreatedAt})
		e.Data = json.RawMessage(data)
		return e, err
	}, `SELECT seq, id, incident_id, kind, actor_kind, actor_id, title, body, data, created_at FROM timeline
		WHERE incident_id = ? ORDER BY seq DESC LIMIT ?`, incidentID, limit)
	slices.Reverse(entries)
	return entries, err
}
