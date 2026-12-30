package store_test

import (
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// What somebody wrote before there were plugins is theirs, and counts.
func TestUpgradeFromBeforePlugins(t *testing.T) {
	for name, schema := range map[string]int{"0.12.1": 11, "0.14.0": 12} {
		t.Run(name, func(t *testing.T) { upgradeFrom(t, schema) })
	}
}

func upgradeFrom(t *testing.T, schema int) {
	t.Helper()
	storetest.Upgraded(t, schema, `
 INSERT INTO runbooks(id,slug,title,body,created_at,updated_at) VALUES('rbk_1','photos','Photos','Check the queue',1,1);
 INSERT INTO check_rules(id,position,match_name,match_labels,muted,managed,created_at,updated_at) VALUES('crl_1',0,'web*','{}',FALSE,FALSE,1,1);
 INSERT INTO mcp_servers(id,slug,name,url,headers_enc,class,read_tools,enabled,managed,last_error,created_at,updated_at) VALUES('mcp_1','grafana','Grafana','http://x','','read','[]',TRUE,FALSE,'',1,1);`, func(t *testing.T, s *store.Store, _ *clock.Fake) {
		book, err := s.Runbook(ctx, "rbk_1")
		must(t, err)
		rules, err := s.CheckRules(ctx)
		must(t, err)
		servers, err := s.MCPServers(ctx)
		must(t, err)
		if !book.Counts() || len(rules) != 1 || !rules[0].Matches(domain.Check{Name: "web"}) || len(servers) != 1 || !servers[0].Counts() {
			t.Fatal(book, rules, servers)
		}
	})
}

// A copy has one plugin, and removing that leaves the copy.
func TestPluginItems(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, _ *clock.Fake) {
		for _, id := range []string{"acme", "other"} {
			must(t, s.PutPlugin(ctx, &domain.Plugin{ID: id, Version: "1.0.0", Enabled: true}))
		}
		book := domain.Runbook{Slug: "photos", Title: "Photos"}
		must(t, s.PutRunbook(ctx, &book))
		item := domain.PluginItem{PluginID: "acme", Kind: "runbook", Name: "photos", ItemID: book.ID}
		must(t, s.PutPluginItem(ctx, item))
		item.PluginID = "other"
		if s.PutPluginItem(ctx, item) == nil {
			t.Fatal("two plugins have the same runbook")
		}
		if got, err := s.Runbook(ctx, book.ID); err != nil || got.Plugin != "acme" || got.Paused {
			t.Fatal(got, err)
		}
		must(t, s.DeletePlugin(ctx, "acme"))
		if got, err := s.Runbook(ctx, book.ID); err != nil || got.Plugin != "" {
			t.Fatal(got, err)
		}
		if items, err := s.PluginItems(ctx, ""); err != nil || len(items) != 0 {
			t.Fatal(items, err)
		}
	})
}

// Only the newest runs stay, and none of a plugin that's gone.
func TestPluginRuns(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		for _, id := range []string{"acme", "other"} {
			must(t, s.PutPlugin(ctx, &domain.Plugin{ID: id, Version: "1.1.0", SHA256: "file 1", Enabled: true, CreatedAt: storetest.Start}))
		}
		if crashes, err := s.PluginCrashes(ctx); err != nil || len(crashes) != 0 {
			t.Fatal(crashes, err)
		}
		add := func(id, sha256, text string, crashed bool) {
			t.Helper()
			clk.Advance(time.Second)
			must(t, s.AddPluginRun(ctx, domain.PluginRun{PluginID: id, Version: "1.1.0", SHA256: sha256, Revision: domain.PluginRevision(sha256, storetest.Start), Kind: id + ".lockers", Function: "fetch", Crashed: crashed, TextEnc: text, At: clk.Now()}, 3))
		}
		add("other", "file 1", "theirs", false)
		add("acme", "file 0", "of the one before", true)
		add("acme", "file 1", "a", false)
		add("acme", "file 1", "b", true)
		crashed := clk.Now()
		add("acme", "file 1", "c", false)
		add("acme", "file 1", "d", false)
		runs, err := s.PluginRuns(ctx, "acme")
		if must(t, err); len(runs) != 3 || runs[0].TextEnc != "d" || runs[2].TextEnc != "b" || !runs[2].Crashed || !runs[2].At.Equal(crashed) || runs[2].Function != "fetch" {
			t.Fatalf("%+v", runs)
		}
		if theirs, err := s.PluginRuns(ctx, "other"); err != nil || len(theirs) != 1 {
			t.Fatal(theirs, err)
		}
		if crashes, err := s.PluginCrashes(ctx); err != nil || len(crashes) != 1 || !crashes["acme"].Equal(crashed) {
			t.Fatal(crashes, err)
		}
		// Another file may not have the mistake any more, whatever its version.
		must(t, s.PutPlugin(ctx, &domain.Plugin{ID: "acme", Version: "1.1.0", SHA256: "file 2", Enabled: true, CreatedAt: storetest.Start}))
		if crashes, err := s.PluginCrashes(ctx); err != nil || len(crashes) != 0 {
			t.Fatal(crashes, err)
		}
		must(t, s.DeletePlugin(ctx, "acme"))
		if runs, err := s.PluginRuns(ctx, "acme"); err != nil || len(runs) != 0 {
			t.Fatal(runs, err)
		}
		// It may finish after somebody removed it.
		add("acme", "file 2", "late", true)
		if runs, err := s.PluginRuns(ctx, "acme"); err != nil || len(runs) != 0 {
			t.Fatal(runs, err)
		}
	})
}

func TestReplicasWithoutLock(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		want := func(without, live int) {
			t.Helper()
			if a, b, err := s.ReplicasWithoutLock(ctx); err != nil || a != without || b != live {
				t.Fatal(a, b, err)
			}
		}
		want(0, 0)
		must(t, s.TouchReplica(ctx, "rep_1", "1"))
		must(t, s.TouchReplica(ctx, "rep_2", "1"))
		want(0, 2)
		must(t, s.SetReplicaLocks(ctx, "rep_1", false))
		must(t, s.TouchReplica(ctx, "rep_1", "1"))
		want(1, 2)
		clk.Advance(time.Minute)
		must(t, s.TouchReplica(ctx, "rep_1", "1"))
		want(1, 1)
		must(t, s.SetReplicaLocks(ctx, "rep_1", true))
		want(0, 1)
	})
}

// Two replicas that note a run at once don't each miss the other's.
func TestPluginRunsAtOnce(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		must(t, s.PutPlugin(ctx, &domain.Plugin{ID: "acme", SHA256: "file 1", Enabled: true, CreatedAt: storetest.Start}))
		var all sync.WaitGroup
		for range 12 {
			all.Go(func() {
				if err := s.AddPluginRun(ctx, domain.PluginRun{PluginID: "acme", SHA256: "file 1", Revision: domain.PluginRevision("file 1", storetest.Start), At: clk.Now()}, 3); err != nil {
					t.Error(err)
				}
			})
		}
		all.Wait()
		if runs, err := s.PluginRuns(ctx, "acme"); err != nil || len(runs) != 3 {
			t.Fatal(len(runs), err)
		}
	})
}
