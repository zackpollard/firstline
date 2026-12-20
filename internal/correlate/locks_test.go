package correlate

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/api"
	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/incident"
	"github.com/zackpollard/firstline/internal/ingest"
)

// halfway stops the first transaction that publishes a check change, with that
// check locked and the rest of its checks still to do.
type halfway struct {
	core.Publisher
	reached, carryOn chan struct{}
	stopped          bool
}

func (h *halfway) Publish(ctx context.Context, kind, incidentID, objectID string, data any) error {
	if kind == core.EventCheckChanged && !h.stopped {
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
	api.New(mux, api.Deps{Store: f.db, Incidents: f.incidents, Publisher: events, Projector: f.status, Signals: f.ingest, Sources: f.ingest, Log: f.deps.Log})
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
