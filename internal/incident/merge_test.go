package incident

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/correlate"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func (f *fixture) belongs(t *testing.T, c domain.Check, i string) {
	t.Helper()
	got, err := f.db.Check(f.ctx, c.ID)
	require(t, err)
	if got.IncidentID == nil || *got.IncidentID != i || got.LastIncidentID == nil || *got.LastIncidentID != i {
		t.Fatalf("%s does not belong to %s: %+v", c.Name, i, got)
	}
	links, err := f.db.IncidentChecks(f.ctx, i)
	require(t, err)
	for _, l := range links {
		if l.CheckID == c.ID {
			return
		}
	}
	t.Fatal("missing link", c.Name)
}

func TestMergeRecovery(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		ctx := f.ctx
		p, q := f.component(t, "Photos", true), f.component(t, "Search", true)
		x, y := f.firing(t, "web", &p.ID, domain.ImpactOutage), f.firing(t, "index", &q.ID, domain.ImpactDegraded)
		k := f.automatic(t, x)
		clk.Advance(time.Minute)
		a := f.automatic(t, y)
		clk.Advance(time.Minute)
		got, err := f.Merge(ctx, user, a.ID, k.ID, "One broken disk")
		require(t, err)
		if len(got.Components) != 2 || len(got.MergedFrom) != 1 || got.MergedFrom[0].Title != a.Title {
			t.Fatal(got)
		}
		f.belongs(t, y, k.ID)
		links, err := db.IncidentChecks(ctx, k.ID)
		require(t, err)
		if len(links) != 2 || !links[1].JoinedAt.Equal(a.OpenedAt) {
			t.Fatal(links)
		}
		f.updates(t, a.ID, 1)
		f.entry(t, a.ID, "Merged into #1")
		f.entry(t, k.ID, "Merged #2 into this incident")
		events, err := db.EventsAfter(ctx, 0, 100)
		require(t, err)
		merged := 0
		for _, e := range events {
			if e.Type == core.EventIncidentResolved {
				t.Fatal("announced a resolution")
			}
			if e.Type == core.EventIncidentMerged && e.IncidentID == a.ID && strings.Contains(string(e.Data), k.ID) {
				merged++
			}
		}
		if merged != 1 {
			t.Fatal("missing or duplicate merge event", merged)
		}
		engine := correlate.New(correlate.Deps{Store: db, Incidents: f, Projector: f.d.Projector, Settings: f.d.Settings, Publisher: f.d.Publisher, Clock: clk})
		tick := func(want domain.IncidentStatus) {
			t.Helper()
			_, err := engine.Tick(ctx)
			require(t, err)
			i, err := db.Incident(ctx, k.ID)
			require(t, err)
			if i.Status != want {
				t.Fatalf("got %s want %s", i.Status, want)
			}
		}
		f.observe(t, &x, domain.CheckOK)
		tick(domain.IncidentTriggered)
		clk.Advance(6 * time.Minute)
		tick(domain.IncidentTriggered)
		f.observe(t, &y, domain.CheckOK)
		tick(domain.IncidentMonitoring)
		clk.Advance(6 * time.Minute)
		tick(domain.IncidentResolved)
		clk.Advance(time.Minute)
		f.observe(t, &y, domain.CheckFiring)
		tick(domain.IncidentInvestigating)
		f.belongs(t, y, k.ID)
		a2, err := db.Incident(ctx, a.ID)
		require(t, err)
		if a2.Status.Open() || a2.MergedInto == nil || a2.MergedInto.ID != k.ID {
			t.Fatal(a2)
		}
	})
}

func TestMergeAndSeparate(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		ctx := f.ctx
		p, q := f.component(t, "Photos", true), f.component(t, "Files", false)
		x, y := f.firing(t, "web", &p.ID, domain.ImpactDegraded), f.firing(t, "storage", &q.ID, domain.ImpactOutage)
		a := f.automatic(t, x, y)
		_, err := f.SetComponentImpact(ctx, user, a.ID, p.ID, domain.ImpactOutage)
		require(t, err)
		_, err = f.SetOwner(ctx, user, a.ID, domain.OwnerUser, "ada")
		require(t, err)
		_, err = f.Edit(ctx, user, a.ID, core.IncidentEdit{HoldResolve: new(true), Severity: new(domain.SeverityCritical)})
		require(t, err)
		clk.Advance(time.Minute)
		k, err := f.Open(ctx, user, core.OpenIncident{Title: "Private host", Automatic: true, Public: new(false), Severity: domain.SeverityMinor, Components: []domain.IncidentComponent{{ComponentID: p.ID, Impact: domain.ImpactDegraded}}})
		require(t, err)
		_, err = f.SetStatus(ctx, user, k.ID, core.StatusChange{To: domain.IncidentMonitoring})
		require(t, err)
		f.observe(t, &y, domain.CheckOK)
		_, err = f.ClearChecks(ctx, a.ID, []domain.Check{y})
		require(t, err)
		clk.Advance(time.Minute)
		k, err = f.Merge(ctx, user, a.ID, k.ID, "Shared failure")
		require(t, err)
		if k.Status != domain.IncidentInvestigating || k.StableSince != nil || !k.HoldResolve || k.OwnerID != "ada" || !k.Public || k.PublicTitle != "" || !k.SeverityLocked || k.Severity != domain.SeverityCritical {
			t.Fatal(k)
		}
		for _, ic := range k.Components {
			if ic.ComponentID == p.ID && (!ic.AddedAt.Equal(a.OpenedAt) || *ic.ManualImpact != domain.ImpactOutage) {
				t.Fatal(ic)
			}
		}
		if strings.Contains(f.updates(t, k.ID, 1)[0].Body, "Private") {
			t.Fatal("internal title exposed")
		}
		check := func(err error) {
			t.Helper()
			if !errors.Is(err, domain.ErrConflict) || err.Error() != "This was merged into #2." {
				t.Fatal(err)
			}
		}
		_, err = f.Reopen(ctx, user, a.ID, "again")
		check(err)
		_, err = f.Edit(ctx, user, a.ID, core.IncidentEdit{Title: new("new")})
		check(err)
		_, err = f.SetStatus(ctx, user, a.ID, core.StatusChange{To: domain.IncidentResolved})
		check(err)
		_, err = f.Note(ctx, user, a.ID, core.TimelineNote{Title: "note"})
		check(err)
		_, err = f.PostUpdate(ctx, user, a.ID, "update")
		check(err)
		_, err = f.Merge(ctx, user, a.ID, k.ID, "again")
		check(err)
		_, err = f.Separate(ctx, agent, a.ID, "different")
		if !errors.Is(err, domain.ErrForbidden) {
			t.Fatal(err)
		}
		a, err = f.Separate(ctx, user, a.ID, "Different disks")
		require(t, err)
		if a.MergedInto != nil || !a.Status.Open() || len(a.Components) != 2 {
			t.Fatal(a)
		}
		if f.updates(t, a.ID, 2)[0].Body != "We're now looking into this separately." {
			t.Fatal("wrong reopening text")
		}
		for _, c := range []domain.Check{x, y} {
			f.belongs(t, c, a.ID)
		}
		links, err := db.IncidentChecks(ctx, a.ID)
		require(t, err)
		for _, l := range links {
			if (l.CheckID == y.ID) != (l.ClearedAt != nil) {
				t.Fatal(links)
			}
		}
		after, err := db.Incident(ctx, k.ID)
		require(t, err)
		if len(after.Components) != 1 || after.Components[0].EffectiveImpact() != domain.ImpactDegraded || after.Title != k.Title || after.OwnerID != k.OwnerID || !after.Public || after.Severity != k.Severity {
			t.Fatal(after)
		}
		links, err = db.IncidentChecks(ctx, k.ID)
		require(t, err)
		if len(links) != 0 {
			t.Fatal(links)
		}
	})
}

func TestMergeConflicts(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		k, a := f.automatic(t), f.automatic(t)
		refuse := func(from, to, want string) {
			t.Helper()
			_, err := f.Merge(f.ctx, user, from, to, "same")
			if !errors.Is(err, domain.ErrConflict) || err.Error() != want {
				t.Fatalf("got %v, want %s", err, want)
			}
		}
		refuse(k.ID, k.ID, "An incident can't be merged into itself.")
		_, err := f.SetStatus(f.ctx, user, a.ID, core.StatusChange{To: domain.IncidentResolved})
		require(t, err)
		refuse(k.ID, a.ID, "#2 is closed. Both incidents must be open.")
		_, err = f.Reopen(f.ctx, user, a.ID, "returned")
		require(t, err)
		_, err = f.Note(f.ctx, user, a.ID, core.TimelineNote{Kind: domain.TimelineNote, Data: map[string]any{"practice": true}})
		require(t, err)
		refuse(a.ID, k.ID, "A practice run can't be merged with a real incident.")
		_, err = f.Note(f.ctx, user, a.ID, core.TimelineNote{Kind: domain.TimelineNote, Data: map[string]any{"practice": false}})
		require(t, err)
		for tool, class := range map[string]domain.ToolClass{
			"run_command": domain.ClassDangerous, "docker_restart": domain.ClassOperate, "propose_change": domain.ClassWrite,
		} {
			c := domain.ToolCall{IncidentID: &a.ID, Tool: tool, Class: class, Status: domain.CallApproved, Args: []byte("{}")}
			require(t, db.InsertToolCall(f.ctx, &c))
			busy := "#2 is still busy with " + tool + ". Merge them when that's done."
			refuse(a.ID, k.ID, busy)
			require(t, db.StartToolCall(f.ctx, c.ID, clk.Now(), clk.Now().Add(time.Minute)))
			refuse(a.ID, k.ID, busy)
			require(t, db.FinishToolCall(f.ctx, c.ID, domain.CallSucceeded, domain.RanYes, "done", false))
		}
		require(t, db.InsertToolCall(f.ctx, &domain.ToolCall{IncidentID: &a.ID, Tool: "docker_list", Class: domain.ClassRead, Status: domain.CallRunning, Args: []byte("{}")}))
		_, err = f.Merge(f.ctx, user, a.ID, k.ID, "same")
		require(t, err)
	})
}

func TestMergeChain(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		c := f.firing(t, "disk", nil, domain.ImpactOutage)
		k, b, a := f.automatic(t), f.automatic(t), f.automatic(t, c)
		_, err := f.Merge(f.ctx, user, a.ID, b.ID, "disk")
		require(t, err)
		_, err = f.Merge(f.ctx, user, b.ID, k.ID, "disk")
		require(t, err)
		root, err := db.MergedInto(f.ctx, a.ID)
		require(t, err)
		family, err := db.MergedFrom(f.ctx, k.ID)
		require(t, err)
		if root.ID != k.ID || len(family) != 2 {
			t.Fatal(root, family)
		}
		f.belongs(t, c, k.ID)
		for _, i := range []*domain.Incident{b, a} {
			_, err = f.Separate(f.ctx, user, i.ID, "other")
			require(t, err)
			f.belongs(t, c, i.ID)
		}
	})
}

func TestMergeRaces(t *testing.T) {
	url := storetest.Postgres(t)
	clk := clock.NewFake(storetest.Start)
	open := func() *store.Store {
		db, err := store.Open(t.Context(), url, clk)
		require(t, err)
		t.Cleanup(func() { db.Close() })
		return db
	}
	db := open()
	require(t, db.Migrate(t.Context()))
	f := setup(t, db, clk)
	d := f.d
	d.Store = open()
	other := New(d)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	for _, what := range []string{"opposite", "resolve", "attach"} {
		t.Run(what, func(t *testing.T) {
			comp := f.component(t, what, true)
			c := f.firing(t, what, &comp.ID, domain.ImpactOutage)
			k, a := f.automatic(t, c), f.automatic(t)
			var extra domain.Check
			if what == "attach" {
				extra = f.firing(t, what+"-extra", &comp.ID, domain.ImpactOutage)
			}
			started := make(chan struct{})
			done := make(chan error, 1)
			go func() {
				close(started)
				var err error
				switch what {
				case "opposite":
					_, err = other.Merge(ctx, user, k.ID, a.ID, "same")
				case "resolve":
					_, err = other.SetStatus(ctx, user, a.ID, core.StatusChange{To: domain.IncidentResolved})
				case "attach":
					_, err = other.AttachChecks(ctx, a.ID, []domain.Check{extra}, "")
				}
				done <- err
			}()
			<-started
			_, mergeErr := f.Merge(ctx, user, a.ID, k.ID, "same")
			err := <-done
			for _, e := range []error{mergeErr, err} {
				if e != nil && !errors.Is(e, domain.ErrConflict) {
					t.Fatal(e)
				}
			}
			if what != "attach" && (err == nil) == (mergeErr == nil) {
				t.Fatal(mergeErr, err)
			}
			target := k.ID
			if what == "opposite" && err == nil {
				target = a.ID
			}
			f.belongs(t, c, target)
			if what == "attach" {
				if err != nil {
					// If the merge won, the correlator picks up the uncommitted attachment on its next pass.
					if mergeErr != nil {
						t.Fatal(err, mergeErr)
					}
					engine := correlate.New(correlate.Deps{Store: db, Incidents: f, Projector: f.d.Projector, Settings: f.d.Settings, Publisher: f.d.Publisher, Clock: clk})
					clk.Advance(2 * time.Minute)
					_, err = engine.Tick(ctx)
					require(t, err)
				}

				if mergeErr != nil {
					target = a.ID
				}
				f.belongs(t, extra, target)
				open, err := db.Incidents(ctx, store.IncidentFilter{Open: true, CheckIDs: []string{extra.ID}})
				require(t, err)
				if len(open) != 1 || open[0].ID != target {
					t.Fatal(open)
				}
			}
		})
	}
}

func TestMergePreservesLaterEdits(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		k, a := f.automatic(t), f.automatic(t)
		p := f.component(t, "Storage", true)
		set := func(id string, v domain.Impact) {
			_, err := f.SetComponentImpact(f.ctx, user, id, p.ID, v)
			require(t, err)
		}
		set(a.ID, domain.ImpactOutage)
		set(k.ID, domain.ImpactDegraded)
		_, err := f.Merge(f.ctx, user, a.ID, k.ID, "one disk")
		require(t, err)
		set(k.ID, domain.ImpactNone)
		set(k.ID, domain.ImpactOutage)
		_, err = f.Separate(f.ctx, user, a.ID, "different disks")
		require(t, err)
		after, err := db.Incident(f.ctx, k.ID)
		require(t, err)
		if len(after.Components) != 1 || after.Components[0].EffectiveImpact() != domain.ImpactOutage {
			t.Fatal(after)
		}
		_, err = f.Merge(f.ctx, user, a.ID, k.ID, "one disk")
		require(t, err)
		_, err = f.SetStatus(f.ctx, user, k.ID, core.StatusChange{To: domain.IncidentResolved})
		require(t, err)
		_, err = f.Separate(f.ctx, user, a.ID, "different disks")
		if !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), "#1 is closed") {
			t.Fatal(err)
		}
	})
}

func TestMergeKeepsTwoInternalIncidentsInternal(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		disk, photos := f.component(t, "Disk", false), f.component(t, "Photos", true)
		k := f.automatic(t, f.firing(t, "disk", &disk.ID, domain.ImpactOutage))
		a, err := f.Open(f.ctx, user, core.OpenIncident{
			Title: "Private report", Public: new(false),
			Components: []domain.IncidentComponent{{ComponentID: photos.ID, Impact: domain.ImpactOutage}},
		})
		require(t, err)
		_, err = f.Merge(f.ctx, user, a.ID, k.ID, "One disk")
		require(t, err)
		require(t, f.RefreshComponents(f.ctx, nil))
		got, err := db.Incident(f.ctx, k.ID)
		require(t, err)
		if got.Public {
			t.Fatal("the merge published an internal incident")
		}
		f.updates(t, k.ID, 0)
	})
}

func TestMergeDuringUpgrade(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		k, a := f.automatic(t), f.automatic(t)
		require(t, db.TouchReplica(f.ctx, "one", "1"))
		require(t, db.TouchReplica(f.ctx, "two", "2"))
		for _, by := range []domain.Actor{user, agent} {
			_, err := f.Merge(f.ctx, by, a.ID, k.ID, "same")
			if !errors.Is(err, domain.ErrConflict) || err.Error() != "Firstline is being updated. Try merging again later." {
				t.Fatal(err)
			}
		}
		clk.Advance(time.Minute)
		require(t, db.TouchReplica(f.ctx, "two", "2"))
		_, err := f.Merge(f.ctx, agent, a.ID, k.ID, "same")
		require(t, err)
	})
}

func TestSeparatePractice(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		k, a, real := f.automatic(t), f.automatic(t), f.automatic(t)
		for _, i := range []*domain.Incident{k, a} {
			_, err := f.Note(f.ctx, user, i.ID, core.TimelineNote{Kind: domain.TimelineNote, Data: map[string]any{"practice": true}})
			require(t, err)
		}
		_, err := f.Merge(f.ctx, user, a.ID, k.ID, "same")
		require(t, err)
		clk.Advance(time.Minute)
		_, err = f.Separate(f.ctx, user, a.ID, "different")
		require(t, err)
		practice, err := db.PracticeRuns(f.ctx, a.ID)
		require(t, err)
		if !practice.Last(a.ID) {
			t.Fatal("separation ended the drill")
		}
		_, err = f.Merge(f.ctx, user, a.ID, real.ID, "same")
		if !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), "practice") {
			t.Fatal(err)
		}
	})
}

func TestSeparateManualImpacts(t *testing.T) {
	for _, tc := range []struct {
		name string
		a, b domain.Impact
	}{
		{"equal", domain.ImpactOutage, domain.ImpactOutage},
		{"rising", domain.ImpactDegraded, domain.ImpactOutage},
		{"falling", domain.ImpactOutage, domain.ImpactDegraded},
	} {
		for first, order := range []string{"first", "second"} {
			t.Run(tc.name+"/"+order, func(t *testing.T) {
				storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
					f := setup(t, db, clk)
					p, h := f.component(t, "Photos", true), f.component(t, "Host", true)
					k := f.automatic(t, f.firing(t, "host", &h.ID, domain.ImpactOutage))
					impacts := []domain.Impact{tc.a, tc.b}
					var ids []string
					for _, impact := range impacts {
						i, err := f.Open(f.ctx, user, core.OpenIncident{Title: "Photos", Components: []domain.IncidentComponent{{ComponentID: p.ID, Impact: impact}}})
						require(t, err)
						ids = append(ids, i.ID)
						_, err = f.Merge(f.ctx, user, i.ID, k.ID, "host")
						require(t, err)
					}
					_, err := f.Separate(f.ctx, user, ids[first], "different")
					require(t, err)
					want := impacts[1-first]
					got, err := db.Incident(f.ctx, k.ID)
					require(t, err)
					if !slices.ContainsFunc(got.Components, func(v domain.IncidentComponent) bool {
						return v.ComponentID == p.ID && v.ManualImpact != nil && *v.ManualImpact == want
					}) {
						t.Fatalf("want Photos %s, got %+v", want, got.Components)
					}
					_, err = f.SetStatus(f.ctx, user, ids[first], core.StatusChange{To: domain.IncidentResolved})
					require(t, err)
					comp, err := db.Component(f.ctx, p.ID)
					require(t, err)
					if comp.Status != want.Status() {
						t.Fatal(comp.Status, want)
					}
					_, err = f.Separate(f.ctx, user, ids[1-first], "different")
					require(t, err)
					got, err = db.Incident(f.ctx, k.ID)
					require(t, err)
					if len(got.Components) != 1 || got.Components[0].ComponentID != h.ID {
						t.Fatal(got.Components)
					}
				})
			})
		}
	}
}

func TestSeparateRestoredImpact(t *testing.T) {
	for _, mode := range []string{"chain", "reopen"} {
		t.Run(mode, func(t *testing.T) {
			storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
				f := setup(t, db, clk)
				a, b := f.automatic(t), f.automatic(t)
				p := f.component(t, "Photos", true)
				_, err := f.SetComponentImpact(f.ctx, user, a.ID, p.ID, domain.ImpactOutage)
				require(t, err)
				_, err = f.Merge(f.ctx, user, a.ID, b.ID, "same")
				require(t, err)
				if mode == "chain" {
					k := f.automatic(t)
					_, err = f.Merge(f.ctx, user, b.ID, k.ID, "same")
					require(t, err)
					b, err = f.Separate(f.ctx, user, b.ID, "different")
				} else {
					_, err = f.SetStatus(f.ctx, user, b.ID, core.StatusChange{To: domain.IncidentResolved})
					require(t, err)
					b, err = f.Reopen(f.ctx, user, b.ID, "to separate")
				}
				require(t, err)
				if len(b.Components) != 1 || b.Components[0].EffectiveImpact() != domain.ImpactOutage {
					t.Fatal(b.Components)
				}
				_, err = f.Separate(f.ctx, user, a.ID, "different")
				require(t, err)
				got, err := db.Incident(f.ctx, b.ID)
				require(t, err)
				if len(got.Components) != 0 {
					t.Fatal(got.Components)
				}
			})
		})
	}
}

func TestMergeManualImpactIntoMonitoring(t *testing.T) {
	for _, mode := range []string{"by hand", "monitoring too"} {
		t.Run(mode, func(t *testing.T) {
			storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
				f := setup(t, db, clk)
				ctx := f.ctx
				p, q := f.component(t, "Photos", true), f.component(t, "Mail", true)
				x := f.firing(t, "web", &p.ID, domain.ImpactOutage)
				k := f.automatic(t, x)
				engine := correlate.New(correlate.Deps{Store: db, Incidents: f, Projector: f.d.Projector, Settings: f.d.Settings, Publisher: f.d.Publisher, Clock: clk})
				tick := func() { t.Helper(); _, err := engine.Tick(ctx); require(t, err) }
				clk.Advance(time.Minute)
				f.observe(t, &x, domain.CheckOK)
				tick()
				f.newest(t, k.ID, "Affected services have recovered. We're keeping an eye on them.")
				a, err := f.Open(ctx, user, core.OpenIncident{Title: "Mail is down", Public: new(true), Severity: domain.SeverityMajor, Components: []domain.IncidentComponent{{ComponentID: q.ID, Impact: domain.ImpactOutage}}})
				require(t, err)
				_, err = f.PostUpdate(ctx, user, a.ID, "Mail isn't arriving. We're looking into it.")
				require(t, err)
				if mode == "monitoring too" {
					_, err = f.SetStatus(ctx, user, a.ID, core.StatusChange{To: domain.IncidentMonitoring})
					require(t, err)
				}
				clk.Advance(time.Minute)
				_, err = f.Merge(ctx, user, a.ID, k.ID, "One broken disk")
				require(t, err)
				const correction = "Some services are still affected. We're keeping an eye on them."
				f.newest(t, k.ID, correction)
				tick()
				clk.Advance(10 * time.Minute)
				tick()
				i, err := db.Incident(ctx, k.ID)
				require(t, err)
				updates, err := db.IncidentUpdates(ctx, k.ID)
				require(t, err)
				if i.Status != domain.IncidentMonitoring || len(updates) != 3 || updates[0].Body != correction {
					t.Fatal(i.Status, updates)
				}
			})
		})
	}
}
