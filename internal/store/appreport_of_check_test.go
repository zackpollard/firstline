package store_test

import (
	"testing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func TestAppReportOfCheck(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		mon := aMonitor(t, s, clk, "mon_1", "Library health")
		mon.Config.Request, mon.Config.Help = "library-health", "Free space on atlas."
		must(t, s.UpdateMonitor(ctx, mon))
		at := clk.Now()

		// The monitor's own check has its monitor and no problem row.
		own, err := s.Check(ctx, mon.CheckID)
		must(t, err)
		m, p, err := s.AppReportOfCheck(ctx, own)
		must(t, err)
		if m == nil || m.ID != mon.ID || p != nil {
			t.Fatalf("own check: %+v %+v", m, p)
		}

		// A problem's check has its monitor and its row, with the link.
		key := "9f2c4a71e0b3d585"
		c := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: mon.ProblemKey(key), Name: mon.ProblemName("Disk full"), Summary: "Disk full"}
		must(t, s.CreateCheck(ctx, &c))
		must(t, s.PutAppProblem(ctx, mon.ID, domain.AppProblem{Key: key, CheckID: &c.ID, Text: "Disk full", Link: "https://wiki.example.org/disk", FirstSeenAt: at, LastSeenAt: at, Seen: 2}))
		m, p, err = s.AppReportOfCheck(ctx, c)
		must(t, err)
		if m == nil || m.Config.Help != "Free space on atlas." || p == nil || p.Link != "https://wiki.example.org/disk" {
			t.Fatalf("problem check: %+v %+v", m, p)
		}

		// A problem whose row is gone still has its monitor; the check outlives the row.
		must(t, s.DeleteAppProblem(ctx, mon.ID, key))
		m, p, err = s.AppReportOfCheck(ctx, c)
		must(t, err)
		if m == nil || p != nil {
			t.Fatalf("row gone: %+v %+v", m, p)
		}

		// A monitor that's gone has nothing, and nothing fails.
		must(t, s.DeleteMonitor(ctx, mon))
		m, p, err = s.AppReportOfCheck(ctx, c)
		must(t, err)
		if m != nil || p != nil {
			t.Fatalf("monitor gone: %+v %+v", m, p)
		}

		// Checks that only look like an app report's have nothing.
		for _, other := range []domain.Check{
			{SourceID: domain.BuiltinSourceID, ExternalKey: "mon_1:certificate"},
			{SourceID: domain.BuiltinSourceID, ExternalKey: "mon_1:problem"},
			{SourceID: domain.BuiltinSourceID, ExternalKey: "mon_1:problems:9f2c4a71e0b3d585"},
			{SourceID: domain.BuiltinSourceID, ExternalKey: "monitors:unchecked"},
			{SourceID: "src_other", ExternalKey: "mon_1:problem:9f2c4a71e0b3d585"},
		} {
			m, p, err = s.AppReportOfCheck(ctx, other)
			must(t, err)
			if m != nil || p != nil {
				t.Errorf("%q: %+v %+v", other.ExternalKey, m, p)
			}
		}
	})
}
