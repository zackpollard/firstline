package service

import (
	"slices"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/plugin/content"
	"github.com/zackpollard/firstline/internal/plugin/file"
)

// report is a monitor that sends a request by itself.
func (e *env) report(name, request string, enabled bool) domain.Monitor {
	e.t.Helper()
	m := domain.Monitor{ID: id.New("mon"), Kind: domain.MonitorApp, Name: name, Enabled: enabled, IntervalSeconds: 600,
		TimeoutSeconds: 10, FailuresToFire: 2, NextRunAt: e.Clock.Now(), Config: domain.MonitorConfig{Request: request, Read: &domain.AppRead{Text: []string{"message"}}}}
	own := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: m.ID, Name: name, Configured: true}
	must(e.t, e.Store.CreateCheck(e.t.Context(), &own))
	m.CheckID = own.ID
	must(e.t, e.Store.CreateMonitor(e.t.Context(), m, nil))
	return m
}

// told is a pick by somebody who saw which monitor sends the request.
func told(do, name, monitor string) Pick {
	p := pick(do, content.Request, name)
	p.Monitors = []string{monitor}
	return p
}

// A monitor can be waiting for a request that isn't here. A plugin can offer one with that name, and the
// monitor would send it at once.
func TestARequestThatAMonitorWaitsFor(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.report("Locker health", "lockers", true)
		it := e.item(e.look(acme(t)), content.Request, "lockers")
		if !slices.Equal(it.Monitors, []string{"Locker health"}) || !strings.Contains(strings.Join(it.Notes, "\n"), `The monitor "Locker health" asks for a request with this name.`) {
			t.Fatalf("%+v", it)
		}
		_, err := e.Install(t.Context(), ada, e.order(acme(t), pick(Add, content.Request, "lockers")))
		says(t, err, `The monitor "Locker health" sends lockers by now.`)
		e.install(acme(t), told(Add, "lockers", "Locker health"))
	})
}

// A monitor sends its request without asking anybody, also the one that an update puts in its place.
// So the page says so before anybody agrees to that.
func TestAnUpdateSaysWhichMonitorSendsTheRequest(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.install(acme(t), pick(Add, content.Request, "lockers"))
		e.report("Locker health", "lockers", true)
		notes := func(raw string) string {
			return strings.Join(e.item(e.look(raw), content.Request, "lockers").Notes, "\n")
		}
		if got := notes(acme(t)); strings.Contains(got, "Locker health") {
			t.Fatal("nothing would change, and the page warns:", got)
		}
		got := notes(second(t))
		if !strings.Contains(got, "The monitor \"Locker health\" sends this by itself, without asking.") {
			t.Fatal(got)
		}
		// Whoever looked before the monitor was there hasn't been told.
		have, err := e.Get(t.Context(), "acme")
		must(t, err)
		o := e.order(second(t), pick(Replace, content.Request, "lockers"))
		o.Values, o.Secrets = nil, nil
		_, err = e.Update(t.Context(), ada, "acme", have.SHA256, o)
		says(t, err, `The monitor "Locker health" sends lockers by now.`)
		e.update(second(t), told(Replace, "lockers", "Locker health"))
		if e.request("lockers").Description != "Lists all lockers" {
			t.Fatal(e.request("lockers"))
		}
	})
}

// An update can't make a request into one that its monitor couldn't send, like the console can't.
func TestAnUpdateDoesNotTakeAMonitorsRequest(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		have := e.install(acme(t), pick(Add, content.Request, "lockers"))
		m := e.report("Locker health", "lockers", true)
		writes := next(t, func(f *file.File) { f.Content.Requests[0].Class = domain.ClassWrite })
		it := e.item(e.look(writes), content.Request, "lockers")
		if !strings.Contains(it.Problem, "the monitor Locker health uses it, and the request lockers has the class write") {
			t.Fatal(it.Problem)
		}
		o := e.order(writes, told(Replace, "lockers", "Locker health"))
		o.Values, o.Secrets = nil, nil
		_, err := e.Update(t.Context(), ada, "acme", have.SHA256, o)
		says(t, err, "Locker health uses the request lockers")
		if e.request("lockers").Class != domain.ClassRead || e.digest() != have.SHA256 {
			t.Fatal("something of the refused update is left:", e.request("lockers"))
		}
		// Without the monitor, nothing is in the way.
		must(t, e.Store.DeleteMonitor(t.Context(), m))
		e.update(writes, pick(Replace, content.Request, "lockers"))
		if e.request("lockers").Class != domain.ClassWrite {
			t.Fatal(e.request("lockers"))
		}
	})
}

// What a monitor sends stays when its plugin goes, or when somebody goes back to before the update
// that brought it.
func TestAMonitorsRequestStays(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.install(acme(t), pick(Add, content.Request, "lockers"))
		e.update(second(t), pick(Keep, content.Request, "lockers"), pick(Add, content.Request, "count"))
		if d, err := e.Get(t.Context(), "acme"); err != nil || !e.item(&d.Looked, content.Request, "count").Added {
			t.Fatal(err, "going back would delete it, and the page doesn't say so")
		}
		e.report("Locker count", "count", true)
		if d, err := e.Get(t.Context(), "acme"); err != nil || e.item(&d.Looked, content.Request, "count").Added {
			t.Fatal(err, "the page says that going back deletes it")
		}
		c, err := e.back()
		must(t, err)
		if got := e.kept(c); got != "request count: the monitor Locker count uses it" || e.request("count").Name == "" {
			t.Fatal(got)
		}
		e.report("Locker health", "lockers", false)
		c, err = e.Remove(t.Context(), ada, "acme", e.digest(), []content.Key{{Kind: content.Request, Name: "lockers"}})
		must(t, err)
		if got := e.kept(c); got != "request lockers: the monitor Locker health uses it" || e.request("lockers").Name == "" {
			t.Fatal(got)
		}
	})
}

// Going back gives a monitor the request from before too, so the page says which ones that is.
func TestThePageSaysWhatGoingBackDoesToAMonitor(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.install(acme(t), pick(Add, content.Request, "lockers"))
		d := e.update(second(t), pick(Replace, content.Request, "lockers"), pick(Add, content.Request, "count"))
		e.report("Locker health", "lockers", true)
		d, err := e.Get(t.Context(), d.ID)
		must(t, err)
		if it := e.item(&d.Looked, content.Request, "lockers"); !it.Replaced || !slices.Equal(it.Monitors, []string{"Locker health"}) || len(it.Notes) > 1 {
			t.Fatalf("%+v", it)
		}
		if it := e.item(&d.Looked, content.Request, "count"); it.Replaced || !it.Added {
			t.Fatalf("%+v", it)
		}
	})
}

// Going back can't give a monitor a request that it can't send either.
func TestGoingBackDoesNotTakeAMonitorsRequest(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.install(next(t, func(f *file.File) { f.Version, f.Content.Requests[0].Class = "1.0.0", domain.ClassWrite }), pick(Add, content.Request, "lockers"))
		e.update(second(t), pick(Replace, content.Request, "lockers"))
		e.report("Locker health", "lockers", true)
		c, err := e.back()
		must(t, err)
		if got := e.kept(c); !strings.Contains(got, "the monitor Locker health uses it, and can't use the one from before") || e.request("lockers").Class != domain.ClassRead {
			t.Fatal(got, e.request("lockers"))
		}
	})
}
