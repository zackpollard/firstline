package incident

import (
	"context"
	"slices"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

type correction struct {
	incident, from, to string
	since              time.Time
}

// endsLater compares when two outages ended. One that hasn't is nil.
func endsLater(a, b *time.Time) bool { return b != nil && (a == nil || a.After(*b)) }

// A check that has counted supports the history of its component, even if it cleared or
// hasn't come back since the incident reopened.
func (s *Service) correctAssignments(ctx context.Context, c *change, byID map[string]domain.Component) error {
	moves, err := s.d.Store.CheckMoves(ctx, c.ID)
	if err != nil || len(moves) == 0 {
		return err
	}
	counted, err := s.d.Store.IncidentCheckComponents(ctx, c.ID)
	if err != nil {
		return err
	}
	for _, check := range c.checks {
		if check.ComponentID != nil && slices.Contains(c.join, check.ID) {
			counted = append(counted, *check.ComponentID)
		}
	}
	for _, m := range moves {
		old := c.component(m.From)
		if old == nil || m.To == "" || old.ManualImpact != nil || slices.Contains(counted, m.From) {
			continue
		}
		before := *old
		before.Root = domain.LikelyCause(c.Components) == m.From
		c.Components = slices.DeleteFunc(c.Components, func(ic domain.IncidentComponent) bool { return ic.ComponentID == m.From })
		dest := c.component(m.To)
		if dest == nil {
			before.ComponentID = m.To
			c.Components = append(c.Components, before)
		} else {
			dest.Root = dest.Root || before.Root
			combineHistory(dest, before)
		}
		c.corrections = append(c.corrections, correction{incident: c.ID, from: m.From, to: m.To, since: before.AddedAt})
		c.record(domain.TimelineComponent, byID[m.From].Name+" was removed, because its check belongs to "+byID[m.To].Name, "",
			map[string]any{"movedFrom": m.From, "movedTo": m.To, "checkId": m.CheckID})
	}
	return s.d.Store.RememberAssignments(ctx, c.ID)
}

func combineHistory(dest *domain.IncidentComponent, before domain.IncidentComponent) {
	if before.AddedAt.Before(dest.AddedAt) {
		dest.AddedAt = before.AddedAt
	}
	if before.WorstImpact == domain.ImpactOutage && (dest.WorstImpact != domain.ImpactOutage || endsLater(before.OutageEndedAt, dest.OutageEndedAt)) {
		dest.OutageEndedAt = before.OutageEndedAt
	}
	if before.WorstImpact.Status().Worse(dest.WorstImpact.Status()) {
		dest.WorstImpact = before.WorstImpact
	}
}
