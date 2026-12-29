package incident

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
)

// dropForbiddenTitle is for an incident that becomes public by itself. Its title may be from
// before a word was forbidden, and refusing would stop the change that made it public.
func (s *Service) dropForbiddenTitle(ctx context.Context, c *change) error {
	if !c.Public {
		return nil
	}
	err := s.d.publicText(ctx, domain.System, "publicTitle", c.PublicTitle)
	if _, forbidden := errors.AsType[*domain.InvalidError](err); !forbidden {
		return err
	}
	c.record(domain.TimelineSettings, "Public title removed, because it contains a word that must never go public", "", transition(c.PublicTitle, ""))
	c.PublicTitle = ""
	return nil
}

func (d Deps) publicText(ctx context.Context, by domain.Actor, field, text string) error {
	if text == "" {
		return nil
	}
	settings, err := d.Settings.Settings(ctx)
	if err != nil {
		return err
	}
	if word := redact.ForbiddenPhrase(text, settings.StatusPage.NeverSay); word != "" {
		return domain.Invalid(field, "it contains %q, which must never go public", word)
	}
	if by.Kind != domain.ActorAgent && by.Kind != domain.ActorToken {
		return nil
	}
	components, err := d.Store.Components(ctx)
	if err != nil {
		return err
	}
	runners, err := d.Store.Runners(ctx)
	if err != nil {
		return err
	}
	names := append([]string{}, settings.StatusPage.PrivateMatches...)
	for _, v := range components {
		if !v.Public {
			names = append(names, v.Name)
		}
	}
	for _, v := range runners {
		names = append(names, v.Name)
	}
	problems := redact.Public(text, redact.Private{Names: names, AllowedHosts: d.AllowedHosts})
	if len(problems) > 0 {
		return domain.Invalid(field, "%s", strings.Join(problems, ". "))
	}
	return nil
}

func (c *change) message(by domain.Actor, body string) {
	c.update = &domain.Update{Body: body, Actor: by, Status: string(c.Status.Public())}
}

// firstUpdate says what the incident is about. Someone can publish an incident late,
// so it has to fit the status too.
func (c *change) firstUpdate(byID map[string]domain.Component) {
	text := "We're investigating a problem"
	switch c.Status {
	case domain.IncidentMonitoring:
		text = "We're monitoring a problem"
	case domain.IncidentResolved:
		text = "We've resolved a problem"
	}
	if names := domain.PublicNames(c.Incident, byID); len(names) > 0 {
		text += " with " + domain.JoinNames(names)
	}
	c.message(domain.System, text+".")
}

// announce posts the first update of an automatic incident that became public.
func (s *Service) announce(ctx context.Context, c *change, byID map[string]domain.Component) error {
	if !c.Public || !c.Automatic {
		return nil
	}
	updates, err := s.d.Store.IncidentUpdates(ctx, c.ID)
	if err != nil {
		return err
	}
	if len(updates) == 0 {
		c.firstUpdate(byID)
	}
	return nil
}

// relapseUpdate corrects the public record when a check fires again and the last thing
// the public read is that we're only watching. A flapping check doesn't get a post
// each time, because automaticUpdate doesn't announce the same recovery twice.
func (s *Service) relapseUpdate(ctx context.Context, c *change) error {
	if !c.Public {
		return nil
	}
	updates, err := s.d.Store.IncidentUpdates(ctx, c.ID)
	if err != nil {
		return err
	}
	if len(updates) > 0 && updates[0].Status == string(domain.IncidentMonitoring) {
		c.message(domain.System, "We're seeing problems again and are looking into them.")
	}
	return nil
}

const someAffected = "Some services are still affected. We're keeping an eye on them."

// stillAffected corrects a recovery that the public has read, when a merge brings a problem without
// a check that fires.
func (s *Service) stillAffected(ctx context.Context, c *change) error {
	if !c.Public || c.update != nil {
		return nil
	}
	updates, err := s.d.Store.IncidentUpdates(ctx, c.ID)
	if err != nil {
		return err
	}
	if len(updates) > 0 && updates[0].Status == string(domain.IncidentMonitoring) && updates[0].Body != someAffected {
		c.message(domain.System, someAffected)
	}
	return nil
}

// automaticUpdate tells the public that an automatic incident moved on by itself,
// once for each status since it opened or reopened.
func (s *Service) automaticUpdate(ctx context.Context, c *change) error {
	if !c.Public || !c.Automatic {
		return nil
	}
	var body string
	switch c.Status {
	case domain.IncidentMonitoring:
		body = "Affected services have recovered. We're keeping an eye on them."
		if c.unproven("") {
			body = "We don't see the problem any more. We're keeping an eye on it."
		}
		byID, err := s.components(ctx)
		if err != nil {
			return err
		}
		// Impact set by hand outlasts the checks.
		if c.HasManualImpact() || slices.ContainsFunc(c.Components, func(ic domain.IncidentComponent) bool {
			return ic.EffectiveImpact() != domain.ImpactNone && byID[ic.ComponentID].Public
		}) {
			body = someAffected
		}
	case domain.IncidentResolved:
		body = "This is resolved."
	default:
		return nil
	}
	updates, err := s.d.Store.IncidentUpdates(ctx, c.ID)
	if err != nil {
		return err
	}
	for _, u := range updates {
		if u.Status == string(c.Status) && !u.CreatedAt.Before(c.ActiveSince) {
			return nil
		}
	}
	c.message(domain.System, body)
	return nil
}

func (d Deps) validateUpdate(ctx context.Context, by domain.Actor, body string, public bool) error {
	if !public {
		return domain.Conflict("it isn't public, and only public incidents and maintenance can have updates")
	}
	if strings.TrimSpace(body) == "" {
		return domain.Invalid("body", "is required")
	}
	return d.publicText(ctx, by, "body", body)
}

func (s *Service) post(ctx context.Context, c *change, body string) error {
	if err := s.d.validateUpdate(ctx, c.by, body, c.Public); err != nil {
		return err
	}
	c.message(c.by, body)
	return nil
}

func (s *Service) PostUpdate(ctx context.Context, by domain.Actor, id, body string) (*domain.Update, error) {
	var update *domain.Update
	_, err := s.change(ctx, by, id, 0, func(ctx context.Context, c *change) error {
		if err := s.post(ctx, c, body); err != nil {
			return err
		}
		update = c.update
		return nil
	})
	if err != nil {
		return nil, err
	}
	return update, nil
}

func (s *Service) saveUpdate(ctx context.Context, c *change) error {
	u := c.update
	title := "Public update posted"
	actor := u.Actor
	if c.editUpdate {
		title, actor = "Public update edited", c.by
		if err := s.d.Store.EditUpdate(ctx, u.ID, u.Body); err != nil {
			return err
		}
		edited, err := s.d.Store.Update(ctx, u.ID)
		if err != nil {
			return err
		}
		*u = edited
	} else {
		u.IncidentID = &c.ID
		if err := s.d.Store.InsertUpdate(ctx, u); err != nil {
			return err
		}
	}
	c.record(domain.TimelineUpdate, title, u.Body, map[string]any{"updateId": u.ID, "status": u.Status})
	c.entries[len(c.entries)-1].Actor = actor
	return s.d.Publisher.Publish(ctx, core.EventUpdatePosted, c.ID, u.ID, map[string]any{"edited": c.editUpdate})
}

func (s *Service) EditUpdate(ctx context.Context, by domain.Actor, id, body string) (*domain.Update, error) {
	var result *domain.Update
	err := s.d.Store.Tx(ctx, func(ctx context.Context) error {
		u, err := s.d.Store.Update(ctx, id)
		if err != nil {
			return err
		}
		if u.MaintenanceID != nil {
			result, err = NewMaintenance(s.d).editUpdate(ctx, by, *u.MaintenanceID, id, body)
			return err
		}
		if u.IncidentID == nil {
			return domain.ErrNotFound
		}
		_, err = s.change(ctx, by, *u.IncidentID, 0, func(ctx context.Context, c *change) error {
			if err := s.d.validateUpdate(ctx, by, body, c.Public); err != nil {
				return err
			}
			current, err := s.d.Store.Update(ctx, id)
			if err != nil {
				return err
			}
			result = &current
			if current.Body != body {
				current.Body = body
				c.update, c.editUpdate = result, true
			}
			return nil
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
