package app

import (
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/api"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/plugin/content"
	plugins "github.com/zackpollard/firstline/internal/plugin/service"
)

// A plugin's check rule counts for the checks that are there already, and stops counting with the
// plugin. Its login is kept sealed, and nowhere else.
func TestPluginChangesChecks(t *testing.T) {
	const login = "a-very-private-token"
	raw, err := os.ReadFile("../plugin/file/testdata/1/whole.json")
	must(t, err)
	servers(t, func(s *server) {
		ctx := s.t.Context()
		check := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: "acme", Name: "Acme north"}
		must(s.t, s.app.store.CreateCheck(ctx, &check))
		impact := func(when string, want domain.Impact) {
			s.t.Helper()
			got, err := s.app.store.Check(ctx, check.ID)
			must(s.t, err)
			if got.EffectiveImpact() != want {
				s.t.Errorf("%s: impact %s, want %s", when, got.EffectiveImpact(), want)
			}
		}
		before := check.EffectiveImpact()
		if before == domain.ImpactDegraded {
			s.t.Fatal("the rule wouldn't change anything")
		}
		var v api.PluginLook
		s.call("POST", "/api/v1/plugins/look", map[string]any{"file": string(raw), "name": "acme.json"}, &v)
		impact("after looking", before)
		order := plugins.Order{
			File: v.File, SHA256: v.SHA256, Agreement: v.Agreement, Origin: v.Origin,
			Values:  map[string]string{"url": "https://lockers.example.com"},
			Secrets: map[string]plugins.SecretAnswer{"token": {Value: login}},
			Picks: []plugins.Pick{
				{Key: content.Key{Kind: content.CheckRule, Name: "lockers"}, Do: plugins.Add},
				{Key: content.Key{Kind: content.Request, Name: "lockers"}, Do: plugins.Add},
			},
		}
		s.call("POST", "/api/v1/plugins", order, &plugins.Detail{})
		impact("installed", domain.ImpactDegraded)
		for _, on := range []bool{false, true} {
			if w := s.call("POST", "/api/v1/plugins/acme/enabled", map[string]any{"enabled": on}, nil); w.Code != http.StatusNoContent {
				s.t.Fatal(w.Code, w.Body)
			}
			if on {
				impact("switched on again", domain.ImpactDegraded)
			} else {
				impact("switched off", before)
			}
		}
		for table, rows := range s.dump() {
			if strings.Contains(rows, login) {
				s.t.Errorf("the login is in the table %s", table)
			}
		}
		var now plugins.Detail
		s.call("GET", "/api/v1/plugins/acme", nil, &now)
		s.call("DELETE", "/api/v1/plugins/acme?installed="+v.SHA256+"&updated="+now.UpdatedAt.UTC().Format(time.RFC3339Nano)+"&delete=checkRule/lockers", nil, &plugins.Changed{})
		impact("removed", before)

		var trail []domain.AuditEntry
		s.call("GET", "/api/v1/audit", nil, &trail)
		var done []string
		for _, e := range trail {
			if strings.HasPrefix(e.Action, "plugin.") && e.Actor.ID == s.admin.ID {
				done = append(done, e.Action)
			}
		}
		if got := strings.Join(done, " "); got != "plugin.remove plugin.enable plugin.disable plugin.install" {
			s.t.Error(got)
		}
	})
}
