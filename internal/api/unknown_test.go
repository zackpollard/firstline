package api

import (
	"context"
	"encoding/json"
	"maps"
	"net/url"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/ingest"
	"github.com/zackpollard/firstline/internal/ingest/sources"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/publish/targets"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/secretbox"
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

// withServices adds what makes sources and channels.
func withServices(t *testing.T, c console, db *store.Store, clk *clock.Fake) {
	t.Helper()
	c.Sources = ingest.New(ingest.Deps{Store: db, Clock: clk, Publisher: c.Publisher, Projector: c.Projector, PublicURL: &url.URL{Scheme: "https", Host: "fl.example"}})
	box, err := secretbox.New(strings.Repeat("k", 32))
	must(t, err)
	c.Channels = paging.New(paging.Deps{Store: db, Box: box, Clock: clk, Publisher: c.Publisher}).Channels()
}

// The API's description can't say which kinds there are, because plugins add some. So each place has
// to say what's wrong with one that isn't there, and what there is instead.
func TestAKindThatIsNotThereIsNamed(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		c := newConsole(db, clk)
		withServices(t, c, db, clk)
		c.Requests = &requests.Service{DB: db}
		must(t, db.PutUser(t.Context(), &domain.User{ID: "ada", Name: "Ada", Email: "ada@example.org", Role: domain.RoleAdmin}))
		tag := c.requestVersion(t, domain.RoleAdmin, "GET", "/requests", "", "", 200, nil)
		for _, place := range []struct{ what, method, path, body, version, there string }{
			{"alert source", "POST", "/sources", `{"name":"New","kind":"KIND"}`, "", "alertmanager"},
			{"paging channel", "POST", "/users/ada/channels", `{"name":"New","kind":"KIND","config":{}}`, "", "pushover"},
			{"paging channel", "POST", "/channels/link", `{"kind":"KIND"}`, "", "telegram"},
			{"importer", "POST", "/monitor-imports/KIND", `{"settings":{}}`, "", "kuma"},
			{"responder engine", "PUT", "/settings/responder", `{"enabled":true,"engine":"KIND"}`, "", "anthropic"},
			{"publish target", "PUT", "/settings/publish", `{"targets":[{"id":"copy","kind":"KIND"}]}`, "", "github"},
			{"secret store", "PUT", "/requests", `{"secretStores":[{"name":"keys","kind":"KIND","config":{}}],"secrets":[],"requests":[]}`, tag, "infisical"},
		} {
			for kind, want := range map[string]string{
				"gone":      "this version of Firstline has no " + place.what + ` called "gone"`,
				"acme.bell": "no plugin here has the " + place.what + ` "acme.bell"`,
			} {
				var problem struct {
					Detail string
					Errors []struct{ Message, Location string }
				}
				c.requestVersion(t, domain.RoleAdmin, place.method, strings.Replace(place.path, "KIND", kind, 1), place.version, strings.Replace(place.body, "KIND", kind, 1), 422, &problem)
				if !strings.Contains(problem.Detail, want) || len(problem.Errors) != 1 || !strings.Contains(problem.Errors[0].Message, want+". Choose one of these: ") {
					t.Errorf("%s %s: %+v", place.method, place.path, problem)
				} else if _, list, _ := strings.Cut(problem.Errors[0].Message, "these: "); !slices.Contains(strings.Split(list, ", "), place.there) {
					t.Errorf("%s %s has no %s: %s", place.method, place.path, place.there, list)
				}
			}
		}
		if all, err := db.Sources(t.Context()); err != nil || len(all) != 0 {
			t.Error("a source was added", all, err)
		}
	})
}

// A plugin's kinds are asked for each time, so they work as soon as they're there, and what uses
// them says so once they're gone.
func TestPluginKindsComeAndGo(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		c := newConsole(db, clk)
		withServices(t, c, db, clk)
		must(t, db.PutUser(ctx, &domain.User{ID: "ada", Name: "Ada", Email: "ada@example.org", Role: domain.RoleAdmin}))
		// Both databases are tested at once, in one program.
		plugin := "acme-" + path.Base(t.Name())
		kind := plugin + ".bell"
		info := integration.Info{Kind: kind, Name: "Acme bell", Description: "A test.", Plugin: &integration.PluginRef{ID: plugin, Name: "Acme", By: "Acme", Version: "1.0.0"}}
		leave := func() {
			must(t, sources.Providers.Replace(plugin, nil))
			must(t, channels.Providers.Replace(plugin, nil))
			must(t, targets.Providers.Replace(plugin, nil))
		}
		t.Cleanup(leave)
		must(t, sources.Providers.Replace(plugin, []integration.Entry[sources.Definition]{{Info: info, Provider: sources.Definition{Info: info, Validate: func(json.RawMessage) error { return nil }}}}))
		must(t, channels.Providers.Replace(plugin, []integration.Entry[channels.Definition]{{Info: info, Provider: channels.Definition{Info: info, Build: func(channels.Setup, map[string]string) channels.Channel { return nil }}}}))
		must(t, targets.Providers.Replace(plugin, []integration.Entry[targets.Definition]{{Info: info, Provider: targets.Definition{Info: info}}}))

		var made struct{ Source domain.Source }
		var ch domain.Channel
		named := func(body string) string { return strings.Replace(body, "KIND", kind, 1) }
		c.request(t, domain.RoleAdmin, "POST", "/sources", named(`{"name":"Door","kind":"KIND"}`), 200, &made)
		c.request(t, domain.RoleAdmin, "POST", "/users/ada/channels", named(`{"name":"Phone","kind":"KIND","config":{}}`), 200, &ch)
		c.request(t, domain.RoleAdmin, "PUT", "/settings/publish", named(`{"targets":[{"id":"copy","kind":"KIND","enabled":true}]}`), 200, nil)
		var o Overview
		c.request(t, domain.RoleAdmin, "GET", "/overview", "", 200, &o)
		if o.ProviderProblem != "" {
			t.Error(o.ProviderProblem)
		}

		mine := func() (kinds []string) {
			t.Helper()
			var all map[string][]integration.Provider
			c.request(t, "", "GET", "/integrations", "", 401, nil)
			c.request(t, domain.RoleViewer, "GET", "/integrations", "", 200, &all)
			for _, family := range slices.Sorted(maps.Keys(all)) {
				for _, p := range all[family] {
					if p.Plugin == nil {
						t.Error("the console has this already:", family, p.Kind)
					} else if p.Plugin.ID == plugin {
						kinds = append(kinds, family+" "+p.Name+" by "+p.Plugin.By)
					}
				}
			}
			return kinds
		}
		if got := mine(); !slices.Equal(got, []string{"channels Acme bell by Acme", "sources Acme bell by Acme", "targets Acme bell by Acme"}) {
			t.Error(got)
		}

		leave()
		if got := mine(); got != nil {
			t.Error("still there:", got)
		}
		c.request(t, domain.RoleAdmin, "GET", "/overview", "", 200, &o)
		if lines := strings.Split(o.ProviderProblem, "\n"); len(lines) != 3 ||
			lines[0] != `Source "Door": no plugin here has the alert source "`+kind+`"` ||
			!strings.HasPrefix(lines[1], `Channel "Phone" of Ada: no plugin here has the paging channel `) ||
			!strings.HasPrefix(lines[2], "Publishing: no plugin here has the publish target ") {
			t.Error(o.ProviderProblem)
		}
		// It can still be renamed and switched off.
		c.request(t, domain.RoleAdmin, "PUT", "/channels/"+ch.ID, named(`{"name":"Old phone","kind":"KIND","enabled":false}`), 200, &ch)
		c.request(t, domain.RoleAdmin, "PATCH", "/sources/"+made.Source.ID, `{"name":"Old door","enabled":false}`, 200, nil)
		if ch.Name != "Old phone" || ch.Enabled {
			t.Error(ch)
		}
		c.request(t, domain.RoleAdmin, "GET", "/overview", "", 200, &o)
		if strings.Contains(o.ProviderProblem, "door") || strings.Contains(o.ProviderProblem, "phone") {
			t.Error(o.ProviderProblem)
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
