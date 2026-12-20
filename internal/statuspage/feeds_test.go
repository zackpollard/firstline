package statuspage

import (
	"encoding/json"
	"encoding/xml"
	"io/fs"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

func newsworthy(f *fixture) (v domain.Incident, m domain.Maintenance) {
	photos := f.component("Photos", true, domain.StatusOutage)
	v = f.incident(domain.Incident{Public: true, Status: domain.IncidentTriggered}, domain.ImpactOutage, photos)
	f.update(v, domain.IncidentTriggered, "We're **investigating** & looking <here>.")
	f.clock.Advance(time.Minute)
	u := f.update(v, domain.IncidentIdentified, "Found it")
	f.clock.Advance(time.Minute)
	must(f.t, f.store.EditUpdate(ctx, u.ID, "Found the cause"))
	m = f.window(domain.Maintenance{Title: "New disks", Description: "Slow for a while", Public: true, Status: domain.MaintenanceScheduled, StartsAt: f.clock.Now().Add(time.Hour)}, photos)
	return v, m
}

func TestRSS(t *testing.T) {
	each(t, func(f *fixture) {
		_, m := newsworthy(f)
		w := f.get("/feed.rss")
		if w.Header().Get("Content-Type") != "application/rss+xml; charset=utf-8" {
			f.t.Error(w.Header())
		}
		var feed struct {
			Channel struct {
				Link  []string `xml:"link"`
				Items []struct {
					Title       string `xml:"title"`
					Link        string `xml:"link"`
					GUID        string `xml:"guid"`
					PubDate     string `xml:"pubDate"`
					Description string `xml:"description"`
				} `xml:"item"`
			} `xml:"channel"`
		}
		must(f.t, xml.Unmarshal(w.Body.Bytes(), &feed))
		items := feed.Channel.Items
		if len(items) != 3 {
			f.t.Fatalf("%d items", len(items))
		}
		if items[0].Title != "Planned: New disks" || items[0].Link != "https://status.example.com/maintenance/"+m.ID || !strings.Contains(items[0].Description, "Slow for a while") {
			f.t.Errorf("%+v", items[0])
		}
		if items[1].Title != "Identified: Photos is unavailable" || !strings.HasPrefix(items[1].Link, "https://status.example.com/incidents/1#upd_") || items[1].GUID != items[1].Link {
			f.t.Errorf("%+v", items[1])
		}
		if items[2].Title != "Investigating: Photos is unavailable" || !strings.Contains(items[2].Description, "<strong>investigating</strong> &amp; looking") || items[2].PubDate != "Sun, 20 Dec 2026 12:00:00 GMT" {
			f.t.Errorf("%+v", items[2])
		}
	})
}

func TestAtom(t *testing.T) {
	each(t, func(f *fixture) {
		newsworthy(f)
		var feed struct {
			XMLName xml.Name `xml:"http://www.w3.org/2005/Atom feed"`
			ID      string   `xml:"id"`
			Updated string   `xml:"updated"`
			Entries []struct {
				ID        string `xml:"id"`
				Published string `xml:"published"`
				Updated   string `xml:"updated"`
				Content   string `xml:"content"`
			} `xml:"entry"`
		}
		must(f.t, xml.Unmarshal(f.get("/feed.atom").Body.Bytes(), &feed))
		if feed.ID != "https://status.example.com/" || feed.Updated != "2026-12-20T12:02:00Z" || len(feed.Entries) != 3 {
			f.t.Fatalf("%+v", feed)
		}
		edited := feed.Entries[1]
		if edited.Published != "2026-12-20T12:01:00Z" || edited.Updated != "2026-12-20T12:02:00Z" || !strings.Contains(edited.Content, "Found the cause") {
			f.t.Errorf("%+v", edited)
		}
		ids := map[string]bool{}
		for _, e := range feed.Entries {
			ids[e.ID] = true
		}
		if len(ids) != 3 {
			f.t.Error("entries share an ID")
		}
	})
}

func TestFeedsAreStable(t *testing.T) {
	each(t, func(f *fixture) {
		for _, path := range []string{"/feed.rss", "/feed.atom"} {
			empty := f.page(path)
			if empty != f.page(path) {
				f.t.Errorf("%s changes although nothing happened", path)
			}
		}
	})
}

// Someone can resolve an incident, or cancel work, without writing anything. Readers still need to hear.
func TestUnannouncedEndings(t *testing.T) {
	each(t, func(f *fixture) {
		photos := f.component("Photos", true, domain.StatusOperational)
		v := f.incident(domain.Incident{Public: true}, domain.ImpactOutage, photos)
		f.update(v, domain.IncidentResolved, "Fixed once") // and then reopened
		f.update(v, domain.IncidentInvestigating, "It's back")
		f.clock.Advance(90 * time.Minute)
		f.resolve(v)
		silent := f.incident(domain.Incident{Public: true}, domain.ImpactOutage, photos)
		now := f.clock.Now()
		m := f.window(domain.Maintenance{Title: "New disks", Public: true, Status: domain.MaintenanceCancelled, CompletedAt: &now}, photos)

		rss := f.page("/feed.rss")
		for _, want := range []string{"Resolved: Photos is unavailable", "/incidents/1#resolved-1-", "Cancelled: New disks", "/incidents/2#investigating-2-"} {
			if !strings.Contains(rss, want) {
				f.t.Errorf("the feed has no %q", want)
			}
		}
		body := f.page("/" + incidentPage(v.Number))
		_, headline, rest := signalOf(f.t, body)
		if headline != "This is fixed" || !strings.Contains(rest, "It lasted 1 hour 30 minutes.") || !strings.Contains(body, `<li id="resolved-1-`) {
			f.t.Errorf("%s %s", headline, rest)
		}
		if !strings.Contains(f.page("/"+incidentPage(silent.Number)), `<li id="investigating-2-`) {
			f.t.Error("an incident without updates shows nothing")
		}
		if !strings.Contains(f.page("/"+maintenancePage(m.ID)), "This work was cancelled.") {
			f.t.Error("cancelled work isn't marked")
		}
	})
}

func TestReopenedWithoutAWord(t *testing.T) {
	each(t, func(f *fixture) {
		photos := f.component("Photos", true, domain.StatusOutage)
		v := f.incident(domain.Incident{Public: true}, domain.ImpactOutage, photos)
		f.clock.Advance(time.Minute)
		f.update(v, domain.IncidentResolved, "Fixed for good")
		f.resolve(v)
		v, err := f.store.Incident(ctx, v.ID)
		must(f.t, err)
		v.Status, v.ResolvedAt, v.ActiveSince = domain.IncidentInvestigating, nil, f.clock.Advance(time.Hour)
		must(f.t, f.store.UpdateIncident(ctx, &v))

		newest := func() string {
			return regexp.MustCompile(`<b>(\w+)</b> <time`).FindStringSubmatch(f.page("/incidents/1"))[1]
		}
		if got := newest(); got != "Investigating" {
			f.t.Errorf("reopened, but the newest entry is %s", got)
		}
		f.clock.Advance(time.Hour)
		v, err = f.store.Incident(ctx, v.ID)
		must(f.t, err)
		f.resolve(v)
		if got := newest(); got != "Resolved" {
			f.t.Errorf("resolved again, but the newest entry is %s", got)
		}
		if items := strings.Count(f.page("/feed.rss"), "<item>"); items != 3 {
			f.t.Errorf("%d items, want resolved, investigating and resolved again", items)
		}
	})
}

func TestReopenedIncidentLastedWhileItWasOpen(t *testing.T) {
	each(t, func(f *fixture) {
		photos := f.component("Photos", true, domain.StatusOperational)
		v := f.incident(domain.Incident{Public: true}, domain.ImpactOutage, photos)
		mark := func(kind domain.TimelineKind) {
			must(f.t, f.store.AppendTimeline(ctx, &domain.TimelineEntry{IncidentID: v.ID, Kind: kind, Actor: domain.System}))
		}
		f.clock.Advance(5 * time.Minute)
		f.resolve(v)
		mark(domain.TimelineResolved)
		f.clock.Advance(7 * 24 * time.Hour)
		v, err := f.store.Incident(ctx, v.ID)
		must(f.t, err)
		v.Status, v.ResolvedAt, v.ActiveSince = domain.IncidentInvestigating, nil, f.clock.Now()
		must(f.t, f.store.UpdateIncident(ctx, &v))
		mark(domain.TimelineReopened)
		f.clock.Advance(10 * time.Minute)
		f.resolve(v)
		mark(domain.TimelineResolved)
		if _, _, rest := signalOf(f.t, f.page("/incidents/1")); !strings.Contains(rest, "It lasted 15 minutes.") {
			f.t.Error(rest)
		}
		for _, path := range []string{"/", "/history"} {
			if !strings.Contains(f.page(path), "Resolved after 15 minutes") {
				f.t.Errorf("%s counts the week in between", path)
			}
		}
	})
}

// Work that starts as soon as it's planned is announced first and starts second.
func TestAnnouncementComesBeforeTheStart(t *testing.T) {
	each(t, func(f *fixture) {
		photos := f.component("Photos", true, domain.StatusMaintenance)
		f.clock.Advance(700 * time.Millisecond)
		m := f.window(domain.Maintenance{Title: "New disks", Public: true, Status: domain.MaintenanceActive}, photos)
		must(f.t, f.store.InsertUpdate(ctx, &domain.Update{MaintenanceID: &m.ID, Status: "active", Body: "Maintenance has started.", Actor: domain.System}))
		rss := f.page("/feed.rss")
		if started, planned := strings.Index(rss, "In progress: New disks"), strings.Index(rss, "Planned: New disks"); started < 0 || started > planned {
			f.t.Error("the newest entry says the work is still planned")
		}
	})
}

func TestRescheduledWorkIsAnUpdatedEntry(t *testing.T) {
	each(t, func(f *fixture) {
		photos := f.component("Photos", true, domain.StatusOperational)
		m := f.window(domain.Maintenance{Title: "New disks", Public: true, Status: domain.MaintenanceScheduled, StartsAt: f.clock.Now().Add(24 * time.Hour)}, photos)
		f.clock.Advance(time.Hour)
		m.StartsAt, m.EndsAt = m.StartsAt.Add(24*time.Hour), m.EndsAt.Add(24*time.Hour)
		must(f.t, f.store.PutMaintenance(ctx, &m))
		atom := f.page("/feed.atom")
		if !strings.Contains(atom, "Tuesday 22 December") || strings.Count(atom, "<updated>2026-12-20T13:00:00Z</updated>") != 2 || !strings.Contains(atom, "<published>2026-12-20T12:00:00Z</published>") {
			f.t.Error("readers can't tell that the plan changed", atom)
		}
	})
}

func TestFeedHasTheLatestNewsOfOldIncidents(t *testing.T) {
	each(t, func(f *fixture) {
		photos := f.component("Photos", true, domain.StatusOperational)
		old := f.incident(domain.Incident{Public: true, PublicTitle: "Slow since spring"}, domain.ImpactDegraded, photos)
		m := f.window(domain.Maintenance{Title: "Planned long ago", Public: true, Status: domain.MaintenanceScheduled, StartsAt: f.clock.Now().Add(1000 * time.Hour)}, photos)
		for range feedLength + 5 {
			f.clock.Advance(time.Minute)
			f.incident(domain.Incident{Public: true}, domain.ImpactDegraded, photos)
		}
		f.clock.Advance(time.Minute)
		f.resolve(old)
		must(f.t, f.store.InsertUpdate(ctx, &domain.Update{MaintenanceID: &m.ID, Status: "scheduled", Body: "Moved to a Sunday", Actor: domain.System}))
		rss := f.page("/feed.rss")
		for _, want := range []string{"Resolved: Slow since spring", "Moved to a Sunday"} {
			if !strings.Contains(rss, want) {
				f.t.Errorf("the feed has no %q", want)
			}
		}
		if n := strings.Count(rss, "<item>"); n != feedLength {
			f.t.Errorf("%d items", n)
		}
	})
}

func TestStatusJSON(t *testing.T) {
	each(t, func(f *fixture) {
		v, m := newsworthy(f)
		g := domain.ComponentGroup{Slug: "media", Name: "Media"}
		must(f.t, f.store.PutGroup(ctx, &g))
		f.put(domain.Component{Name: "Films", Public: true, GroupID: &g.ID}, domain.StatusOperational)
		w := f.get("/status.json")
		if w.Header().Get("Content-Type") != "application/json; charset=utf-8" || w.Header().Get("Access-Control-Allow-Origin") != "*" {
			f.t.Error(w.Header())
		}
		var got statusJSON
		must(f.t, json.Unmarshal(w.Body.Bytes(), &got))
		if got.Version != 1 || got.AsOf != "2026-12-20T12:02:00Z" || got.Status != "outage" || got.Headline != "Photos is unavailable" || got.Page.URL != "https://status.example.com/" {
			f.t.Errorf("%+v", got)
		}
		if len(got.Components) != 2 || got.Components[0].Group != nil || *got.Components[1].Group != "Media" || got.Components[0].Uptime.Days != 90 {
			f.t.Errorf("%+v", got.Components)
		}
		i := got.Incidents[0]
		if i.Number != v.Number || i.Status != "investigating" || len(i.Updates) != 2 || i.Updates[0].Edited == nil || i.Updates[1].Status != "investigating" || i.Updates[1].Body != "We're **investigating** & looking <here>." {
			f.t.Errorf("%+v", i)
		}
		if got.Maintenance[0].ID != m.ID || got.Maintenance[0].Components[0] != "Photos" || got.Maintenance[0].Status != "scheduled" {
			f.t.Errorf("%+v", got.Maintenance)
		}
	})
}

// The document in docs is what others build on, so it has to name every field there is.
func TestStatusJSONIsDocumented(t *testing.T) {
	doc, err := os.ReadFile("../../docs/status-json.md")
	must(t, err)
	each(t, func(f *fixture) {
		newsworthy(f)
		for _, m := range regexp.MustCompile(`"(\w+)":`).FindAllStringSubmatch(f.page("/status.json"), -1) {
			if !regexp.MustCompile("`(\\w+\\.)?" + m[1] + "[.`]").Match(doc) {
				f.t.Errorf("%s isn't documented", m[1])
			}
		}
		// Lists are never null.
		f.settings.StatusPage.ShowUptime = false
		empty := newFixture(f.t, f.store, f.clock)
		if strings.Contains(empty.page("/status.json"), `s": null`) {
			f.t.Error("a list is null")
		}
	})
}

func TestPublishedCopyLinks(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		const root = "https://copy.example.org/team/status/"
		f.service.PublishedURL, _ = url.Parse(root)
		_, window := newsworthy(f)
		files, err := f.service.Render(ctx)
		must(t, err)
		missing, err := fs.ReadFile(files, "404.html")
		must(t, err)
		if page := string(missing); !strings.Contains(page, `href="/team/status/index.html"`) || strings.Contains(page, `="/index.html"`) || strings.Contains(page, `="/assets/`) {
			t.Error("404.html leads out of the copy")
		}
		for _, name := range []string{"feed.rss", "feed.atom", "status.json"} {
			raw, err := fs.ReadFile(files, name)
			must(t, err)
			for _, text := range []string{string(raw), f.page("/" + name)} {
				if strings.Contains(text, "status.example.com") || !strings.Contains(text, root+"incidents/1") || !strings.Contains(text, root+"maintenance/"+window.ID) {
					t.Fatalf("%s: %s", name, text)
				}
			}
		}
	})
}
