package configfile

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

func (a *apply) setUsers(ctx context.Context) error {
	rows, err := a.Store.Users(ctx)
	if err != nil {
		return err
	}
	existing := index(rows, func(u domain.User) string { return u.Email })
	for _, x := range a.files.users {
		v := x.v
		old := existing[v.Email]
		u := old
		u.Email, u.Name, u.Role, u.Timezone, u.Disabled, u.Managed = v.Email, v.Name, v.Role, v.Timezone, false, true
		u.Hours = append([]domain.HoursWindow{}, v.Hours...)
		if a.change("user "+u.Email, u.ID, old.Managed, !reflect.DeepEqual(old, u)) {
			if err := a.Store.ConfigUser(ctx, &u); err != nil {
				return err
			}
		}
		if err := a.channels(ctx, u, v.Channels); err != nil {
			return err
		}
		a.users[u.Email] = u.ID
		delete(existing, u.Email)
	}
	for _, u := range existing {
		if !u.Managed {
			continue
		}
		if err := a.channels(ctx, u, nil); err != nil {
			return err
		}
		if a.adopted[u.ID] {
			a.remove("user "+u.Email, u.ID, true)
		} else {
			u.Disabled = true
			a.plan = append(a.plan, "Disable user "+u.Email)
		}
		u.Managed = false
		if err := a.Store.ConfigUser(ctx, &u); err != nil {
			return err
		}
	}
	return nil
}

func (a *apply) channels(ctx context.Context, u domain.User, list []channel) error {
	rows, err := a.Store.Channels(ctx, u.ID)
	if err != nil {
		return err
	}
	existing := index(rows, func(c domain.Channel) string { return c.Name })
	for i, v := range list {
		old := existing[v.Name]
		if old.ID != "" && old.Kind != v.Kind {
			return errors.New("cannot change the kind of an existing channel")
		}
		c := old
		c.UserID, c.Name, c.Kind, c.Managed = u.ID, v.Name, v.Kind, true
		c.Enabled, c.UrgentOnly, c.Position = enabled(v.Enabled), v.UrgentOnly, i
		c.Summary = string(v.Kind)
		if v.Config == nil {
			v.Config = map[string]any{}
		}
		raw, err := json.Marshal(v.Config)
		if err != nil {
			return err
		}
		if c.ID == "" {
			c.ID = id.New("chn")
		}
		plain := ""
		if old.ID != "" {
			plain, err = a.Box.Open(c.ID, c.ConfigEnc)
			if err != nil {
				return err
			}
		}
		if plain != string(raw) {
			c.ConfigEnc = a.Box.Seal(c.ID, string(raw))
			c.TestedAt = nil
			c.LastError = ""
		}
		if a.change("channel "+u.Email+" / "+v.Name, old.ID, old.Managed, !reflect.DeepEqual(old, c)) {
			if err := a.Store.PutChannel(ctx, &c); err != nil {
				return err
			}
		}
		delete(existing, v.Name)
	}
	for _, c := range existing {
		if !c.Managed {
			continue
		}
		if a.remove("channel "+u.Email+" / "+c.Name, c.ID, false) {
			err = a.Store.DeleteChannel(ctx, c.ID)
		} else {
			c.Managed = false
			err = a.Store.PutChannel(ctx, &c)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (a *apply) onCall(ctx context.Context) error {
	rows, err := a.Store.Rotas(ctx)
	if err != nil {
		return err
	}
	existing := index(rows, func(r domain.Rota) string { return r.Slug })
	for _, x := range a.files.rotas {
		v := x.v
		old := existing[v.Slug]
		r := old
		r.Slug, r.Name, r.Managed, r.Timezone, r.ShiftDays = v.Slug, v.Name, true, v.Timezone, v.ShiftDays
		if r.Timezone == "" {
			r.Timezone = "UTC"
		}
		r.StartsAt = v.StartsAt.UTC().Truncate(time.Millisecond)
		r.Members = nil
		for _, email := range v.Members {
			r.Members = append(r.Members, a.users[strings.ToLower(email)])
		}
		if a.change("rota "+v.Slug, r.ID, old.Managed, !reflect.DeepEqual(old, r)) {
			if err := a.Store.PutRota(ctx, &r); err != nil {
				return err
			}
		}
		a.rotas[v.Slug] = r.ID
		delete(existing, v.Slug)
	}
	for _, r := range existing {
		if !r.Managed {
			continue
		}
		if a.remove("rota "+r.Slug, r.ID, false) {
			err = a.Store.DeleteRota(ctx, r.ID)
		} else {
			r.Managed = false
			err = a.Store.PutRota(ctx, &r)
		}
		if err != nil {
			return err
		}
	}
	return a.setEscalations(ctx)
}

func (a *apply) setEscalations(ctx context.Context) error {
	rows, err := a.Store.EscalationPolicies(ctx)
	if err != nil {
		return err
	}
	existing := index(rows, func(r domain.EscalationPolicy) string { return r.Slug })
	for _, x := range a.escalations {
		v := x.v
		old := existing[v.Slug]
		p := old
		p.Name, p.Slug, p.Managed, p.Repeat, p.IsDefault = v.Name, v.Slug, true, v.Repeat, v.Default
		p.Steps = nil
		for _, st := range v.Steps {
			step := domain.EscalationStep{WaitMinutes: st.Wait}
			for _, t := range st.Targets {
				target := domain.PageTarget{Kind: "rota", ID: a.rotas[t.Rota]}
				if t.User != "" {
					target = domain.PageTarget{Kind: "user", ID: a.users[strings.ToLower(t.User)]}
				}
				step.Targets = append(step.Targets, target)
			}
			p.Steps = append(p.Steps, step)
		}
		if a.change("escalation policy "+v.Slug, p.ID, old.Managed, !reflect.DeepEqual(old, p)) {
			if err := a.Store.PutEscalationPolicy(ctx, &p); err != nil {
				return err
			}
		}
		delete(existing, p.Slug)
	}
	for _, p := range existing {
		if !p.Managed {
			continue
		}
		if a.remove("escalation policy "+p.Slug, p.ID, false) {
			err = a.Store.DeleteEscalationPolicy(ctx, p.ID)
		} else {
			p.Managed = false
			err = a.Store.PutEscalationPolicy(ctx, &p)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
