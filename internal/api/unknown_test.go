package api

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// Another version, or a provider that somebody removed, leaves rows behind that nothing here
// can use. The console still has to show them, and admins have to hear about it.
func TestUnknownIntegrationsAreNamed(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		c := newConsole(db, clk)
		problem := func(role domain.Role) string {
			t.Helper()
			var o Overview
			c.request(t, role, "GET", "/overview", "", 200, &o)
			return o.ProviderProblem
		}
		if got := problem(domain.RoleAdmin); got != "" {
			t.Fatal("nothing is wrong yet:", got)
		}
		for _, name := range []string{"Old", "Off"} {
			must(t, db.CreateSource(ctx, &domain.Source{Name: name, Kind: "gone", Enabled: name == "Old", Config: json.RawMessage(`{}`)}, "hash "+name))
		}
		me := domain.User{Name: "Ada", Email: "ada@example.org", Role: domain.RoleAdmin}
		must(t, db.PutUser(ctx, &me))
		must(t, db.PutChannel(ctx, &domain.Channel{UserID: me.ID, Name: "Pager", Kind: "gone", Enabled: true}))
		must(t, db.PutSetting(ctx, "responder", json.RawMessage(`{"enabled":true,"engine":"gone"}`), false))
		must(t, db.PutRepository(ctx, domain.Repository{ID: "repo_1", Name: "app", URL: "https://code.example.invalid/app", Changes: &domain.ChangeSettings{}}))
		must(t, db.PutSetting(ctx, "namedRequests", json.RawMessage(`{"secretStores":[{"name":"keys","kind":"gone","config":{}}],"secrets":[],"requests":[],"revision":"req_1"}`), false))
		must(t, db.PutSetting(ctx, "publish", json.RawMessage(`{"targets":[{"id":"copy","kind":"gone","enabled":true,"bucket":"backup"}]}`), false))

		if got := problem(domain.RoleViewer); got != "" {
			t.Error("a viewer sees what's configured:", got)
		}
		want := `Source "Old": this version of Firstline has no alert source called "gone"
Channel "Pager" of Ada: this version of Firstline has no paging channel called "gone"
Responder: this version of Firstline has no responder engine called "gone"
Publishing: this version of Firstline has no publish target called "gone"
Repository "app": this version of Firstline has no code host for this address: use a GitHub owner and repository name
Secret store "keys": this version of Firstline has no secret store called "gone"`
		if got := problem(domain.RoleAdmin); got != want {
			t.Errorf("got\n%s\nwant\n%s", got, want)
		}
		for _, path := range []string{"/sources", "/settings"} {
			c.request(t, domain.RoleAdmin, "GET", path, "", 200, nil)
		}

		// The rest of a section can change while it's there, but nobody can choose it anew.
		c.request(t, domain.RoleAdmin, "PUT", "/settings/publish", `{"targets":[{"id":"copy","kind":"gone","bucket":"backup"},{"id":"site","kind":"directory","path":"site"}]}`, 200, nil)
		s, err := c.Settings.Settings(ctx)
		must(t, err)
		if !slices.Equal(s.Publish.Targets, []domain.PublishTarget{{ID: "copy", Kind: "gone", Bucket: "backup"}, {ID: "site", Kind: "directory", Path: "site"}}) {
			t.Error(s.Publish.Targets)
		}
		c.request(t, domain.RoleAdmin, "PUT", "/settings/publish", `{"targets":[{"id":"copy","kind":"other"}]}`, 422, nil)
		c.request(t, domain.RoleAdmin, "PUT", "/settings/publish", `{"targets":[{"id":"copy","kind":"gone"},{"id":"second","kind":"gone"}]}`, 422, nil)
		c.request(t, domain.RoleAdmin, "PUT", "/settings/publish", `{"targets":[{"id":"second","kind":"gone"}]}`, 422, nil)
		c.request(t, domain.RoleAdmin, "PUT", "/settings/publish", `{"targets":[]}`, 200, nil)
		c.request(t, domain.RoleAdmin, "PUT", "/settings/publish", `{"targets":[{"id":"copy","kind":"gone"}]}`, 422, nil)

		// The console sends all of these at once.
		c.Requests = &requests.Service{DB: db}
		put := func(stores string, status int) {
			t.Helper()
			tag := c.requestVersion(t, domain.RoleAdmin, "GET", "/requests", "", "", 200, nil)
			c.requestVersion(t, domain.RoleAdmin, "PUT", "/requests", tag, `{"secretStores":[`+stores+`],"secrets":[{"name":"spare"}],"requests":[]}`, status, nil)
		}
		const store = `{"name":"keys","kind":"gone","config":{}}`
		put(store, 200)
		put(strings.Replace(store, "{}", `{"path":"/"}`, 1), 422)
		c.request(t, domain.RoleAdmin, "POST", "/secret-stores/keys/test", "", 422, nil)
		put("", 200)
		put(store, 422)

		c.ConfigSkipped = func() string { return `firstline.yaml:3: Source "New"` }
		if got := problem(domain.RoleAdmin); !strings.HasPrefix(got, "firstline.yaml:3: Source \"New\"\nSource \"Old\"") {
			t.Error("the files aren't named first:", got)
		}
	})
}

type installing struct {
	overviewResponder
	kinds *[]string
}

func (i installing) Install(_ context.Context, _ domain.Actor, engine string) error {
	*i.kinds = append(*i.kinds, engine)
	return nil
}

func TestOnlyEnginesThatNeedItCanBeInstalled(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		var kinds []string
		c := newConsole(db, clk)
		c.Responder = installing{kinds: &kinds}
		c.request(t, domain.RoleResponder, "POST", "/responder/claude-code/install", "", 403, nil)
		c.request(t, domain.RoleAdmin, "POST", "/responder/anthropic/install", "", 404, nil)
		c.request(t, domain.RoleAdmin, "POST", "/responder/claude-code/install", "", 204, nil)
		if !slices.Equal(kinds, []string{"claude-code"}) {
			t.Error(kinds)
		}
	})
}
