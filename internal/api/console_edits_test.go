package api

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/config"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/ingest"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func TestSettingsAreReplaced(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		c := newConsole(db, clk)
		must(t, db.PutSetting(ctx, "paging", domain.DefaultSettings().Paging, true))
		must(t, db.PutSealedSecret(ctx, "key", "sealed"))
		var got Settings
		c.request(t, domain.RoleViewer, "GET", "/settings", "", 200, &got)
		if len(got.Managed) != 1 || !got.Managed["paging"] {
			t.Fatal(got.Managed)
		}
		c.request(t, domain.RoleAdmin, "PUT", "/settings/paging", `{"remindMinutes":1}`, 409, nil)
		for _, body := range []string{
			`{"title":"Old","showUptime":false,"description":"Old","historyDays":14}`,
			`{"title":"New","neverSay":["Private Product"]}`,
		} {
			c.request(t, domain.RoleAdmin, "PUT", "/settings/statusPage", body, 200, &got)
		}
		if !got.StatusPage.ShowUptime || got.StatusPage.Description != "" || got.StatusPage.HistoryDays != 90 || got.StatusPage.Title != "New" || !slices.Equal(got.StatusPage.NeverSay, []string{"Private Product"}) || got.Paging.RemindMinutes != 30 {
			t.Fatal(got)
		}
		for _, body := range []string{
			`{"targets":[{"id":"one","kind":"s3","bucket":"backup","secretName":"key","enabled":true}]}`,
			`{"targets":[{"id":"one","kind":"directory","path":"site"}]}`,
		} {
			c.request(t, domain.RoleAdmin, "PUT", "/settings/publish", body, 200, nil)
		}
		c.request(t, domain.RoleAdmin, "PUT", "/settings/publish", `{"targets":[{"id":"one","kind":"directory"}]}`, 422, nil)
		settings, err := c.Settings.Settings(ctx)
		must(t, err)
		if !slices.Equal(settings.Publish.Targets, []domain.PublishTarget{{ID: "one", Kind: "directory", Path: "site"}}) {
			t.Fatal(settings.Publish)
		}
		if secret, err := db.SealedSecret(ctx, "key"); err != nil || secret != "sealed" {
			t.Fatal(secret, err)
		}
	})
}

func TestRunnerTokenWithdrawal(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		c := newConsole(db, clk)
		const secret = "private-enrolment-token"
		token := domain.RunnerToken{Name: "edge", TokenHash: id.Hash(secret), ExpiresAt: clk.Now().Add(time.Hour)}
		must(t, db.InsertRunnerToken(ctx, &token))
		path := "/runner-tokens/" + token.ID
		c.request(t, domain.RoleViewer, "GET", "/runner-tokens", "", 403, nil)
		c.request(t, domain.RoleViewer, "DELETE", path, "", 403, nil)
		var raw json.RawMessage
		c.request(t, domain.RoleAdmin, "GET", "/runner-tokens", "", 200, &raw)
		if strings.Contains(string(raw), secret) || strings.Contains(string(raw), token.TokenHash) || !strings.Contains(string(raw), token.ID) {
			t.Fatal(string(raw))
		}
		c.request(t, domain.RoleAdmin, "DELETE", path, "", 204, nil)
		c.request(t, domain.RoleAdmin, "DELETE", path, "", 404, nil)
		if _, err := db.EnrollRunner(ctx, token.TokenHash, "key"); !errors.Is(err, domain.ErrForbidden) {
			t.Fatal(err)
		}
		var audit []domain.AuditEntry
		c.request(t, domain.RoleAdmin, "GET", "/audit", "", 200, &audit)
		if len(audit) != 1 || audit[0].ObjectName != "edge" || audit[0].ObjectID != token.ID {
			t.Fatal(audit)
		}
		must(t, db.InsertRunnerToken(ctx, &token))
		runner, err := db.EnrollRunner(ctx, token.TokenHash, "key")
		must(t, err)
		c.request(t, domain.RoleAdmin, "DELETE", "/runner-tokens/"+token.ID, "", 409, nil)
		again, err := db.EnrolledRunner(ctx, token.TokenHash, "key")
		must(t, err)
		if again.ID != runner.ID {
			t.Fatal(again)
		}
	})
}

func TestAdminProfilesSessionsAndAudit(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		c := newConsole(db, clk)
		c.Accounts = auth.New(auth.Deps{Store: db, Clock: clk, Config: &config.Config{}})
		admin := domain.User{ID: "ada", Name: "Ada", Email: "ada@example.org", Role: domain.RoleAdmin, PasswordHash: "hash"}
		must(t, db.PutUser(ctx, &admin))
		for _, key := range []string{"here", "there"} {
			must(t, db.InsertSession(ctx, domain.Session{ID: key, UserID: admin.ID, TokenHash: id.Hash(key), CreatedAt: clk.Now(), LastSeenAt: clk.Now(), ExpiresAt: clk.Now().Add(time.Hour)}))
		}
		req := httptest.NewRequestWithContext(auth.WithPrincipal(ctx, &auth.Principal{User: &admin, SessionID: "here"}), "GET", "/api/v1/me/sessions", nil)
		w := httptest.NewRecorder()
		c.mux.ServeHTTP(w, req)
		var sessions []domain.Session
		must(t, json.Unmarshal(w.Body.Bytes(), &sessions))
		if len(sessions) != 2 {
			t.Fatal(sessions)
		}
		for _, s := range sessions {
			if s.Current != (s.ID == "here") {
				t.Fatal(sessions)
			}
		}
		u := domain.User{Name: "Grace", Email: "grace@example.org", Role: domain.RoleViewer, Managed: true, ManagedFields: domain.ManagedFields{Name: true}}
		must(t, db.PutUser(ctx, &u))
		path := "/users/" + u.ID
		c.request(t, domain.RoleAdmin, "PATCH", path, `{"name":"X","timezone":"Europe/Berlin"}`, 409, nil)
		c.request(t, domain.RoleAdmin, "PATCH", path, `{"timezone":"Europe/London","hours":[{"days":[1],"start":"10:00","end":"13:00"}]}`, 200, &u)
		if u.Name != "Grace" || u.Timezone != "Europe/London" || len(u.Hours) != 1 {
			t.Fatal(u)
		}
		u.ManagedFields = domain.ManagedFields{Timezone: true, Hours: true}
		must(t, db.PutUser(ctx, &u))
		for _, body := range []string{`{"timezone":"UTC"}`, `{"hours":[]}`, `{"role":"admin"}`} {
			c.request(t, domain.RoleAdmin, "PATCH", path, body, 409, nil)
		}
		c.request(t, domain.RoleAdmin, "PATCH", path, `{"name":"Grace Field"}`, 200, &u)
		u.Managed = false
		must(t, db.PutUser(ctx, &u))
		c.request(t, domain.RoleAdmin, "DELETE", path, "", 204, nil)
		var entries []domain.AuditEntry
		c.request(t, domain.RoleAdmin, "GET", "/audit", "", 200, &entries)
		if len(entries) != 3 || entries[0].ObjectName != "Grace Field" || entries[1].ObjectName != "Grace Field" || entries[2].ObjectName != "Grace" {
			t.Fatal(entries)
		}
	})
}

func TestNamedConflictsAndDeletedSource(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		c := newConsole(db, clk)
		cfg, err := config.Load(func(name string) (string, bool) {
			return "https://copy.example.org/site", name == "FIRSTLINE_STATUS_URL"
		})
		must(t, err)
		c.Config = cfg
		var me Me
		c.request(t, domain.RoleViewer, "GET", "/me", "", 200, &me)
		// The console resolves the addresses of pages against this one.
		page, err := url.Parse(me.StatusURL)
		must(t, err)
		if got := page.ResolveReference(&url.URL{Path: "incidents/1"}).String(); got != "https://copy.example.org/site/incidents/1" {
			t.Fatal(got)
		}
		c.Sources = ingest.New(ingest.Deps{Store: db, Clock: clk, PublicURL: cfg.PublicURL, Projector: c.Projector, Publisher: c.Publisher})
		c.Accounts = auth.New(auth.Deps{Store: db, Clock: clk, Config: cfg})
		admin := domain.User{ID: "ada", Name: "Ada", Email: "ada@example.org", Role: domain.RoleAdmin, PasswordHash: "hash"}
		must(t, db.PutUser(ctx, &admin))
		const source = `{"name":"East","kind":"kuma"}`
		const component = `{"name":"Web","slug":"web"}`
		var src CreatedSource
		var web domain.Component
		c.request(t, domain.RoleAdmin, "POST", "/sources", source, 200, &src)
		c.request(t, domain.RoleAdmin, "POST", "/components", component, 200, &web)
		dep := domain.Component{Slug: "mail", Name: "Mail", DependsOn: []string{web.ID}}
		must(t, db.PutComponent(ctx, &dep))
		for _, tc := range []struct{ method, path, body, want string }{
			{"POST", "/sources", source, "name"},
			{"POST", "/components", component, "slug"},
			{"POST", "/users", `{"name":"Other","email":"ada@example.org","role":"viewer"}`, "email address"},
			{"DELETE", "/users/ada", "", "admin who can sign in"},
			{"DELETE", "/components/" + web.ID, "", "Mail"},
		} {
			var problem struct{ Detail string }
			c.request(t, domain.RoleAdmin, tc.method, tc.path, tc.body, 409, &problem)
			if !strings.Contains(problem.Detail, tc.want) {
				t.Errorf("%s: %s", tc.path, problem.Detail)
			}
		}
		path := "/sources/" + src.Source.ID
		c.request(t, domain.RoleAdmin, "PATCH", path, `{"name":"West"}`, 200, nil)
		c.request(t, domain.RoleAdmin, "DELETE", path, "", 204, nil)
		var entries []domain.AuditEntry
		c.request(t, domain.RoleAdmin, "GET", "/audit", "", 200, &entries)
		if len(entries) != 4 || entries[0].ObjectName != "West" || entries[1].ObjectName != "West" || entries[3].ObjectName != "East" {
			t.Fatal(entries)
		}
	})
}

func TestComponentPolicy(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		c := newConsole(db, clk)
		p := domain.EscalationPolicy{Slug: "main", Name: "Main", Repeat: 1}
		must(t, db.PutEscalationPolicy(t.Context(), &p))
		body := `{"slug":"web","name":"Web","escalationPolicyId":"` + p.ID + `"}`
		var web domain.Component
		c.request(t, domain.RoleAdmin, "POST", "/components", body, 200, &web)
		if web.EscalationPolicyID == nil || *web.EscalationPolicyID != p.ID {
			t.Fatal(web)
		}
		path := "/components/" + web.ID
		c.request(t, domain.RoleAdmin, "PUT", path, `{"slug":"bad","name":"Bad","escalationPolicyId":"missing"}`, 404, nil)
		var rows []domain.Component
		c.request(t, domain.RoleViewer, "GET", "/components", "", 200, &rows)
		if len(rows) != 1 || rows[0].Slug != "web" || rows[0].EscalationPolicyID == nil || *rows[0].EscalationPolicyID != p.ID {
			t.Fatal(rows)
		}
		var updated domain.Component
		c.request(t, domain.RoleAdmin, "PUT", path, `{"slug":"web","name":"Web"}`, 200, &updated)
		if updated.EscalationPolicyID != nil {
			t.Fatal(updated)
		}
		must(t, db.DeleteEscalationPolicy(t.Context(), p.ID))
	})
}

func TestPlannedWorkUsesComponent(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		c := newConsole(db, clk)
		ctx := t.Context()
		web := domain.Component{Name: "Web", Slug: "web"}
		must(t, db.PutComponent(ctx, &web))
		w := domain.Maintenance{Title: "Upgrade", Status: domain.MaintenanceScheduled, ComponentIDs: []string{web.ID}, StartsAt: clk.Now().Add(time.Hour), EndsAt: clk.Now().Add(time.Hour * 2)}
		must(t, db.PutMaintenance(ctx, &w))
		var problem struct{ Detail string }
		c.request(t, domain.RoleAdmin, "DELETE", "/components/"+web.ID, "", 409, &problem)
		if !strings.Contains(problem.Detail, w.Title) {
			t.Fatal(problem)
		}
	})
}

func TestPublicNamesKeepWordsPrivate(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		c := newConsole(db, clk)
		must(t, db.PutSetting(t.Context(), "statusPage", map[string]any{"neverSay": []string{"Atlas"}}, false))
		refused := func(method, path, body, field string) {
			t.Helper()
			var problem struct {
				Errors []struct{ Location, Message string }
			}
			c.request(t, domain.RoleAdmin, method, path, body, 422, &problem)
			if len(problem.Errors) != 1 || problem.Errors[0].Location != "body."+field || !strings.Contains(problem.Errors[0].Message, "Atlas") {
				t.Errorf("%s %s: %+v", path, body, problem)
			}
		}
		var group domain.ComponentGroup
		var photos domain.Component
		c.request(t, domain.RoleAdmin, "POST", "/groups", `{"slug":"atlas","name":"Atlas"}`, 200, &group)
		inGroup := `,"groupId":"` + group.ID + `"}`
		c.request(t, domain.RoleAdmin, "POST", "/components", `{"slug":"atlas-db","name":"Atlas database","description":"For Atlas"`+inGroup, 200, nil)
		refused("POST", "/components", `{"slug":"photos","name":"Photos (ATLAS)","public":true}`, "name")
		refused("POST", "/components", `{"slug":"photos","name":"Photos","description":"Runs atlas.","public":true}`, "description")
		refused("POST", "/components", `{"slug":"photos","name":"Photos","public":true`+inGroup, "groupId")
		c.request(t, domain.RoleAdmin, "PUT", "/groups/"+group.ID, `{"slug":"atlas","name":"Media"}`, 200, nil)
		c.request(t, domain.RoleAdmin, "POST", "/components", `{"slug":"photos","name":"Photos","public":true`+inGroup, 200, &photos)
		refused("PUT", "/groups/"+group.ID, `{"slug":"atlas","name":"Atlas"}`, "name")
		refused("PUT", "/components/"+photos.ID, `{"slug":"photos","name":"Atlas","public":true}`, "name")
	})
}
