package configfile

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/zackpollard/firstline/internal/bus"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/ingest"
	probes "github.com/zackpollard/firstline/internal/monitor"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/vault"
)

// TestAppReportEndToEnd goes all the way: a config file with a request and an app
// monitor, an app that reports two problems with status 400, two checks, then an
// answer without one of them.
func TestAppReportEndToEnd(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		if err := db.EnsureBuiltinSource(ctx); err != nil {
			t.Fatal(err)
		}

		// The app: it answers 400 with the list, and later drops one problem.
		var problems atomic.Value
		problems.Store(`[{"id":"disk","message":"Disk full"},{"id":"cert","message":"Cert soon"}]`)
		app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(400)
			fmt.Fprint(w, problems.Load().(string))
		}))
		defer app.Close()

		// A config file with the request and the monitor.
		text := fmt.Sprintf(`requests:
  - name: library-health
    description: What is wrong with the library
    class: read
    method: GET
    url: %q
monitors:
  - name: Library health
    kind: app
    intervalSeconds: 3600
    config:
      request: library-health
      expectStatus: ["200-299", "400"]
      read:
        id: [id]
        text: [message]
`, app.URL)
		f := newFolder(t, fixture(db, clk))
		plan := f.apply(text)
		if len(plan) != 2 {
			t.Fatalf("plan: %v", plan)
		}

		// The monitor service, wired to the real requests service and the real ingest.
		named := &requests.Service{DB: db, Secrets: vault.New(db, nil, nil), Clock: clk}
		log := slog.New(slog.DiscardHandler)
		publisher := bus.New(db, log)
		sink := ingest.New(ingest.Deps{Store: db, Clock: clk, Publisher: publisher, Projector: testProjector{}, Settings: vault.New(db, nil, nil), Log: log})
		if err := sink.EnsureBuiltin(ctx); err != nil {
			t.Fatal(err)
		}
		mon := probes.New(probes.Deps{
			Store: db, Sink: sink, Publisher: publisher, Secrets: vault.New(db, nil, nil),
			Clock: clk, Log: log, PublicURL: &url.URL{Scheme: "https", Host: "fl.example"},
			Apps: named,
		})

		list, err := db.Monitors(ctx)
		if err != nil || len(list) != 1 {
			t.Fatalf("monitors: %v, %v", list, err)
		}
		m := list[0]

		// The first look: two problems, two checks.
		if _, err := mon.RunNow(ctx, m.ID); err != nil {
			t.Fatal(err)
		}
		rows, err := db.AppProblems(ctx, m.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 2 {
			t.Fatalf("rows: %+v", rows)
		}
		for _, row := range rows {
			if row.CheckID == nil {
				t.Errorf("no check for %s", row.Text)
				continue
			}
			c, err := db.Check(ctx, *row.CheckID)
			if err != nil {
				t.Fatal(err)
			}
			if c.State != domain.CheckFiring {
				t.Errorf("check %s: %s", row.Text, c.State)
			}
		}

		// The monitor's own check is OK: the answer was read.
		own, err := db.Check(ctx, m.CheckID)
		if err != nil {
			t.Fatal(err)
		}
		if own.State != domain.CheckOK {
			t.Errorf("own check: %s, summary %q", own.State, own.Summary)
		}

		// The app drops one problem. The next look ends its check.
		problems.Store(`[{"id":"disk","message":"Disk full"}]`)
		if _, err := mon.RunNow(ctx, m.ID); err != nil {
			t.Fatal(err)
		}
		rows, err = db.AppProblems(ctx, m.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.CheckID == nil {
				continue
			}
			c, err := db.Check(ctx, *row.CheckID)
			if err != nil {
				t.Fatal(err)
			}
			switch row.Text {
			case "Disk full":
				if c.State != domain.CheckFiring {
					t.Errorf("Disk full: %s", c.State)
				}
				if row.OverSince != nil {
					t.Errorf("Disk full is over: %+v", row)
				}
			case "Cert soon":
				if c.State != domain.CheckOK {
					t.Errorf("Cert soon: %s", c.State)
				}
				if row.OverSince == nil {
					t.Errorf("Cert soon isn't over: %+v", row)
				}
			}
		}
	})
}

// testProjector does nothing; the test reads check states from the store.
type testProjector struct{}

func (testProjector) Recompute(context.Context, ...string) error { return nil }
