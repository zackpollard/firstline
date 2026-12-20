package incident

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/status"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func TestIncidentDaysAcrossRecoveryAndReopen(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		ctx := f.ctx
		p := f.component(t, "Photos", true)
		i, err := f.Open(ctx, user, core.OpenIncident{Title: "Disk failure", Announce: true, Components: []domain.IncidentComponent{{ComponentID: p.ID, Impact: domain.ImpactNone, ManualImpact: new(domain.ImpactDegraded)}}})
		require(t, err)
		f.updates(t, i.ID, 1)
		impact := func(to domain.Impact) {
			t.Helper()
			var err error
			i, err = f.SetComponentImpact(ctx, user, i.ID, p.ID, to)
			require(t, err)
			if i.SeverityLocked {
				t.Fatal("an automatic increase locked the severity")
			}
		}
		clk.Advance(time.Hour)
		impact(domain.ImpactNone)
		clk.Advance(48 * time.Hour)
		impact(domain.ImpactOutage)
		clk.Advance(time.Hour)
		impact(domain.ImpactNone)
		clk.Advance(time.Hour)
		impact(domain.ImpactDegraded)
		clk.Advance(time.Hour)
		i, err = f.SetStatus(ctx, user, i.ID, core.StatusChange{To: domain.IncidentResolved})
		require(t, err)
		clk.Advance(48 * time.Hour)
		i, err = f.Reopen(ctx, user, i.ID, "The disk failed again")
		require(t, err)
		f.updates(t, i.ID, 2)
		clk.Advance(time.Hour)
		rows, err := f.d.Projector.(*status.Service).Uptime(ctx, 5, p.ID)
		require(t, err)
		for n, day := range rows[0].Days {
			var want []int64
			if n == 0 || n == 2 {
				want = []int64{i.Number}
			}
			if !slices.Equal(day.IncidentNumber, want) {
				t.Errorf("day %d has incidents %v, want %v", n, day.IncidentNumber, want)
			}
		}
	})
}

func TestOpenStatesAndIdempotence(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		ctx := f.ctx
		i := f.automatic(t)
		for _, to := range []domain.IncidentStatus{domain.IncidentIdentified, domain.IncidentInvestigating, domain.IncidentTriggered, domain.IncidentMonitoring} {
			var err error
			i, err = f.SetStatus(ctx, user, i.ID, core.StatusChange{To: to, Reason: "New information"})
			require(t, err)
			if i.Status != to {
				t.Fatal(i)
			}
			again, err := f.SetStatus(ctx, user, i.ID, core.StatusChange{To: to, Reason: "New information"})
			require(t, err)
			if again.Version != i.Version {
				t.Fatal(again)
			}
		}
		i, err := f.ClearChecks(ctx, i.ID, nil)
		require(t, err)
		if i.StableSince == nil || i.Status != domain.IncidentMonitoring {
			t.Fatal(i)
		}
		i, err = f.SetStatus(ctx, domain.System, i.ID, core.StatusChange{To: domain.IncidentResolved, IfVersion: i.Version})
		require(t, err)
		clk.Advance(time.Hour)
		i, err = f.Reopen(ctx, user, i.ID, "Another problem")
		require(t, err)
		if i.StableSince != nil || i.ResolvedAt != nil {
			t.Fatal(i)
		}
		f.updates(t, i.ID, 0)
		_, err = f.Edit(ctx, user, i.ID, core.IncidentEdit{Severity: new(domain.Severity("high"))})
		invalid(t, err)
		_, err = f.SetOwner(ctx, user, i.ID, domain.OwnerUser, "")
		invalid(t, err)
		_, err = f.SetStatus(ctx, user, i.ID, core.StatusChange{To: "finished"})
		invalid(t, err)
		_, err = f.SetComponentImpact(ctx, user, i.ID, "missing", domain.Impact("broken"))
		invalid(t, err)
		if _, err := f.SetComponentImpact(ctx, user, i.ID, "missing", domain.ImpactOutage); !errors.Is(err, domain.ErrNotFound) {
			t.Fatal(err)
		}
		if _, err := f.Note(ctx, user, i.ID, core.TimelineNote{Title: "Bad data", Data: map[string]any{"unencodable": make(chan int)}}); err == nil {
			t.Fatal("invalid note accepted")
		}
		got, err := db.Incident(ctx, i.ID)
		require(t, err)
		if got.Version != i.Version {
			t.Fatal(got)
		}
	})
}

func TestCheckCountingAndDeletedChecks(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		p := f.component(t, "Photos", true)
		a := f.firing(t, "A", &p.ID, domain.ImpactOutage)
		b := f.firing(t, "B", &p.ID, domain.ImpactNone)
		c := f.firing(t, "C", &p.ID, domain.ImpactOutage)
		c.Muted = true
		require(t, db.ConfigureCheck(f.ctx, &c))
		f.observe(t, &a, domain.CheckOK)
		unmapped := f.firing(t, "Unmapped", nil, domain.ImpactOutage)
		i := f.automatic(t, unmapped)
		again, err := f.AttachChecks(f.ctx, i.ID, []domain.Check{a, b, c}, "")
		require(t, err)
		if again.Version != i.Version || again.Public || len(again.Components) > 0 {
			t.Fatal(again)
		}
		require(t, db.DeleteCheck(f.ctx, unmapped.ID))
		i, err = f.ClearChecks(f.ctx, i.ID, nil)
		require(t, err)
		if i.StableSince == nil || i.Status != domain.IncidentMonitoring {
			t.Fatal(i)
		}
	})
}

func TestConcurrentAttachments(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		p := f.component(t, "Photos", true)
		check := f.firing(t, "Web", &p.ID, domain.ImpactOutage)
		i := f.automatic(t)
		done := make(chan error, 2)
		for range 2 {
			go func() { _, err := New(f.d).AttachChecks(f.ctx, i.ID, []domain.Check{check}, ""); done <- err }()
		}
		require(t, <-done)
		require(t, <-done)
		current, err := db.Incident(f.ctx, i.ID)
		require(t, err)
		if current.Version != i.Version+1 || len(current.Components) != 1 || !current.Public {
			t.Fatal(current)
		}
		f.updates(t, i.ID, 1)
		entries, err := db.Timeline(f.ctx, i.ID, 0, 100)
		require(t, err)
		alerts := 0
		for _, e := range entries {
			if e.Kind == domain.TimelineAlert {
				alerts++
			}
		}
		if alerts != 1 {
			t.Fatal(entries)
		}
	})
}

func TestManualFloorThroughPartialRecovery(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		p := f.component(t, "Photos", true)
		byID := map[string]domain.Component{p.ID: p}
		a := f.firing(t, "Web", &p.ID, domain.ImpactDegraded)
		i := f.automatic(t, a)
		_, err := f.SetComponentImpact(f.ctx, agent, i.ID, p.ID, domain.ImpactDegraded)
		require(t, err)
		b := f.firing(t, "Storage", &p.ID, domain.ImpactOutage)
		_, err = f.AttachChecks(f.ctx, i.ID, []domain.Check{b}, "")
		require(t, err)
		check := func(check, manual, effective domain.Impact, title string) {
			t.Helper()
			got, err := db.Incident(f.ctx, i.ID)
			require(t, err)
			ic := got.Components[0]
			if ic.Impact != check || ic.ManualImpact == nil || *ic.ManualImpact != manual || ic.EffectiveImpact() != effective || ic.RecoveredAt != nil ||
				domain.PublicTitle(got, byID) != title {
				t.Fatal(ic, domain.PublicTitle(got, byID))
			}
			f.status(t, p.ID, effective.Status())
			data, err := json.Marshal(ic)
			require(t, err)
			var fields map[string]any
			require(t, json.Unmarshal(data, &fields))
			if fields["impact"] != string(effective) || fields["manualImpact"] != string(manual) || fields["checkImpact"] != string(check) || fields["manual"] != nil {
				t.Fatal(string(data))
			}
			clk.Advance(time.Minute)
		}
		check(domain.ImpactOutage, domain.ImpactDegraded, domain.ImpactOutage, "Photos is unavailable")
		f.observe(t, &b, domain.CheckOK)
		_, err = f.ClearChecks(f.ctx, i.ID, []domain.Check{b})
		require(t, err)
		check(domain.ImpactDegraded, domain.ImpactDegraded, domain.ImpactDegraded, "Photos is having problems")
		_, err = f.SetComponentImpact(f.ctx, user, i.ID, p.ID, domain.ImpactOutage)
		require(t, err)
		f.observe(t, &a, domain.CheckOK)
		i, err = f.ClearChecks(f.ctx, i.ID, []domain.Check{a})
		require(t, err)
		check(domain.ImpactNone, domain.ImpactOutage, domain.ImpactOutage, "Photos is unavailable")
		if domain.SeverityFor(i.Components, byID) != domain.SeverityMajor {
			t.Fatal(i)
		}
		_, err = f.SetStatus(f.ctx, domain.System, i.ID, core.StatusChange{To: domain.IncidentResolved})
		if !errors.Is(err, domain.ErrConflict) {
			t.Fatal(err)
		}
		_, err = f.SetStatus(f.ctx, user, i.ID, core.StatusChange{To: domain.IncidentResolved})
		require(t, err)
		i, err = f.Reopen(f.ctx, user, i.ID, "Checking")
		require(t, err)
		if i.Components[0].ManualImpact != nil || i.Components[0].RecoveredAt == nil {
			t.Fatal(i)
		}
		f.status(t, p.ID, domain.StatusOperational)
		rows, err := f.d.Projector.(*status.Service).Uptime(f.ctx, 1, p.ID)
		require(t, err)
		if day := rows[0].Days[0]; day.OutageSeconds != 120 || day.DegradedSecs != 60 || !slices.Equal(day.IncidentNumber, []int64{i.Number}) {
			t.Fatal(day)
		}
	})
}

func TestResolvedIncidentStillSaysWhatItHit(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		p, q := f.component(t, "Photos", true), f.component(t, "Files", true)
		byID := map[string]domain.Component{p.ID: p, q.ID: q}
		a, b := f.firing(t, "Web", &p.ID, domain.ImpactOutage), f.firing(t, "Sync", &q.ID, domain.ImpactDegraded)
		i := f.automatic(t, a, b)
		title := func(want string) {
			t.Helper()
			got, err := db.Incident(f.ctx, i.ID)
			require(t, err)
			if title := domain.PublicTitle(got, byID); title != want {
				t.Fatalf("got %q, want %q", title, want)
			}
		}
		title("Photos and Files are unavailable")
		f.observe(t, &a, domain.CheckOK)
		_, err := f.ClearChecks(f.ctx, i.ID, []domain.Check{a})
		require(t, err)
		title("Files is having problems")
		f.observe(t, &b, domain.CheckOK)
		_, err = f.ClearChecks(f.ctx, i.ID, []domain.Check{b})
		require(t, err)
		title("Photos and Files were unavailable")
		_, err = f.SetStatus(f.ctx, domain.System, i.ID, core.StatusChange{To: domain.IncidentResolved})
		require(t, err)
		title("Photos and Files were unavailable")
	})
}

func TestAutomaticTitleFollowsTheCauseUntilSomeoneNamesIt(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		sso, files, host := f.component(t, "Single sign-on", true), f.component(t, "Files", true), f.component(t, "Atlas", false)
		i := f.automatic(t, f.firing(t, "Login", &sso.ID, domain.ImpactOutage))
		title := func(want string) {
			t.Helper()
			got, err := db.Incident(f.ctx, i.ID)
			require(t, err)
			if got.Title != want {
				t.Fatalf("got %q, want %q", got.Title, want)
			}
		}
		_, err := f.AttachChecks(f.ctx, i.ID, []domain.Check{f.firing(t, "Ping", &host.ID, domain.ImpactOutage)}, host.ID)
		require(t, err)
		title("Atlas is down, affecting Single sign-on")
		_, err = f.Edit(f.ctx, user, i.ID, core.IncidentEdit{Title: new("Atlas lost power")})
		require(t, err)
		_, err = f.AttachChecks(f.ctx, i.ID, []domain.Check{f.firing(t, "Sync", &files.ID, domain.ImpactOutage)}, "")
		require(t, err)
		title("Atlas lost power")
	})
}

func TestAutomaticTitleKeepsUpWithItsComponents(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		mail, photos, host := f.component(t, "Mail", true), f.component(t, "Photos", true), f.component(t, "Atlas", false)
		i := f.automatic(t, f.firing(t, "Ping", &host.ID, domain.ImpactOutage))
		_, err := f.AttachChecks(f.ctx, i.ID, []domain.Check{f.firing(t, "Web", &photos.ID, domain.ImpactOutage), f.firing(t, "IMAP", &mail.ID, domain.ImpactOutage)}, host.ID)
		require(t, err)
		refreshed := func(want string) int64 {
			t.Helper()
			require(t, f.RefreshComponents(f.ctx, nil))
			got, err := db.Incident(f.ctx, i.ID)
			require(t, err)
			if got.Title != want {
				t.Fatalf("got %q, want %q", got.Title, want)
			}
			return got.Version
		}
		joined, err := db.Incident(f.ctx, i.ID)
		require(t, err)
		if version := refreshed("Atlas is down, affecting Mail and Photos"); joined.Title != "Atlas is down, affecting Mail and Photos" || version != joined.Version {
			t.Fatalf("%q changed though nothing else did", joined.Title)
		}
		files := f.component(t, "Files", true)
		clk.Advance(time.Minute)
		i, err = f.SetComponentImpact(f.ctx, agent, i.ID, files.ID, domain.ImpactDegraded)
		require(t, err)
		if i.Title != "Atlas is down, affecting Mail, Photos and Files" {
			t.Fatal(i.Title)
		}
		host.Name = "Titan"
		require(t, db.PutComponent(f.ctx, &host))
		refreshed("Titan is down, affecting Mail, Photos and Files")

		// Someone can settle for the title it has.
		_, err = f.Edit(f.ctx, user, i.ID, core.IncidentEdit{Title: new("Titan is down, affecting Mail, Photos and Files")})
		require(t, err)
		f.entry(t, i.ID, "Title locked")
		host.Name = "Atlas"
		require(t, db.PutComponent(f.ctx, &host))
		refreshed("Titan is down, affecting Mail, Photos and Files")
	})
}
