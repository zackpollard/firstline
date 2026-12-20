package paging

import (
	"context"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

func (s *Service) edit(ctx context.Context, by domain.Actor, kind, action string, id, name *string, write func(context.Context) error) error {
	return s.d.Store.Tx(ctx, func(ctx context.Context) error {
		if kind != "channel" {
			if err := s.d.Store.LockConfigApply(ctx); err != nil {
				return err
			}
		}
		if err := write(ctx); err != nil {
			return err
		}
		return s.d.Store.AppendAudit(ctx, by, kind+"."+action, kind, *id, *name, nil)
	})
}

func (s *Service) editableRota(ctx context.Context, id string) (domain.Rota, error) {
	r, err := s.d.Store.Rota(ctx, id)
	if r.Managed {
		return r, domain.ErrManaged
	}
	return r, err
}

func (s *Service) PutRota(ctx context.Context, by domain.Actor, r domain.Rota) (*domain.Rota, error) {
	if strings.TrimSpace(r.Name) == "" || strings.TrimSpace(r.Slug) == "" {
		return nil, domain.Invalid("name", "a name and slug are required")
	}
	if _, err := time.LoadLocation(r.Timezone); err != nil || r.Timezone == "" {
		return nil, domain.Invalid("timezone", "use a known time zone")
	}
	if r.ShiftDays < 1 || r.ShiftDays > 90 || r.StartsAt.IsZero() {
		return nil, domain.Invalid("shiftDays", "set a start time and a shift of 1 to 90 days")
	}
	if len(r.Members) == 0 {
		return nil, domain.Invalid("members", "add at least one person")
	}
	r.StartsAt = r.StartsAt.UTC().Truncate(time.Millisecond)
	r.Managed = false
	err := s.edit(ctx, by, "rota", "put", &r.ID, &r.Name, func(ctx context.Context) error {
		if r.ID != "" {
			old, err := s.editableRota(ctx, r.ID)
			if err != nil {
				return err
			}
			r.CreatedAt = old.CreatedAt
		}
		for _, id := range r.Members {
			if _, err := s.d.Store.User(ctx, id); err != nil {
				return err
			}
		}
		return s.d.Store.PutRota(ctx, &r)
	})
	return &r, err
}

func (s *Service) DeleteRota(ctx context.Context, by domain.Actor, id string) error {
	var name string
	return s.edit(ctx, by, "rota", "delete", &id, &name, func(ctx context.Context) error {
		r, err := s.editableRota(ctx, id)
		if err != nil {
			return err
		}
		name = r.Name
		policies, err := s.d.Store.EscalationPolicies(ctx)
		if err != nil {
			return err
		}
		var uses []string
		for _, p := range policies {
			if p.Pages(domain.PageTarget{Kind: "rota", ID: id}) {
				uses = append(uses, p.Name)
			}
		}
		if len(uses) > 0 {
			return domain.Conflict("Take %s out of the escalation policy %s first.", name, strings.Join(uses, ", "))
		}
		return s.d.Store.DeleteRota(ctx, id)
	})
}

func (s *Service) AddOverride(ctx context.Context, by domain.Actor, o domain.RotaOverride) (*domain.RotaOverride, error) {
	o.StartsAt = o.StartsAt.UTC().Truncate(time.Millisecond)
	o.EndsAt = o.EndsAt.UTC().Truncate(time.Millisecond)
	if o.StartsAt.IsZero() || !o.EndsAt.After(o.StartsAt) {
		return nil, domain.Invalid("endsAt", "must be after the start")
	}
	err := s.edit(ctx, by, "rota_override", "add", &o.ID, new(""), func(ctx context.Context) error {
		if _, err := s.editableRota(ctx, o.RotaID); err != nil {
			return err
		}
		if _, err := s.d.Store.User(ctx, o.UserID); err != nil {
			return err
		}
		return s.d.Store.InsertRotaOverride(ctx, &o)
	})
	return &o, err
}

func (s *Service) DeleteOverride(ctx context.Context, by domain.Actor, id string) error {
	return s.edit(ctx, by, "rota_override", "delete", &id, new(""), func(ctx context.Context) error {
		rota, err := s.d.Store.PagingOverride(ctx, id)
		if err != nil {
			return err
		}
		if _, err = s.editableRota(ctx, rota); err != nil {
			return err
		}
		return s.d.Store.DeleteRotaOverride(ctx, id)
	})
}

func (s *Service) PutPolicy(ctx context.Context, by domain.Actor, p domain.EscalationPolicy) (*domain.EscalationPolicy, error) {
	if strings.TrimSpace(p.Name) == "" || strings.TrimSpace(p.Slug) == "" {
		return nil, domain.Invalid("name", "a name and slug are required")
	}
	if len(p.Steps) < 1 || len(p.Steps) > 10 || p.Repeat < 1 || p.Repeat > 10 {
		return nil, domain.Invalid("steps", "use 1 to 10 steps and 1 to 10 rounds")
	}
	p.Managed = false
	err := s.edit(ctx, by, "escalation", "put", &p.ID, &p.Name, func(ctx context.Context) error {
		if p.ID != "" {
			old, err := s.d.Store.EscalationPolicy(ctx, p.ID)
			if err != nil {
				return err
			}
			if old.Managed {
				return domain.ErrManaged
			}
			p.CreatedAt = old.CreatedAt
		}
		if p.IsDefault {
			policies, err := s.d.Store.EscalationPolicies(ctx)
			if err != nil {
				return err
			}
			for _, v := range policies {
				if v.IsDefault && v.Managed {
					return domain.ErrManaged
				}
			}
		}
		for _, step := range p.Steps {
			if step.WaitMinutes < 1 || step.WaitMinutes > int((1<<63-1)/time.Minute) || len(step.Targets) == 0 {
				return domain.Invalid("steps", "each step needs a target and a positive wait in minutes")
			}
			for _, t := range step.Targets {
				switch t.Kind {
				case "user":
					if _, err := s.d.Store.User(ctx, t.ID); err != nil {
						return err
					}
				case "rota":
					if _, err := s.d.Store.Rota(ctx, t.ID); err != nil {
						return err
					}
				default:
					return domain.Invalid("targets", "choose a user or rota")
				}
			}
		}
		return s.d.Store.PutEscalationPolicy(ctx, &p)
	})
	return &p, err
}

func (s *Service) DeletePolicy(ctx context.Context, by domain.Actor, id string) error {
	var name string
	return s.edit(ctx, by, "escalation", "delete", &id, &name, func(ctx context.Context) error {
		p, err := s.d.Store.EscalationPolicy(ctx, id)
		if err != nil {
			return err
		}
		if p.Managed {
			return domain.ErrManaged
		}
		name = p.Name
		return s.d.Store.DeleteEscalationPolicy(ctx, id)
	})
}
