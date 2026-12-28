package subscribe

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/bus"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/incident"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

type projector struct{}

func (projector) Recompute(context.Context, ...string) error { return nil }

func incidentDeps(t *testing.T, d Deps) incident.Deps {
	return incident.Deps{Store: d.Store, Publisher: bus.New(d.Store, testLog(t)), Projector: projector{}, Settings: d.Settings, Clock: d.Clock, Log: testLog(t)}
}

func subscriber(t *testing.T, d Deps, address string, components ...string) {
	t.Helper()
	now := d.Clock.Now()
	sub := domain.Subscription{Components: components, ID: "sub_" + address, Kind: domain.SubscribeEmail, Target: address, TokenHash: address, ConfirmedAt: &now, CreatedAt: now}
	ok, err := d.Store.CreateSubscription(t.Context(), sub)
	must(t, err)
	if !ok {
		t.Fatal("subscription")
	}
}

func texts(m *mailbox) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, v := range m.sent {
		out = append(out, strings.ReplaceAll(v.Text[:strings.Index(v.Text, "Unsubscribe")], "\n\n", " | "))
	}
	return out
}

// An automatic incident's life, with the responder working on it in between.
func TestOneEmailForEachPieceOfNews(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		d, m := setup(t, db, clk)
		subscriber(t, d, "reader@example.org")
		c := domain.Component{Slug: "photos", Name: "Photos", Public: true}
		must(t, db.PutComponent(ctx, &c))
		tick(t, d)
		incidents := incident.New(incidentDeps(t, d))
		expect := func(when string, want int) {
			t.Helper()
			clk.Advance(time.Second)
			tick(t, d)
			if got := texts(m); len(got) != want {
				t.Fatalf("%s: %d emails, want %d: %q", when, len(got), want, got)
			}
		}
		i, err := incidents.Open(ctx, domain.System, core.OpenIncident{Title: "disk on nas1", Automatic: true, Components: []domain.IncidentComponent{{ComponentID: c.ID, Impact: domain.ImpactOutage}}})
		must(t, err)
		expect("opened", 1)
		if !strings.Contains(texts(m)[0], "We're investigating a problem with Photos") {
			t.Fatal(texts(m))
		}
		for range 3 {
			_, err = incidents.Note(ctx, domain.AgentActor("run"), i.ID, core.TimelineNote{Kind: domain.TimelineNote, Title: "Looked at the logs"})
			must(t, err)
		}
		summary := "It's the disk"
		_, err = incidents.Edit(ctx, domain.AgentActor("run"), i.ID, core.IncidentEdit{Summary: &summary})
		must(t, err)
		expect("internal work", 1)
		u, err := incidents.PostUpdate(ctx, domain.UserActor("me"), i.ID, "Fixed soon.")
		must(t, err)
		expect("update", 2)
		_, err = incidents.EditUpdate(ctx, domain.UserActor("me"), u.ID, "Fixed soon!")
		must(t, err)
		expect("a corrected typo", 2)
		_, err = incidents.SetStatus(ctx, domain.UserActor("me"), i.ID, core.StatusChange{To: domain.IncidentResolved})
		must(t, err)
		expect("resolved", 3)
		if last := texts(m)[2]; !strings.Contains(last, "resolved") {
			t.Fatal(last)
		}
	})
}

func TestAnUpdateKeepsTheStatusItWasPostedWith(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		d, m := setup(t, db, clk)
		subscriber(t, d, "reader@example.org")
		tick(t, d)
		i := domain.Incident{Title: "x", PublicTitle: "Photos", Public: true, Status: domain.IncidentResolved}
		must(t, db.CreateIncident(ctx, &i))
		u := domain.Update{IncidentID: &i.ID, Body: "We're looking into it.", Status: "investigating"}
		must(t, db.InsertUpdate(ctx, &u))
		must(t, db.AppendEvent(ctx, domain.Event{Type: core.EventUpdatePosted, IncidentID: i.ID, ObjectID: u.ID}))
		tick(t, d)
		if got := texts(m); len(got) != 1 || strings.Contains(got[0], "resolved") {
			t.Fatalf("an old update says it's over: %q", got)
		}
	})
}

func TestUnsubscribeAlwaysWorks(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		d, m := setup(t, db, clk)
		req(d, "POST", "/subscribe", "email=a@example.org")
		tick(t, d)
		fields := strings.Fields(m.sent[0].Text)
		if code := req(d, "POST", fields[len(fields)-1], "").Code; code != 200 {
			t.Fatal(code)
		}
		subs, err := New(d).List(ctx)
		must(t, err)
		link := "/subscribe/" + New(d).token(subs[0].ID, true)
		must(t, db.PutSetting(ctx, "statusPage", map[string]bool{"subscriptions": false}, false))
		if code := req(d, "POST", link, "List-Unsubscribe=One-Click").Code; code != 200 {
			t.Fatal("told to go away, and will get mail again once it's back on", code)
		}
		if subs, _ := New(d).List(ctx); len(subs) != 0 {
			t.Fatal(subs)
		}
	})
}

func TestBusyWorkersDontSpin(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		d, _ := setup(t, db, clk)
		subscriber(t, d, "reader@example.org")
		must(t, db.QueueNotification(ctx, "sub_reader@example.org", "1", []byte("{}")))
		s := New(d)
		for range cap(s.workers) {
			s.workers <- struct{}{}
		}
		next, err := s.Tick(ctx)
		must(t, err)
		if !next.After(clk.Now()) {
			t.Fatal("asked to run again at once while every worker waits on a slow webhook")
		}
	})
}

func TestScheduledMaintenanceSaysWhen(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		d, m := setup(t, db, clk)
		must(t, db.PutSetting(ctx, "statusPage", map[string]any{"subscriptions": true, "timezone": "Europe/Berlin"}, false))
		subscriber(t, d, "reader@example.org")
		c := domain.Component{Slug: "photos", Name: "Photos", Public: true}
		must(t, db.PutComponent(ctx, &c))
		tick(t, d)
		windows := incident.NewMaintenance(incidentDeps(t, d))
		_, err := windows.Schedule(ctx, domain.UserActor("me"), domain.Maintenance{
			Title: "New disks", Public: true, ComponentIDs: []string{c.ID}, StartsAt: clk.Now().Add(24 * time.Hour), EndsAt: clk.Now().Add(26 * time.Hour),
		})
		must(t, err)
		tick(t, d)
		got := texts(m)
		if len(got) != 1 || !strings.Contains(got[0], "21 December 2026, 13:00") || !strings.Contains(got[0], "15:00 CET") {
			t.Fatalf("%q", got)
		}
		clk.Advance(24 * time.Hour)
		_, err = windows.Tick(ctx)
		must(t, err)
		tick(t, d)
		if got := texts(m); len(got) != 2 || !strings.Contains(got[1], "Maintenance has started") {
			t.Fatalf("%q", got)
		}
	})
}

func TestMaintenanceWhileTheClocksChange(t *testing.T) {
	from := time.Date(2026, 10, 25, 0, 45, 0, 0, time.UTC)
	to := from.Add(30 * time.Minute)
	if got := (news{StartsAt: &from, EndsAt: &to}).when("Europe/London"); got != "25 October 2026, 01:45 BST to 01:15 GMT" {
		t.Fatal(got)
	}
}

func TestPublicWebhookHearsOnlyPublicNews(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		d, _ := setup(t, db, clk)
		var public, internal atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			if r.URL.Path == "/internal" {
				internal.Add(1)
			} else {
				public.Add(1)
			}
		}))
		defer srv.Close()
		for _, inside := range []bool{false, true} {
			target := srv.URL
			if inside {
				target += "/internal"
			}
			_, _, err := New(d).AddWebhook(ctx, domain.System, target, nil, inside)
			must(t, err)
		}
		c := domain.Component{Slug: "photos", Name: "Photos", Public: true}
		must(t, db.PutComponent(ctx, &c))
		tick(t, d)
		incidents := incident.New(incidentDeps(t, d))
		i, err := incidents.Open(ctx, domain.System, core.OpenIncident{Title: "disk", Automatic: true, Components: []domain.IncidentComponent{{ComponentID: c.ID, Impact: domain.ImpactOutage}}})
		must(t, err)
		_, err = incidents.Note(ctx, domain.AgentActor("run"), i.ID, core.TimelineNote{Kind: domain.TimelineNote, Title: "Looked at the logs"})
		must(t, err)
		tick(t, d)
		// It opened and has a first update. Only insiders hear that someone is working on it.
		if public.Load() != 2 || internal.Load() != 3 {
			t.Fatal(public.Load(), internal.Load())
		}
	})
}

func TestGivingUpIsLogged(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		d, _ := setup(t, db, clk)
		var lines strings.Builder
		d.Log = logTo(&lines)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }))
		defer srv.Close()
		_, _, err := New(d).AddWebhook(ctx, domain.System, srv.URL+"/private-path", nil, false)
		must(t, err)
		tick(t, d)
		m := domain.Maintenance{Public: true, Title: "Maintenance", Status: domain.MaintenanceActive}
		must(t, db.PutMaintenance(ctx, &m))
		must(t, db.AppendEvent(ctx, domain.Event{Type: core.EventMaintenance, ObjectID: m.ID}))
		for range 4 {
			tick(t, d)
			clk.Advance(10 * time.Minute)
		}
		if got := lines.String(); !strings.Contains(got, "HTTP 500") || strings.Contains(got, "private-path") {
			t.Fatalf("%q", got)
		}
	})
}

func TestNeighbouringNewsIsntSwallowed(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		d, m := setup(t, db, clk)
		subscriber(t, d, "reader@example.org")
		c := domain.Component{Slug: "photos", Name: "Photos", Public: true}
		must(t, db.PutComponent(ctx, &c))
		windows := incident.NewMaintenance(incidentDeps(t, d))
		me := domain.UserActor("me")
		var ids []string
		for _, title := range []string{"New disks", "New router"} {
			w, err := windows.Schedule(ctx, me, domain.Maintenance{Title: title, Public: true, ComponentIDs: []string{c.ID}, StartsAt: clk.Now().Add(time.Hour), EndsAt: clk.Now().Add(2 * time.Hour)})
			must(t, err)
			ids = append(ids, w.ID)
		}
		tick(t, d)
		_, err := windows.Cancel(ctx, me, ids[0])
		must(t, err)
		for _, body := range []string{"First", "Second"} {
			_, err = windows.PostUpdate(ctx, me, ids[1], body)
			must(t, err)
		}
		tick(t, d)
		_, err = windows.Cancel(ctx, me, ids[1])
		must(t, err)
		updates, err := db.MaintenanceUpdates(ctx, ids[1])
		must(t, err)
		_, err = incident.New(incidentDeps(t, d)).EditUpdate(ctx, me, updates[0].ID, "Corrected")
		must(t, err)
		clk.Advance(time.Second)
		tick(t, d)
		if len(m.sent) != 4 || !strings.Contains(texts(m)[3], "cancelled") {
			t.Fatalf("%q", texts(m))
		}
		if got := strings.Join(texts(m)[:3], "\n"); !strings.Contains(got, "cancelled") || !strings.Contains(got, "First") || !strings.Contains(got, "Second") {
			t.Fatalf("%q", got)
		}
	})
}

func TestSubscriberToOneServiceHearsHowItEnds(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		d, m := setup(t, db, clk)
		photos, mail := domain.Component{Slug: "photos", Name: "Photos", Public: true}, domain.Component{Slug: "mail", Name: "Mail", Public: true}
		must(t, db.PutComponent(ctx, &photos))
		must(t, db.PutComponent(ctx, &mail))
		now := clk.Now()
		for _, c := range []domain.Component{photos, mail} {
			_, err := db.CreateSubscription(ctx, domain.Subscription{ID: c.Slug, Kind: domain.SubscribeEmail, Target: c.Slug + "@example.org", TokenHash: c.Slug, Components: []string{c.ID}, ConfirmedAt: &now, CreatedAt: now})
			must(t, err)
		}
		tick(t, d)
		incidents := incident.New(incidentDeps(t, d))
		i, err := incidents.Open(ctx, domain.System, core.OpenIncident{Title: "disk", Automatic: true, Components: []domain.IncidentComponent{{ComponentID: photos.ID, Impact: domain.ImpactOutage}}})
		must(t, err)
		clk.Advance(time.Second)
		tick(t, d)
		_, err = incidents.SetStatus(ctx, domain.UserActor("me"), i.ID, core.StatusChange{To: domain.IncidentResolved, PublicBody: "Fixed."})
		must(t, err)
		clk.Advance(time.Second)
		tick(t, d)
		if len(m.sent) != 2 || m.sent[0].To != "photos@example.org" || m.sent[1].To != "photos@example.org" || !strings.Contains(m.sent[1].Text, "Fixed.") {
			t.Fatalf("%+v", m.sent)
		}
	})
}

func TestPublishedNewsAndLiveSubscriptions(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		d, m := setup(t, db, clk)
		const copyURL = "https://copy.example.org/team/status"
		const live = "https://status.example.org/subscribe/"
		d.PublishedURL, _ = url.Parse(copyURL + "/")
		req(d, "POST", "/subscribe", "email=a@example.org")
		tick(t, d)
		fields := strings.Fields(m.sent[0].Text)
		confirm := fields[len(fields)-1]
		if !strings.HasPrefix(confirm, live) || req(d, "POST", confirm, "").Code != 200 {
			t.Fatal(confirm)
		}
		received := make(chan news, 2)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var item news
			if err := json.NewDecoder(r.Body).Decode(&item); err != nil {
				t.Error(err)
			}
			received <- item
		}))
		defer srv.Close()
		_, _, err := New(d).AddWebhook(ctx, domain.System, srv.URL, nil, false)
		must(t, err)
		_, _, err = New(d).AddWebhook(ctx, domain.System, srv.URL, nil, false)
		if _, ok := errors.AsType[*domain.ConflictError](err); !ok {
			t.Fatal(err)
		}
		i := domain.Incident{Title: "Internal", Public: true, Status: domain.IncidentInvestigating}
		must(t, db.CreateIncident(ctx, &i))
		must(t, db.AppendEvent(ctx, domain.Event{Type: core.EventIncidentOpened, IncidentID: i.ID}))
		tick(t, d)
		tick(t, d)
		if len(m.sent) != 2 || len(received) != 1 {
			t.Fatal(m.sent, len(received))
		}
		msg, item := m.sent[1], <-received
		if item.URL != copyURL+"/incidents/1" || item.HistoryURL != copyURL+"/history" || item.StatusURL != copyURL+"/" {
			t.Fatal(item)
		}
		for _, link := range []string{item.URL, item.HistoryURL, "Status page " + item.StatusURL + "\n", live} {
			if !strings.Contains(msg.Text, link) {
				t.Error(msg.Text, link)
			}
		}
		if !strings.HasPrefix(msg.Headers["List-Unsubscribe"], "<"+live) || strings.Contains(msg.Text, copyURL+"/subscribe") {
			t.Fatal(msg)
		}
	})
}

func TestSubscriberHearsTheEndAfterACheckMoves(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		d, m := setup(t, db, clk)
		photos, mail := domain.Component{Slug: "photos", Name: "Photos", Public: true}, domain.Component{Slug: "mail", Name: "Mail", Public: true}
		must(t, db.PutComponent(ctx, &photos))
		must(t, db.PutComponent(ctx, &mail))
		now := clk.Now()
		_, err := db.CreateSubscription(ctx, domain.Subscription{ID: "photos", Kind: domain.SubscribeEmail, Target: "photos@example.org", TokenHash: "photos", Components: []string{photos.ID}, ConfirmedAt: &now, CreatedAt: now})
		must(t, err)
		must(t, db.EnsureBuiltinSource(ctx))
		check := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: "web", Name: "Web", ComponentID: &photos.ID, State: domain.CheckFiring}
		must(t, db.CreateCheck(ctx, &check))
		tick(t, d)
		incidents := incident.New(incidentDeps(t, d))
		i, err := incidents.Open(ctx, domain.System, core.OpenIncident{Title: "web", Automatic: true, CheckIDs: []string{check.ID}})
		must(t, err)
		clk.Advance(time.Second)
		tick(t, d)
		check.ComponentID = &mail.ID
		must(t, db.ConfigureCheck(ctx, &check))
		must(t, incidents.RefreshComponents(ctx, nil))
		// A merge must keep the original audience, even after the correction.
		k, err := incidents.Open(ctx, domain.System, core.OpenIncident{Title: "Mail", Public: new(true)})
		must(t, err)
		tick(t, d)
		_, err = incidents.Merge(ctx, domain.UserActor("me"), i.ID, k.ID, "Same failure")
		must(t, err)
		_, err = incidents.SetStatus(ctx, domain.UserActor("me"), k.ID, core.StatusChange{To: domain.IncidentResolved, PublicBody: "Fixed.", ClearChecks: []string{check.ID}})
		must(t, err)
		clk.Advance(time.Second)
		tick(t, d)
		if got := texts(m); len(got) != 2 || !strings.Contains(got[0], "a problem with Photos") || !strings.Contains(got[1], "Fixed.") {
			t.Fatalf("%q", got)
		}
	})
}

func TestMergeSubscribers(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		d, m := setup(t, db, clk)
		d.PublishedURL = d.StatusURL
		incidents := incident.New(incidentDeps(t, d))
		open := func(name string) (string, string) {
			c := domain.Component{Slug: name, Name: name, Public: true}
			must(t, db.PutComponent(ctx, &c))
			i, err := incidents.Open(ctx, domain.System, core.OpenIncident{Title: name, Automatic: true, Components: []domain.IncidentComponent{{ComponentID: c.ID, Impact: domain.ImpactOutage}}})
			must(t, err)
			return i.ID, c.ID
		}
		k, photos := open("photos")
		a, uploads := open("uploads")
		subscriber(t, d, "one@example.org", uploads)
		subscriber(t, d, "both@example.org", photos, uploads)
		var public, merged atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var item news
			if err := json.NewDecoder(r.Body).Decode(&item); err != nil {
				t.Error(err)
			}
			if r.URL.Path == "/public" {
				public.Add(1)
				if item.MergedInto != nil || item.Type == core.EventIncidentMerged {
					t.Error("public merge", item)
				}
			} else if item.Type == core.EventIncidentMerged {
				merged.Add(1)
				if item.Number != 2 || item.Status != "merged" || item.MergedInto == nil || item.MergedInto.Number != 1 || item.MergedInto.ID != k {
					t.Error("wrong destination", item)
				}
			}
		}))
		defer srv.Close()
		for path, inside := range map[string]bool{"/public": false, "/internal": true} {
			_, _, err := New(d).AddWebhook(ctx, domain.System, srv.URL+path, nil, inside)
			must(t, err)
		}
		tick(t, d)
		by := domain.UserActor("sam")
		_, err := incidents.Merge(ctx, by, a, k, "One disk")
		must(t, err)
		tick(t, d)
		if len(m.sent) != 0 || public.Load() != 0 || merged.Load() != 1 {
			t.Fatal("merge notifications", texts(m), public.Load(), merged.Load())
		}
		expect := func(want string) {
			t.Helper()
			tick(t, d)
			tick(t, d)
			if len(m.sent) != 2 || m.sent[0].To == m.sent[1].To {
				t.Fatal("expected one email each", texts(m))
			}
			for _, v := range texts(m) {
				if !strings.Contains(v, want) || !strings.Contains(v, "/incidents/1") {
					t.Error(v)
				}
			}
			m.sent = nil
		}
		_, err = incidents.PostUpdate(ctx, by, k, "Working on it.")
		must(t, err)
		expect("Working on it.")
		_, err = incidents.SetStatus(ctx, by, k, core.StatusChange{To: domain.IncidentResolved, PublicBody: "This is resolved."})
		must(t, err)
		expect("This is resolved.")
	})
}
