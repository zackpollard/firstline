package store_test

import (
	"database/sql"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// aMonitor stores an app monitor with its own check, without the service around it.
func aMonitor(t *testing.T, s *store.Store, clk *clock.Fake, id, name string) domain.Monitor {
	t.Helper()
	ctx := t.Context()
	must(t, s.EnsureBuiltinSource(ctx))
	k := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: id, Name: name, Configured: true}
	must(t, s.CreateCheck(ctx, &k))
	m := domain.Monitor{ID: id, Kind: domain.MonitorApp, Name: name, CheckID: k.ID, Enabled: true,
		IntervalSeconds: 3600, FailuresToFire: 1, NextRunAt: clk.Now(), CreatedAt: clk.Now(), UpdatedAt: clk.Now()}
	must(t, s.CreateMonitor(ctx, m, nil))
	return m
}

func TestAppProblemsForTheConsole(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		m := aMonitor(t, s, clk, "mon_1", "Backup")
		at := clk.Now()
		put := func(p domain.AppProblem) {
			t.Helper()
			must(t, s.PutAppProblem(ctx, m.ID, p))
		}
		put(domain.AppProblem{Key: "a", Text: "Disk full", Link: "https://status.example.org/disk", FirstSeenAt: at, LastSeenAt: at.Add(time.Minute), Seen: 2})
		put(domain.AppProblem{Key: "b", Text: "Cert soon", FirstSeenAt: at, LastSeenAt: at.Add(2 * time.Minute), OverSince: &at, Seen: 1})
		put(domain.AppProblem{Key: "c", Text: "Queue grows", FirstSeenAt: at, LastSeenAt: at.Add(3 * time.Minute), Seen: 1, MutedWithMonitor: true})

		// Those that aren't over come first, the latest first, and the over ones follow.
		list, err := s.AppProblems(ctx, m.ID)
		must(t, err)
		if len(list) != 3 || list[0].Key != "c" || list[1].Key != "a" || list[2].Key != "b" {
			t.Fatalf("got %+v", list)
		}
		got := list[1]
		if got.Text != "Disk full" || got.Link != "https://status.example.org/disk" || got.CheckID != nil || got.OverSince != nil ||
			got.Seen != 2 || got.MutedWithMonitor || !got.FirstSeenAt.Equal(at) || !got.LastSeenAt.Equal(at.Add(time.Minute)) {
			t.Fatalf("got %+v", got)
		}
		if list[2].OverSince == nil || !list[2].OverSince.Equal(at) {
			t.Fatalf("the over one lost when it ended: %+v", list[2])
		}

		// Putting a problem again updates its row instead of making a second one.
		put(domain.AppProblem{Key: "a", Text: "Disk full again", FirstSeenAt: at, LastSeenAt: at.Add(4 * time.Minute), Seen: 3})
		list, err = s.AppProblems(ctx, m.ID)
		must(t, err)
		if len(list) != 3 || list[0].Key != "a" || list[0].Text != "Disk full again" || list[0].Seen != 3 {
			t.Fatalf("got %+v", list)
		}

		must(t, s.DeleteAppProblem(ctx, m.ID, "b"))
		list, err = s.AppProblems(ctx, m.ID)
		must(t, err)
		if len(list) != 2 {
			t.Fatalf("got %+v", list)
		}

		// A row goes with its check.
		k := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: m.ProblemKey("a"), Name: "Backup: Disk full again", Configured: true}
		must(t, s.CreateCheck(ctx, &k))
		put(domain.AppProblem{Key: "a", CheckID: &k.ID, Text: "Disk full again", FirstSeenAt: at, LastSeenAt: at.Add(4 * time.Minute), Seen: 3})
		must(t, s.DeleteCheck(ctx, k.ID))
		list, err = s.AppProblems(ctx, m.ID)
		must(t, err)
		if len(list) != 1 || list[0].Key != "c" {
			t.Fatalf("got %+v", list)
		}

		// And with its monitor.
		must(t, s.DeleteMonitor(ctx, m))
		list, err = s.AppProblems(ctx, m.ID)
		must(t, err)
		if len(list) != 0 {
			t.Fatalf("got %+v", list)
		}
	})
}

// A database from before app problems keeps what it had and gains the table.
func TestAppProblemsUpgrade(t *testing.T) {
	storetest.UpgradedSQL(t, 13, `
 INSERT INTO sources(id,kind,name,token_hash,created_at,updated_at) VALUES('src_builtin','builtin','Built-in monitors','',1,1);
 INSERT INTO checks(id,source_id,external_key,name,state_since,last_seen_at,created_at) VALUES('chk_1','src_builtin','mon_1','Backup',1,1,1);
 INSERT INTO monitors(id,kind,name,check_id,interval_seconds,next_run_at,created_at,updated_at) VALUES('mon_1','http','Backup','chk_1',60,1,1,1);
`, func(t *testing.T, s *store.Store, clk *clock.Fake, raw *sql.DB) {
		ctx := t.Context()
		m, err := s.Monitor(ctx, "mon_1")
		must(t, err)
		if m.Name != "Backup" || m.CheckID != "chk_1" {
			t.Fatalf("the old monitor changed: %+v", m)
		}
		list, err := s.AppProblems(ctx, m.ID)
		must(t, err)
		if len(list) != 0 {
			t.Fatalf("got %+v", list)
		}
		// The new table takes a row, and the row goes with the monitor again.
		must(t, s.PutAppProblem(ctx, m.ID, domain.AppProblem{Key: "a", Text: "Disk full", FirstSeenAt: clk.Now(), LastSeenAt: clk.Now(), Seen: 1}))
		list, err = s.AppProblems(ctx, m.ID)
		must(t, err)
		if len(list) != 1 || list[0].Text != "Disk full" {
			t.Fatalf("got %+v", list)
		}
		must(t, s.DeleteMonitor(ctx, m))
		list, err = s.AppProblems(ctx, m.ID)
		must(t, err)
		if len(list) != 0 {
			t.Fatalf("got %+v", list)
		}
	})
}
