package incident

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/api"
	"github.com/zackpollard/firstline/internal/bus"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/status"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/vault"
)

var _ api.MaintenanceService = (*Maintenance)(nil)

var (
	user  = domain.UserActor("ada")
	agent = domain.AgentActor("run")
	token = domain.Actor{Kind: domain.ActorToken, ID: "tok"}
)

func require(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func invalid(t *testing.T, err error) {
	t.Helper()
	if _, ok := errors.AsType[*domain.InvalidError](err); !ok {
		t.Fatalf("expected a validation error, got %v", err)
	}
}

type fixture struct {
	*Service
	ctx    context.Context
	db     *store.Store
	clk    *clock.Fake
	source domain.Source
}

func setup(t *testing.T, db *store.Store, clk *clock.Fake) *fixture {
	t.Helper()
	pub := bus.New(db, slog.Default())
	settings := vault.New(db, nil, nil)
	projection := status.New(status.Deps{Store: db, Clock: clk, Settings: settings, Publisher: pub})
	d := Deps{Store: db, Clock: clk, Publisher: pub, Projector: projection, Settings: settings, AllowedHosts: []string{"status.example.com"}}
	f := &fixture{Service: New(d), ctx: t.Context(), db: db, clk: clk, source: domain.Source{Kind: "webhook", Name: "Example", Enabled: true}}
	require(t, db.CreateSource(f.ctx, &f.source, "hash"))
	return f
}
func (f *fixture) component(t *testing.T, name string, public bool, upstream ...string) domain.Component {
	t.Helper()
	c := domain.Component{Name: name, Slug: strings.ToLower(name), Public: public, DependsOn: upstream}
	require(t, f.db.PutComponent(f.ctx, &c))
	return c
}
func (f *fixture) firing(t *testing.T, name string, id *string, impact domain.Impact) domain.Check {
	t.Helper()
	c := domain.Check{Name: name, ExternalKey: name, SourceID: f.source.ID, ComponentID: id, State: domain.CheckFiring, ReportedImpact: impact}
	require(t, f.db.CreateCheck(f.ctx, &c))
	return c
}
func (f *fixture) observe(t *testing.T, c *domain.Check, state domain.CheckState) {
	t.Helper()
	c.State, c.StateSince = state, f.clk.Now()
	require(t, f.db.ObserveCheck(f.ctx, c))
}
func (f *fixture) automatic(t *testing.T, checks ...domain.Check) *domain.Incident {
	t.Helper()
	i, err := f.Open(f.ctx, domain.System, core.OpenIncident{Title: "Internal alert on atlas", Automatic: true, CheckIDs: checkIDs(checks)})
	require(t, err)
	return i
}
func (f *fixture) updates(t *testing.T, id string, n int) []domain.Update {
	t.Helper()
	u, err := f.db.IncidentUpdates(f.ctx, id)
	require(t, err)
	if len(u) != n {
		t.Fatalf("got %d updates, want %d: %+v", len(u), n, u)
	}
	return u
}
func (f *fixture) entry(t *testing.T, id, title string) domain.TimelineEntry {
	t.Helper()
	entries, err := f.db.Timeline(f.ctx, id, 0, 100)
	require(t, err)
	for _, e := range entries {
		if e.Title == title {
			return e
		}
	}
	t.Fatalf("missing %q in %+v", title, entries)
	return domain.TimelineEntry{}
}
func (f *fixture) status(t *testing.T, id string, want domain.ComponentStatus) {
	t.Helper()
	c, err := f.db.Component(f.ctx, id)
	require(t, err)
	if c.Status != want {
		t.Fatalf("%s is %s, want %s", c.Name, c.Status, want)
	}
}

func TestAttachAndRecover(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		ctx := f.ctx
		host := f.component(t, "Atlas", false)
		p := f.component(t, "Photos", true)
		m := f.component(t, "Mail", true)
		h := f.firing(t, "Internal", &host.ID, domain.ImpactOutage)
		a := f.firing(t, "Photos web", &p.ID, domain.ImpactDegraded)
		b := f.firing(t, "Photos API", &p.ID, domain.ImpactDegraded)
		mail := f.firing(t, "Mail", &m.ID, domain.ImpactOutage)
		inc := f.automatic(t, h)
		if inc.Public || inc.Severity != domain.SeverityMinor || inc.Status != domain.IncidentTriggered || inc.Version != 1 {
			t.Fatal(inc)
		}
		f.updates(t, inc.ID, 0)
		clk.Advance(time.Second)
		i, err := f.AttachChecks(ctx, inc.ID, []domain.Check{a, b, mail, a}, host.ID)
		require(t, err)
		if !i.Public || i.PublicLocked || i.PublicTitle != "" || i.Severity != domain.SeverityMajor || !i.Components[0].Root || len(i.Components) != 3 {
			t.Fatal(i)
		}
		u := f.updates(t, i.ID, 1)[0]
		if u.Body != "We're investigating a problem with Photos and Mail." || u.Status != "investigating" || u.Actor != domain.System {
			t.Fatal(u)
		}
		f.status(t, p.ID, domain.StatusDegraded)
		f.entry(t, i.ID, "Photos and Mail are affected")
		e := f.entry(t, i.ID, "Severity raised from minor to major")
		var data map[string]any
		require(t, json.Unmarshal(e.Data, &data))
		if data["from"] != "minor" || data["to"] != "major" {
			t.Fatal(data)
		}
		before, err := db.LastEventSeq(ctx)
		require(t, err)
		again, err := f.AttachChecks(ctx, i.ID, []domain.Check{a, b, mail}, host.ID)
		require(t, err)
		after, err := db.LastEventSeq(ctx)
		require(t, err)
		if again.Version != i.Version || before != after {
			t.Fatal("duplicate attach wrote changes")
		}
		if _, err := f.Open(ctx, domain.System, core.OpenIncident{Title: "duplicate", Automatic: true, CheckIDs: []string{a.ID}}); !errors.Is(err, domain.ErrConflict) {
			t.Fatal(err)
		}
		clk.Advance(time.Minute)
		f.observe(t, &a, domain.CheckOK)
		i, err = f.ClearChecks(ctx, i.ID, []domain.Check{a, b})
		require(t, err)
		if i.StableSince != nil || i.Components[1].RecoveredAt != nil {
			t.Fatal(i)
		}
		e = f.entry(t, i.ID, "Check “Photos web” recovered")
		if !strings.Contains(string(e.Data), a.ID) {
			t.Fatal(e)
		}
		b.Muted = true
		require(t, db.ConfigureCheck(ctx, &b))
		f.observe(t, &mail, domain.CheckUnknown)
		require(t, db.DeleteCheck(ctx, h.ID))
		i, err = f.ClearChecks(ctx, i.ID, []domain.Check{mail, b})
		require(t, err)
		if i.Status != domain.IncidentMonitoring || i.StableSince == nil || !i.StableSince.Equal(clk.Now()) || i.Severity != domain.SeverityMajor {
			t.Fatal(i)
		}
		for _, v := range i.Components {
			if v.RecoveredAt == nil {
				t.Fatal(v)
			}
		}
		f.status(t, p.ID, domain.StatusOperational)
		// One was muted and nobody watches the other any more, so nothing says that they work.
		f.entry(t, i.ID, "Check “Photos API” no longer counts")
		if u := f.updates(t, i.ID, 2)[0]; u.Body != "We don't see the problem any more. We're keeping an eye on it." || u.Status != "monitoring" {
			t.Fatal(u)
		}
		clk.Advance(time.Minute)
		again, err = New(f.d).ClearChecks(ctx, i.ID, nil)
		require(t, err)
		if again.Version != i.Version || !again.StableSince.Equal(*i.StableSince) {
			t.Fatal(again)
		}
		f.observe(t, &a, domain.CheckFiring)
		i, err = f.AttachChecks(ctx, i.ID, []domain.Check{a}, p.ID)
		require(t, err)
		if i.StableSince != nil || i.Status != domain.IncidentInvestigating {
			t.Fatal(i)
		}
		links, err := db.IncidentChecks(ctx, i.ID)
		require(t, err)
		if len(links) != 3 || links[2].CheckID != a.ID || links[2].ClearedAt != nil || !links[2].JoinedAt.Equal(clk.Now()) {
			t.Fatal(links)
		}
		saved, err := db.Incident(ctx, i.ID)
		require(t, err)
		if saved.Components[0].ComponentID != p.ID || !saved.Components[0].Root || saved.Components[0].RecoveredAt != nil || saved.Components[1].Root {
			t.Fatal(saved)
		}
		f.updates(t, i.ID, 3)
	})
}

func TestResolutionAndReopen(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		ctx := f.ctx
		p := f.component(t, "Photos", true)
		a := f.firing(t, "Web", &p.ID, domain.ImpactOutage)
		b := f.firing(t, "API", &p.ID, domain.ImpactOutage)
		i := f.automatic(t, a, b)
		f.status(t, p.ID, domain.StatusOutage)
		if _, err := f.Reopen(ctx, user, i.ID, ""); !errors.Is(err, domain.ErrConflict) {
			t.Fatal(err)
		}
		for _, by := range []domain.Actor{agent, token, domain.System, user} {
			var ids []string
			if by != user {
				ids = []string{a.ID, b.ID}
			}
			_, err := f.SetStatus(ctx, by, i.ID, core.StatusChange{To: domain.IncidentResolved, ClearChecks: ids})
			if !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), "Web") || !strings.Contains(err.Error(), "API") {
				t.Fatal(err)
			}
		}
		f.observe(t, &b, domain.CheckOK)
		clk.Advance(time.Minute)
		i, err := f.SetStatus(ctx, user, i.ID, core.StatusChange{To: domain.IncidentResolved, ClearChecks: []string{a.ID, b.ID}, IfVersion: i.Version})
		require(t, err)
		if i.ResolvedAt == nil || !i.ResolvedAt.Equal(clk.Now()) {
			t.Fatal(i)
		}
		f.updates(t, i.ID, 1)
		f.status(t, p.ID, domain.StatusOperational)
		links, err := db.IncidentChecks(ctx, i.ID)
		require(t, err)
		if len(links) != 2 {
			t.Fatal(links)
		}
		for _, link := range links {
			v, err := db.Check(ctx, link.CheckID)
			require(t, err)
			if link.ClearedAt == nil || v.IncidentID != nil || v.LastIncidentID == nil || *v.LastIncidentID != i.ID {
				t.Fatal(v, link)
			}
			if v.ID == a.ID && (v.State != domain.CheckUnknown || !v.StateSince.Equal(clk.Now()) || v.BadSince != nil) {
				t.Fatal(v)
			}
			if v.ID == b.ID && v.State != domain.CheckOK {
				t.Fatal(v)
			}
		}
		if e := f.entry(t, i.ID, "Check “Web” was marked as incorrect"); e.Actor != user {
			t.Fatal(e)
		}
		if _, err := f.SetStatus(ctx, user, i.ID, core.StatusChange{To: domain.IncidentInvestigating}); !errors.Is(err, domain.ErrConflict) {
			t.Fatal(err)
		}
		if _, err := f.AttachChecks(ctx, i.ID, []domain.Check{a}, ""); !errors.Is(err, domain.ErrConflict) {
			t.Fatal(err)
		}
		clk.Advance(time.Hour)
		i, err = f.Reopen(ctx, domain.System, i.ID, "Firing again")
		require(t, err)
		if i.Status != domain.IncidentInvestigating || i.ResolvedAt != nil || i.StableSince != nil || !i.ActiveSince.Equal(clk.Now()) || !i.OpenedAt.Equal(storetest.Start) {
			t.Fatal(i)
		}
		if u := f.updates(t, i.ID, 2)[0]; u.Body != "This has come back and we're looking into it again." {
			t.Fatal(u)
		}
		i, err = f.ClearChecks(ctx, i.ID, nil)
		require(t, err)
		stale := i.Version
		i, err = f.SetOwner(ctx, user, i.ID, domain.OwnerUser, user.ID)
		require(t, err)
		if i.AcknowledgedAt == nil || i.OwnerID != user.ID {
			t.Fatal(i)
		}
		ack := *i.AcknowledgedAt
		if _, err := f.SetStatus(ctx, domain.System, i.ID, core.StatusChange{To: domain.IncidentResolved, IfVersion: stale}); !errors.Is(err, domain.ErrConflict) {
			t.Fatal(err)
		}
		for _, kind := range []domain.OwnerKind{domain.OwnerAgent, domain.OwnerUser, domain.OwnerNone} {
			clk.Advance(time.Minute)
			i, err = f.SetOwner(ctx, user, i.ID, kind, user.ID)
			require(t, err)
			if !i.AcknowledgedAt.Equal(ack) || i.OwnerKind != kind || kind != domain.OwnerUser && i.OwnerID != "" {
				t.Fatal(i)
			}
		}
		i, err = f.SetStatus(ctx, domain.System, i.ID, core.StatusChange{To: domain.IncidentResolved, IfVersion: i.Version})
		require(t, err)
		if u := f.updates(t, i.ID, 4)[0]; u.Body != "This is resolved." || u.Status != "resolved" {
			t.Fatal(u)
		}
		events, err := db.EventsAfter(ctx, 0, 100)
		require(t, err)
		for _, kind := range []string{core.EventIncidentOpened, core.EventIncidentResolved, core.EventIncidentReopened, core.EventIncidentUpdated, core.EventUpdatePosted, core.EventCheckChanged, core.EventTimelineAppended} {
			if !slices.ContainsFunc(events, func(e domain.Event) bool { return e.Type == kind && e.IncidentID == i.ID }) {
				t.Error(kind)
			}
		}
	})
}
