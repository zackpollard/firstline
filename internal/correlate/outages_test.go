package correlate

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

func TestHostDiesAndFortyChecksFireBeforeItsOwn(t *testing.T) {
	each(t, func(f *fixture) {
		host := f.component("atlas")
		var services [40]string
		for i := range services {
			services[i] = f.component(fmt.Sprintf("Service %02d", i), host)
		}
		// Reuse the graph, rolling each night's data back before the next order.
		reset := errors.New("reset night")
		for seed := range 50 {
			order := rand.New(rand.NewPCG(uint64(seed), 1)).Perm(len(services))
			ctx := f.ctx
			err := f.db.Tx(ctx, func(tx context.Context) error {
				f.ctx = tx
				defer func() { f.ctx = ctx }()
				for i, n := range order {
					f.fire(fmt.Sprintf("check %02d", n), services[n])
					f.clk.Advance(4500 * time.Millisecond)
					if i%10 == 9 {
						f.tick(0)
					}
				}
				f.only(domain.IncidentTriggered)
				f.fire("atlas", host)
				f.tick(time.Minute)
				f.tick(0)
				inc := f.only(domain.IncidentTriggered)
				links, err := f.db.IncidentChecks(tx, inc.ID)
				f.must(err)
				if len(links) != 41 || len(inc.Components) != 41 || !inc.Components[0].Root || inc.Components[0].ComponentID != host ||
					inc.Severity != domain.SeverityCritical {
					f.t.Fatalf("seed %d: %d links, %+v", seed, len(links), inc)
				}
				return reset
			})
			if !errors.Is(err, reset) {
				f.t.Fatal(err)
			}
		}
	})
}

// The whole night through the real services: forty services fail, then their
// host's own check, and they come back one at a time.
func TestHostOutageFromFirstAlertToResolution(t *testing.T) {
	each(t, func(f *fixture) {
		host := f.component("atlas")
		h, err := f.db.Component(f.ctx, host)
		f.must(err)
		h.Public = false
		f.must(f.db.PutComponent(f.ctx, &h))
		rules := []domain.CheckRule{{MatchName: "atlas", ComponentID: &host}}
		for i := range 40 {
			id := f.component(fmt.Sprintf("Service %02d", i), host)
			rules = append(rules, domain.CheckRule{MatchName: fmt.Sprintf("web %02d", i), ComponentID: &id})
		}
		f.must(f.db.ReplaceCheckRules(f.ctx, rules))
		report := func(state domain.CheckState, name string) {
			f.must(f.ingest.Record(f.ctx, f.source, "", []domain.Signal{{ExternalKey: name, State: state, OccurredAt: f.clk.Now()}}))
			f.tick(0)
		}
		statuses := func(want domain.ComponentStatus) {
			f.t.Helper()
			components, err := f.db.Components(f.ctx)
			f.must(err)
			for _, c := range components {
				if c.Status != want {
					f.t.Fatalf("%s is %s, want %s", c.Name, c.Status, want)
				}
			}
		}
		updates := func(inc domain.Incident, want ...string) {
			f.t.Helper()
			list, err := f.db.IncidentUpdates(f.ctx, inc.ID)
			f.must(err)
			var got []string
			for _, u := range list {
				got = append(got, u.Status)
			}
			if !slices.Equal(got, want) {
				f.t.Fatalf("public updates %v, want %v", got, want)
			}
		}

		for i := range 40 {
			report(domain.CheckFiring, fmt.Sprintf("web %02d", i))
			f.clk.Advance(4500 * time.Millisecond)
		}
		report(domain.CheckFiring, "atlas")
		f.tick(time.Minute)
		inc := f.only(domain.IncidentTriggered)
		if root := inc.Components[0]; root.ComponentID != host || !root.Root || len(inc.Components) != 41 || inc.Severity != domain.SeverityCritical || !inc.Public {
			f.t.Fatal(inc)
		}
		statuses(domain.StatusOutage)
		updates(inc, "investigating")

		f.clk.Advance(20 * time.Minute)
		report(domain.CheckOK, "atlas")
		for i := range 40 {
			f.clk.Advance(20 * time.Second)
			f.only(domain.IncidentTriggered)
			report(domain.CheckOK, fmt.Sprintf("web %02d", i))
		}
		inc = f.only(domain.IncidentMonitoring)
		statuses(domain.StatusOperational)
		f.tick(5*time.Minute - time.Millisecond)
		f.only(domain.IncidentMonitoring)
		f.tick(time.Millisecond)
		updates(f.only(domain.IncidentResolved), "resolved", "monitoring", "investigating")
		links, err := f.db.IncidentChecks(f.ctx, inc.ID)
		f.must(err)
		if len(links) != 41 {
			f.t.Fatal(links)
		}
	})
}

func TestTwoUnrelatedOutagesAtTheSameMoment(t *testing.T) {
	each(t, func(f *fixture) {
		f.fire("B", f.component("Mail"))
		f.fire("A", f.component("Photos"))
		f.tick(time.Minute)
		got := f.list(2)
		if got[0].Title != "Mail is down" || got[1].Title != "Photos is down" {
			f.t.Fatal(got)
		}
	})
}

func TestOneOpenForSimultaneousChecks(t *testing.T) {
	each(t, func(f *fixture) {
		host := f.component("atlas")
		h, err := f.db.Component(f.ctx, host)
		f.must(err)
		h.Public = false
		f.must(f.db.PutComponent(f.ctx, &h))
		var ids []string
		for i, name := range []string{"Photos", "Mail", "Chat", "Maps", "Music", "Video"} {
			c := f.fire(fmt.Sprint(i), f.component(name, host))
			ids = append(ids, c.ID)
		}
		f.clk.Advance(time.Second)
		weak := f.fire("y", host)
		weak.ReportedImpact = domain.ImpactDegraded
		f.must(f.db.ObserveCheck(f.ctx, &weak))
		strong := f.fire("z", host)
		f.tick(time.Minute)
		f.only(domain.IncidentTriggered)
		in := f.calls.opens[0]
		if !slices.Equal(f.calls.calls, []string{"open"}) || !slices.Equal(in.CheckIDs, append([]string{weak.ID, strong.ID}, ids...)) ||
			len(in.Components) != 7 || in.Components[0].ComponentID != host || !in.Components[0].Root || in.Components[0].Impact != domain.ImpactOutage ||
			in.Title != "atlas is down, affecting Photos, Mail and 4 others" || in.Severity != domain.SeverityCritical ||
			in.PublicTitle != "" || in.Public != nil || !in.Automatic {
			f.t.Fatalf("open %+v, calls %v", in, f.calls.calls)
		}
	})
}

func TestFlapsEveryTwentySeconds(t *testing.T) {
	each(t, func(f *fixture) {
		c := f.fire("web", f.component("Photos"))
		for i := range 15 {
			if i > 0 {
				f.clk.Advance(20 * time.Second)
				state := domain.CheckFiring
				if i%2 == 1 {
					state = domain.CheckOK
				}
				f.observe(&c, state)
			}
			f.tick(0)
			if i < 4 {
				f.list(0)
			} else {
				f.list(1)
			}
		}
		if len(f.calls.opens) != 1 {
			f.t.Fatal(f.calls.calls)
		}
		f.only(domain.IncidentInvestigating)
	})
}

func TestThreeDayOldDegradedHostDoesNotSwallowServiceOutage(t *testing.T) {
	each(t, func(f *fixture) {
		host := f.component("atlas")
		c := f.fire("host", host)
		c.ReportedImpact = domain.ImpactDegraded
		f.must(f.db.ObserveCheck(f.ctx, &c))
		f.tick(time.Minute)
		if got := f.only(domain.IncidentTriggered); got.Title != "atlas is degraded" || got.Severity != domain.SeverityMinor {
			f.t.Fatal(got)
		}
		f.clk.Advance(72 * time.Hour)
		f.fire("web", f.component("Photos", host))
		f.tick(time.Minute)
		if got := f.list(2); got[0].Title != "Photos is down" {
			f.t.Fatal(got)
		}
	})
}

// A reboot outlasts the grouping window, and what doesn't come back with the host is
// still the host's doing.
func TestServiceThatFailsAsItsHostRecovers(t *testing.T) {
	each(t, func(f *fixture) {
		host := f.component("atlas")
		c := f.fire("host", host)
		f.tick(time.Minute)
		f.clk.Advance(10 * time.Minute)
		f.observe(&c, domain.CheckOK)
		f.tick(0)
		f.only(domain.IncidentMonitoring)
		f.fire("web", f.component("Photos", host))
		f.tick(time.Minute)
		if got := f.only(domain.IncidentInvestigating); got.Title != "atlas is down, affecting Photos" {
			f.t.Fatal(got)
		}
	})
}

// It's what a reboot looks like, whichever check says so and in whichever order.
func TestServiceThatFailsAsItsHostComesBackDegraded(t *testing.T) {
	disk := func(f *fixture, host string) {
		c := f.fire("disk", host)
		c.ReportedImpact = domain.ImpactDegraded
		f.must(f.db.ObserveCheck(f.ctx, &c))
	}
	for name, back := range map[string]func(f *fixture, host string, down domain.Check){
		"by the same check": func(f *fixture, _ string, down domain.Check) {
			down.ReportedImpact = domain.ImpactDegraded
			f.must(f.db.ObserveCheck(f.ctx, &down))
		},
		"by another check in the same tick": func(f *fixture, host string, down domain.Check) {
			disk(f, host)
			f.clk.Advance(time.Minute)
			f.observe(&down, domain.CheckOK)
		},
		"by another check that fired before": func(f *fixture, host string, down domain.Check) {
			disk(f, host)
			f.tick(time.Minute)
			f.observe(&down, domain.CheckOK)
		},
		"by another check that fires after": func(f *fixture, host string, down domain.Check) {
			f.observe(&down, domain.CheckOK)
			f.tick(0)
			disk(f, host)
			f.clk.Advance(time.Minute)
		},
		"by hand": func(f *fixture, host string, down domain.Check) {
			inc := f.list(1)[0]
			_, err := f.incidents.SetComponentImpact(f.ctx, operator, inc.ID, host, domain.ImpactOutage)
			f.must(err)
			f.observe(&down, domain.CheckOK)
			f.tick(time.Hour)
			_, err = f.incidents.SetComponentImpact(f.ctx, operator, inc.ID, host, domain.ImpactDegraded)
			f.must(err)
		},
	} {
		for order, late := range map[string]time.Duration{
			"in the same tick": -1, "a minute later": time.Minute, "at the last moment": 15 * time.Minute, "too late": 15*time.Minute + time.Millisecond,
		} {
			t.Run(name+", "+order, func(t *testing.T) {
				each(t, func(f *fixture) {
					host := f.component("atlas")
					photos, mail := f.component("Photos", host), f.component("Mail", f.component("hera"))
					down := f.fire("host", host)
					f.tick(time.Minute)
					f.clk.Advance(3 * time.Hour)
					first := f.only(domain.IncidentTriggered)
					fail := func() {
						f.fire("web", photos)
						f.fire("smtp", mail)
						f.clk.Advance(time.Minute)
					}
					if late < 0 {
						fail()
					}
					back(f, host, down)
					f.tick(0)
					if late > 0 {
						f.clk.Set(f.part(f.list(1)[0], host).OutageEndedAt.Add(late - time.Minute))
						fail()
						f.tick(0)
					}
					incidents, components := 2, 2 // Mail has nothing to do with it.
					if order == "too late" {
						incidents, components = 3, 1
					}
					list := f.list(incidents)
					inc := list[len(list)-1]
					if inc.ID != first.ID || len(inc.Components) != components || f.part(inc, host).EffectiveImpact() != domain.ImpactDegraded || f.part(inc, host).RecoveredAt != nil {
						f.t.Fatal(inc)
					}
				})
			})
		}
	}
}

// The outage is over once the host is only degraded. Getting better from there starts no new wait.
func TestServiceThatFailsLongAfterItsHostWasDown(t *testing.T) {
	each(t, func(f *fixture) {
		host := f.component("atlas")
		c := f.fire("host", host)
		f.tick(time.Minute)
		c.ReportedImpact = domain.ImpactDegraded
		f.must(f.db.ObserveCheck(f.ctx, &c))
		f.tick(0)
		f.clk.Advance(time.Hour)
		f.fire("web", f.component("Photos", host))
		f.clk.Advance(time.Minute)
		f.observe(&c, domain.CheckOK)
		f.tick(0)
		if got := f.list(2); got[0].Title != "Photos is down" {
			f.t.Fatal(got)
		}
	})
}

// During an upgrade, a leader of an earlier version can write that the host is only degraded, but not
// since when. It can't have been before the host joined, and an edit later on isn't when.
func TestServiceThatFailsAfterAnEarlierVersionSawItsHostComeBack(t *testing.T) {
	for name, tc := range map[string]struct {
		open      time.Duration
		incidents int
	}{"soon after it went down": {8 * time.Minute, 1}, "long after it went down": {3 * time.Hour, 2}} {
		for _, edited := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, edited %v", name, edited), func(t *testing.T) {
				each(t, func(f *fixture) {
					host := f.component("atlas")
					c := f.fire("host", host)
					f.tick(time.Minute)
					c.ReportedImpact = domain.ImpactDegraded
					f.must(f.db.ObserveCheck(f.ctx, &c))
					f.exec(`UPDATE incident_components SET impact = 'degraded' WHERE component_id = ?`, host)
					f.clk.Advance(tc.open)
					if edited {
						summary := "It's slow since it came back."
						_, err := f.incidents.Edit(f.ctx, operator, f.list(1)[0].ID, core.IncidentEdit{Summary: &summary})
						f.must(err)
					}
					f.fire("web", f.component("Photos", host))
					f.tick(time.Minute)
					f.list(tc.incidents)
				})
			})
		}
	}
}

func TestCycleAndTransitiveUpstreamOrdering(t *testing.T) {
	each(t, func(f *fixture) {
		a := f.component("A")
		b := f.component("B", a)
		c, err := f.db.Component(f.ctx, a)
		f.must(err)
		c.DependsOn = []string{b}
		f.must(f.db.PutComponent(f.ctx, &c))
		web := f.fire("first", f.component("Web", f.component("DB", b)))
		root := f.fire("zz", b)
		f.clk.Advance(time.Second)
		second := f.fire("aa", a)
		f.tick(time.Minute)
		f.only(domain.IncidentTriggered)
		if got := f.calls.opens[0].CheckIDs; !slices.Equal(got, []string{root.ID, second.ID, web.ID}) {
			f.t.Fatal(got)
		}
	})
}

func TestUnmappedChecks(t *testing.T) {
	each(t, func(f *fixture) {
		src := f.source
		f.fire("A", "")
		f.fire("B", "")
		f.fire("mapped", f.component("Mail"))
		f.source = f.addSource("other")
		f.fire("C", "")
		f.tick(time.Minute)
		got := f.list(3)
		if got[2].Title != "A" || got[2].Public || got[2].Severity != domain.SeverityMinor || len(f.calls.opens[0].CheckIDs) != 2 {
			f.t.Fatal(got)
		}
		f.source = src
		c := f.fire("D", "")
		f.tick(5 * time.Minute)
		if *f.check(c.ID).IncidentID != got[2].ID {
			f.t.Fatal("missed source at group boundary")
		}
		f.fire("E", "")
		f.tick(time.Minute)
		f.list(4)
		s := domain.DefaultSettings().Correlation
		s.Unmapped = "ignore"
		f.settings(s)
		ignored := f.fire("F", "")
		f.tick(time.Minute)
		if f.check(ignored.ID).IncidentID != nil {
			f.t.Fatal("attached ignored check")
		}
		f.list(4)
		// Nobody can map a check that Firstline made beside a monitor's own.
		f.must(f.db.EnsureBuiltinSource(f.ctx))
		now := f.clk.Now()
		derived := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: "mon_1:certificate", Name: "G", State: domain.CheckFiring, BadSince: &now, Configured: true, ReportedImpact: domain.ImpactDegraded}
		f.must(f.db.CreateCheck(f.ctx, &derived))
		f.tick(time.Minute)
		if f.check(derived.ID).IncidentID == nil {
			f.t.Fatal("a certificate that runs out goes unnoticed")
		}
	})
}

// What Firstline finds by itself has nothing to do with a job that has just failed. Under the job's
// name it would go unnoticed, and keep that incident open for weeks.
func TestFirstlinesOwnChecksKeepToThemselves(t *testing.T) {
	const job, other, photos, mail, attic, cellar, unchecked = "mon_1", "mon_2", "mon_3:certificate", "mon_4:certificate", "rnr_1:connection", "rnr_2:connection", domain.UncheckedKey
	for name, together := range map[string][][]string{
		"a certificate after a job":         {{job}, {photos}},
		"a job after a certificate":         {{photos}, {job}},
		"a connection after a job":          {{job}, {attic}},
		"a job after a connection":          {{attic}, {job}},
		"what can't be checked and a job":   {{job}, {unchecked}},
		"a job and what can't be checked":   {{unchecked}, {job}},
		"a certificate and a connection":    {{photos}, {attic}, {unchecked}},
		"several of each, one by one":       {{job, other}, {photos, mail}, {attic, cellar}},
		"everything fires at the same time": {{job, other, photos, mail, attic, cellar, unchecked}},
	} {
		t.Run(name, func(t *testing.T) {
			each(t, func(f *fixture) {
				f.must(f.db.EnsureBuiltinSource(f.ctx))
				f.source = domain.BuiltinSourceID
				checks := map[string]domain.Check{}
				for _, keys := range together {
					for _, key := range keys {
						now := f.clk.Now()
						c := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: key, Name: key, State: domain.CheckFiring, BadSince: &now}
						f.must(f.db.CreateCheck(f.ctx, &c))
						checks[key] = c
					}
					f.tick(time.Minute)
				}
				about := map[string]string{} // by incident
				for key := range checks {
					c := f.check(checks[key].ID)
					if c.IncidentID == nil {
						f.t.Fatal("no incident for", key)
					}
					_, kind, _ := strings.Cut(key, ":")
					if was, ok := about[*c.IncidentID]; ok && was != kind {
						f.t.Errorf("%s shares an incident with something else: %q and %q", key, was, kind)
					}
					about[*c.IncidentID] = kind
				}
				kinds := map[string]bool{}
				for _, kind := range about {
					if kinds[kind] {
						f.t.Errorf("more than one incident for %q at once", kind)
					}
					kinds[kind] = true
				}

				// The job is fine again, so its incident ends, whatever else goes on.
				c, ok := checks[job]
				if !ok {
					return
				}
				c = f.check(c.ID)
				inc := *c.IncidentID
				f.observe(&c, domain.CheckOK)
				if o, ok := checks[other]; ok {
					o = f.check(o.ID)
					f.observe(&o, domain.CheckOK)
				}
				f.tick(0)
				f.tick(5 * time.Minute)
				if v, err := f.db.Incident(f.ctx, inc); err != nil || v.Status != domain.IncidentResolved {
					f.t.Errorf("%+v, %v", v, err)
				}
			})
		})
	}
}
