package service

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/monitor"
	"github.com/zackpollard/firstline/internal/plugin/content"
	"github.com/zackpollard/firstline/internal/plugin/file"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

const health = "Lockers in ${room}"

func withReport(t *testing.T, raw, request string) string {
	t.Helper()
	return with(t, raw, func(f *file.File) {
		f.Needs = file.MonitorsSince
		f.Content.Monitors = []file.Monitor{{Name: health, Kind: domain.MonitorApp, Request: request, IntervalSeconds: 1800,
			Read: domain.AppRead{List: "faults", Only: map[string][]string{"closed": {"false"}}, ID: []string{"number"}, Text: []string{"reason"}},
			Help: "Go to ${room}."}}
	})
}

func (e *env) monitor() domain.Monitor {
	e.t.Helper()
	ms, err := e.Store.Monitors(e.t.Context())
	must(e.t, err)
	if len(ms) != 1 {
		e.t.Fatal(ms)
	}
	return ms[0]
}

func (e *env) problem(m domain.Monitor) domain.Check {
	ctx := e.t.Context()
	c := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: m.ProblemKey("3"), Name: m.ProblemName("Stuck"), Labels: m.ProblemLabels(), Configured: true}
	must(e.t, e.Store.CreateCheck(ctx, &c))
	must(e.t, e.Store.PutAppProblem(ctx, m.ID, domain.AppProblem{Key: "3", CheckID: &c.ID, Text: "Stuck", Seen: 1, FirstSeenAt: e.Clock.Now(), LastSeenAt: e.Clock.Now()}))
	return c
}

type signals struct {
	core.SignalSink
	got []domain.Signal
}

func (s *signals) Record(_ context.Context, _, _ string, got []domain.Signal) error {
	s.got = got
	return nil
}

func TestPickMonitor(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		raw := withReport(t, acme(t), "lockers")
		add := pick(Add, content.Monitor, health)
		it := e.item(e.look(raw), content.Monitor, health)
		for _, text := range []string{"Sends lockers every 30 minutes without asking, once you turn it on", "faults", "closed", "false", "number", "reason", "Go to ${room}."} {
			if !strings.Contains(it.Preview, text) {
				t.Fatal(it)
			}
		}
		_, err := e.Install(ctx, ada, e.order(raw, add))
		says(t, err, "pick the request lockers")
		d := e.install(raw, add, pick(Add, content.Request, "lockers"))
		it = e.item(&d.Looked, content.Monitor, health)
		m := e.monitor()
		if m.Name != "Lockers in north" || m.Config.Help != "Go to north." || m.Config.Request != "lockers" || m.Enabled || m.TimeoutSeconds != 10 || it.Changed || m.Plugin != "acme" || it.ItemID != m.ID || m.CheckID == "" {
			t.Fatal(m, it)
		}
		if _, ok := e.audited("monitor.create"); !ok {
			t.Fatal("no audit")
		}
		events, err := e.Store.EventsAfter(ctx, 0, 100)
		must(t, err)
		if !slices.ContainsFunc(events, func(v domain.Event) bool { return v.Type == core.EventCheckChanged && v.ObjectID == m.CheckID }) {
			t.Fatal(events)
		}
		other := replica(t, e.Store, e.Clock)
		m.Enabled = true
		must(t, other.Store.UpdateMonitor(ctx, m))
		must(t, other.Enable(ctx, ada, "acme", false))
		m = e.monitor()
		if !m.Enabled || !m.Paused {
			t.Fatal(m)
		}
		sink := &signals{}
		watcher := monitor.New(monitor.Deps{Store: e.Store, Apps: e.Requests, Clock: e.Clock, Sink: sink})
		_, err = watcher.RunNow(ctx, m.ID)
		must(t, err)
		if len(sink.got) != 1 || sink.got[0].State != domain.CheckUnknown || sink.got[0].Summary != "the plugin that brought its request is switched off" {
			t.Fatal(sink.got)
		}
		must(t, e.Enable(ctx, ada, "acme", true))
		if m = e.monitor(); m.Paused || !m.Enabled {
			t.Fatal(m)
		}
	})
}

func TestMonitorNeedsItsOwnRequest(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		raw := withReport(t, acme(t), "lockers")
		e.install(raw, pick(Add, content.Request, "lockers"))
		other := with(t, raw, func(f *file.File) { f.ID = "other" })
		add := pick(Add, content.Monitor, health)
		_, err := e.Install(t.Context(), ada, e.order(other, add))
		says(t, err, "pick the request lockers")
		e.edit(func(c *requests.Catalog) { c.Requests[0].Class = domain.ClassWrite })
		if it := e.item(e.look(raw), content.Monitor, health); !strings.Contains(it.Problem, "class write") {
			t.Fatal(it)
		}
		_, err = e.Update(t.Context(), ada, "acme", e.digest(), e.order(raw, add))
		says(t, err, "class write")
		e.edit(func(c *requests.Catalog) { c.Requests[0].Class, c.Requests[0].Name = domain.ClassRead, "boxes" })
		if it := e.item(e.look(raw), content.Monitor, health); !strings.Contains(strings.Join(it.Notes, " "), "called boxes here") {
			t.Fatal(it)
		}
		e.update(raw, add)
		if got := e.monitor().Config.Request; got != "boxes" {
			t.Fatal(got)
		}
	})
}

func TestMonitorUpdateAndBack(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		raw := withReport(t, acme(t), "lockers")
		d := e.install(raw, pick(Add, content.Request, "lockers"), pick(Add, content.Monitor, health))
		newer := with(t, withReport(t, second(t), "count"), func(f *file.File) {
			m := &f.Content.Monitors[0]
			m.IntervalSeconds, m.TimeoutSeconds, m.ExpectStatus, m.Help = 600, 45, []string{"202"}, "Call for help."
			m.Read.Text = []string{"message"}
		})
		replace := pick(Replace, content.Monitor, health)
		count := pick(Add, content.Request, "count")
		stale := e.order(newer, replace, count)
		m := e.monitor()
		problem := e.problem(m)
		cmp := domain.Component{Name: "Storage", Slug: "storage"}
		must(t, e.Store.PutComponent(ctx, &cmp))
		problem.Muted, problem.ComponentID, problem.Impact = true, &cmp.ID, new(domain.ImpactDegraded)
		must(t, e.Store.ConfigureCheck(ctx, &problem))
		m.Enabled, m.FailuresToFire = true, 4
		must(t, replica(t, e.Store, e.Clock).Store.UpdateMonitor(ctx, m))
		_, err := e.Update(ctx, ada, d.ID, d.SHA256, stale)
		says(t, err, "is on now")
		it := e.item(e.look(newer), content.Monitor, health)
		if it.Changed || !it.Running || it.State != StateNewer || !strings.Contains(strings.Join(it.Notes, " "), "at once") {
			t.Fatal(it)
		}
		replace.Running = true
		d = e.update(newer, replace, count)
		if !e.item(&d.Looked, content.Monitor, health).Replaced {
			t.Fatal("the page doesn't say what going back does")
		}
		check := func() domain.Monitor {
			got := e.monitor()
			c, err := e.Store.Check(ctx, problem.ID)
			must(t, err)
			if got.ID != m.ID || got.CheckID != m.CheckID || !got.Enabled || got.FailuresToFire != 4 || !c.Muted || *c.Impact != *problem.Impact || *c.ComponentID != cmp.ID {
				t.Fatal(got, c)
			}
			return got
		}
		if got := check(); got.Config.Request != "count" || got.IntervalSeconds != 600 || got.TimeoutSeconds != 45 || got.Config.ExpectStatus[0] != "202" || got.Config.Help != "Call for help." || got.Config.Read.Text[0] != "message" || e.item(&d.Looked, content.Monitor, health).Changed {
			t.Fatal(got)
		}
		_, err = e.back()
		must(t, err)
		if got := check(); got.Config.Request != "lockers" || got.IntervalSeconds != 1800 || got.Config.Help != "Go to north." || e.request("count").Name != "" {
			t.Fatal(got)
		}
		// Replacing both needs the request's own pick, not its old digest.
		both := with(t, newer, func(f *file.File) { f.Content.Monitors[0].Request = "lockers" })
		e.update(both, replace, told(Replace, "lockers", m.Name))
		if got := check(); got.IntervalSeconds != 600 || e.request("lockers").Description != "Lists all lockers" {
			t.Fatal(got)
		}
	})
}

func TestBackAfterAddingMonitor(t *testing.T) {
	for _, on := range []bool{false, true} {
		each(t, func(t *testing.T, e *env) {
			e.install(acme(t))
			o := e.order(withReport(t, second(t), "count"), pick(Add, content.Request, "count"), pick(Add, content.Monitor, health))
			d, err := e.Update(t.Context(), ada, "acme", e.digest(), o)
			must(t, err)
			if !e.item(&d.Looked, content.Request, "count").Added {
				t.Fatal("the request would go too")
			}
			m := e.monitor()
			m.Enabled = on
			must(t, e.Store.UpdateMonitor(t.Context(), m))
			_, err = e.back()
			must(t, err)
			ms, err := e.Store.Monitors(t.Context())
			must(t, err)
			if (len(ms) == 1) != on || (e.request("count").Name != "") != on {
				t.Fatal(ms)
			}
		})
	}
}

func TestRemoveMonitor(t *testing.T) {
	for _, changed := range []bool{false, true} {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			r, m := pick(Add, content.Request, "lockers"), pick(Add, content.Monitor, health)
			d := e.install(withReport(t, acme(t), "lockers"), r, m)
			v := e.monitor()
			problem := e.problem(v)
			v.Enabled = true
			if changed {
				v.Config.Help = "My instructions."
			}
			must(t, e.Store.UpdateMonitor(ctx, v))
			newer := withReport(t, second(t), "count")
			it := e.item(e.look(newer), content.Monitor, health)
			if it.Changed != changed || changed && !strings.Contains(it.Now, v.Config.Help) {
				t.Fatal(it)
			}
			if changed {
				_, err := e.Update(ctx, ada, "acme", d.SHA256, e.order(newer, pick(Replace, content.Monitor, health)))
				says(t, err, "Somebody changed")
			}
			_, err := e.Remove(ctx, ada, "acme", d.SHA256, []content.Key{r.Key, m.Key})
			must(t, err)
			for _, id := range []string{v.CheckID, problem.ID} {
				_, err := e.Store.Check(ctx, id)
				if changed && err != nil || !changed && !errors.Is(err, domain.ErrNotFound) {
					t.Fatal(id, err)
				}
			}
			if _, err := e.Store.Monitor(ctx, v.ID); (err == nil) != changed || (e.request("lockers").Name != "") != changed {
				t.Fatal(err)
			}
			if changed && e.monitor().Plugin != "" {
				t.Fatal("still owned")
			}
			if _, ok := e.audited("monitor.delete"); ok == changed {
				t.Fatal("wrong audit")
			}
		})
	}
}

func TestMonitorNameTaken(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.report("Taken", "another", true)
		raw := with(t, withReport(t, acme(t), "lockers"), func(f *file.File) { f.Content.Monitors[0].Name = "Taken" })
		if it := e.item(e.look(raw), content.Monitor, "Taken"); it.Problem == "" {
			t.Fatal(it)
		}
		_, err := e.Install(t.Context(), ada, e.order(raw, pick(Add, content.Request, "lockers"), pick(Add, content.Monitor, "Taken")))
		says(t, err, "already have a monitor")
		if e.request("lockers").Name != "" {
			t.Fatal("partly installed")
		}
	})
}

func TestReplacingLocalMonitorEdits(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		first := withReport(t, acme(t), "lockers")
		d := e.install(first, pick(Add, content.Request, "lockers"), pick(Add, content.Monitor, health))
		m := e.monitor()
		m.Name, m.Config.Help = "My lockers", "Ask first."
		must(t, e.Store.UpdateMonitor(ctx, m))
		newer := withReport(t, second(t), "count")
		it := e.item(e.look(newer), content.Monitor, health)
		if it.ItemID != m.ID || !it.Changed || !strings.Contains(it.Now, "My lockers") {
			t.Fatal(it)
		}
		replace := pick(Replace, content.Monitor, health)
		replace.Overwrite = true
		o := e.order(newer, pick(Add, content.Request, "count"), replace)
		o.Values["room"] = "west"
		_, err := e.Update(ctx, ada, d.ID, d.SHA256, o)
		must(t, err)
		if got := e.monitor(); got.Name != "Lockers in west" || got.Config.Help != "Go to west." || got.ID != m.ID {
			t.Fatal(got)
		}
		_, err = e.back()
		must(t, err)
		if got := e.monitor(); got.Name != m.Name || got.Config.Help != m.Config.Help || got.Config.Request != "lockers" {
			t.Fatal(got)
		}
	})
}

func TestTwoReplicasPickOneMonitor(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		raw := withReport(t, acme(t), "lockers")
		d := e.install(raw, pick(Add, content.Request, "lockers"))
		results := make(chan error, 2)
		for _, server := range []*env{e, replica(t, e.Store, e.Clock)} {
			o := e.order(raw, pick(Add, content.Monitor, health))
			go func() {
				_, err := server.Update(t.Context(), ada, d.ID, d.SHA256, o)
				results <- err
			}()
		}
		a, b := <-results, <-results
		if a != nil {
			a, b = b, a
		}
		if a != nil || !errors.Is(b, domain.ErrConflict) || e.monitor().Plugin != "acme" {
			t.Fatal(a, b)
		}
	})
}

func TestReplaceWhileTurningOnMonitor(t *testing.T) {
	ctx := t.Context()
	url := storetest.Postgres(t)
	clk := clock.NewFake(storetest.Start)
	db, err := store.Open(ctx, url, clk)
	must(t, err)
	defer db.Close()
	must(t, db.Migrate(ctx))
	must(t, db.EnsureBuiltinSource(ctx))
	e := replica(t, db, clk)
	d := e.install(withReport(t, acme(t), "lockers"), pick(Add, content.Request, "lockers"), pick(Add, content.Monitor, health))
	next := with(t, withReport(t, second(t), "lockers"), func(f *file.File) {
		f.Content.Monitors[0].Read.Text = []string{"message"}
	})
	o := e.order(next, pick(Replace, content.Monitor, health))
	m := e.monitor()
	m.Enabled = true
	editor := monitor.New(monitor.Deps{Store: db, Clock: clk, Publisher: e.Publisher, Apps: e.Requests})
	observer, err := sql.Open("pgx", url)
	must(t, err)
	defer observer.Close()
	done := make(chan error, 1)
	must(t, db.Tx(ctx, func(edit context.Context) error {
		_, err := editor.Update(edit, ada, m, nil, nil)
		must(t, err)
		go func() {
			_, err := e.Update(ctx, ada, d.ID, d.SHA256, o)
			done <- err
		}()
		// Commit only once the replacement is waiting for this edit.
		for until := time.Now().Add(5 * time.Second); time.Now().Before(until); time.Sleep(5 * time.Millisecond) {
			var waiting bool
			must(t, observer.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
				WHERE datname = current_database() AND wait_event_type = 'Lock')`).Scan(&waiting))
			if waiting {
				return nil
			}
		}
		return errors.New("the replacement didn't wait for the edit")
	}))
	err = <-done
	if got := e.monitor(); !errors.Is(err, domain.ErrConflict) || !got.Enabled || content.Sum(got) != content.Sum(m) {
		t.Fatal(err, got.Enabled, got.Config.Read)
	}
	says(t, err, "is on now")
}

func TestBackAfterReusingARequestName(t *testing.T) {
	for _, on := range []bool{true, false} {
		each(t, func(t *testing.T, e *env) {
			e.install(withReport(t, acme(t), "lockers"), pick(Add, content.Request, "lockers"), pick(Add, content.Monitor, health))
			raw := withReport(t, second(t), "count")
			e.update(raw, pick(Add, content.Request, "count"), pick(Replace, content.Monitor, health))
			m := e.monitor()
			m.Enabled = on
			must(t, e.Store.UpdateMonitor(t.Context(), m))
			e.edit(func(c *requests.Catalog) { c.Requests = c.Requests[1:] })
			e.edit(func(c *requests.Catalog) {
				c.Requests = append(c.Requests, requests.Request{Name: "lockers", Description: "Open", Class: domain.ClassOperate, Method: "POST", URL: "https://local.example/open"})
			})
			if it := e.item(e.look(raw), content.Request, "count"); it.Added == on {
				t.Fatal(it)
			}
			c, err := e.back()
			must(t, err)
			got := e.monitor()
			if on {
				if !got.Enabled || got.Config.Request != "count" || e.request("count").Name == "" || !strings.Contains(e.kept(c), "the request lockers isn't from this plugin any more") {
					t.Fatal(got, c)
				}
			} else if got.Enabled || got.Config.Request != "lockers" || e.request("count").Name != "" {
				t.Fatal(got, c)
			}
		})
	}
}

func TestMonitorRequestChangedMeanwhile(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		first := with(t, withReport(t, second(t), "lockers"), func(f *file.File) { f.Version = "1.0.0" })
		d := e.install(first, pick(Add, content.Request, "lockers"), pick(Add, content.Request, "count"), pick(Add, content.Monitor, health))
		next := withReport(t, second(t), "count")
		if it := e.item(e.look(next), content.Monitor, health); it.RequestSum != "" {
			t.Fatal(it)
		}
		m := e.monitor()
		m.Enabled = true
		must(t, e.Store.UpdateMonitor(ctx, m))
		it := e.item(e.look(next), content.Monitor, health)
		if it.RequestSum != content.Sum(e.request("count")) {
			t.Fatal(it)
		}
		replace := pick(Replace, content.Monitor, health)
		replace.Running, replace.RequestSum = it.Running, it.RequestSum
		o := e.order(next, replace)
		replica(t, e.Store, e.Clock).edit(func(c *requests.Catalog) {
			r := &c.Requests[1]
			r.Name, r.Class, r.Method, r.URL = "operate", domain.ClassOperate, "POST", "https://local.example/open"
		})
		_, err := e.Update(ctx, ada, d.ID, d.SHA256, o)
		says(t, err, "The request count changed meanwhile. Look at the plugin again.")
		if !errors.Is(err, domain.ErrConflict) || e.monitor().Config.Request != "lockers" {
			t.Fatal(err)
		}
		it = e.item(e.look(next), content.Monitor, health)
		if !strings.Contains(strings.Join(it.Notes, " "), "POST https://local.example/open") || it.RequestSum != content.Sum(e.request("operate")) {
			t.Fatal(it)
		}
		replace.RequestSum = it.RequestSum
		e.update(next, replace)
		if got := e.monitor(); !got.Enabled || got.Config.Request != "operate" {
			t.Fatal(got)
		}
	})
}

func TestMonitorInPastIncidents(t *testing.T) {
	for _, back := range []bool{false, true} {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			e.install(acme(t))
			r, add := pick(Add, content.Request, "count"), pick(Add, content.Monitor, health)
			raw := withReport(t, second(t), "count")
			d := e.update(raw, r, add)
			m := e.monitor()
			m.Enabled = true
			must(t, e.Store.UpdateMonitor(ctx, m))
			m.LastRunAt = new(e.Clock.Now())
			saved, err := e.Store.FinishMonitor(ctx, m, m.NextRunAt)
			must(t, err)
			if !saved {
				t.Fatal("the run wasn't saved")
			}
			incident := domain.Incident{Title: "Stuck", Status: "resolved"}
			must(t, e.Store.CreateIncident(ctx, &incident))
			for _, id := range []string{m.CheckID, e.problem(m).ID} {
				must(t, e.Store.JoinIncidentCheck(ctx, incident.ID, id))
				must(t, e.Store.ClearIncidentCheck(ctx, incident.ID, id))
			}
			if back {
				m.Enabled = false
				must(t, e.Store.UpdateMonitor(ctx, m))
				look := e.look(raw)
				if e.item(look, content.Monitor, health).Added || e.item(look, content.Request, "count").Added {
					t.Fatal(look.Items)
				}
				_, err = e.back()
				must(t, err)
			} else {
				c, err := e.Remove(ctx, ada, d.ID, d.SHA256, []content.Key{r.Key, add.Key})
				must(t, err)
				if !strings.Contains(e.kept(c), "it's part of past incidents, and is turned off now") || e.monitor().Plugin != "" {
					t.Fatal(c)
				}
			}
			checks, err := e.Store.IncidentChecks(ctx, incident.ID)
			must(t, err)
			if len(checks) != 2 || e.monitor().Enabled || e.request("count").Name == "" {
				t.Fatal(checks)
			}
		})
	}
}

func TestMonitorWithALocalRequest(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Write([]byte(`{"faults":[]}`))
		}))
		defer server.Close()
		e.install(withReport(t, acme(t), "lockers"), pick(Add, content.Request, "lockers"), pick(Add, content.Monitor, health))
		e.edit(func(c *requests.Catalog) {
			c.Requests = append(c.Requests, requests.Request{Name: "local", Description: "Local", Method: "GET", Class: domain.ClassRead, URL: server.URL})
		})
		m := e.monitor()
		m.Enabled, m.Config.Request = true, "local"
		must(t, e.Store.UpdateMonitor(ctx, m))
		must(t, e.Enable(ctx, ada, "acme", false))
		watcher := monitor.New(monitor.Deps{Store: e.Store, Apps: e.Requests, Clock: e.Clock, Sink: &signals{}, Log: e.Requests.Log})
		_, err := watcher.Tick(ctx)
		must(t, err)
		for until := time.Now().Add(3 * time.Second); time.Now().Before(until); time.Sleep(5 * time.Millisecond) {
			if got := e.monitor(); got.Paused && got.LastOKAt != nil {
				return
			}
		}
		t.Fatal(e.monitor())
	})
}

func TestRequestLeftWithItsMonitor(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.install(withReport(t, second(t), "count"), pick(Add, content.Request, "count"), pick(Add, content.Monitor, health))
		m := e.monitor()
		m.Enabled, m.Config.Help = true, "Ask first."
		must(t, e.Store.UpdateMonitor(ctx, m))
		d := e.update(acme(t))
		if len(d.Left) != 2 || d.Left[0].Name != "count" || !slices.Equal(d.Left[0].Monitors, []string{m.Name}) || !d.Left[1].Changed {
			t.Fatal(d.Left)
		}
		p, err := e.Store.Plugin(ctx, d.ID)
		must(t, err)
		p.File = "broken"
		must(t, e.Store.PutPlugin(ctx, &p))
		d, err = e.Get(ctx, d.ID)
		must(t, err)
		if d.Problem == "" || len(d.Left) != 2 || !slices.Equal(d.Left[0].Monitors, []string{m.Name}) {
			t.Fatal(d.Left)
		}
	})
}

func TestMonitorShowsTheWholeFilter(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		prefix := strings.Repeat("x", 180)
		raw := with(t, withReport(t, acme(t), "lockers"), func(f *file.File) {
			f.Needs = file.NewerSince
			r := &f.Content.Monitors[0].Read
			r.Link = "details"
			r.Only = map[string][]string{"channel": {prefix + "-production"}, prefix: {prefix + "-staging", "two  spaces"}}
			r.Except = map[string][]string{"parts.id": {"@any"}, "@name": {"spare"}}
		})
		got := e.item(e.look(raw), content.Monitor, health).Preview
		for _, want := range []string{
			`"faults"`, `"number"`, `"reason"`, `"details"`,
			`"channel" is "` + prefix + `-production"`,
			`"` + prefix + `" is one of "` + prefix + `-staging" and "two  spaces"`,
			"\nPasses over an entry if its name in the list is \"spare\".\nPasses over an entry if \"parts.id\" is there.\n",
		} {
			if !strings.Contains(got, want) {
				t.Fatal(got)
			}
		}
	})
}

// Nobody turned the report on for what somebody made of the request that it sent before.
func TestBackAfterRewritingARequest(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.install(withReport(t, acme(t), "lockers"), pick(Add, content.Request, "lockers"), pick(Add, content.Monitor, health))
		e.update(withReport(t, second(t), "count"), pick(Add, content.Request, "count"), pick(Replace, content.Monitor, health))
		m := e.monitor()
		m.Enabled = true
		must(t, e.Store.UpdateMonitor(t.Context(), m))
		e.edit(func(c *requests.Catalog) {
			r := &c.Requests[0]
			r.Class, r.Method, r.URL, r.Headers = domain.ClassOperate, "POST", "https://local.example/open", nil
		})
		c, err := e.back()
		must(t, err)
		if got := e.monitor(); got.Config.Request != "count" || !strings.Contains(e.kept(c), "the request lockers was changed here") {
			t.Fatal(got, c)
		}
	})
}

// Somebody kept the POST when the file made a GET of it, so the file doesn't say what's sent.
func TestMonitorShowsAKeptRequest(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		version := func(v, sends, method string, class domain.ToolClass) string {
			return with(t, withReport(t, second(t), sends), func(f *file.File) {
				f.Version = v
				r := &f.Content.Requests[len(f.Content.Requests)-1]
				r.Method, r.Class = method, class
			})
		}
		e.install(version("1.0.0", "lockers", "POST", domain.ClassOperate), pick(Add, content.Request, "lockers"), pick(Add, content.Request, "count"), pick(Add, content.Monitor, health))
		m := e.monitor()
		m.Enabled = true
		must(t, e.Store.UpdateMonitor(t.Context(), m))
		e.update(version("1.1.0", "lockers", "GET", domain.ClassRead), pick(Keep, content.Request, "count"))
		it := e.item(e.look(version("1.2.0", "count", "GET", domain.ClassRead)), content.Monitor, health)
		if !strings.Contains(strings.Join(it.Notes, " "), "Here the request count sends POST https://") {
			t.Fatal(it.Notes)
		}
	})
}

func TestBackGivesAMonitorItsNameAgain(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		const one, two = "A ${room}", "A ${zone}"
		named := func(raw, request string) string {
			return with(t, withReport(t, raw, request), func(f *file.File) { f.Content.Monitors[0].Name = one })
		}
		e.install(named(acme(t), "lockers"), pick(Add, content.Request, "lockers"), pick(Add, content.Monitor, one))
		o := e.order(with(t, named(second(t), "count"), func(f *file.File) {
			f.Content.Fields = append(f.Content.Fields, file.Field{Name: "zone", Label: "Zone", Type: file.FieldText, Required: true})
			f.Content.Monitors = append(f.Content.Monitors, f.Content.Monitors[0])
			f.Content.Monitors[1].Name, f.Content.Monitors[1].Help = two, ""
		}), pick(Add, content.Request, "count"), pick(Replace, content.Monitor, one), pick(Add, content.Monitor, two))
		o.Secrets, o.Values = nil, map[string]string{"room": "south", "zone": "north"}
		_, err := e.Update(t.Context(), ada, "acme", e.digest(), o)
		must(t, err)
		for range 20 { // the page can't depend on the order of a map
			if d, err := e.Get(t.Context(), "acme"); err != nil || !e.item(&d.Looked, content.Request, "count").Added {
				t.Fatal(d, err)
			}
		}
		c, err := e.back()
		must(t, err)
		if got := e.monitor(); got.Name != "A north" || got.Config.Request != "lockers" || e.request("count").Name != "" {
			t.Fatal(got, c)
		}
	})
}

// The page names the reports that send a replaced request after going back, not the ones that do now.
func TestBackNamesTheMonitors(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		first := with(t, withReport(t, second(t), "lockers"), func(f *file.File) { f.Version = "1.0.0" })
		e.install(first, pick(Add, content.Request, "lockers"), pick(Add, content.Request, "count"), pick(Add, content.Monitor, health))
		next := with(t, withReport(t, second(t), "count"), func(f *file.File) {
			for i := range f.Content.Requests {
				f.Content.Requests[i].Description += " Newer."
			}
		})
		name := []string{e.monitor().Name}
		lockers := pick(Replace, content.Request, "lockers")
		lockers.Monitors = name
		d := e.update(next, lockers, pick(Replace, content.Request, "count"), pick(Replace, content.Monitor, health))
		if a, b := e.item(&d.Looked, content.Request, "lockers"), e.item(&d.Looked, content.Request, "count"); !slices.Equal(a.Back, name) || len(b.Back) != 0 || !slices.Equal(b.Monitors, name) {
			t.Fatal(a, b)
		}
	})
}
