package incident

import (
	"context"
	"fmt"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

func (c *change) move(to domain.IncidentStatus, reason string) {
	kind := domain.TimelineStatus
	title := fmt.Sprintf("Status changed from %s to %s", c.Status, to)
	if to == domain.IncidentResolved {
		kind, title = domain.TimelineResolved, "Incident resolved"
	}
	c.record(kind, title, reason, transition(c.Status, to))
	c.Status = to
}

func (s *Service) SetStatus(ctx context.Context, by domain.Actor, id string, in core.StatusChange) (*domain.Incident, error) {
	if !in.To.Valid() {
		return nil, domain.Invalid("status", "isn't an incident status")
	}
	return s.change(ctx, by, id, in.IfVersion, func(ctx context.Context, c *change) error {
		if !c.Status.Open() && c.Status != in.To {
			return fmt.Errorf("%w: reopen the incident first", domain.ErrConflict)
		}
		moved := c.Status != in.To
		if moved {
			if in.To == domain.IncidentResolved {
				if err := s.resolve(ctx, c, in.ClearFiring); err != nil {
					return err
				}
			}
			c.move(in.To, in.Reason)
		}
		if in.PublicBody != "" {
			if !c.Public {
				c.record(domain.TimelineNote, "Internal note", in.PublicBody, nil)
				return nil
			}
			return s.post(ctx, c, in.PublicBody)
		}
		if moved && by.Kind == domain.ActorSystem {
			return s.automaticUpdate(ctx, c)
		}
		return nil
	})
}

func (s *Service) Reopen(ctx context.Context, by domain.Actor, id, reason string) (*domain.Incident, error) {
	return s.change(ctx, by, id, 0, func(ctx context.Context, c *change) error {
		if c.Status.Open() {
			return fmt.Errorf("%w: the incident is already open", domain.ErrConflict)
		}
		c.record(domain.TimelineReopened, "Incident reopened", reason, transition(c.Status, domain.IncidentInvestigating))
		c.Status, c.ActiveSince, c.ResolvedAt, c.StableSince = domain.IncidentInvestigating, c.now, nil, nil
		c.event = core.EventIncidentReopened
		if !c.Public {
			return nil
		}
		if !c.Automatic {
			updates, err := s.d.Store.IncidentUpdates(ctx, id)
			if err != nil || len(updates) == 0 {
				return err
			}
		}
		c.message(domain.System, "This has come back and we're looking into it again.")
		return nil
	})
}
