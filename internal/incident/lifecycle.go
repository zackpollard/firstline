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
	prepare := func(ctx context.Context, c *change) error {
		if !c.Status.Open() && c.Status != in.To {
			return domain.Conflict("the incident is resolved; reopen it to change its status")
		}
		moved := c.Status != in.To
		if moved {
			if in.To == domain.IncidentResolved {
				if err := c.resolve(in.ClearChecks); err != nil {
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
	}
	if in.To == domain.IncidentResolved {
		return s.changeWithChecks(ctx, by, id, in.IfVersion, nil, prepare)
	}
	return s.change(ctx, by, id, in.IfVersion, prepare)
}

func (s *Service) Reopen(ctx context.Context, by domain.Actor, id, reason string) (i *domain.Incident, err error) {
	err = s.d.Store.Tx(ctx, func(ctx context.Context) error {
		if err := s.d.Store.LockOpenings(ctx); err != nil {
			return err
		}
		i, err = s.reopen(ctx, by, id, reason)
		return err
	})
	if err != nil {
		return nil, err
	}
	return i, nil
}

func (s *Service) reopen(ctx context.Context, by domain.Actor, id, reason string) (*domain.Incident, error) {
	return s.change(ctx, by, id, 0, func(ctx context.Context, c *change) error {
		if c.Status.Open() {
			return domain.Conflict("the incident is already open")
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
