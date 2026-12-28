package statuspage

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/bus"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/incident"
	"github.com/zackpollard/firstline/internal/status"
)

func (f *fixture) incidents() *incident.Service {
	events := bus.New(f.store, f.service.Log)
	projector := status.New(status.Deps{Store: f.store, Publisher: events, Settings: f, Clock: f.clock, Log: f.service.Log})
	f.service.Uptime = projector
	return incident.New(incident.Deps{Store: f.store, Publisher: events, Settings: f, Projector: projector, Clock: f.clock, Log: f.service.Log})
}

func TestPublicMerge(t *testing.T) {
	for name, tc := range map[string]struct{ keeper, source bool }{
		"both": {true, true}, "keeper": {true, false}, "source": {false, true}, "neither": {},
	} {
		t.Run(name, func(t *testing.T) {
			each(t, func(f *fixture) {
				t, incidents := f.t, f.incidents()
				component := f.component("Photos", true, domain.StatusOperational)
				open := func(title string, public bool) *domain.Incident {
					i, err := incidents.Open(ctx, domain.System, core.OpenIncident{
						Title: "internal " + title, PublicTitle: title, Public: &public, Automatic: true,
						Components: []domain.IncidentComponent{{ComponentID: component.ID, Impact: domain.ImpactOutage}},
					})
					must(t, err)
					return i
				}
				k := open("First title", tc.keeper)
				a := open("Second title", tc.source)
				f.clock.Advance(time.Minute)
				_, err := incidents.Merge(ctx, domain.UserActor("sam"), a.ID, k.ID, "private finding")
				must(t, err)
				files, err := f.service.Render(ctx)
				must(t, err)
				public := tc.keeper || tc.source
				check := func(path, body string) {
					t.Helper()
					for _, secret := range []string{"internal ", "Second title", "private finding", "incidents/2", "Incident 2", "mergedInto", "mergedFrom"} {
						if strings.Contains(body, secret) {
							t.Errorf("%s shows %q", path, secret)
						}
					}
					if strings.Contains(body, "First title") != tc.keeper || strings.Contains(body, "incidents/1") != public {
						t.Errorf("%s shows the wrong incident", path)
					}
					if strings.HasSuffix(path, jsonName) {
						var doc statusJSON
						must(t, json.Unmarshal([]byte(body), &doc))
						if public && (len(doc.Incidents) != 1 || doc.Incidents[0].Number != k.Number) || !public && len(doc.Incidents) > 0 {
							t.Error(path, doc.Incidents)
						}
					}
				}
				for live, copy := range map[string]string{"/": "index.html", "/history": "history/index.html", "/status.json": jsonName, "/feed.atom": atomName, "/feed.rss": rssName} {
					check(live, f.page(live))
					raw, err := fs.ReadFile(files, copy)
					must(t, err)
					check(copy, string(raw))
				}
				for _, n := range []string{"1", "2"} {
					w := f.get("/incidents/" + n)
					raw, err := fs.ReadFile(files, "incidents/"+n+"/index.html")
					switch {
					case !public || n == "2" && !tc.source:
						if w.Code != http.StatusNotFound || w.Header().Get("Location") != "" || !errors.Is(err, fs.ErrNotExist) {
							t.Error("private address", n, w.Code, err)
						}
					case n == "2":
						must(t, err)
						if w.Code != http.StatusFound || w.Header().Get("Location") != "/incidents/1" || !strings.Contains(string(raw), `content="0;url=../../incidents/1/index.html"`) || !strings.Contains(string(raw), `href="../../incidents/1/index.html"`) {
							t.Error("missing redirect", w.Code, w.Header(), string(raw))
						}
					default:
						must(t, err)
						for _, body := range []string{w.Body.String(), string(raw)} {
							if w.Code != http.StatusOK || !strings.Contains(body, "Incident 1") || strings.Contains(body, "internal ") || strings.Contains(body, "First title") != tc.keeper || strings.Contains(body, "Second title") {
								t.Error("wrong public page", w.Code)
							}
						}
					}
				}
			})
		})
	}
}

func TestMergedUptime(t *testing.T) {
	each(t, func(f *fixture) {
		t, incidents := f.t, f.incidents()
		c := f.component("Photos", true, domain.StatusOperational)
		open := func(title string) string {
			f.clock.Advance(time.Minute)
			i, err := incidents.Open(ctx, domain.System, core.OpenIncident{Title: title, Components: []domain.IncidentComponent{{ComponentID: c.ID, Impact: domain.ImpactOutage}}})
			must(t, err)
			return i.ID
		}
		k, a := open("Storage"), open("Uploads")
		by := domain.UserActor("sam")
		f.clock.Advance(time.Minute)
		_, err := incidents.Merge(ctx, by, a, k, "Same disk")
		must(t, err)
		check := func(seconds int64) {
			t.Helper()
			f.clock.Advance(time.Minute)
			rows, err := f.service.Uptime.Uptime(ctx, 1, c.ID)
			must(t, err)
			if day := rows[0].Days[0]; day.OutageSeconds != seconds || day.DegradedSecs != 0 {
				t.Fatalf("want %d seconds down, got %+v", seconds, day)
			}
		}
		check(180)
		if w := f.get("/incidents/2"); w.Code != http.StatusFound {
			t.Fatal(w.Code)
		}
		_, err = incidents.Separate(ctx, by, a, "Different disks")
		must(t, err)
		check(240)
		if w := f.get("/incidents/2"); w.Code != http.StatusOK {
			t.Fatal(w.Code)
		}
		_, err = incidents.SetStatus(ctx, by, k, core.StatusChange{To: domain.IncidentResolved})
		must(t, err)
		check(300)
		_, err = incidents.SetStatus(ctx, by, a, core.StatusChange{To: domain.IncidentResolved})
		must(t, err)
		check(300)
	})
}

func TestRedirectFollowsOnlyAPublicDestination(t *testing.T) {
	each(t, func(f *fixture) {
		t, incidents := f.t, f.incidents()
		open := func() string {
			return f.incident(domain.Incident{Public: true, PublicLocked: true}, domain.ImpactNone).ID
		}
		k, middle, a := open(), open(), open()
		by := domain.UserActor("sam")
		_, err := incidents.Merge(ctx, by, a, middle, "Storage")
		must(t, err)
		_, err = incidents.Merge(ctx, by, middle, k, "Storage")
		must(t, err)
		if w := f.get("/incidents/3"); w.Header().Get("Location") != "/incidents/1" {
			t.Error("redirect stopped at an intermediate incident")
		}
		_, err = incidents.Edit(ctx, by, k, core.IncidentEdit{Public: new(false)})
		must(t, err)
		f.clock.Advance(freshFor)
		files, err := f.service.Render(ctx)
		must(t, err)
		missing := f.get("/incidents/999")
		for _, page := range []string{"incidents/1", "incidents/2", "incidents/3"} {
			w := f.get("/" + page)
			if w.Code != http.StatusNotFound || w.Header().Get("Location") != "" || w.Body.String() != missing.Body.String() {
				t.Error("revealed a private destination", page)
			}
			if _, err := fs.Stat(files, page+"/index.html"); !errors.Is(err, fs.ErrNotExist) {
				t.Error("published a private destination", page)
			}
		}
	})
}

func TestSeparatedHistory(t *testing.T) {
	for _, mode := range []string{"still firing", "reconciled", "just cleared"} {
		t.Run(mode, func(t *testing.T) {
			each(t, func(f *fixture) {
				t, incidents := f.t, f.incidents()
				by := domain.UserActor("sam")
				photos, mail := f.component("Photos", true, domain.StatusOperational), f.component("Mail", true, domain.StatusOperational)
				must(t, f.store.EnsureBuiltinSource(ctx))
				open := func(name string, c domain.Component) (string, string) {
					check := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: name, Name: name, ComponentID: &c.ID, State: domain.CheckFiring, ReportedImpact: domain.ImpactOutage}
					must(t, f.store.CreateCheck(ctx, &check))
					i, err := incidents.Open(ctx, domain.System, core.OpenIncident{Title: name, Automatic: true, CheckIDs: []string{check.ID}})
					must(t, err)
					return i.ID, check.ID
				}
				k, _ := open("mail", mail)
				a, check := open("photos", photos)
				const day = 24 * time.Hour
				f.clock.Advance(day)
				_, err := incidents.Merge(ctx, by, a, k, "Same disk")
				must(t, err)
				recovered := f.clock.Advance(2 * day)
				if mode != "still firing" {
					c, err := f.store.Check(ctx, check)
					must(t, err)
					c.State, c.StateSince = domain.CheckOK, recovered
					must(t, f.store.ObserveCheck(ctx, &c))
					if mode == "reconciled" {
						_, err = incidents.ClearChecks(ctx, k, []domain.Check{c})
						must(t, err)
						f.clock.Advance(day)
					}
				}
				source, err := incidents.Separate(ctx, by, a, "Different disks")
				must(t, err)
				want := 3 * day
				if mode == "still firing" {
					want += day
					f.clock.Advance(day)
					_, err = incidents.SetStatus(ctx, by, a, core.StatusChange{To: domain.IncidentResolved, ClearChecks: []string{check}})
					must(t, err)
					if !strings.Contains(f.page("/incidents/2"), "It lasted 4 days") {
						t.Error("the outage lasted four days")
					}
				} else if c := source.Components[0]; c.RecoveredAt == nil || !c.RecoveredAt.Equal(recovered) || c.OutageEndedAt == nil || !c.OutageEndedAt.Equal(recovered) {
					t.Fatal("wrong recovery time", c)
				}
				rows, err := f.service.Uptime.Uptime(ctx, 6, photos.ID)
				must(t, err)
				var down int64
				for _, d := range rows[0].Days {
					down += d.OutageSeconds
					if d.OutageSeconds > 0 && !slices.Contains(d.IncidentNumber, 2) {
						t.Error("missing incident", d)
					}
				}
				if down != int64(want/time.Second) {
					t.Errorf("got %d seconds down, want %v", down, want)
				}
			})
		})
	}
}
