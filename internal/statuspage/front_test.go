package statuspage

import (
	"context"
	"io/fs"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

var headlineTag = regexp.MustCompile(`(?s)<div class="signal s-(\w+)">.*?<h1>(.*?)</h1>(.*?)</div>`)

// signalOf reads the state, headline and the text below it from a page.
func signalOf(t *testing.T, body string) (state, headline, rest string) {
	t.Helper()
	m := headlineTag.FindStringSubmatch(body)
	if m == nil {
		t.Fatal("no headline")
	}
	return m[1], strings.ReplaceAll(m[2], "&#39;", "'"), strings.ReplaceAll(m[3], "&#39;", "'")
}

func TestHeadline(t *testing.T) {
	const ok, bad, out, work = domain.StatusOperational, domain.StatusDegraded, domain.StatusOutage, domain.StatusMaintenance
	long := strings.Repeat("Photographs ", 4)
	for name, tc := range map[string]struct {
		components     map[string]domain.ComponentStatus
		internal       domain.ComponentStatus
		state, text    string
		says, saysNone string
	}{
		"all well":            {components: map[string]domain.ComponentStatus{"Photos": ok, "Mail": ok}, state: "operational", text: "Everything is working"},
		"internal trouble":    {components: map[string]domain.ComponentStatus{"Photos": ok}, internal: out, state: "operational", text: "Everything is working"},
		"nothing listed":      {internal: out, state: "none", text: "Nothing to show yet"},
		"one out":             {components: map[string]domain.ComponentStatus{"Photos": out, "Mail": ok}, state: "outage", text: "Photos is unavailable", says: "We don't have any details yet"},
		"one poor":            {components: map[string]domain.ComponentStatus{"Photos": bad, "Mail": ok}, state: "degraded", text: "Photos is having problems"},
		"the only one out":    {components: map[string]domain.ComponentStatus{"Photos": out}, state: "outage", text: "Photos is unavailable"},
		"two out":             {components: map[string]domain.ComponentStatus{"Mail": out, "Photos": out, "Wiki": ok}, state: "outage", text: "Mail and Photos are unavailable"},
		"two with long names": {components: map[string]domain.ComponentStatus{long + "1": bad, long + "2": bad, "Wiki": ok}, state: "degraded", text: "2 services are having problems", says: long + "1 and"},
		"mixed":               {components: map[string]domain.ComponentStatus{"Mail": bad, "Photos": out, "Files": bad, "Wiki": ok}, state: "outage", text: "3 services are having problems", says: "Photos, Files and Mail"},
		"everything out":      {components: map[string]domain.ComponentStatus{"Mail": out, "Photos": out, "Wiki": out}, state: "outage", text: "Everything is unavailable"},
		"maintenance":         {components: map[string]domain.ComponentStatus{"Photos": work, "Mail": ok}, state: "maintenance", text: "Photos is under maintenance", says: "planned work"},
		"trouble beats maintenance": {
			components: map[string]domain.ComponentStatus{"Photos": work, "Mail": bad}, state: "degraded", text: "Mail is having problems", saysNone: "planned work",
		},
	} {
		t.Run(name, func(t *testing.T) {
			each(t, func(f *fixture) {
				for component, status := range tc.components {
					f.component(component, true, status)
				}
				if tc.internal != "" {
					f.component("atlas", false, tc.internal)
				}
				state, text, rest := signalOf(f.t, f.page("/"))
				if state != tc.state || text != tc.text {
					f.t.Errorf("%s: %q, want %s: %q", state, text, tc.state, tc.text)
				}
				if !strings.Contains(rest, tc.says) || tc.saysNone != "" && strings.Contains(rest, tc.saysNone) {
					f.t.Errorf("then says %s", rest)
				}
			})
		})
	}
}

// The second thing a visitor asks is whether anyone knows.
func TestHeadlineSaysWhatIsBeingDone(t *testing.T) {
	each(t, func(f *fixture) {
		photos := f.component("Photos", true, domain.StatusOutage)
		v := f.incident(domain.Incident{Public: true, Status: domain.IncidentTriggered}, domain.ImpactOutage, photos)
		f.update(v, domain.IncidentTriggered, "We're investigating a problem with Photos.")
		for status, want := range map[domain.IncidentStatus]string{
			domain.IncidentTriggered: "We know, and we're looking into it.", domain.IncidentIdentified: "We've found the cause", domain.IncidentMonitoring: "We're monitoring the problem.",
		} {
			v.Status = status
			must(f.t, f.store.UpdateIncident(ctx, &v))
			_, _, rest := signalOf(f.t, f.page("/"))
			if !strings.Contains(rest, want) || !strings.Contains(rest, `<a href="/incidents/1">Latest update</a>`) {
				f.t.Errorf("%s: %s", status, rest)
			}
		}

		// The services recovered but the incident is still open.
		_, err := f.store.SetComponentStatus(ctx, photos.ID, domain.StatusOperational, f.clock.Now())
		must(f.t, err)
		state, text, rest := signalOf(f.t, f.page("/"))
		if state != "operational" || text != "Everything is working" || !strings.Contains(rest, "keeping an eye on a recent problem") {
			f.t.Errorf("%s: %s %s", state, text, rest)
		}

		// What's known about Photos says nothing about Mail.
		mail := f.component("Mail", true, domain.StatusOutage)
		if _, _, rest := signalOf(f.t, f.page("/")); !strings.Contains(rest, "We don't have any details yet") {
			f.t.Error(rest)
		}
		// With several incidents, the one furthest from being fixed decides.
		for _, status := range []domain.IncidentStatus{domain.IncidentIdentified, domain.IncidentInvestigating, domain.IncidentIdentified, domain.IncidentMonitoring} {
			f.clock.Advance(time.Minute)
			f.incident(domain.Incident{Public: true, Status: status}, domain.ImpactOutage, mail)
		}
		if _, _, rest := signalOf(f.t, f.page("/")); !strings.Contains(rest, "looking into it") || !strings.Contains(rest, "/incidents/3") {
			f.t.Error(rest)
		}
	})
}

func TestProblemWithoutAComponentIsTheHeadline(t *testing.T) {
	each(t, func(f *fixture) {
		f.component("Photos", true, domain.StatusOperational)
		v := f.incident(domain.Incident{Public: true, PublicTitle: "Sign-in is slow"}, domain.ImpactNone)
		if state, text, _ := signalOf(f.t, f.page("/")); state != "degraded" || text != "Sign-in is slow" {
			f.t.Errorf("%s: %s", state, text)
		}
		v.Status = domain.IncidentMonitoring
		must(f.t, f.store.UpdateIncident(ctx, &v))
		if state, text, _ := signalOf(f.t, f.page("/")); state != "operational" || text != "Everything is working" {
			f.t.Errorf("%s: %s", state, text)
		}
	})
}

func TestGroups(t *testing.T) {
	each(t, func(f *fixture) {
		group := func(name string, position int, collapsed bool) *string {
			g := domain.ComponentGroup{Slug: name, Name: name, Position: position, Collapsed: collapsed}
			must(f.t, f.store.PutGroup(ctx, &g))
			return &g.ID
		}
		media, home := group("Media", 1, false), group("Home", 2, true)
		group("Vacant", 3, false)
		f.put(domain.Component{Name: "Films", Public: true, GroupID: media}, domain.StatusOperational)
		f.put(domain.Component{Name: "Lights", Public: true, GroupID: home}, domain.StatusOperational)
		heating := f.put(domain.Component{Name: "Heating", Public: true, GroupID: home}, domain.StatusOperational)
		f.put(domain.Component{Name: "Zebra", Public: true, Position: 99}, domain.StatusOperational)

		body := f.page("/")
		last := -1
		for _, name := range []string{"<h2>Services</h2>", "<span>Zebra</span>", "<h2>Media</h2>", "<span>Films</span>", "<h2>Home</h2>", "<span>Lights</span>"} {
			at := strings.Index(body, name)
			if at <= last {
				f.t.Errorf("%s is missing or out of order", name)
			}
			last = at
		}
		if strings.Contains(body, "Vacant") {
			f.t.Error("shows a group with nothing in it")
		}
		folded, unfolded := regexp.MustCompile(`<details class="fold" id="[\w-]+">`), regexp.MustCompile(`<details class="fold" id="[\w-]+" open>`)
		if len(folded.FindAllString(body, -1)) != 1 || !strings.Contains(body, "All 2 working") {
			f.t.Error("want one folded group")
		}
		_, err := f.store.SetComponentStatus(ctx, heating.ID, domain.StatusDegraded, f.clock.Now())
		must(f.t, err)
		if body := f.page("/"); !unfolded.MatchString(body) || !strings.Contains(body, "1 of 2 working") {
			f.t.Error("a group with trouble in it stays folded")
		}
	})
}

func TestFrontPageListsIncidentsAndMaintenance(t *testing.T) {
	each(t, func(f *fixture) {
		photos := f.component("Photos", true, domain.StatusOutage)
		hour := time.Hour
		old := f.incident(domain.Incident{Public: true, PublicTitle: "Long gone"}, domain.ImpactOutage, photos)
		f.resolve(old)
		f.clock.Advance(recentFor + hour)
		fixed := f.incident(domain.Incident{Public: true, PublicTitle: "Just fixed"}, domain.ImpactOutage, photos)
		f.resolve(fixed)
		v := f.incident(domain.Incident{Public: true}, domain.ImpactOutage, photos)
		for _, body := range []string{"first", "second", "third", "fourth", "fifth", "sixth", "seventh"} {
			f.clock.Advance(time.Minute)
			f.update(v, domain.IncidentInvestigating, body+" update")
		}
		now := f.clock.Now()
		f.window(domain.Maintenance{Title: "Next month", Public: true, Status: domain.MaintenanceScheduled, StartsAt: now.Add(700 * hour)}, photos)
		f.window(domain.Maintenance{Title: "Tomorrow", Public: true, Status: domain.MaintenanceScheduled, StartsAt: now.Add(24 * hour)}, photos)
		f.window(domain.Maintenance{Title: "Right now", Public: true, Status: domain.MaintenanceActive, StartsAt: now.Add(-hour), EndsAt: now.Add(hour)}, photos)
		f.window(domain.Maintenance{Title: "Called off", Public: true, Status: domain.MaintenanceCancelled}, photos)

		body, last := f.page("/"), -1
		for _, text := range []string{"seventh update", "sixth update", "third update", "2 earlier updates", "Right now", "Tomorrow", "Next month", "<h2>Services</h2>", "Just fixed"} {
			at := strings.Index(body, text)
			if at <= last {
				f.t.Errorf("%q is missing or out of order", text)
			}
			last = at
		}
		for _, text := range []string{"second update", "Long gone", "Called off"} {
			if strings.Contains(body, text) {
				f.t.Errorf("shows %q", text)
			}
		}
	})
}

func TestMaintenanceEndIsTheRightOne(t *testing.T) {
	each(t, func(f *fixture) {
		host := f.component("atlas", false, domain.StatusMaintenance)
		photos := f.put(domain.Component{Name: "Photos", Public: true, DependsOn: []string{host.ID}}, domain.StatusMaintenance)
		f.component("Mail", true, domain.StatusOperational)
		other := f.component("wiki-db", false, domain.StatusMaintenance)
		window := func(title string, hours int, components ...domain.Component) domain.Maintenance {
			return f.window(domain.Maintenance{Title: title, Public: true, Status: domain.MaintenanceActive, EndsAt: f.clock.Now().Add(time.Duration(hours) * time.Hour)}, components...)
		}
		lead := func() string { _, _, rest := signalOf(f.t, f.page("/")); return rest }

		window("Unrelated", 1, other)
		if got := lead(); strings.Contains(got, "done by") || strings.Contains(got, "/maintenance/") {
			f.t.Errorf("promises the end of work that has nothing to do with it: %s", got)
		}
		m := window("New disks", 2, host)
		if got := lead(); !strings.Contains(got, "done by 20 Dec, 14:00 UTC") || !strings.Contains(got, maintenancePage(m.ID)) {
			f.t.Errorf("doesn't point at the window that covers what Photos needs: %s", got)
		}
		if body := f.page("/" + maintenancePage(m.ID)); !strings.Contains(body, "Affects Photos") || strings.Contains(body, "atlas") {
			f.t.Error("want the public service affected, and not the internal one")
		}
		window("New software", 5, photos)
		if got := lead(); strings.Contains(got, "done by") {
			f.t.Errorf("gives one end although there are two: %s", got)
		}
	})
}

func TestEveryOpenIncidentCounts(t *testing.T) {
	each(t, func(f *fixture) {
		photos := f.component("Photos", true, domain.StatusOperational)
		f.incident(domain.Incident{Public: true, PublicTitle: "Sign-in is slow"}, domain.ImpactNone)
		for range 101 {
			f.incident(domain.Incident{Public: true, Status: domain.IncidentMonitoring}, domain.ImpactDegraded, photos)
		}
		if _, text, _ := signalOf(f.t, f.page("/")); text != "Sign-in is slow" {
			f.t.Errorf("%q passes over the oldest incident", text)
		}
	})
}

func TestLateMaintenance(t *testing.T) {
	each(t, func(f *fixture) {
		photos := f.component("Photos", true, domain.StatusMaintenance)
		m := f.window(domain.Maintenance{Title: "New disks", Public: true, Status: domain.MaintenanceActive}, photos)
		if body := f.page("/"); !strings.Contains(body, "It should be done by 20 Dec, 13:00 UTC.") || !strings.Contains(body, "Sunday 20 December, 12:00 to 13:00 UTC") {
			f.t.Error("doesn't say when it ends")
		}
		f.clock.Advance(2 * time.Hour)
		for _, path := range []string{"/", "/" + maintenancePage(m.ID)} {
			if !strings.Contains(f.page(path), "taking longer than expected") {
				f.t.Errorf("%s still promises a time that has passed", path)
			}
		}
	})
}

func TestMonitoringWithPrivateManualImpact(t *testing.T) {
	each(t, func(f *fixture) {
		f.component("Photos", true, domain.StatusOperational)
		host := f.component("Atlas", false, domain.StatusOutage)
		v := f.incident(domain.Incident{Public: true, Status: domain.IncidentMonitoring}, domain.ImpactNone, host)
		v.Components[0].ManualImpact = new(domain.ImpactOutage)
		must(f.t, f.store.UpdateIncident(ctx, &v))
		state, text, rest := signalOf(f.t, f.page("/"))
		if state != "degraded" || text != "Service problem" || strings.Contains(rest, "Atlas") || strings.Contains(rest, "fixed") {
			f.t.Fatal(state, text, rest)
		}
	})
}

// The page already shows what's wrong with a public component, unless maintenance or a
// pinned status says otherwise, and then the headline has to agree with it.
func TestHandSetImpactDuringMaintenance(t *testing.T) {
	each(t, func(f *fixture) {
		photos := f.component("Photos", true, domain.StatusMaintenance)
		v := f.incident(domain.Incident{Public: true}, domain.ImpactNone, photos)
		v.Components[0].ManualImpact = new(domain.ImpactOutage)
		must(f.t, f.store.UpdateIncident(ctx, &v))
		if state, text, _ := signalOf(f.t, f.page("/")); state != "maintenance" || text != "Photos is under maintenance" {
			f.t.Fatal(state, text)
		}
	})
}

// A page takes several queries. What was public at the first and renamed for internal use
// by the second must not be published under its new name.
func TestPagesShowOneMoment(t *testing.T) {
	for name, build := range map[string]func(f *fixture) string{
		"live": func(f *fixture) string { return f.page("/") + f.page("/status.json") },
		"static": func(f *fixture) string {
			files, err := f.service.Render(ctx)
			must(f.t, err)
			body, err := fs.ReadFile(files, "index.html")
			must(f.t, err)
			return string(body)
		},
	} {
		t.Run(name, func(t *testing.T) {
			each(t, func(f *fixture) {
				group := domain.ComponentGroup{Slug: "media", Name: "Media"}
				must(f.t, f.store.PutGroup(ctx, &group))
				photos := f.put(domain.Component{Name: "Photos", Public: true, GroupID: &group.ID}, domain.StatusOperational)
				f.settings.StatusPage.Subscriptions = true
				var once sync.Once
				f.service.SubscribeEnabled = func(context.Context) bool {
					once.Do(func() {
						photos.Public, group.Name = false, "codename"
						must(f.t, f.store.PutComponent(ctx, &photos))
						must(f.t, f.store.PutGroup(ctx, &group))
					})
					return true
				}
				if body := build(f); strings.Contains(body, "codename") {
					f.t.Error("shows the new name of a group that's internal by now")
				}
			})
		})
	}
}

// An incident whose services have recovered knows nothing about what breaks next.
func TestNewOutageIsntTheRecoveredIncident(t *testing.T) {
	each(t, func(f *fixture) {
		photos := f.component("Photos", true, domain.StatusOutage)
		v := f.incident(domain.Incident{Public: true, Status: domain.IncidentMonitoring}, domain.ImpactOutage, photos)
		v.Components[0].Impact, v.Components[0].RecoveredAt = domain.ImpactNone, new(f.clock.Now())
		must(f.t, f.store.UpdateIncident(ctx, &v))
		if _, text, rest := signalOf(f.t, f.page("/")); text != "Photos is unavailable" || !strings.Contains(rest, "We don't have any details yet") || strings.Contains(rest, "/incidents/") {
			f.t.Errorf("%s: %s", text, rest)
		}
	})
}

func TestRecoveredIncidentSaysSo(t *testing.T) {
	each(t, func(f *fixture) {
		photos := f.component("Photos", true, domain.StatusOperational)
		v := f.incident(domain.Incident{Public: true, PublicTitle: "Uploads fail"}, domain.ImpactOutage, photos)
		path := "/" + incidentPage(v.Number)
		check := func(when, wantState, wantNote string) {
			f.t.Helper()
			body := f.page(path)
			if state, _, _ := signalOf(f.t, body); state != wantState || !strings.Contains(body, `<p class="note">`+wantNote+`</p>`) {
				f.t.Errorf("%s it's %s, want %s and %q", when, state, wantState, wantNote)
			}
		}
		check("while it's broken", "outage", "Affects Photos")
		v.Status, v.Components[0].Impact, v.Components[0].RecoveredAt = domain.IncidentMonitoring, domain.ImpactNone, new(f.clock.Now())
		must(f.t, f.store.UpdateIncident(ctx, &v))
		check("once it recovered", "operational", "Affected Photos")
		f.resolve(v)
		check("once it's resolved", "operational", "Affected Photos")
	})
}

func TestRecentlyFixedAreTheLatestFixes(t *testing.T) {
	each(t, func(f *fixture) {
		photos := f.component("Photos", true, domain.StatusOperational)
		long := f.incident(domain.Incident{Public: true, PublicTitle: "Slow since spring"}, domain.ImpactDegraded, photos)
		for range recentCount {
			f.resolve(f.incident(domain.Incident{Public: true, PublicTitle: "A blip"}, domain.ImpactDegraded, photos))
			f.clock.Advance(time.Minute)
		}
		f.resolve(long)
		_, fixed, _ := strings.Cut(f.page("/"), "Recently fixed")
		if at := strings.Index(fixed, "Slow since spring"); at < 0 || at > strings.Index(fixed, "A blip") || strings.Count(fixed, "A blip") != recentCount-1 {
			f.t.Error("the incident that was fixed last isn't first")
		}
	})
}
