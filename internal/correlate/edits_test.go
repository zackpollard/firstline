package correlate

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/zackpollard/firstline/internal/configfile"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/ingest"
	"github.com/zackpollard/firstline/internal/monitor"
	"github.com/zackpollard/firstline/internal/paging"
	"github.com/zackpollard/firstline/internal/statuspage"
)

func (f *fixture) publicPage(affected string) {
	f.t.Helper()
	page := statuspage.New(statuspage.Deps{
		Store: f.db, Clock: f.clk, Settings: f.deps.Settings, Uptime: f.status, Log: f.deps.Log,
		BaseURL: &url.URL{Scheme: "https", Host: "status.example.org"},
	})
	w := httptest.NewRecorder()
	page.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/status.json", nil))
	var doc struct {
		Headline   string
		Components []struct{ Name, Status string }
		Incidents  []struct {
			Title      string
			Components []string
		}
	}
	f.must(json.Unmarshal(w.Body.Bytes(), &doc))
	for _, c := range doc.Components {
		want := "operational"
		if c.Name == affected {
			want = "outage"
		}
		if c.Status != want {
			f.t.Fatal(doc)
		}
	}
	if affected == "" {
		if len(doc.Incidents) != 0 {
			f.t.Fatal(doc)
		}
		return
	}
	title := affected + " is unavailable"
	if doc.Headline != title || len(doc.Incidents) != 1 || doc.Incidents[0].Title != title || !slices.Equal(doc.Incidents[0].Components, []string{affected}) {
		f.t.Fatal(doc)
	}
}

func TestConsoleEditsDuringIncident(t *testing.T) {
	each(t, func(f *fixture) {
		photos, mail := f.component("Photos"), f.component("Mail")
		c := f.fire("web", photos)
		f.tick(time.Minute)
		f.publicPage("Photos")
		f.clk.Advance(10 * time.Minute)
		f.must(f.call(f.deps.Publisher, http.MethodPatch, "/checks", fmt.Sprintf(`{"ids":[%q],"edit":{"componentId":%q}}`, c.ID, mail)))
		f.publicPage("Mail")
		f.must(f.call(f.deps.Publisher, http.MethodPut, "/components/"+mail, `{"slug":"mail","name":"Inbox","public":true,"critical":true}`))
		f.publicPage("Inbox")
		i := f.only(domain.IncidentTriggered)
		if i.Severity != domain.SeverityCritical || len(i.Components) != 1 || !f.part(i, mail).Root || i.Title != "Inbox is down" {
			f.t.Fatal(i)
		}
		entries, err := f.db.Timeline(f.ctx, i.ID, 0, 100)
		f.must(err)
		if !slices.ContainsFunc(entries, func(e domain.TimelineEntry) bool {
			return e.Title == "Photos was removed, because its check belongs to Mail"
		}) {
			f.t.Fatal(entries)
		}
		rows, err := f.status.Uptime(f.ctx, 1, photos, mail)
		f.must(err)
		if rows[0].Days[0].OutageSeconds != 0 || len(rows[0].Days[0].IncidentNumber) != 0 || rows[1].Days[0].OutageSeconds != 600 || !slices.Equal(rows[1].Days[0].IncidentNumber, []int64{i.Number}) {
			f.t.Fatal(rows)
		}
		f.must(f.call(f.deps.Publisher, http.MethodDelete, "/components/"+photos, ""))
		f.publicPage("Inbox")
		_, err = f.incidents.SetPostmortem(f.ctx, operator, i.ID, "Details", true)
		f.must(err)
		f.must(f.call(f.deps.Publisher, http.MethodDelete, "/components/"+mail, ""))
		f.publicPage("")
		f.tick(0)
		i = f.only(domain.IncidentTriggered)
		if i.Public || i.PostmortemPublic || len(i.Components) != 0 || f.check(c.ID).ComponentID != nil {
			f.t.Fatal(i)
		}
	})
}

// The tick corrects the incident before it groups, so the incident has no claim left on
// the component its check was moved from.
func TestNewCheckWhereAnotherWasMovedFrom(t *testing.T) {
	each(t, func(f *fixture) {
		photos, mail := f.component("Photos"), f.component("Mail")
		c := f.fire("web", photos)
		f.tick(time.Minute)
		first := f.only(domain.IncidentTriggered)
		f.fire("api", photos)
		c = f.check(c.ID)
		c.ComponentID = &mail
		f.must(f.db.ConfigureCheck(f.ctx, &c))
		f.clk.Advance(time.Minute)
		(&night{fixture: f}).settle()
		got := f.list(2)
		if got[1].ID != first.ID || len(got[1].Components) != 1 || got[1].Components[0].ComponentID != mail {
			f.t.Fatal(got[1])
		}
		if len(got[0].Components) != 1 || got[0].Components[0].ComponentID != photos {
			f.t.Fatal(got[0])
		}
	})
}

func TestAnOutageEndedWhenItDidWhereverItsCheckBelongs(t *testing.T) {
	for name, own := range map[string]time.Duration{ // when an outage of the other component ended, if it had one
		"the only one": 0, "the later one": 5 * time.Minute, "the earlier one": 15 * time.Minute,
	} {
		t.Run(name, func(t *testing.T) {
			each(t, func(f *fixture) {
				power := f.component("power")
				atlas, hera := f.component("atlas", power), f.component("hera", power)
				moved, disk := f.fire("host", atlas), f.fire("disk", hera)
				disk.ReportedImpact = domain.ImpactDegraded
				f.must(f.db.ObserveCheck(f.ctx, &disk))
				var other domain.Check
				if own > 0 {
					other = f.fire("other", hera)
				}
				f.tick(time.Minute)
				opened := f.clk.Now()
				for _, at := range []time.Duration{5 * time.Minute, 10 * time.Minute, 15 * time.Minute} {
					f.clk.Set(opened.Add(at))
					if at == own {
						f.observe(&other, domain.CheckOK)
					}
					if at == 10*time.Minute {
						f.observe(&moved, domain.CheckOK)
					}
					f.tick(0)
				}
				f.clk.Advance(20 * time.Minute)
				f.must(f.call(f.deps.Publisher, http.MethodPatch, "/checks", fmt.Sprintf(`{"ids":[%q],"edit":{"componentId":%q}}`, moved.ID, hera)))
				inc := f.only(domain.IncidentTriggered)
				if at := f.part(inc, hera).OutageEndedAt; len(inc.Components) != 1 || at == nil || !at.Equal(opened.Add(max(own, 10*time.Minute))) {
					f.t.Fatal(inc.Components, at)
				}
			})
		})
	}
}

func TestFileEditsDuringIncident(t *testing.T) {
	each(t, func(f *fixture) {
		d := f.fileDeps()
		dir := f.t.TempDir()
		apply := func(name, component string, public bool) {
			f.t.Helper()
			data := fmt.Sprintf(`components:
  - {slug: photos, name: Photos, public: true}
  - {slug: mail, name: %s, public: %t}
checkRules:
  - {component: %s}
`, name, public, component)
			f.must(os.WriteFile(filepath.Join(dir, "firstline.yaml"), []byte(data), 0600))
			_, err := configfile.New(d).Apply(f.ctx, dir, false)
			f.must(err)
		}
		apply("Mail", "mail", false)
		f.must(f.ingest.Record(f.ctx, f.source, "", []domain.Signal{{ExternalKey: "web", State: domain.CheckFiring}}))
		f.tick(time.Minute)
		f.publicPage("")
		apply("Inbox", "mail", true)
		f.publicPage("Inbox")
		apply("Letters", "mail", true)
		f.publicPage("Letters")
		apply("Letters", "photos", true)
		f.publicPage("Photos")
		f.tick(0)
		f.publicPage("Photos")
	})
}

func (f *fixture) fileDeps() configfile.Deps {
	return configfile.Deps{
		Store: f.db, Clock: f.clk, Publisher: f.deps.Publisher, Projector: f.status, Signals: f.ingest, Incidents: f.incidents,
		ValidateSource: ingest.ValidateSource, ValidateMonitor: monitor.Validate, ValidateChannel: paging.ValidateChannel,
	}
}

// Fail after the caller has generated IDs, written rows and queued an event.
type failOnce struct {
	core.Publisher
	failed bool
}

func (p *failOnce) Publish(ctx context.Context, kind, incidentID, objectID string, data any) error {
	if err := p.Publisher.Publish(ctx, kind, incidentID, objectID, data); err != nil {
		return err
	}
	if !p.failed {
		p.failed = true
		return &pgconn.PgError{Code: "40001"}
	}
	return nil
}

func TestEditsRetryFromFreshState(t *testing.T) {
	each(t, func(f *fixture) {
		if !f.db.Replicated() {
			f.t.Skip("Postgres serialization failures")
		}
		publisher := func() core.Publisher { return &failOnce{Publisher: f.deps.Publisher} }
		f.ingest.Publisher = publisher()
		f.must(f.ingest.Record(f.ctx, f.source, "", []domain.Signal{{ExternalKey: "web", State: domain.CheckFiring}}))
		c, err := f.db.CheckByKey(f.ctx, f.source, "web")
		f.must(err)
		f.must(f.call(publisher(), http.MethodPost, "/components", `{"slug":"photos","name":"Photos","public":true}`))
		photos, err := f.db.ComponentBySlug(f.ctx, "photos")
		f.must(err)
		f.must(f.call(publisher(), http.MethodPatch, "/checks", fmt.Sprintf(`{"ids":[%q],"edit":{"componentId":%q}}`, c.ID, photos.ID)))
		f.tick(time.Minute)
		f.publicPage("Photos")

		d := f.fileDeps()
		d.Publisher = publisher()
		dir := f.t.TempDir()
		f.must(os.WriteFile(filepath.Join(dir, "firstline.yaml"), []byte("components: [{slug: photos, name: Gallery, public: true}]"), 0600))
		plan, err := configfile.New(d).Apply(f.ctx, dir, false)
		f.must(err)
		if !slices.Equal(plan, []string{"Adopt component photos"}) {
			f.t.Fatal(plan)
		}
		f.publicPage("Gallery")
	})
}

func TestRemovingManagedOwnerReleasesIncident(t *testing.T) {
	each(t, func(f *fixture) {
		dir := f.t.TempDir()
		apply := func(data string) {
			f.must(os.WriteFile(filepath.Join(dir, "firstline.yaml"), []byte(data), 0600))
			_, err := configfile.New(f.fileDeps()).Apply(f.ctx, dir, false)
			f.must(err)
		}
		apply("users: [{email: grace@example.org, role: responder}]")
		u, err := f.db.UserByEmail(f.ctx, "grace@example.org")
		f.must(err)
		f.fire("web", f.component("Photos"))
		f.tick(time.Minute)
		i := f.only(domain.IncidentTriggered)
		_, err = f.incidents.SetOwner(f.ctx, domain.UserActor(u.ID), i.ID, domain.OwnerUser, u.ID)
		f.must(err)
		apply("users: []")
		if got := f.only(domain.IncidentTriggered); got.OwnerKind != domain.OwnerNone || got.OwnerID != "" {
			f.t.Fatal(got)
		}
		f.tick(0)
		entries, err := f.db.Timeline(f.ctx, i.ID, 0, 100)
		f.must(err)
		if !slices.ContainsFunc(entries, func(e domain.TimelineEntry) bool {
			return e.Kind == domain.TimelineOwner && e.Title == "Ownership released because the owner's account was disabled"
		}) {
			f.t.Fatal(entries)
		}
	})
}
