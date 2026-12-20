package incident

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func TestSeverityAndVisibility(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		ctx := f.ctx
		p := f.component(t, "Photos", true)
		critical := f.component(t, "Database", false)
		critical.Critical = true
		require(t, db.PutComponent(ctx, &critical))
		a := f.firing(t, "Web", &p.ID, domain.ImpactDegraded)
		i := f.automatic(t, a)
		if !i.Public || i.Severity != domain.SeverityMinor || i.SeverityLocked {
			t.Fatal(i)
		}
		if f.updates(t, i.ID, 1)[0].Body != "We're investigating a problem with Photos." {
			t.Fatal(i)
		}
		a.ReportedImpact = domain.ImpactOutage
		f.observe(t, &a, domain.CheckFiring)
		i, err := f.AttachChecks(ctx, i.ID, []domain.Check{a}, "")
		require(t, err)
		if i.Severity != domain.SeverityMajor || i.Components[0].Impact != domain.ImpactOutage {
			t.Fatal(i)
		}
		minor := domain.SeverityMinor
		for _, by := range []domain.Actor{agent, token, domain.System} {
			_, err := f.Edit(ctx, by, i.ID, core.IncidentEdit{Severity: &minor})
			invalid(t, err)
			got, err := f.Edit(ctx, by, i.ID, core.IncidentEdit{Severity: new(domain.SeverityCritical)})
			require(t, err)
			if got.SeverityLocked {
				t.Fatal(got)
			}
		}
		i, err = f.Edit(ctx, user, i.ID, core.IncidentEdit{Severity: &minor, Public: new(false), HoldResolve: new(true), Title: new("New title"), Summary: new("Details"), Reason: "Planned"})
		require(t, err)
		if !i.SeverityLocked || i.Severity != minor || i.Public || !i.PublicLocked || !i.HoldResolve || i.Title != "New title" || i.Summary != "Details" {
			t.Fatal(i)
		}
		b := f.firing(t, "Backend", &critical.ID, domain.ImpactOutage)
		i, err = f.AttachChecks(ctx, i.ID, []domain.Check{b}, "")
		require(t, err)
		if i.Public || i.Severity != minor {
			t.Fatal(i)
		}
		f.updates(t, i.ID, 1)
		if _, err := f.PostUpdate(ctx, user, i.ID, "Now internal"); !errors.Is(err, domain.ErrConflict) {
			t.Fatal(err)
		}
		j, err := f.Open(ctx, agent, core.OpenIncident{Title: "Backend problems", Components: []domain.IncidentComponent{{ComponentID: critical.ID, Impact: domain.ImpactNone, ManualImpact: new(domain.ImpactOutage)}}})
		require(t, err)
		if j.Severity != domain.SeverityCritical || j.Public {
			t.Fatal(j)
		}
	})
}

func TestManualImpactAndPostmortem(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		ctx := f.ctx
		p := f.component(t, "Photos", true)
		i, err := f.Open(ctx, user, core.OpenIncident{Title: "Manual", Severity: domain.SeverityMinor})
		require(t, err)
		i, err = f.SetComponentImpact(ctx, agent, i.ID, p.ID, domain.ImpactOutage)
		require(t, err)
		if !i.Public || !i.SeverityLocked || i.Severity != domain.SeverityMinor || i.Components[0].ManualImpact == nil {
			t.Fatal(i)
		}
		f.updates(t, i.ID, 0)
		f.status(t, p.ID, domain.StatusOutage)
		i, err = f.ClearChecks(ctx, i.ID, nil)
		require(t, err)
		if i.StableSince != nil || i.Components[0].RecoveredAt != nil || i.Status != domain.IncidentTriggered {
			t.Fatal(i)
		}
		clk.Advance(time.Minute)
		i, err = f.SetComponentImpact(ctx, user, i.ID, p.ID, domain.ImpactNone)
		require(t, err)
		if len(i.Components) != 1 || i.Components[0].RecoveredAt == nil || !i.Components[0].RecoveredAt.Equal(clk.Now()) || i.Components[0].ManualImpact != nil {
			t.Fatal(i)
		}
		f.status(t, p.ID, domain.StatusOperational)
		version := i.Version
		clk.Advance(time.Minute)
		i, err = f.SetComponentImpact(ctx, user, i.ID, p.ID, domain.ImpactNone)
		require(t, err)
		if i.Version != version {
			t.Fatal(i)
		}
		i, err = f.SetComponentImpact(ctx, agent, i.ID, p.ID, domain.ImpactDegraded)
		require(t, err)
		if i.Components[0].RecoveredAt != nil {
			t.Fatal(i)
		}
		f.status(t, p.ID, domain.StatusDegraded)
		i, err = f.SetStatus(ctx, user, i.ID, core.StatusChange{To: domain.IncidentResolved})
		require(t, err)
		f.status(t, p.ID, domain.StatusOperational)
		i, err = f.Reopen(ctx, user, i.ID, "Again")
		require(t, err)
		f.updates(t, i.ID, 0)
		if _, err = f.SetPostmortem(ctx, agent, i.ID, "Draft", false); err != nil {
			t.Fatal(err)
		}
		for _, by := range []domain.Actor{agent, token, domain.System} {
			if _, err := f.SetPostmortem(ctx, by, i.ID, "Published", true); !errors.Is(err, domain.ErrForbidden) {
				t.Fatal(err)
			}
		}
		i, err = f.SetPostmortem(ctx, user, i.ID, "Published", true)
		require(t, err)
		for _, by := range []domain.Actor{agent, token, domain.System} {
			if _, err := f.SetPostmortem(ctx, by, i.ID, "Replace", false); !errors.Is(err, domain.ErrForbidden) {
				t.Fatal(err)
			}
		}
		got, err := db.Incident(ctx, i.ID)
		require(t, err)
		if !got.PostmortemPublic || got.Postmortem != "Published" {
			t.Fatal(got)
		}
	})
}

func TestInternalNotesAndPublicText(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		ctx := f.ctx
		f.component(t, "Atlas", false)
		require(t, db.CreateRunner(ctx, &domain.Runner{Name: "Hermes"}))
		require(t, db.PutSetting(ctx, "statusPage", map[string]any{"privateMatches": []string{"Blackbird"}}, false))
		i := f.automatic(t)
		i, err := f.SetStatus(ctx, user, i.ID, core.StatusChange{To: domain.IncidentIdentified, PublicBody: "Internal details"})
		require(t, err)
		if e := f.entry(t, i.ID, "Internal note"); e.Body != "Internal details" {
			t.Fatal(e)
		}
		if _, err := f.PostUpdate(ctx, agent, i.ID, "Internal"); !errors.Is(err, domain.ErrConflict) {
			t.Fatal(err)
		}
		note, err := f.Note(ctx, agent, i.ID, core.TimelineNote{Kind: domain.TimelineTool, Title: "Checked disk space", Data: map[string]any{"toolCallId": "call"}})
		require(t, err)
		if note.Seq == 0 || note.Actor != agent || note.IncidentID != i.ID || !strings.Contains(string(note.Data), "call") {
			t.Fatal(note)
		}
		i, err = f.Edit(ctx, user, i.ID, core.IncidentEdit{Public: new(true)})
		require(t, err)
		u := f.updates(t, i.ID, 1)[0]
		if u.Body != "We're investigating a problem." {
			t.Fatal(u)
		}
		for _, by := range []domain.Actor{agent, token} {
			for _, text := range []string{"Atlas", "Hermes", "Blackbird", "192.168.1.2", "box.private", "/var/log/test", "PASSWORD=hidden"} {
				_, err := f.Open(ctx, by, core.OpenIncident{Title: "Internal", PublicTitle: text})
				invalid(t, err)
				_, err = f.Edit(ctx, by, i.ID, core.IncidentEdit{PublicTitle: &text})
				invalid(t, err)
				_, err = f.PostUpdate(ctx, by, i.ID, text)
				invalid(t, err)
				_, err = f.EditUpdate(ctx, by, u.ID, text)
				invalid(t, err)
				_, err = f.SetStatus(ctx, by, i.ID, core.StatusChange{To: domain.IncidentMonitoring, PublicBody: text})
				invalid(t, err)
			}
		}
		current, err := db.Incident(ctx, i.ID)
		require(t, err)
		if current.Version != i.Version || current.Status != domain.IncidentIdentified || current.PublicTitle != "" {
			t.Fatal(current)
		}
		f.updates(t, i.ID, 1)
		for _, by := range []domain.Actor{user, domain.System} {
			_, err := f.PostUpdate(ctx, by, i.ID, "Atlas")
			require(t, err)
		}
		u2, err := f.PostUpdate(ctx, token, i.ID, "See https://status.example.com/")
		require(t, err)
		edited, err := f.EditUpdate(ctx, agent, u2.ID, "Service is improving.")
		require(t, err)
		if edited.Actor != token || edited.EditedAt == nil || edited.Body != "Service is improving." {
			t.Fatal(edited)
		}
		i, err = f.SetStatus(ctx, agent, i.ID, core.StatusChange{To: domain.IncidentMonitoring, PublicBody: "Watching closely."})
		require(t, err)
		i, err = f.SetStatus(ctx, user, i.ID, core.StatusChange{To: domain.IncidentInvestigating})
		require(t, err)
		i, err = f.ClearChecks(ctx, i.ID, nil)
		require(t, err)
		if i.Status != domain.IncidentMonitoring {
			t.Fatal(i)
		}
		f.updates(t, i.ID, 5)
	})
}

func TestJoinedTransactionRollsBack(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		p := f.component(t, "Photos", true)
		a := f.firing(t, "Web", &p.ID, domain.ImpactOutage)
		stop := errors.New("stop before commit")
		err := db.Tx(f.ctx, func(ctx context.Context) error {
			i, err := f.Open(ctx, domain.System, core.OpenIncident{Title: "Failure", Automatic: true, CheckIDs: []string{a.ID}})
			if err != nil {
				return err
			}
			if _, err = f.Note(ctx, user, i.ID, core.TimelineNote{Kind: domain.TimelineNote, Title: "Note"}); err != nil {
				return err
			}
			c, err := db.Component(ctx, p.ID)
			if err != nil {
				return err
			}
			if c.Status != domain.StatusOutage {
				t.Fatal(c)
			}
			return stop
		})
		if !errors.Is(err, stop) {
			t.Fatal(err)
		}
		list, err := db.Incidents(f.ctx, store.IncidentFilter{})
		require(t, err)
		seq, err := db.LastEventSeq(f.ctx)
		require(t, err)
		check, err := db.Check(f.ctx, a.ID)
		require(t, err)
		if len(list) != 0 || seq != 0 || check.IncidentID != nil {
			t.Fatal(list, seq, check)
		}
		f.status(t, p.ID, domain.StatusOperational)
	})
}

func TestCheckCannotRemoveHandSetImpact(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		for _, by := range []domain.Impact{domain.ImpactNone, domain.ImpactDegraded} {
			p := f.component(t, "Photos-"+string(by), true)
			a := f.firing(t, "Web-"+string(by), &p.ID, domain.ImpactOutage)
			i := f.automatic(t, a)
			_, err := f.SetComponentImpact(f.ctx, user, i.ID, p.ID, domain.ImpactOutage)
			require(t, err)
			i, err = f.SetComponentImpact(f.ctx, agent, i.ID, p.ID, by)
			require(t, err)
			if i.Components[0].EffectiveImpact() != domain.ImpactOutage || (i.Components[0].ManualImpact == nil) != (by == domain.ImpactNone) {
				t.Fatal(i.Components)
			}
			i, err = f.AttachChecks(f.ctx, i.ID, []domain.Check{a}, "")
			require(t, err)
			if i.Components[0].Impact != domain.ImpactOutage || i.Components[0].RecoveredAt != nil {
				t.Fatal(i.Components)
			}
			f.observe(t, &a, domain.CheckOK)
			i, err = f.ClearChecks(f.ctx, i.ID, []domain.Check{a})
			require(t, err)
			ic := i.Components[0]
			if ic.Impact != domain.ImpactNone || ic.EffectiveImpact() != by || (ic.RecoveredAt != nil) != (by == domain.ImpactNone) {
				t.Error(by, i.Components)
			}
			f.status(t, p.ID, by.Status())
		}
	})
}

// An outage that recovered doesn't make a later slowdown an outage.
func TestReturningComponentHasItsNewImpact(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		p := f.component(t, "Photos", true)
		a := f.firing(t, "Web", &p.ID, domain.ImpactOutage)
		i := f.automatic(t, a)
		f.observe(t, &a, domain.CheckOK)
		_, err := f.ClearChecks(f.ctx, i.ID, []domain.Check{a})
		require(t, err)
		a.ReportedImpact = domain.ImpactDegraded
		f.observe(t, &a, domain.CheckFiring)
		i, err = f.AttachChecks(f.ctx, i.ID, []domain.Check{a}, "")
		require(t, err)
		f.status(t, p.ID, domain.StatusDegraded)
		if i.Components[0].Impact != domain.ImpactDegraded || i.Severity != domain.SeverityMajor {
			t.Fatal(i)
		}
		_, err = f.Edit(f.ctx, agent, i.ID, core.IncidentEdit{Severity: new(domain.SeverityMinor)})
		require(t, err)
	})
}

func TestSeverityLockNamesTheUser(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		ada := domain.User{Name: "Ada", Email: "ada@example.org"}
		require(t, db.PutUser(f.ctx, &ada))
		i, err := f.Open(f.ctx, domain.UserActor(ada.ID), core.OpenIncident{Title: "Slow", Severity: domain.SeverityMinor})
		require(t, err)
		for _, name := range []string{"Ada", "grace"} {
			for _, by := range []domain.Actor{agent, token, domain.System} {
				_, err = f.Edit(f.ctx, by, i.ID, core.IncidentEdit{Severity: new(domain.SeverityCritical)})
				if !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), "Ask") {
					t.Fatalf("%s changing severity locked by %s: %v", by.Kind, name, err)
				}
			}
			i, err = f.Edit(f.ctx, domain.UserActor("grace"), i.ID, core.IncidentEdit{Severity: new(domain.SeverityMajor)})
			require(t, err)
			if i.Severity != domain.SeverityMajor || !i.SeverityLocked {
				t.Fatal(i)
			}
		}
	})
}

func TestPostmortemNeedsPublicIncident(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		i := f.automatic(t)
		if _, err := f.SetPostmortem(f.ctx, user, i.ID, "Details", true); !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), "incident public") {
			t.Fatal(err)
		}
		visibility := func(public bool) {
			t.Helper()
			var err error
			i, err = f.Edit(f.ctx, user, i.ID, core.IncidentEdit{Public: &public})
			require(t, err)
			if i.Public != public || i.PostmortemPublic {
				t.Fatal(i)
			}
		}
		visibility(true)
		_, err := f.SetPostmortem(f.ctx, user, i.ID, "Details", true)
		require(t, err)
		visibility(false)
		visibility(true)
		if i.Postmortem != "Details" {
			t.Fatal(i)
		}
		f.entry(t, i.ID, "Postmortem made internal")
	})
}

func TestNeverSayAppliesToEveryAuthor(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		ctx := f.ctx
		i, err := f.Open(ctx, user, core.OpenIncident{Title: "Internal", Public: new(true)})
		require(t, err)
		old, err := f.PostUpdate(ctx, user, i.ID, "Atlas is offline.")
		require(t, err)
		require(t, db.PutSetting(ctx, "statusPage", map[string]any{"neverSay": []string{"Atlas", "Blue Sky", "X"}}, false))
		for _, by := range []domain.Actor{user, agent, token, domain.System} {
			for _, tc := range []struct{ text, word string }{
				{"We use ATLAS.", "Atlas"}, {"At**la**s", "Atlas"}, {"Atl&#97;s", "Atlas"}, {"a Blue   SKY event", "Blue Sky"}, {"Check x.", "X"},
			} {
				_, err := f.PostUpdate(ctx, by, i.ID, tc.text)
				invalid(t, err)
				if !strings.Contains(err.Error(), tc.word) {
					t.Error(by, err)
				}
			}
		}
		_, err = f.EditUpdate(ctx, user, old.ID, "Atlas is back.")
		invalid(t, err)
		_, err = f.Edit(ctx, user, i.ID, core.IncidentEdit{PublicTitle: new("Atlas")})
		invalid(t, err)
		_, err = f.SetStatus(ctx, user, i.ID, core.StatusChange{To: domain.IncidentResolved, PublicBody: "Using Atlas"})
		invalid(t, err)
		_, err = f.SetPostmortem(ctx, user, i.ID, "Using Atlas", true)
		invalid(t, err)
		_, err = f.SetPostmortem(ctx, user, i.ID, "Using Atlas", false)
		require(t, err)
		kept, err := db.Update(ctx, old.ID)
		require(t, err)
		current, err := db.Incident(ctx, i.ID)
		require(t, err)
		if kept.Body != old.Body || current.Status != i.Status || current.PostmortemPublic {
			t.Fatal(kept, current)
		}
		_, err = f.PostUpdate(ctx, user, i.ID, "SuperAtlas Atlas2 éAtlas blue skylight box")
		require(t, err)
	})
}

// A title written while the incident was internal has never been public, so a word that was
// forbidden since then can't come out when the incident turns public by itself.
func TestOldTitleKeepsWordsPrivate(t *testing.T) {
	for _, how := range []string{"reopened", "a public component joins"} {
		t.Run(how, func(t *testing.T) {
			storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
				f := setup(t, db, clk)
				photos, mail := f.component(t, "Photos", false), f.component(t, "Mail", true)
				i, err := f.Open(f.ctx, user, core.OpenIncident{Title: "Disk", Components: []domain.IncidentComponent{{ComponentID: photos.ID, Impact: domain.ImpactOutage}}})
				require(t, err)
				_, err = f.Edit(f.ctx, user, i.ID, core.IncidentEdit{PublicTitle: new("Atlas is offline")})
				require(t, err)
				require(t, db.PutSetting(f.ctx, "statusPage", map[string]any{"neverSay": []string{"Atlas"}}, false))
				want := "Photos and Mail are unavailable"
				if how == "reopened" {
					want = "Photos is unavailable"
					_, err = f.SetStatus(f.ctx, user, i.ID, core.StatusChange{To: domain.IncidentResolved})
					require(t, err)
				}
				photos.Public = true
				require(t, db.PutComponent(f.ctx, &photos))
				if how == "reopened" {
					i, err = f.Reopen(f.ctx, user, i.ID, "")
				} else {
					i, err = f.SetComponentImpact(f.ctx, user, i.ID, mail.ID, domain.ImpactOutage)
				}
				require(t, err)
				byID, err := f.components(f.ctx)
				require(t, err)
				if got := domain.PublicTitle(*i, byID); !i.Public || got != want {
					t.Errorf("public %v: %q, want %q", i.Public, got, want)
				}
			})
		})
	}
}
