package statuspage

import (
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/bus"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
)

// internals are words that only people who are signed in may see. They're spread over
// every field outsiders aren't meant to get.
var internals = []string{
	"atlas", "pg-primary", "10.0.7.12", "docker.service", "hypervisor", "Zed the operator", "tank0", "nightly-scrub", "swap the failing", "codename",
}

// leaky fills a store with a busy incident in which everything internal is recognisable.
func leaky(f *fixture) (open, hidden domain.Incident, hiddenWindow domain.Maintenance) {
	now := f.clock.Now()
	secretGroup := domain.ComponentGroup{Slug: "hypervisor", Name: "hypervisor hosts"}
	must(f.t, f.store.PutGroup(ctx, &secretGroup))
	mixed := domain.ComponentGroup{Slug: "codename-everyday", Name: "Everyday"}
	must(f.t, f.store.PutGroup(ctx, &mixed))

	outage := domain.StatusOutage
	host := f.put(domain.Component{Name: "atlas", Slug: "atlas", Description: "hypervisor at 10.0.7.12", GroupID: &secretGroup.ID}, outage)
	database := f.put(domain.Component{Name: "pg-primary", Slug: "pg-primary", GroupID: &mixed.ID, DependsOn: []string{host.ID}}, outage)
	photos := f.put(domain.Component{
		Name: "Photos", Slug: "photos-on-atlas", Public: true, Critical: true, GroupID: &mixed.ID,
		DependsOn: []string{database.ID}, OverrideStatus: &outage, OverrideReason: "atlas lost tank0",
	}, outage)

	hidden = f.incident(domain.Incident{Title: "pg-primary is slow", PublicTitle: "codename trouble"}, domain.ImpactDegraded, photos, database)
	f.update(hidden, domain.IncidentInvestigating, "swap the failing disk in atlas")
	open = f.incident(domain.Incident{
		Title: "atlas: docker.service failed on 10.0.7.12", Public: true, OwnerKind: domain.OwnerUser, OwnerID: "Zed the operator",
		Summary: "tank0 is degraded", Postmortem: "pg-primary ran out of space", PostmortemPublic: false,
	}, domain.ImpactOutage, host, database, photos)
	f.update(open, domain.IncidentInvestigating, "We're investigating a problem with Photos.")
	must(f.t, f.store.AppendTimeline(ctx, &domain.TimelineEntry{IncidentID: open.ID, Kind: domain.TimelineAlert, Title: "docker.service", Body: "10.0.7.12"}))
	f.days[photos.ID] = history(90, map[int]domain.DayUptime{
		3: {Worst: outage, HasData: true, OutageSeconds: 600, IncidentNumber: []int64{hidden.Number, open.Number}},
	})

	hiddenWindow = f.window(domain.Maintenance{Title: "nightly-scrub", Description: "tank0", Status: domain.MaintenanceActive}, photos)
	links := []domain.NewMemoryLink{{MemoryTarget: domain.MemoryTarget{TargetID: open.ID, Relation: "explains"}}}
	_, err := f.store.WriteMemory(ctx, bus.New(f.store, slog.New(slog.DiscardHandler)), domain.UserActor("Zed the operator"), store.MemoryWrite{
		Action: "create", IncidentID: &open.ID,
		Edit: domain.MemoryEdit{Title: new("tank0 fills up"), Body: new("swap the failing disk"), Kind: new("cause"), Components: &[]string{photos.Slug}, AddLinks: links},
	})
	must(f.t, err)
	f.window(domain.Maintenance{Title: "Storage work", Status: domain.MaintenanceActive, Public: true, CreatedBy: "Zed the operator"}, photos, database, host)
	f.window(domain.Maintenance{Title: "nightly-scrub", Status: domain.MaintenanceCompleted, CompletedAt: &now}, photos)
	return open, hidden, hiddenWindow
}

func assertClean(t *testing.T, where, body string) {
	t.Helper()
	for _, word := range internals {
		if strings.Contains(strings.ToLower(body), strings.ToLower(word)) {
			t.Errorf("%s says %q", where, word)
		}
	}
}

func TestNothingInternalLeaks(t *testing.T) {
	each(t, func(f *fixture) {
		open, hidden, hiddenWindow := leaky(f)
		month := f.clock.Now().Format(monthLayout)
		for _, path := range []string{
			"/", fmt.Sprintf("/incidents/%d", open.Number), "/history", "/history/" + month, "/feed.rss", "/feed.atom", "/status.json",
		} {
			body := f.page(path)
			assertClean(f.t, path, body)
			if link := incidentPage(hidden.Number); strings.Contains(body, link) {
				f.t.Errorf("%s links to an internal incident", path)
			}
			if !strings.Contains(body, "Photos") && !strings.Contains(body, "Storage work") {
				f.t.Errorf("%s shows none of the public data, so this proves nothing", path)
			}
		}
		for _, path := range []string{incidentPage(hidden.Number), maintenancePage(hiddenWindow.ID)} {
			assertClean(f.t, path, f.get("/"+path).Body.String())
		}

		files, err := f.service.Render(ctx)
		must(f.t, err)
		seen := 0
		must(f.t, fs.WalkDir(files, ".", func(name string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			body, err := fs.ReadFile(files, name)
			seen++
			assertClean(f.t, "static "+name, name+string(body))
			return err
		}))
		if seen < 10 {
			f.t.Errorf("the static copy has only %d files", seen)
		}
		if _, err := fs.Stat(files, incidentPage(hidden.Number)+"/index.html"); err == nil {
			f.t.Error("the static copy has a page for an internal incident")
		}
	})
}

// A hidden thing must look exactly like one that doesn't exist, or its address says it does.
func TestInternalIsTheSameAsMissing(t *testing.T) {
	each(t, func(f *fixture) {
		_, hidden, hiddenWindow := leaky(f)
		missing := f.get("/incidents/999999")
		if missing.Code != http.StatusNotFound {
			f.t.Fatal(missing.Code)
		}
		for _, path := range []string{
			"/" + incidentPage(hidden.Number), "/" + maintenancePage(hiddenWindow.ID), "/maintenance/mnt_none", "/maintenance/%00", "/maintenance/%ff",
			"/history/2020-01", "/incidents/x", "/incidents/0" + fmt.Sprint(hidden.Number), "/incidents/-1", "/nope", "/assets/nope.css",
		} {
			got := f.get(path)
			if got.Code != http.StatusNotFound || got.Body.String() != missing.Body.String() || !reflect.DeepEqual(got.Header(), missing.Header()) {
				f.t.Errorf("%s: %d differs from a page that doesn't exist", path, got.Code)
			}
		}
	})
}

func TestPageGoesAwayWhenMadeInternal(t *testing.T) {
	each(t, func(f *fixture) {
		photos := f.component("Photos", true, domain.StatusOutage)
		v := f.incident(domain.Incident{Public: true}, domain.ImpactOutage, photos)
		path := "/" + incidentPage(v.Number)
		f.page(path)
		v.Public = false
		must(f.t, f.store.UpdateIncident(ctx, &v))
		f.clock.Advance(freshFor)
		if got := f.get(path); got.Code != http.StatusNotFound {
			f.t.Fatalf("still %d", got.Code)
		}
		// Not even a database that then fails may bring the old page back.
		f.broken.Store(true)
		f.clock.Advance(freshFor)
		if got := f.get(path); got.Code == http.StatusOK {
			f.t.Fatal("an unpublished page came back")
		}
	})
}

func TestPublicPostmortemOnly(t *testing.T) {
	each(t, func(f *fixture) {
		photos := f.component("Photos", true, domain.StatusOperational)
		v := f.incident(domain.Incident{Public: true, Postmortem: "The disk was full."}, domain.ImpactOutage, photos)
		path := "/" + incidentPage(v.Number)
		if strings.Contains(f.page(path), "The disk was full.") {
			f.t.Fatal("shows a postmortem nobody published")
		}
		v.PostmortemPublic = true
		must(f.t, f.store.UpdateIncident(ctx, &v))
		if !strings.Contains(f.page(path), "The disk was full.") {
			f.t.Fatal("doesn't show a published postmortem")
		}
	})
}

// Whatever reaches a template or JSON must be a plain value. A domain type there would
// expose fields nobody chose to publish.
func TestViewsHoldNoDomainTypes(t *testing.T) {
	seen := map[reflect.Type]bool{}
	var walk func(path string, typ reflect.Type)
	walk = func(path string, typ reflect.Type) {
		switch typ.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
			walk(path, typ.Elem())
			return
		}
		if strings.HasSuffix(typ.PkgPath(), "internal/domain") {
			t.Errorf("%s is a %s", path, typ)
		}
		if typ.Kind() != reflect.Struct || seen[typ] || typ == reflect.TypeFor[time.Time]() {
			return
		}
		seen[typ] = true
		for i := range typ.NumField() {
			walk(path+"."+typ.Field(i).Name, typ.Field(i).Type)
		}
	}
	for _, v := range []any{document{}, frontView{}, incidentView{}, maintenanceView{}, historyView{}, statusJSON{}, rssFeed{}, atomFeed{}} {
		walk(reflect.TypeOf(v).Name(), reflect.TypeOf(v))
	}
	if len(seen) < 20 {
		t.Fatalf("looked at only %d types", len(seen))
	}
}
