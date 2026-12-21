package correlate

import (
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func matchingPass() *pass {
	now := clock.NewFake(storetest.Start).Now()
	return &pass{
		now: now, groupSince: now.Add(-5 * time.Minute), reopenSince: now.Add(-15 * time.Minute),
		graph: newGraph([]domain.Component{
			{ID: "power"}, {ID: "host", DependsOn: []string{"power"}},
			{ID: "web", DependsOn: []string{"host"}}, {ID: "db", DependsOn: []string{"host"}},
			{ID: "photos", DependsOn: []string{"web"}}, {ID: "cdn", DependsOn: []string{"photos"}},
		}),
	}
}

func (p *pass) candidate(id string, impact domain.Impact, age time.Duration) *group {
	g := &group{incident: domain.Incident{ID: id, ActiveSince: p.now.Add(-age), OpenedAt: p.now.Add(-age),
		Status: domain.IncidentInvestigating, Components: []domain.IncidentComponent{{ComponentID: id, Impact: impact}}}}
	p.groups = append(p.groups, g)
	return g
}

func TestMatchWindows(t *testing.T) {
	const edge = 5 * time.Minute
	const old = edge + time.Millisecond
	for _, tc := range []struct {
		name, existing string
		age            time.Duration
		impact         domain.Impact
		want           rule
	}{
		{"same does not age out", "web", old, domain.ImpactDegraded, sameComponent},
		{"upstream outage", "power", old, domain.ImpactOutage, upstream},
		{"upstream just inside", "power", edge, domain.ImpactDegraded, upstream},
		{"upstream too old", "power", old, domain.ImpactDegraded, noMatch},
		{"downstream outage", "cdn", old, domain.ImpactOutage, downstream},
		{"downstream just inside", "cdn", edge, domain.ImpactDegraded, downstream},
		{"downstream too old", "cdn", old, domain.ImpactDegraded, noMatch},
		{"shared at boundary", "db", edge, domain.ImpactDegraded, sharedUpstream},
		{"shared too old even in outage", "db", old, domain.ImpactOutage, noMatch},
		{"unrelated", "other", 0, domain.ImpactOutage, noMatch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := matchingPass()
			g := p.candidate(tc.existing, tc.impact, tc.age)
			web := "web"
			if got := p.match(g, domain.Check{ComponentID: &web}); got != tc.want {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
}

func TestRecoveryCutoffOnlyAppliesToFirstThreeRules(t *testing.T) {
	for _, tc := range []struct {
		id   string
		want rule
	}{
		{"web", sameComponent}, {"host", upstream}, {"photos", downstream}, {"db", sharedUpstream},
	} {
		t.Run(tc.id, func(t *testing.T) {
			p := matchingPass()
			g := p.candidate(tc.id, domain.ImpactOutage, time.Hour)
			if tc.want == sharedUpstream {
				g.incident.OpenedAt, g.incident.ActiveSince = p.now, p.now
			}
			web := "web"
			c := domain.Check{ComponentID: &web}
			at := p.reopenSince
			ic := &g.incident.Components[0]
			ic.Impact, ic.RecoveredAt, ic.OutageEndedAt = domain.ImpactNone, &at, &at
			if got := p.match(g, c); got != tc.want {
				t.Fatal(got)
			}
			at = at.Add(-time.Millisecond)
			want := noMatch
			if tc.want == sharedUpstream {
				want = sharedUpstream
			}
			if got := p.match(g, c); got != want {
				t.Fatal(got)
			}
		})
	}
}

func TestJoiningNeverLowersWhatAComponentCountsBy(t *testing.T) {
	host, web := "host", "web"
	for _, tc := range []struct {
		name string
		age  time.Duration
		want rule
	}{
		{"just recovered", 15 * time.Minute, upstream},
		{"recovered too long ago", 15*time.Minute + time.Millisecond, noMatch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := matchingPass()
			g := p.candidate(host, domain.ImpactNone, time.Hour)
			at := p.now.Add(-tc.age)
			g.incident.Components[0].RecoveredAt, g.incident.Components[0].OutageEndedAt = &at, &at
			g.add(domain.Check{ComponentID: &host, ReportedImpact: domain.ImpactDegraded})
			if got := p.match(g, domain.Check{ComponentID: &host}); got != sameComponent {
				t.Fatal(got)
			}
			if got := p.match(g, domain.Check{ComponentID: &web}); got != tc.want {
				t.Fatal(got)
			}
		})
	}
}

func TestRulePriorityBeforeRecency(t *testing.T) {
	for i, id := range []string{"web", "host", "photos", "db", "resolved"} {
		t.Run(id, func(t *testing.T) {
			p := matchingPass()
			for j, other := range []string{"web", "host", "photos", "db"} {
				if i <= j {
					p.candidate(other, domain.ImpactOutage, time.Duration(4-j)*time.Minute)
				}
			}
			resolved := &group{incident: domain.Incident{ID: "resolved", Status: domain.IncidentResolved}}
			p.byID = map[string]*group{"resolved": resolved}
			p.history = map[string]store.CorrelationHistory{"c": {ReopenID: "resolved"}}
			web := "web"
			p.assign(domain.Check{ID: "c", ComponentID: &web})
			if len(p.groups[0].checks) != 1 || p.groups[0].incident.ID != id || resolved.reopen != (i == 4) {
				t.Fatal(p.groups[0], resolved)
			}
			if (p.groups[0].root == web) != (i == 2) {
				t.Fatal(p.groups[0].root)
			}
		})
	}
}

func TestMostRecentlyActiveWithinRule(t *testing.T) {
	p := matchingPass()
	first := p.candidate("web", domain.ImpactDegraded, time.Hour)
	second := p.candidate("web", domain.ImpactOutage, time.Minute)
	second.incident.Number = 2
	first.incident.ActiveSince = p.now
	web := "web"
	p.assign(domain.Check{ComponentID: &web})
	if len(first.checks) != 1 || len(second.checks) != 0 {
		t.Fatal(first, second)
	}
}

func TestNewCheckJoinsBeforeResolution(t *testing.T) {
	each(t, func(f *fixture) {
		c, inc := f.recovered()
		other := f.fire("different", *c.ComponentID)
		f.tick(5 * time.Minute)
		got := f.only(domain.IncidentInvestigating)
		if got.ID != inc.ID || got.StableSince != nil || *f.check(other.ID).IncidentID != inc.ID {
			f.t.Fatal(got)
		}
	})
}

func TestGroupingWindowUsesOpeningTime(t *testing.T) {
	p := matchingPass()
	g := p.candidate("host", domain.ImpactDegraded, time.Hour)
	g.incident.ActiveSince = p.now
	web := "web"
	if got := p.match(g, domain.Check{ComponentID: &web}); got != noMatch {
		t.Fatal(got)
	}
}
