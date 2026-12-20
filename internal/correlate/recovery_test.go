package correlate

import (
	"slices"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
)

func (f *fixture) recovered() (domain.Check, domain.Incident) {
	f.t.Helper()
	c := f.fire("web", f.component("Photos"))
	f.tick(time.Minute)
	f.observe(&c, domain.CheckOK)
	next := f.tick(0)
	inc := f.only(domain.IncidentMonitoring)
	if inc.StableSince == nil || !inc.StableSince.Equal(f.clk.Now()) || !next.Equal(f.clk.Now().Add(5*time.Minute)) {
		f.t.Fatal(inc, next)
	}
	return c, inc
}

func TestLostRecovery(t *testing.T) {
	each(t, func(f *fixture) {
		c, inc := f.recovered()
		f.tick(5*time.Minute - time.Millisecond)
		if still := f.only(domain.IncidentMonitoring); still.Version != inc.Version || f.check(c.ID).IncidentID == nil {
			f.t.Fatal(still)
		}
		f.tick(time.Millisecond)
		f.tick(0)
		f.only(domain.IncidentResolved)
		if f.check(c.ID).IncidentID != nil || !slices.Equal(f.fake.calls, []string{"open", "clear", "resolve"}) {
			f.t.Fatal(f.fake.calls)
		}
	})
}

func TestRecoveryReturns(t *testing.T) {
	for _, tc := range []struct {
		name   string
		after  time.Duration
		status domain.IncidentStatus
	}{
		{"within resolve window", 4 * time.Minute, domain.IncidentMonitoring},
		{"within reopen window", 15 * time.Minute, domain.IncidentResolved},
		{"after reopen window", 15*time.Minute + time.Millisecond, domain.IncidentResolved},
	} {
		t.Run(tc.name, func(t *testing.T) {
			each(t, func(f *fixture) {
				c, inc := f.recovered()
				if tc.status == domain.IncidentResolved {
					f.tick(5 * time.Minute)
					f.only(domain.IncidentResolved)
				}
				f.clk.Advance(tc.after)
				f.observe(&c, domain.CheckFiring)
				next := f.tick(0)
				if tc.after > 15*time.Minute {
					f.only(domain.IncidentResolved)
					if !next.Equal(f.clk.Now().Add(time.Minute)) {
						f.t.Fatal(next)
					}
					f.tick(time.Minute)
					if got := f.list(2); got[0].Status != domain.IncidentTriggered || got[1].ID != inc.ID {
						f.t.Fatal(got)
					}
					return
				}
				now := f.only(domain.IncidentInvestigating)
				if now.ID != inc.ID || now.StableSince != nil || now.Components[0].RecoveredAt != nil || !next.IsZero() ||
					slices.Contains(f.fake.calls, "reopen") != (tc.status == domain.IncidentResolved) {
					f.t.Fatal(now, next, f.fake.calls)
				}
				links, err := f.db.IncidentChecks(f.ctx, inc.ID)
				f.must(err)
				if len(links) != 1 || links[0].ClearedAt != nil || !links[0].JoinedAt.Equal(f.clk.Now()) {
					f.t.Fatal(links)
				}
			})
		})
	}
}

func TestLateTickSeparatesDueAndReopenWindows(t *testing.T) {
	each(t, func(f *fixture) {
		c, _ := f.recovered()
		f.tick(5 * time.Minute)
		f.clk.Advance(15 * time.Minute)
		f.observe(&c, domain.CheckFiring)
		f.tick(time.Millisecond)
		f.list(2)
	})
}

func TestNoLongerCounting(t *testing.T) {
	for _, reason := range []string{"muted", "unknown", "impact none", "reported none"} {
		t.Run(reason, func(t *testing.T) {
			each(t, func(f *fixture) {
				c := f.fire("web", f.component("Photos"))
				f.tick(time.Minute)
				none := domain.ImpactNone
				switch reason {
				case "muted":
					c.Muted = true
				case "unknown":
					c.State = domain.CheckUnknown
				case "impact none":
					c.Impact = &none
				case "reported none":
					c.ReportedImpact = none
				}
				f.must(f.db.ConfigureCheck(f.ctx, &c))
				f.must(f.db.ObserveCheck(f.ctx, &c))
				f.tick(0)
				inc := f.only(domain.IncidentMonitoring)
				links, err := f.db.IncidentChecks(f.ctx, inc.ID)
				f.must(err)
				if len(links) != 1 || links[0].ClearedAt == nil || inc.Components[0].RecoveredAt == nil || f.check(c.ID).IncidentID == nil {
					f.t.Fatal(inc, links)
				}
				c.Muted, c.State, c.Impact, c.ReportedImpact = false, domain.CheckFiring, nil, domain.ImpactOutage
				f.must(f.db.ConfigureCheck(f.ctx, &c))
				f.must(f.db.ObserveCheck(f.ctx, &c))
				f.tick(5 * time.Minute)
				f.only(domain.IncidentInvestigating)
			})
		})
	}
}

func TestImpactRisesButNeverFalls(t *testing.T) {
	for _, locked := range []bool{false, true} {
		t.Run(map[bool]string{false: "automatic", true: "locked"}[locked], func(t *testing.T) {
			each(t, func(f *fixture) {
				c := f.fire("web", f.component("Photos"))
				degraded := domain.ImpactDegraded
				c.Impact = &degraded
				f.must(f.db.ConfigureCheck(f.ctx, &c))
				f.tick(time.Minute)
				inc := f.only(domain.IncidentTriggered)
				if inc.Severity != domain.SeverityMinor || inc.Title != "Photos is degraded" {
					f.t.Fatal(inc)
				}
				inc.SeverityLocked = locked
				f.must(f.db.UpdateIncident(f.ctx, &inc))
				c.Impact = nil
				f.must(f.db.ConfigureCheck(f.ctx, &c))
				f.tick(0)
				c.ReportedImpact = degraded
				f.must(f.db.ObserveCheck(f.ctx, &c))
				f.tick(0)
				inc = f.only(domain.IncidentTriggered)
				want := domain.SeverityMajor
				if locked {
					want = domain.SeverityMinor
				}
				if inc.Components[0].Impact != domain.ImpactOutage || inc.Severity != want || !slices.Equal(f.fake.calls, []string{"open", "attach"}) {
					f.t.Fatal(inc, f.fake.calls)
				}
			})
		})
	}
}

func TestResolutionGuards(t *testing.T) {
	for _, tc := range []struct {
		name  string
		block bool
	}{
		{"human-owned", true}, {"hold", true}, {"working", true}, {"open question", true},
		{"answered question", false}, {"waiting", false}, {"queued", false}, {"agent-owned", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			each(t, func(f *fixture) {
				_, inc := f.recovered()
				switch tc.name {
				case "human-owned":
					inc.OwnerKind, inc.OwnerID = domain.OwnerUser, "user"
				case "agent-owned":
					inc.OwnerKind = domain.OwnerAgent
				case "hold":
					inc.HoldResolve = true
				case "open question", "answered question":
					q := domain.Question{IncidentID: inc.ID, Body: "Continue?"}
					f.must(f.db.InsertQuestion(f.ctx, &q))
					if tc.name == "answered question" {
						f.must(f.db.AnswerQuestion(f.ctx, q.ID, "yes", "user"))
					}
				default:
					f.must(f.db.CreateRun(f.ctx, &domain.Run{IncidentID: inc.ID, Status: domain.RunStatus(tc.name)}))
				}
				f.must(f.db.UpdateIncident(f.ctx, &inc))
				if next := f.tick(5 * time.Minute); !next.IsZero() {
					f.t.Fatal(next)
				}
				if tc.block {
					f.only(domain.IncidentMonitoring)
					if slices.Contains(f.fake.calls, "resolve") {
						f.t.Fatal(f.fake.calls)
					}
				} else {
					f.only(domain.IncidentResolved)
				}
			})
		})
	}
}

func TestDeletionWhileOpen(t *testing.T) {
	for _, kind := range []string{"check", "component"} {
		t.Run(kind, func(t *testing.T) {
			each(t, func(f *fixture) {
				c := f.fire("web", f.component("Photos"))
				f.tick(time.Minute)
				if kind == "check" {
					f.must(f.db.DeleteCheck(f.ctx, c.ID))
				} else {
					f.must(f.db.DeleteComponent(f.ctx, *c.ComponentID))
					f.tick(time.Hour)
					if got := f.only(domain.IncidentTriggered); len(got.Components) > 0 || f.check(c.ID).IncidentID == nil {
						f.t.Fatal(got)
					}
					f.observe(&c, domain.CheckOK)
				}
				f.tick(0)
				f.only(domain.IncidentMonitoring)
				f.tick(5 * time.Minute)
				f.only(domain.IncidentResolved)
			})
		})
	}
}

func TestEveryOpenIncidentIncludingBeyondFirstPage(t *testing.T) {
	each(t, func(f *fixture) {
		for i := range 102 {
			inc := domain.Incident{Automatic: i != 50, Status: domain.IncidentInvestigating, Severity: domain.SeverityMinor}
			f.must(f.db.CreateIncident(f.ctx, &inc))
		}
		f.tick(0)
		f.tick(5 * time.Minute)
		got, err := f.db.Incidents(f.ctx, store.IncidentFilter{Open: true})
		f.must(err)
		if len(got) != 1 || got[0].Automatic || got[0].Status != domain.IncidentInvestigating {
			f.t.Fatal(got)
		}
	})
}

func TestPartialRecoveryAndReturnToOwnIncident(t *testing.T) {
	each(t, func(f *fixture) {
		host := f.component("atlas")
		a := f.fire("web", f.component("Photos", host))
		b := f.fire("mail", f.component("Mail", host))
		f.tick(time.Minute)
		f.observe(&a, domain.CheckOK)
		f.tick(0)
		inc := f.only(domain.IncidentTriggered)
		if inc.StableSince != nil {
			f.t.Fatal(inc)
		}
		for _, ic := range inc.Components {
			if (ic.RecoveredAt != nil) != (ic.ComponentID == *a.ComponentID) {
				f.t.Fatal(ic)
			}
		}
		f.clk.Advance(time.Hour)
		newer := domain.Incident{Status: domain.IncidentInvestigating, Severity: domain.SeverityMinor,
			Components: []domain.IncidentComponent{{ComponentID: *a.ComponentID, Impact: domain.ImpactOutage}}}
		f.must(f.db.CreateIncident(f.ctx, &newer))
		f.observe(&b, domain.CheckOK)
		f.observe(&a, domain.CheckFiring)
		f.tick(0)
		got := f.list(2)[1]
		if got.StableSince != nil || got.Status != domain.IncidentTriggered || *f.check(a.ID).IncidentID != inc.ID {
			f.t.Fatal(got)
		}
		for _, ic := range got.Components {
			if (ic.RecoveredAt != nil) != (ic.ComponentID == *b.ComponentID) {
				f.t.Fatal(ic)
			}
		}
	})
}
