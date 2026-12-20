package paging

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/domain"
)

func TestPageKeepsCausePolicyUntilAcknowledged(t *testing.T) {
	each(t, func(f *fixture) {
		t, ctx := f.t, f.ctx
		grace := f.user("Grace", domain.RoleResponder)
		f.email(grace)
		f.email(f.u)
		main := f.policy(2, f.u)
		special, err := f.s.PutPolicy(ctx, domain.System, domain.EscalationPolicy{
			Name: "Specialists", Slug: "specialists", Repeat: 3,
			Steps: []domain.EscalationStep{{Targets: []domain.PageTarget{{Kind: "user", ID: grace.ID}}, WaitMinutes: 1}},
		})
		must(t, err)
		for _, name := range []string{"Web", "Photos", "Albums"} {
			c := domain.Component{Name: name, Slug: strings.ToLower(name)}
			if name != "Web" {
				c.EscalationPolicyID = &special.ID
			}
			must(t, f.db.PutComponent(ctx, &c))
			f.i.Components = append(f.i.Components, domain.IncidentComponent{ComponentID: c.ID, Root: name == "Photos", AddedAt: f.clk.Now(), Impact: domain.ImpactOutage})
		}
		must(t, f.db.UpdateIncident(ctx, &f.i))
		err = f.s.DeletePolicy(ctx, domain.System, special.ID)
		if !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), "Photos") || !strings.Contains(err.Error(), "Albums") {
			t.Fatal(err)
		}
		p := f.request(false)
		if p.PolicyID == nil || *p.PolicyID != special.ID || p.RoundsLeft != 3 {
			t.Fatal(p)
		}
		f.i.Components[0].Root = true
		f.i.Components[1].Root = false
		must(t, f.db.UpdateIncident(ctx, &f.i))
		f.restart()
		merged := f.request(true)
		if p.ID != merged.ID || merged.PolicyID == nil || *merged.PolicyID != special.ID {
			t.Fatal(merged)
		}
		f.restart()
		f.tick()
		got := f.latest()
		if len(got.Deliveries) != 1 || got.Deliveries[0].UserID != grace.ID {
			t.Fatal(got)
		}
		if err := f.db.CheckUserRemoval(ctx, grace); !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), "incident #1") {
			t.Fatal(err)
		}
		key, err := f.db.IncidentPolicyID(ctx, f.i.ID)
		must(t, err)
		if key == nil || *key != main.ID {
			t.Fatal(key)
		}
		for _, c := range f.i.Components {
			saved, err := f.db.Component(ctx, c.ComponentID)
			must(t, err)
			saved.EscalationPolicyID = nil
			must(t, f.db.PutComponent(ctx, &saved))
		}
		if err := f.s.DeletePolicy(ctx, domain.System, special.ID); !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), "live page") {
			t.Fatal(err)
		}
		f.ack(got, grace)
		f.restart()
		next := f.request(false)
		if next.ID == p.ID || next.PolicyID == nil || *next.PolicyID != main.ID {
			t.Fatal(next)
		}
		must(t, f.s.DeletePolicy(ctx, domain.System, special.ID))
	})
}

func TestOrdinaryAndUrgentChannelCounts(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		urgent := f.email(f.u)
		urgent.UrgentOnly = true
		_, err := f.s.Channels().Update(f.ctx, domain.System, urgent, nil)
		must(t, err)
		check := func(normal, all int) {
			t.Helper()
			now, err := f.s.Now(f.ctx)
			must(t, err)
			who := now[0].Steps[0].People[0]
			if who.Channels != normal || who.UrgentChannels != all {
				t.Fatal(who)
			}
		}
		check(0, 1)
		regular := f.email(f.u)
		check(1, 2)
		regular.Enabled = false
		_, err = f.s.Channels().Update(f.ctx, domain.System, regular, nil)
		must(t, err)
		check(0, 1)
	})
}

func TestPageCreatedAfterTickReadRoster(t *testing.T) {
	each(t, func(f *fixture) {
		t, ctx := f.t, f.ctx
		f.email(f.u)
		earlier, err := f.s.roster(ctx, f.clk.Now())
		must(t, err)
		grace := f.user("Grace", domain.RoleResponder)
		f.email(grace)
		f.policy(2, grace)
		f.request(false)
		must(t, f.db.Tx(ctx, func(ctx context.Context) error {
			i, err := f.db.LockPagingIncident(ctx, f.i.ID)
			if err != nil {
				return err
			}
			_, err = f.s.reconcile(ctx, i, earlier, domain.DefaultSettings().Paging, true, f.clk.Now())
			return err
		}))
		f.restart()
		f.tick()
		got := f.latest()
		if len(got.Deliveries) != 1 || got.Deliveries[0].UserID != grace.ID {
			t.Fatal(got)
		}
	})
}

func TestLiveAdminFallbackSurvivesNewDefault(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.email(f.u)
		p := f.request(false)
		if p.PolicyID != nil {
			t.Fatal(p)
		}
		grace := f.user("Grace", domain.RoleResponder)
		f.email(grace)
		f.policy(2, grace)
		f.restart()
		f.tick()
		got := f.latest()
		if got.PolicyID != nil || len(got.Deliveries) != 1 || got.Deliveries[0].UserID != f.u.ID {
			t.Fatal(got)
		}
	})
}

// Nobody marks a cause on an incident opened by hand, so it's the first component, as in a title.
func TestHandOpenedIncidentPagesItsComponentsPolicy(t *testing.T) {
	each(t, func(f *fixture) {
		t, ctx := f.t, f.ctx
		grace := f.user("Grace", domain.RoleResponder)
		f.email(f.u)
		f.email(grace)
		f.policy(2, f.u)
		special := domain.EscalationPolicy{Slug: "specialists", Name: "Specialists", Repeat: 1, Steps: []domain.EscalationStep{{WaitMinutes: 1, Targets: []domain.PageTarget{{Kind: "user", ID: grace.ID}}}}}
		must(t, f.db.PutEscalationPolicy(ctx, &special))
		photos := domain.Component{Name: "Photos", Slug: "photos", EscalationPolicyID: &special.ID}
		must(t, f.db.PutComponent(ctx, &photos))
		f.i.Components = []domain.IncidentComponent{{ComponentID: photos.ID, AddedAt: f.clk.Now(), ManualImpact: new(domain.ImpactOutage)}}
		must(t, f.db.UpdateIncident(ctx, &f.i))
		f.request(false)
		f.tick()
		if got := f.latest(); got.PolicyID == nil || *got.PolicyID != special.ID || len(got.Deliveries) != 1 || got.Deliveries[0].UserID != grace.ID {
			t.Fatal(got)
		}
	})
}

func TestRotaInUseStays(t *testing.T) {
	each(t, func(f *fixture) {
		t, ctx := f.t, f.ctx
		rota, err := f.s.PutRota(ctx, domain.System, domain.Rota{Slug: "east", Name: "East", Members: []string{f.u.ID}, StartsAt: f.clk.Now(), Timezone: "UTC", ShiftDays: 7})
		must(t, err)
		policy, err := f.s.PutPolicy(ctx, domain.System, domain.EscalationPolicy{
			Slug: "nights", Name: "Nights", Repeat: 1,
			Steps: []domain.EscalationStep{{WaitMinutes: 5, Targets: []domain.PageTarget{{Kind: "rota", ID: rota.ID}}}},
		})
		must(t, err)
		if err := f.s.DeleteRota(ctx, domain.System, rota.ID); !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), "Nights") {
			t.Fatal("the policy would page nobody", err)
		}
		must(t, f.s.DeletePolicy(ctx, domain.System, policy.ID))
		must(t, f.s.DeleteRota(ctx, domain.System, rota.ID))
	})
}
