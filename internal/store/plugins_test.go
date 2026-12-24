package store_test

import (
	"testing"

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
