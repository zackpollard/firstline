package configfile

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

// setUsers holds off other account changes, so nobody can remove the last admin who
// can sign in at the same time as the files do.
func (a *apply) setUsers(ctx context.Context) error {
	return a.Store.AuthTx(ctx, func(ctx context.Context) error {
		before, err := a.Store.HasOtherAdmin(ctx, "", a.OIDCIssuer)
		if err != nil {
			return err
		}
		if err := a.saveUsers(ctx); err != nil {
			return err
		}
		after, err := a.Store.HasOtherAdmin(ctx, "", a.OIDCIssuer)
		if err != nil || after {
			return err
		}
		if before {
			return errors.New("these files would leave no admin who can sign in. Keep one admin who has a password or has signed in through single sign-on")
		}
		return nil
	})
}

func (a *apply) saveUsers(ctx context.Context) error {
	rows, err := a.Store.Users(ctx)
	if err != nil {
		return err
	}
	existing := index(rows, func(u domain.User) string { return u.Email })
	for _, x := range a.files.users {
		v := x.v
		old := existing[v.Email]
		u := old
		u.Email, u.Role, u.Disabled, u.Managed = v.Email, v.Role, false, true
		_, u.ManagedFields.Name = x.fields["name"]
		_, u.ManagedFields.Timezone = x.fields["timezone"]
		_, u.ManagedFields.Hours = x.fields["hours"]
		if u.ID == "" || u.ManagedFields.Name {
			u.Name = v.Name
		}
		if u.ID == "" || u.ManagedFields.Timezone {
			u.Timezone = v.Timezone
		}
		if u.ManagedFields.Hours {
			u.Hours = append([]domain.HoursWindow{}, v.Hours...)
		}
		if a.change("user "+u.Email, u.ID, old.Managed, !reflect.DeepEqual(old, u)) {
			if err := a.Store.ConfigUser(ctx, &u); err != nil {
				return err
			}
		}
		if err := a.channels(ctx, x.field("channels"), u, v.Channels); err != nil {
			return err
		}
		a.users[u.Email] = u.ID
		delete(existing, u.Email)
	}
	for _, u := range existing {
		if !u.Managed {
			continue
		}
		if err := a.channels(ctx, position{}, u, nil); err != nil {
			return err
		}
		if a.adopted[u.ID] {
			a.remove("user "+u.Email, u.ID, false)
		} else {
			a.disable("user "+u.Email, u.ID)
			u.Disabled = true
			if err := a.Store.DeleteOtherSessions(ctx, u.ID, ""); err != nil {
				return err
			}
		}
		u.Managed = false
		u.ManagedFields = domain.ManagedFields{}
		if err := a.Store.ConfigUser(ctx, &u); err != nil {
			return err
		}
	}
	return nil
}

func (a *apply) channels(ctx context.Context, pos position, u domain.User, list []channel) error {
	rows, err := a.Store.Channels(ctx, u.ID)
	if err != nil {
		return err
	}
	existing := index(rows, func(c domain.Channel) string { return c.Name })
	for i, v := range list {
		old := existing[v.Name]
		if v.skip {
			delete(existing, v.Name)
			continue
		}
		if old.ID != "" && old.Kind != v.Kind {
			return fmt.Errorf("%s:%d: Channel %s can't change its kind from %s: give the new one another name", pos.file, pos.line, v.Name, old.Kind)
		}
		c := old
		c.UserID, c.Name, c.Kind, c.Managed = u.ID, v.Name, v.Kind, true
		c.Enabled, c.UrgentOnly, c.Position = enabled(v.Enabled), v.UrgentOnly, i
		c.Summary = v.summary
		if c.ID == "" {
			c.ID = id.New("chn")
		}
		// The files hold the settings, so a copy that can't be opened is just replaced.
		sealed := "channel/" + c.ID
		if next := integration.Seal(a.Box, sealed, c.ConfigEnc, v.stored); next != c.ConfigEnc {
			c.ConfigEnc = next
			c.TestedAt = nil
			c.LastError = ""
		}
		if a.change("channel "+u.Email+" / "+v.Name, old.ID, old.Managed, !reflect.DeepEqual(old, c)) {
			if err := a.Store.PutChannel(ctx, &c); err != nil {
				return err
			}
			if err := a.auditApprovals(ctx, old, c, v.stored); err != nil {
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

// auditApprovals records it when the files let a chat approve, or stop that, as the console does.
func (a *apply) auditApprovals(ctx context.Context, old, c domain.Channel, stored string) error {
	e, _ := channels.Providers.Lookup(string(c.Kind))
	before, _ := a.Box.Open("channel/"+c.ID, old.ConfigEnc)
	on := e.Provider.Approvals([]byte(stored))
	if on == e.Provider.Approvals([]byte(before)) {
		return nil
	}
	return a.Store.AuditApprovals(ctx, domain.System, c, on)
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
	ids := map[string]string{}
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
		ids[p.Slug] = p.ID
		delete(existing, p.Slug)
	}
	if err := a.linkPolicies(ctx, ids); err != nil {
		return err
	}
	for _, p := range existing {
		if !p.Managed {
			continue
		}
		if a.remove("escalation policy "+p.Slug, p.ID, false) {
			err = a.removePolicy(ctx, p.ID)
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
