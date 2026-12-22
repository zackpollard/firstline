package correlate

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/api"
	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/configfile"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/incident"
	"github.com/zackpollard/firstline/internal/ingest"
)

// halfway stops the first transaction that publishes a check change, or another kind
// of event, with that check locked and the rest of its checks still to do.
type halfway struct {
	core.Publisher
	kind             string
	reached, carryOn chan struct{}
	stopped          bool
}

func (h *halfway) Publish(ctx context.Context, kind, incidentID, objectID string, data any) error {
	if kind == cmp.Or(h.kind, core.EventCheckChanged) && !h.stopped {
		h.stopped = true
		close(h.reached)
		<-h.carryOn
	}
	return h.Publisher.Publish(ctx, kind, incidentID, objectID, data)
}

func TestSourceAndCorrelatorNeverDeadlock(t *testing.T) {
	for _, tc := range []struct {
		name     string
		attached []string // in an incident before the others fire
		order    []string // how the payload lists them; IDs ascend from a to c
		disable  bool
	}{
		{"payload in reverse", nil, []string{"c", "b", "a"}, false},
		{"joining an incident the payload also touches", []string{"a", "b"}, []string{"a", "b", "c"}, false},
		{"source disabled", nil, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			each(t, func(f *fixture) {
				if !f.db.Replicated() {
					f.t.Skip("SQLite has one writer at a time")
				}
				photos := f.component("Photos")
				f.must(f.db.ReplaceCheckRules(f.ctx, []domain.CheckRule{{ComponentID: &photos}}))
				names := map[string]string{"a": "3", "b": "2", "c": "1"} // a source's checks are read by name
				signals := func(keys ...string) (out []domain.Signal) {
					for _, key := range keys {
						out = append(out, domain.Signal{ExternalKey: key, Name: names[key], State: domain.CheckFiring})
					}
					return out
				}
				if len(tc.attached) > 0 {
					f.must(f.ingest.Record(f.ctx, f.source, "", signals(tc.attached...)))
					f.tick(time.Minute)
				}
				f.must(f.ingest.Record(f.ctx, f.source, "", signals("a", "b", "c")))
				f.clk.Advance(time.Minute)

				pub := &halfway{Publisher: f.deps.Publisher, reached: make(chan struct{}), carryOn: make(chan struct{})}
				slow := ingest.New(ingest.Deps{Store: f.db, Publisher: pub, Projector: f.status, Settings: f.deps.Settings, Clock: f.clk, Log: f.deps.Log})
				source, tick := make(chan error, 1), make(chan error, 1)
				go func() {
					if tc.disable {
						_, err := slow.Update(f.ctx, operator, f.source, nil, nil, new(false))
						source <- err
						return
					}
					again := signals(tc.order...)
					for i := range again {
						again[i].Summary = "still down" // an unchanged repeat would touch nothing
					}
					source <- slow.Record(f.ctx, f.source, "", again)
				}()
				<-pub.reached
				go func() { _, err := New(f.deps).Tick(f.ctx); tick <- err }()
				time.Sleep(200 * time.Millisecond) // until the tick waits for a lock
				close(pub.carryOn)
				if err := <-source; err != nil {
					f.t.Error("source:", err)
				}
				if err := <-tick; err != nil {
					f.t.Error("tick:", err)
				}
			})
		})
	}
}

func TestClearChecksAndSourceNeverDeadlock(t *testing.T) {
	each(t, func(f *fixture) {
		if !f.db.Replicated() {
			f.t.Skip("SQLite has one writer at a time")
		}
		firing := []domain.Signal{{ExternalKey: "web", State: domain.CheckFiring}}
		f.must(f.ingest.Record(f.ctx, f.source, "", firing))
		f.tick(time.Minute)
		inc := f.only(domain.IncidentTriggered)

		pub := &halfway{Publisher: f.deps.Publisher, reached: make(chan struct{}), carryOn: make(chan struct{})}
		slow := incident.New(incident.Deps{Store: f.db, Publisher: pub, Projector: f.status, Settings: f.deps.Settings, Clock: f.clk, Log: f.deps.Log})
		web, err := f.db.CheckByKey(f.ctx, f.source, "web")
		f.must(err)
		person, source := make(chan error, 1), make(chan error, 1)
		go func() {
			_, err := slow.SetStatus(f.ctx, operator, inc.ID, core.StatusChange{To: domain.IncidentResolved, ClearChecks: []string{web.ID}})
			person <- err
		}()
		<-pub.reached
		go func() { source <- f.ingest.Record(f.ctx, f.source, "", firing) }()
		time.Sleep(200 * time.Millisecond) // until the signal waits for the check
		close(pub.carryOn)
		if err := <-person; err != nil {
			f.t.Error("person:", err)
		}
		if err := <-source; err != nil {
			f.t.Error("source:", err)
		}
	})
}

func TestReopenAndProjectionNeverDeadlock(t *testing.T) {
	each(t, func(f *fixture) {
		if !f.db.Replicated() {
			f.t.Skip("SQLite has one writer at a time")
		}
		search := f.component("Search") // created first, so it sorts before Photos
		photos := f.component("Photos")
		c, err := f.db.Component(f.ctx, search)
		f.must(err)
		c.DependsOn = []string{photos}
		f.must(f.db.PutComponent(f.ctx, &c))
		web := f.fire("web", photos)
		f.tick(time.Minute)
		f.observe(&web, domain.CheckOK)
		f.tick(0)
		f.tick(5 * time.Minute)
		f.only(domain.IncidentResolved)
		f.fire("search", search)
		f.clk.Advance(time.Minute)
		f.observe(&web, domain.CheckFiring)

		reopened, carryOn := make(chan struct{}), make(chan struct{})
		f.calls.fail = func(method, _ string) error {
			if method == "reopen" {
				close(reopened)
				<-carryOn
			}
			return nil
		}
		tick, projection := make(chan error, 1), make(chan error, 1)
		go func() { _, err := New(f.deps).Tick(f.ctx); tick <- err }()
		<-reopened
		go func() { projection <- f.status.Recompute(f.ctx) }()
		time.Sleep(200 * time.Millisecond) // until the projection waits for a component
		close(carryOn)
		if err := <-tick; err != nil {
			f.t.Error("tick:", err)
		}
		if err := <-projection; err != nil {
			f.t.Error("projection:", err)
		}
		if inc := f.only(domain.IncidentInvestigating); len(inc.Components) != 2 {
			f.t.Error(inc)
		}
	})
}

// call sends a request to the console API as an admin.
func (f *fixture) call(events core.Publisher, method, path, body string) error {
	mux := http.NewServeMux()
	api.New(mux, api.Deps{Store: f.db, Incidents: f.incidents, Publisher: events, Settings: f.deps.Settings, Projector: f.status, Signals: f.ingest, Sources: f.ingest, Log: f.deps.Log})
	r := httptest.NewRequestWithContext(auth.WithPrincipal(f.ctx, &auth.Principal{User: &domain.User{ID: operator.ID, Role: domain.RoleAdmin}}),
		method, "/api/v1"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code >= http.StatusInternalServerError {
		return fmt.Errorf("%s %s: %d %s", method, path, w.Code, w.Body)
	}
	return nil
}

func TestBulkEditAndCorrelatorNeverDeadlock(t *testing.T) {
	each(t, func(f *fixture) {
		if !f.db.Replicated() {
			f.t.Skip("SQLite has one writer at a time")
		}
		photos := f.component("Photos")
		a, b := f.fire("a", photos), f.fire("b", photos)
		f.clk.Advance(time.Minute)
		pub := &halfway{Publisher: f.deps.Publisher, reached: make(chan struct{}), carryOn: make(chan struct{})}
		edit, tick := make(chan error, 1), make(chan error, 1)
		go func() {
			edit <- f.call(pub, http.MethodPatch, "/checks", fmt.Sprintf(`{"ids":[%q,%q],"edit":{"graceSeconds":30}}`, b.ID, a.ID))
		}()
		<-pub.reached
		go func() { _, err := New(f.deps).Tick(f.ctx); tick <- err }()
		time.Sleep(200 * time.Millisecond) // until the tick waits for a check
		close(pub.carryOn)
		if err := <-edit; err != nil {
			f.t.Error("edit:", err)
		}
		if err := <-tick; err != nil {
			f.t.Error("tick:", err)
		}
	})
}

func TestDeletingACheckAndTheCorrelatorNeverDeadlock(t *testing.T) {
	each(t, func(f *fixture) {
		if !f.db.Replicated() {
			f.t.Skip("SQLite has one writer at a time")
		}
		c := f.fire("web", f.component("Photos"))
		f.tick(time.Minute)
		inc := f.only(domain.IncidentTriggered)
		held, release := make(chan struct{}), make(chan struct{})
		clearing, deletion := make(chan error, 1), make(chan error, 1)
		go func() {
			clearing <- f.db.Tx(f.ctx, func(ctx context.Context) error {
				if _, err := f.db.IncidentChecksForChange(ctx, inc.ID, nil); err != nil {
					return err
				}
				close(held)
				<-release
				return f.db.ClearIncidentCheck(ctx, inc.ID, c.ID)
			})
		}()
		<-held
		go func() { deletion <- f.db.DeleteCheck(f.ctx, c.ID) }()
		time.Sleep(200 * time.Millisecond) // until the deletion waits for the check
		close(release)
		for name, done := range map[string]chan error{"clearing": clearing, "deletion": deletion} {
			if err := <-done; err != nil {
				f.t.Errorf("%s: %v", name, err)
			}
		}
	})
}

func TestSourceDeletionAndRulesNeverDeadlock(t *testing.T) {
	each(t, func(f *fixture) {
		if !f.db.Replicated() {
			f.t.Skip("SQLite has one writer at a time")
		}
		c := f.fire("web", f.component("Photos"))
		held, release := make(chan struct{}), make(chan struct{})
		other, deletion, rules := make(chan error, 1), make(chan error, 1), make(chan error, 1)
		go func() {
			other <- f.db.Tx(f.ctx, func(ctx context.Context) error {
				if err := f.db.ConfigureCheck(ctx, &c); err != nil {
					return err
				}
				close(held)
				<-release
				return nil
			})
		}()
		<-held
		go func() { deletion <- f.ingest.Delete(f.ctx, operator, f.source) }()
		time.Sleep(200 * time.Millisecond) // until the deletion waits for the check
		go func() {
			rules <- f.call(f.deps.Publisher, http.MethodPut, "/check-rules", fmt.Sprintf(`[{"sourceId":%q}]`, f.source))
		}()
		time.Sleep(200 * time.Millisecond) // until the rules wait for the source
		close(release)
		for name, done := range map[string]chan error{"other": other, "deletion": deletion, "rules": rules} {
			if err := <-done; err != nil {
				f.t.Errorf("%s: %v", name, err)
			}
		}
	})
}

// An edit that's halfway holds what it changed, and still has the incidents to refresh.
func TestEditsAndPeopleNeverDeadlock(t *testing.T) {
	for _, tc := range []struct{ name, pauseOn, method, path, body string }{
		{"component renamed", core.EventComponentsChanged, http.MethodPut, "/components/PHOTOS", `{"slug":"photos","name":"Gallery","public":true}`},
		{"component pinned", core.EventComponentsChanged, http.MethodPut, "/components/PHOTOS/override", `{"status":"degraded"}`},
		{"rules replaced", core.EventSettingsChanged, http.MethodPut, "/check-rules", `[]`},
		{"check moved", core.EventCheckChanged, http.MethodPatch, "/checks", `{"ids":["LAST"],"edit":{"componentId":"MAIL"}}`},
		{"files applied", core.EventCheckChanged, "", "", `components: [{slug: photos, name: Gallery, public: true}]`},
	} {
		for _, resolve := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/resolve=%t", tc.name, resolve), func(t *testing.T) {
				each(t, func(f *fixture) {
					if !f.db.Replicated() {
						f.t.Skip("SQLite has one writer at a time")
					}
					c := domain.Component{Name: "Photos", Slug: "photos", Public: true}
					f.must(f.db.PutComponent(f.ctx, &c))
					f.must(f.db.ReplaceCheckRules(f.ctx, []domain.CheckRule{{ComponentID: &c.ID}}))
					f.must(f.ingest.Record(f.ctx, f.source, "", []domain.Signal{
						{ExternalKey: "first", State: domain.CheckFiring, Impact: domain.ImpactDegraded},
						{ExternalKey: "last", State: domain.CheckFiring, Impact: domain.ImpactDegraded},
					}))
					first, err := f.db.CheckByKey(f.ctx, f.source, "first")
					f.must(err)
					last, err := f.db.CheckByKey(f.ctx, f.source, "last")
					f.must(err)
					f.tick(time.Minute)
					inc := f.only(domain.IncidentTriggered)

					ids := strings.NewReplacer("PHOTOS", c.ID, "MAIL", f.component("Mail"), "LAST", last.ID)
					pub := &halfway{Publisher: f.deps.Publisher, kind: tc.pauseOn, reached: make(chan struct{}), carryOn: make(chan struct{})}
					edit, person := make(chan error, 1), make(chan error, 1)
					go func() {
						if tc.method != "" {
							edit <- f.call(pub, tc.method, ids.Replace(tc.path), ids.Replace(tc.body))
							return
						}
						d, dir := f.fileDeps(), f.t.TempDir()
						d.Signals = ingest.New(ingest.Deps{Store: f.db, Publisher: pub, Projector: f.status, Settings: f.deps.Settings, Clock: f.clk, Log: f.deps.Log})
						err := os.WriteFile(filepath.Join(dir, "firstline.yaml"), []byte(tc.body), 0600)
						if err == nil {
							_, err = configfile.New(d).Apply(f.ctx, dir, false)
						}
						edit <- err
					}()
					<-pub.reached
					go func() {
						var err error
						if resolve {
							_, err = f.incidents.SetStatus(f.ctx, operator, inc.ID, core.StatusChange{To: domain.IncidentResolved, ClearChecks: []string{first.ID, last.ID}})
						} else {
							_, err = f.incidents.SetComponentImpact(f.ctx, operator, inc.ID, c.ID, domain.ImpactOutage)
						}
						person <- err
					}()
					time.Sleep(200 * time.Millisecond) // until the person waits for a lock
					close(pub.carryOn)
					if err := <-edit; err != nil {
						f.t.Error("edit:", err)
					}
					if err := <-person; err != nil {
						f.t.Error("person:", err)
					}
				})
			})
		}
	}
}

func TestResolvingAndFilesNeverDeadlock(t *testing.T) {
	each(t, func(f *fixture) {
		if !f.db.Replicated() {
			f.t.Skip("SQLite has one writer at a time")
		}
		f.must(f.ingest.Record(f.ctx, f.source, "", []domain.Signal{{ExternalKey: "web", State: domain.CheckFiring}}))
		f.tick(time.Minute)
		inc := f.only(domain.IncidentTriggered)
		web, err := f.db.CheckByKey(f.ctx, f.source, "web")
		f.must(err)
		pub := &halfway{Publisher: f.deps.Publisher, reached: make(chan struct{}), carryOn: make(chan struct{})}
		slow := incident.New(incident.Deps{Store: f.db, Publisher: pub, Projector: f.status, Settings: f.deps.Settings, Clock: f.clk, Log: f.deps.Log})
		person, edit := make(chan error, 1), make(chan error, 1)
		go func() {
			_, err := slow.SetStatus(f.ctx, operator, inc.ID, core.StatusChange{To: domain.IncidentResolved, ClearChecks: []string{web.ID}})
			person <- err
		}()
		<-pub.reached
		go func() {
			dir := f.t.TempDir()
			err := os.WriteFile(filepath.Join(dir, "firstline.yaml"), []byte(`components: [{slug: photos, name: Photos}]`), 0600)
			if err == nil {
				_, err = configfile.New(f.fileDeps()).Apply(f.ctx, dir, false)
			}
			edit <- err
		}()
		// Postgres fails whoever notices a deadlock first. Wait until the files have looked, a second
		// after they began to wait, so that it would be the person.
		time.Sleep(1200 * time.Millisecond)
		close(pub.carryOn)
		if err := <-person; err != nil {
			f.t.Error("person:", err)
		}
		if err := <-edit; err != nil {
			f.t.Error("edit:", err)
		}
	})
}

// Whoever opens an incident or plans maintenance refers to components and then projects
// them. An edit of those components holds the projector first, and no incident tells it to wait.
func TestNewIncidentsAndEditsNeverDeadlock(t *testing.T) {
	hit := domain.ImpactOutage
	open := func(ctx context.Context, s *incident.Service, component string) (*domain.Incident, error) {
		return s.Open(ctx, operator, core.OpenIncident{Title: "Photos is slow", Components: []domain.IncidentComponent{{ComponentID: component, ManualImpact: &hit}}})
	}
	for name, tc := range map[string]struct {
		pauseOn string
		start   func(f *fixture, d incident.Deps, component string) func() error
	}{
		"opened by hand": {core.EventIncidentOpened, func(f *fixture, d incident.Deps, component string) func() error {
			return func() error { _, err := open(f.ctx, incident.New(d), component); return err }
		}},
		"reopened": {core.EventIncidentReopened, func(f *fixture, d incident.Deps, component string) func() error {
			i, err := open(f.ctx, f.incidents, component)
			f.must(err)
			_, err = f.incidents.SetStatus(f.ctx, operator, i.ID, core.StatusChange{To: domain.IncidentResolved})
			f.must(err)
			return func() error { _, err := incident.New(d).Reopen(f.ctx, operator, i.ID, ""); return err }
		}},
		"maintenance planned": {core.EventMaintenance, func(f *fixture, d incident.Deps, component string) func() error {
			w := domain.Maintenance{Title: "Upgrade", ComponentIDs: []string{component}, StartsAt: f.clk.Now().Add(time.Hour), EndsAt: f.clk.Now().Add(2 * time.Hour)}
			return func() error { _, err := incident.NewMaintenance(d).Schedule(f.ctx, operator, w); return err }
		}},
	} {
		for _, edit := range []struct{ name, method, body string }{
			{"address changed", http.MethodPut, `{"slug":"gallery","name":"Gallery","public":true}`},
			{"component deleted", http.MethodDelete, ""},
		} {
			t.Run(name+"/"+edit.name, func(t *testing.T) {
				each(t, func(f *fixture) {
					if !f.db.Replicated() {
						f.t.Skip("SQLite has one writer at a time")
					}
					photos := f.component("Photos")
					pub := &halfway{Publisher: f.deps.Publisher, kind: tc.pauseOn, reached: make(chan struct{}), carryOn: make(chan struct{})}
					start := tc.start(f, incident.Deps{Store: f.db, Publisher: pub, Projector: f.status, Settings: f.deps.Settings, Clock: f.clk, Log: f.deps.Log}, photos)
					person, admin := make(chan error, 1), make(chan error, 1)
					go func() { person <- start() }()
					<-pub.reached
					go func() { admin <- f.call(f.deps.Publisher, edit.method, "/components/"+photos, edit.body) }()
					// As above, so that it would be the person who loses.
					time.Sleep(1200 * time.Millisecond)
					close(pub.carryOn)
					if err := <-person; err != nil {
						f.t.Error("person:", err)
					}
					if err := <-admin; err != nil {
						f.t.Error("edit:", err)
					}
				})
			})
		}
	}
}

// An edit takes the incidents that are open, and then waits for the projector. One that
// opens meanwhile is an incident it never took, and somebody may be working on it already.
func TestAnIncidentOpenedDuringAnEditNeverDeadlocks(t *testing.T) {
	each(t, func(f *fixture) {
		if !f.db.Replicated() {
			f.t.Skip("SQLite has one writer at a time")
		}
		photos := f.component("Photos")
		pub := &halfway{Publisher: f.deps.Publisher, kind: core.EventIncidentUpdated, reached: make(chan struct{}), carryOn: make(chan struct{})}
		slow := incident.New(incident.Deps{Store: f.db, Publisher: pub, Projector: f.status, Settings: f.deps.Settings, Clock: f.clk, Log: f.deps.Log})
		admin, person := make(chan error, 1), make(chan error, 1)
		f.must(f.db.Tx(f.ctx, func(ctx context.Context) error {
			if err := f.db.LockProjector(ctx); err != nil {
				return err
			}
			go func() {
				admin <- f.call(f.deps.Publisher, http.MethodPut, "/components/"+photos, `{"slug":"gallery","name":"Gallery","public":true}`)
			}()
			time.Sleep(200 * time.Millisecond) // until the edit waits for the projector
			go func() {
				i, err := slow.Open(f.ctx, operator, core.OpenIncident{Title: "Photos is slow"})
				if err == nil {
					_, err = slow.SetComponentImpact(f.ctx, operator, i.ID, photos, domain.ImpactOutage)
				}
				person <- err
			}()
			time.Sleep(200 * time.Millisecond)
			return nil
		}))
		time.Sleep(1200 * time.Millisecond) // as above, so that it would be the person who loses
		close(pub.carryOn)
		if err := <-person; err != nil {
			f.t.Error("person:", err)
		}
		if err := <-admin; err != nil {
			f.t.Error("edit:", err)
		}
	})
}
