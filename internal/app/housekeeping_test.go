package app

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

type usual struct{}

func (usual) Settings(context.Context) (domain.Settings, error) { return domain.DefaultSettings(), nil }

// The page of a monitor goes back a year, although other alerts are only kept for 90 days.
func TestAMonitorsYearIsKept(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		must(t, db.EnsureBuiltinSource(ctx))
		kuma := domain.Source{Kind: "kuma", Name: "Kuma"}
		must(t, db.CreateSource(ctx, &kuma, "hash"))
		ours := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: "mon_web", Name: "Web"}
		must(t, db.CreateCheck(ctx, &ours))
		m := domain.Monitor{ID: "mon_web", Name: "Web", Kind: domain.MonitorHTTP, CheckID: ours.ID, Enabled: true, IntervalSeconds: 60}
		must(t, db.CreateMonitor(ctx, m, nil))
		theirs := domain.Check{SourceID: kuma.ID, ExternalKey: "1", Name: "Web"}
		must(t, db.CreateCheck(ctx, &theirs))

		now := clk.Now()
		for _, ago := range []int{500, 450, 370, 300, 100, 1} { // days
			clk.Set(now.AddDate(0, 0, -ago))
			must(t, db.AddProbe(ctx, m.ID, clk.Now(), new(int64(20))))
			for _, c := range []domain.Check{ours, theirs} {
				_, err := db.InsertAlert(ctx, &domain.Alert{SourceID: c.SourceID, CheckID: c.ID, IdempotencyKey: fmt.Sprint(ago), State: domain.CheckOK, OccurredAt: clk.Now()})
				must(t, err)
			}
		}
		clk.Set(now)

		h := &housekeeping{store: db, auth: auth.New(auth.Deps{Store: db, Clock: clk}), settings: usual{}, clock: clk}
		next, err := h.Tick(ctx)
		must(t, err)
		if !next.Equal(now.Add(time.Hour)) {
			t.Error("next at", next)
		}
		hours, err := db.MonitorHours(ctx, m.ID, now.AddDate(-2, 0, 0))
		must(t, err)
		if len(hours) != 3 {
			t.Error("hours kept:", hours)
		}
		// The newest of those that are too old says how the year began.
		for _, want := range []struct {
			check domain.Check
			kept  int
		}{{ours, 5}, {theirs, 1}} {
			alerts, err := db.Alerts(ctx, 10, want.check.ID)
			must(t, err)
			if len(alerts) != want.kept {
				t.Errorf("%s keeps %d alerts, want %d", want.check.SourceID, len(alerts), want.kept)
			}
		}
	})
}
