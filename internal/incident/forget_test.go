package incident

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func TestForgetCheck(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		p, m := f.component(t, "Photos", true), f.component(t, "Mail", true)
		web, mail := f.firing(t, "Web", &p.ID, domain.ImpactOutage), f.firing(t, "Mail", &m.ID, domain.ImpactDegraded)
		i := f.automatic(t, web, mail)
		forget := func(id string) error {
			_, err := f.ForgetCheck(f.ctx, agent, i.ID, id, "The alarm is gone.")
			return err
		}
		clk.Advance(time.Minute)
		_, err := f.ForgetCheck(f.ctx, agent, i.ID, web.ID, " \n")
		invalid(t, err)
		stray := f.firing(t, "Stray", nil, domain.ImpactOutage)
		if err := forget(stray.ID); !errors.Is(err, domain.ErrNotFound) {
			t.Fatal(err)
		}

		require(t, forget(web.ID))
		if e := f.entry(t, i.ID, "The responder cleared the check “Web”"); e.Kind != domain.TimelineRecovery || e.Actor != agent || e.Body != "The alarm is gone." || !e.Dismissed() {
			t.Error(e)
		}
		if e := f.entry(t, i.ID, "Photos is no longer affected"); e.Actor != domain.System {
			t.Error(e)
		}
		f.status(t, p.ID, domain.StatusOperational)
		f.status(t, m.ID, domain.StatusDegraded)
		c, err := db.Check(f.ctx, web.ID)
		require(t, err)
		if c.State != domain.CheckUnknown || !c.StateSince.Equal(clk.Now()) || c.BadSince != nil || c.IncidentID == nil {
			t.Error("not as if somebody had marked it as incorrect", c)
		}
		if v, err := db.Incident(f.ctx, i.ID); err != nil || v.StableSince != nil || v.Status == domain.IncidentMonitoring {
			t.Error(v, err)
		}
		if err := forget(web.ID); !errors.Is(err, domain.ErrConflict) {
			t.Error(err)
		}

		// The other one really recovers, and only that is called a recovery.
		f.observe(t, &mail, domain.CheckOK)
		i, err = f.ClearChecks(f.ctx, i.ID, []domain.Check{web, mail})
		require(t, err)
		if i.Status != domain.IncidentMonitoring || !i.StableSince.Equal(clk.Now()) {
			t.Error(i)
		}
		entries, err := db.Timeline(f.ctx, i.ID, 0, 100)
		require(t, err)
		if n := slices.IndexFunc(entries, func(e domain.TimelineEntry) bool { return e.Title == "Check “Web” recovered" }); n >= 0 {
			t.Error("the check never recovered")
		}
		if e := f.entry(t, i.ID, "Check “Mail” recovered"); e.Dismissed() {
			t.Error(e)
		}
		if err := forget(mail.ID); !errors.Is(err, domain.ErrConflict) {
			t.Error(err)
		}
		_, err = f.SetStatus(f.ctx, agent, i.ID, core.StatusChange{To: domain.IncidentResolved})
		require(t, err)
		if err := forget(web.ID); !errors.Is(err, domain.ErrConflict) {
			t.Error(err)
		}
	})
}

// Whatever ends last, nothing is said to have recovered because its check was cleared.
func TestWhatIsCalledRecovered(t *testing.T) {
	const cleared, recovered = "cleared", "recovered"
	for name, test := range map[string]struct {
		order  []string
		same   bool // both checks are about Photos
		public string
	}{
		"cleared first":            {[]string{cleared, recovered}, false, "We don't see the problem any more. We're keeping an eye on it."},
		"cleared last":             {[]string{recovered, cleared}, false, "We don't see the problem any more. We're keeping an eye on it."},
		"cleared first, on one":    {[]string{cleared, recovered}, true, "We don't see the problem any more. We're keeping an eye on it."},
		"cleared last, on one":     {[]string{recovered, cleared}, true, "We don't see the problem any more. We're keeping an eye on it."},
		"cleared, fine after that": {[]string{cleared, "fires", recovered}, false, "Affected services have recovered. We're keeping an eye on them."},
	} {
		t.Run(name, func(t *testing.T) {
			storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
				f := setup(t, db, clk)
				p, m := f.component(t, "Photos", true), f.component(t, "Mail", true)
				about := &m.ID
				if test.same {
					about = &p.ID
				}
				i := f.automatic(t, f.firing(t, "Web", &p.ID, domain.ImpactOutage), f.firing(t, "Mail", about, domain.ImpactOutage))
				says := func(name string, state domain.CheckState) domain.Check {
					c, err := db.CheckByKey(f.ctx, f.source.ID, name)
					require(t, err)
					f.observe(t, &c, state)
					return c
				}
				for _, step := range test.order {
					clk.Advance(time.Minute)
					var err error
					switch step {
					case cleared:
						web, e := db.CheckByKey(f.ctx, f.source.ID, "Web")
						require(t, e)
						_, err = f.ForgetCheck(f.ctx, agent, i.ID, web.ID, "The alarm is gone.")
					case recovered:
						list := []domain.Check{says("Mail", domain.CheckOK)}
						if slices.Contains(test.order, "fires") {
							list = append(list, says("Web", domain.CheckOK))
						}
						_, err = f.ClearChecks(f.ctx, i.ID, list)
					default:
						_, err = f.AttachChecks(f.ctx, i.ID, []domain.Check{says("Web", domain.CheckFiring)}, "")
					}
					require(t, err)
				}
				if u := f.updates(t, i.ID, 2)[0]; u.Body != test.public {
					t.Error(u.Body)
				}
				unproven := !slices.Contains(test.order, "fires")
				if unproven {
					f.entry(t, i.ID, "Photos is no longer affected")
				} else {
					f.entry(t, i.ID, "Photos recovered")
				}
				if !test.same {
					f.entry(t, i.ID, "Mail recovered")
				}
				_, err := f.SetStatus(f.ctx, domain.System, i.ID, core.StatusChange{To: domain.IncidentResolved})
				require(t, err)
				says("Web", domain.CheckOK) // which says nothing about how this incident ended
				v, err := db.Incident(f.ctx, i.ID)
				require(t, err)
				for _, ic := range v.Components {
					if ic.RecoveredAt == nil || ic.Unproven != (unproven && ic.ComponentID == p.ID) {
						t.Errorf("%+v", ic)
					}
				}
			})
		})
	}
}

// What keeps an incident open after a recovery does the same here.
func TestForgetTheLastCheck(t *testing.T) {
	for name, test := range map[string]struct {
		manual, byHand bool
		status         domain.IncidentStatus
		update         string
	}{
		"automatic":      {status: domain.IncidentMonitoring, update: "We don't see the problem any more. We're keeping an eye on it."},
		"with an impact": {byHand: true, status: domain.IncidentMonitoring, update: "Some services are still affected. We're keeping an eye on them."},
		"opened by hand": {manual: true, status: domain.IncidentTriggered},
	} {
		t.Run(name, func(t *testing.T) {
			storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
				f := setup(t, db, clk)
				p := f.component(t, "Photos", true)
				web := f.firing(t, "Web", &p.ID, domain.ImpactOutage)
				i, err := f.Open(f.ctx, domain.System, core.OpenIncident{Title: "Photos", Automatic: !test.manual, CheckIDs: []string{web.ID}})
				require(t, err)
				if test.byHand {
					_, err := f.SetComponentImpact(f.ctx, user, i.ID, p.ID, domain.ImpactDegraded)
					require(t, err)
				}
				clk.Advance(time.Minute)
				i, err = f.ForgetCheck(f.ctx, agent, i.ID, web.ID, "The alarm is gone.")
				require(t, err)
				if i.Status != test.status || (i.StableSince != nil) != !test.manual {
					t.Error(i.Status, i.StableSince)
				}
				updates, err := db.IncidentUpdates(f.ctx, i.ID)
				require(t, err)
				if test.update != "" && updates[0].Body != test.update || test.update == "" && len(updates) > 1 {
					t.Error(updates)
				}
			})
		})
	}
}
