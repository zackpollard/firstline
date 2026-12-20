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
		f.must(f.call(f.deps.Publisher, http.MethodPatch, "/checks", fmt.Sprintf(`{"ids":[%q],"edit":{"componentId":%q}}`, c.ID, mail)))
		f.publicPage("Mail")
		f.must(f.call(f.deps.Publisher, http.MethodPut, "/components/"+mail, `{"slug":"mail","name":"Inbox","public":true,"critical":true}`))
		f.publicPage("Inbox")
		i := f.only(domain.IncidentTriggered)
		if i.Severity != domain.SeverityCritical || f.part(i, photos).RecoveredAt == nil {
			f.t.Fatal(i)
		}
		f.must(f.call(f.deps.Publisher, http.MethodDelete, "/components/"+photos, ""))
		f.publicPage("Inbox")
		_, err := f.incidents.SetPostmortem(f.ctx, operator, i.ID, "Details", true)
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
