package correlate

import (
	"context"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/incident"
)

func (f *fixture) pair() (x, y domain.Check, keeper, source string) {
	x = f.fire("disk", f.component("Storage"))
	f.tick(time.Minute)
	y = f.fire("web", f.component("Photos"))
	f.tick(time.Minute)
	return x, y, *f.check(x.ID).IncidentID, *f.check(y.ID).IncidentID
}

func (f *fixture) joinIncidents(source, keeper string) {
	f.t.Helper()
	_, err := f.incidents.Merge(f.ctx, operator, source, keeper, "same")
	f.must(err)
}

func (f *fixture) wantStatus(id string, status domain.IncidentStatus) {
	f.t.Helper()
	i, err := f.db.Incident(f.ctx, id)
	f.must(err)
	if i.Status != status {
		f.t.Fatalf("got %s, want %s", i.Status, status)
	}
}

func TestMergeRecoveryWindow(t *testing.T) {
	for _, mode := range []string{"reconciled", "just cleared"} {
		t.Run(mode, func(t *testing.T) {
			each(t, func(f *fixture) {
				x, y, k, a := f.pair()
				f.observe(&x, domain.CheckOK)
				f.tick(0)
				f.clk.Advance(299 * time.Second)
				f.observe(&y, domain.CheckOK)
				if mode == "reconciled" {
					f.tick(0)
				}
				f.joinIncidents(a, k)
				f.tick(time.Second)
				f.wantStatus(k, domain.IncidentMonitoring)
				f.tick(5 * time.Minute)
				f.wantStatus(k, domain.IncidentResolved)
			})
		})
	}
}

func TestSeparateAfterRecovery(t *testing.T) {
	each(t, func(f *fixture) {
		x, y, k, a := f.pair()
		f.joinIncidents(a, k)
		f.observe(&x, domain.CheckOK)
		f.observe(&y, domain.CheckOK)
		f.tick(time.Minute)
		f.tick(6 * time.Minute)
		_, err := f.incidents.Reopen(f.ctx, operator, k, "to separate")
		f.must(err)
		_, err = f.incidents.Separate(f.ctx, operator, a, "different")
		f.must(err)
		f.clk.Advance(time.Minute)
		f.observe(&y, domain.CheckFiring)
		f.tick(time.Minute)
		if id := f.check(y.ID).IncidentID; id == nil || *id != a {
			f.t.Fatal("check did not rejoin the separated incident")
		}
		before, err := f.db.Timeline(f.ctx, a, 0, 100)
		f.must(err)
		for range 3 {
			f.tick(time.Second)
		}
		after, err := f.db.Timeline(f.ctx, a, 0, 100)
		f.must(err)
		if len(after) != len(before) {
			f.t.Fatal("repeated timeline entries", after[len(before):])
		}
	})
}

func TestSeparateRemappedCheck(t *testing.T) {
	for _, mode := range []string{"cleared", "firing"} {
		t.Run(mode, func(t *testing.T) {
			each(t, func(f *fixture) {
				x, y, k, a := f.pair()
				f.joinIncidents(a, k)
				mail := f.component("Mail")
				y = f.check(y.ID)
				y.ComponentID = &mail
				f.must(f.db.ConfigureCheck(f.ctx, &y))
				f.must(f.incidents.RefreshComponents(f.ctx, nil))
				if mode == "cleared" {
					f.observe(&y, domain.CheckOK)
					f.tick(time.Minute)
				}
				source, err := f.incidents.Separate(f.ctx, operator, a, "different")
				f.must(err)
				keeper, err := f.db.Incident(f.ctx, k)
				f.must(err)
				if len(source.Components) != 1 || source.Components[0].ComponentID != mail || !source.Components[0].Root ||
					len(keeper.Components) != 1 || keeper.Components[0].ComponentID != *x.ComponentID {
					f.t.Fatal(source.Components, keeper.Components)
				}
			})
		})
	}
}

func TestMergeReopenHistory(t *testing.T) {
	for _, mode := range []string{"unmapped", "keeper reopened", "quiet"} {
		t.Run(mode, func(t *testing.T) {
			each(t, func(f *fixture) {
				x := f.fire("web", f.component("Photos"))
				f.tick(time.Minute)
				k := *f.check(x.ID).IncidentID
				component := ""
				if mode == "quiet" {
					component = f.component("Mail")
				}
				y := f.fire("job", component)
				f.tick(time.Minute)
				a := *f.check(y.ID).IncidentID
				if mode == "quiet" {
					z := f.fire("smtp", component)
					f.tick(time.Minute)
					f.observe(&y, domain.CheckOK)
					f.observe(&z, domain.CheckOK)
					f.tick(time.Second)
					f.tick(5 * time.Minute)
					f.wantStatus(a, domain.IncidentResolved)
					f.observe(&z, domain.CheckFiring)
					f.tick(time.Second)
					f.wantStatus(a, domain.IncidentInvestigating)
					f.joinIncidents(a, k)
					f.observe(&z, domain.CheckOK)
				} else {
					f.joinIncidents(a, k)
					f.observe(&y, domain.CheckOK)
				}
				f.observe(&x, domain.CheckOK)
				f.tick(time.Second)
				f.tick(5 * time.Minute)
				f.wantStatus(k, domain.IncidentResolved)
				f.clk.Advance(4 * time.Minute)
				if mode == "keeper reopened" {
					f.observe(&x, domain.CheckFiring)
					f.tick(0)
					f.wantStatus(k, domain.IncidentInvestigating)
					f.clk.Advance(time.Minute)
				}
				f.observe(&y, domain.CheckFiring)
				f.tick(0)
				if mode == "keeper reopened" {
					f.tick(time.Minute)
					f.tick(time.Minute)
				}
				f.list(2)
				f.wantStatus(k, domain.IncidentInvestigating)
				if id := f.check(y.ID).IncidentID; id == nil || *id != k {
					f.t.Fatal("the job did not reopen its keeper")
				}
			})
		})
	}
}

func TestSeparatedJobReopensItsOwnIncident(t *testing.T) {
	each(t, func(f *fixture) {
		x := f.fire("web", f.component("Photos"))
		f.tick(time.Minute)
		k := *f.check(x.ID).IncidentID
		y := f.fire("job", "")
		f.tick(time.Minute)
		a := *f.check(y.ID).IncidentID
		z := f.fire("disk", f.component("Disk"))
		f.tick(time.Minute)
		f.joinIncidents(*f.check(z.ID).IncidentID, k) // the keeper still covers another one
		f.joinIncidents(a, k)
		_, err := f.incidents.Separate(f.ctx, operator, a, "different")
		f.must(err)
		f.observe(&y, domain.CheckOK)
		f.tick(time.Second)
		f.tick(5 * time.Minute)
		f.wantStatus(a, domain.IncidentResolved)
		f.clk.Advance(4 * time.Minute)
		f.observe(&y, domain.CheckFiring)
		f.tick(0)
		f.tick(time.Minute)
		if got := f.check(y.ID).IncidentID; got == nil || *got != a {
			t.Error("it joined another incident")
		}
	})
}

func TestSeparateResolveHold(t *testing.T) {
	for _, mode := range []string{"manual", "held", "keeper paused before", "resumed", "paused again", "two sources"} {
		t.Run(mode, func(t *testing.T) {
			each(t, func(f *fixture) {
				x := f.fire("web", f.component("Photos"))
				f.tick(time.Minute)
				k := *f.check(x.ID).IncidentID
				hold := func(id string, v bool) {
					_, err := f.incidents.Edit(f.ctx, operator, id, core.IncidentEdit{HoldResolve: &v})
					f.must(err)
				}
				manual := func() string {
					i, err := f.incidents.Open(f.ctx, operator, core.OpenIncident{Title: "Phone call"})
					f.must(err)
					return i.ID
				}
				separate := func(id string, want bool) {
					f.t.Helper()
					_, err := f.incidents.Separate(f.ctx, operator, id, "different")
					f.must(err)
					i, err := f.db.Incident(f.ctx, k)
					f.must(err)
					if i.HoldResolve != want {
						f.t.Fatalf("hold after separation = %v, want %v", i.HoldResolve, want)
					}
				}
				var a string
				if mode == "held" {
					y := f.fire("mail", f.component("Mail"))
					f.tick(time.Minute)
					a = *f.check(y.ID).IncidentID
					hold(a, true)
				} else {
					a = manual()
				}
				if mode == "keeper paused before" {
					hold(k, true)
				}
				f.joinIncidents(a, k)
				switch mode {
				case "resumed", "paused again":
					hold(k, false)
					if mode == "paused again" {
						hold(k, true)
					}
				case "two sources":
					b := manual()
					f.joinIncidents(b, k)
					separate(a, true)
					a = b
				}
				// Visibility is another boolean setting.
				_, err := f.incidents.Edit(f.ctx, operator, k, core.IncidentEdit{Public: new(true)})
				f.must(err)
				paused := mode == "keeper paused before" || mode == "paused again"
				separate(a, paused)
				f.observe(&x, domain.CheckOK)
				f.tick(time.Second)
				f.tick(6 * time.Minute)
				if paused {
					f.wantStatus(k, domain.IncidentMonitoring)
				} else {
					f.wantStatus(k, domain.IncidentResolved)
				}
			})
		})
	}
}

// slow has a merge take a few milliseconds, as it does outside tests.
type slow struct{ *fixture }

func (f slow) Recompute(ctx context.Context, ids ...string) error {
	f.clk.Advance(3 * time.Millisecond)
	return f.status.Recompute(ctx, ids...)
}

// What fails soon after a host's outage belongs with it, and what fails while the host has long been
// only degraded doesn't. That's no different if the outage ended while the incident was merged.
func TestSeparateOutageEnd(t *testing.T) {
	for mode, together := range map[string]bool{"recovered": true, "degraded": true, "degraded, not seen yet": true, "degraded for hours": false} {
		t.Run(mode, func(t *testing.T) {
			each(t, func(f *fixture) {
				if together { // the other way round, it only went wrong within the same millisecond
					f.incidents = incident.New(incident.Deps{Store: f.db, Publisher: f.deps.Publisher, Projector: slow{f}, Settings: f.deps.Settings, Clock: f.clk, Log: f.deps.Log})
				}
				host := f.component("atlas")
				photos := f.component("Photos", host)
				f.fire("disk", f.component("Storage"))
				f.tick(time.Minute)
				down, fs := f.fire("host", host), f.fire("fs", host)
				fs.ReportedImpact = domain.ImpactDegraded
				f.must(f.db.ObserveCheck(f.ctx, &fs))
				f.tick(time.Minute)
				list := f.list(2)
				a, k := list[0].ID, list[1].ID
				f.clk.Advance(time.Hour)
				f.joinIncidents(a, k)
				f.clk.Advance(3 * time.Hour)
				f.observe(&down, domain.CheckOK)
				if mode == "degraded for hours" {
					f.tick(0)
					f.clk.Advance(3 * time.Hour)
				}
				if mode == "recovered" || mode == "degraded for hours" {
					f.observe(&fs, domain.CheckOK)
				}
				if mode != "degraded, not seen yet" {
					f.tick(0)
				}
				f.clk.Advance(time.Minute)
				_, err := f.incidents.Separate(f.ctx, operator, a, "different")
				f.must(err)
				web := f.fire("web", photos)
				f.tick(time.Minute)
				if got := *f.check(web.ID).IncidentID; (got == a) != together || got == k {
					f.t.Fatal("wrong incident", got, a, k)
				}
			})
		})
	}
}
