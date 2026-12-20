package incident

import (
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// What Firstline says by itself has to be true at the time.

func (f *fixture) newest(t *testing.T, id, body string) {
	t.Helper()
	u, err := f.db.IncidentUpdates(f.ctx, id)
	require(t, err)
	if len(u) == 0 || u[0].Body != body {
		t.Fatalf("the public reads %+v, want %q", u, body)
	}
}

func TestFirstUpdateFitsTheStatus(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		p := f.component(t, "Photos", true)
		for status, want := range map[domain.IncidentStatus]string{
			domain.IncidentIdentified: "We're investigating a problem with Photos.",
			domain.IncidentMonitoring: "We're monitoring a problem with Photos.",
			domain.IncidentResolved:   "We've resolved a problem with Photos.",
		} {
			i, err := f.Open(f.ctx, domain.System, core.OpenIncident{Title: "Photos is down", Automatic: true, Public: new(false),
				Components: []domain.IncidentComponent{{ComponentID: p.ID, Impact: domain.ImpactOutage}}})
			require(t, err)
			_, err = f.SetStatus(f.ctx, user, i.ID, core.StatusChange{To: status})
			require(t, err)
			_, err = f.Edit(f.ctx, user, i.ID, core.IncidentEdit{Public: new(true)})
			require(t, err)
			f.newest(t, i.ID, want)
		}
	})
}

func TestNoRecoveryIsAnnouncedWhileHandSetImpactLasts(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		p := f.component(t, "Photos", true)
		a := f.firing(t, "Web", &p.ID, domain.ImpactOutage)
		i := f.automatic(t, a)
		_, err := f.SetComponentImpact(f.ctx, user, i.ID, p.ID, domain.ImpactOutage)
		require(t, err)
		f.observe(t, &a, domain.CheckOK)
		i, err = f.ClearChecks(f.ctx, i.ID, []domain.Check{a})
		require(t, err)
		if i.Status != domain.IncidentMonitoring {
			t.Fatal(i)
		}
		f.status(t, p.ID, domain.StatusOutage)
		f.newest(t, i.ID, "Some services are still affected. We're keeping an eye on them.")
	})
}

func TestRelapseCorrectsTheRecordOnce(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		p := f.component(t, "Photos", true)
		a := f.firing(t, "Web", &p.ID, domain.ImpactOutage)
		i := f.automatic(t, a)
		for flap := range 3 {
			clk.Advance(time.Minute)
			f.observe(t, &a, domain.CheckOK)
			_, err := f.ClearChecks(f.ctx, i.ID, []domain.Check{a})
			require(t, err)
			if flap == 0 {
				f.newest(t, i.ID, "Affected services have recovered. We're keeping an eye on them.")
			}
			clk.Advance(time.Minute)
			f.observe(t, &a, domain.CheckFiring)
			_, err = f.AttachChecks(f.ctx, i.ID, []domain.Check{a}, "")
			require(t, err)
			f.status(t, p.ID, domain.StatusOutage)
			f.newest(t, i.ID, "We're seeing problems again and are looking into them.")
		}
		f.updates(t, i.ID, 3)
	})
}

func TestUnaffectedComponentsStayOut(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		p := f.component(t, "Photos", true)
		host := f.component(t, "Atlas", false)
		i, err := f.Open(f.ctx, user, core.OpenIncident{Title: "Disk failure", Components: []domain.IncidentComponent{
			{ComponentID: host.ID, Impact: domain.ImpactNone, ManualImpact: new(domain.ImpactOutage)}, {ComponentID: p.ID, Impact: domain.ImpactNone, ManualImpact: new(domain.ImpactNone)}}})
		require(t, err)
		if i.Public || len(i.Components) != 1 {
			t.Fatalf("%+v", i)
		}
		f.entry(t, i.ID, "Atlas is affected")
	})
}

func TestBlankPublicTitleIsRendered(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		i, err := f.Open(f.ctx, user, core.OpenIncident{Title: "Disk failure", PublicTitle: " "})
		require(t, err)
		if got := domain.PublicTitle(*i, nil); got != "Service problem" {
			t.Fatalf("%q", got)
		}
		i, err = f.Edit(f.ctx, user, i.ID, core.IncidentEdit{PublicTitle: new("\t")})
		require(t, err)
		if got := domain.PublicTitle(*i, nil); got != "Service problem" {
			t.Fatalf("%q", got)
		}
	})
}
