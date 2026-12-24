package configfile

import (
	"bytes"
	"encoding/json"
	"path"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/ingest/sources"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/publish/targets"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// Files can name integrations that this version doesn't have, for example after a downgrade.
// The server applies everything else then, and says what it skipped.
func TestUnknownIntegrationsAreSkipped(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		f := newFolder(t, fixture(db, clk))
		text := `components: [{slug: web, name: Web}]
sources:
  - {name: Pager, kind: webhook, token: "${ONE}"}
  - {name: Hook, kind: webhook, token: "${TWO}"}
users:
  - email: me@example.org
    role: admin
    channels:
      - {name: Phone, kind: ntfy, config: {topic: phone}}
      - {name: Tablet, kind: ntfy, config: {topic: tablet}}
repositories:
  - {name: deploy, branch: main, url: https://git.example.invalid/team/app, public: true, changes: {branch: main, workflow: apply.yml, paths: ["*.yaml"], token: "${FOUR}"}}
settings:
  responder: {engine: claude-code, enabled: true}
  publish: {targets: [{id: site, kind: directory, path: old}, {id: copy, kind: s3, bucket: copy}, {id: spare, kind: directory, path: spare}]}
`
		f.apply(text)
		me, err := db.UserByEmail(ctx, "me@example.org")
		must(t, err)
		sources, err := db.Sources(ctx)
		must(t, err)
		channels, err := db.Channels(ctx, me.ID)
		must(t, err)
		repositories, err := db.Repositories(ctx)
		must(t, err)
		responder, _, err := db.Setting(ctx, "responder")
		must(t, err)

		next := strings.NewReplacer(
			"{name: Pager, kind: webhook", "{name: Pager, kind: gone",
			"{name: Phone, kind: ntfy", "{name: Phone, kind: gone",
			"engine: claude-code", "engine: gone",
			"path: old", "path: new",
			"{id: copy, kind: s3, bucket: copy}, {id: spare, kind: directory, path: spare}", "{id: copy, kind: gone}, {id: other, kind: gone}",
			// Another version could have a host for this address. It may need no token.
			"https://git.example.invalid/team/app", "https://code.example.invalid/app",
			`, token: "${FOUR}"`, "",
			"slug: web, name: Web", "slug: web, name: Website",
			"sources:\n", "checkRules:\n  - {component: web, source: New, matchLabels: {app: web}}\nsources:\n  - {name: New, kind: gone, token: \"${THREE}\"}\n",
			"topic: tablet", "topic: other",
		).Replace(text)
		wants := []string{
			`Source "New": this version of Firstline has no alert source called "gone"`,
			`Source "Pager": this version of Firstline has no alert source called "gone"`,
			`Channel "Phone": this version of Firstline has no paging channel called "gone"`,
			`responder: this version of Firstline has no responder engine called "gone"`,
			`publish: this version of Firstline has no publish target called "gone"`,
		}
		// Whoever checks or applies files by hand wants to know before anything changes.
		f.refuse(next, wants...)
		noHost := `Repository "deploy": this version of Firstline has no code host for this address: use a GitHub owner and repository name`
		f.refuse(strings.Replace(text, "team/app", "app", 1), "firstline.yaml:12: "+noHost)

		s := New(f.d)
		s.Load(ctx, f.write(next).dir)
		if s.Problem() != "" {
			t.Fatal("the files were refused:", s.Problem())
		}
		for _, want := range append(wants, noHost) {
			if !strings.Contains(s.Skipped(), want) {
				t.Errorf("want %q in: %s", want, s.Skipped())
			}
		}
		if c, err := db.ComponentBySlug(ctx, "web"); err != nil || c.Name != "Website" {
			t.Error("the rest wasn't applied", c, err)
		}
		// What's there stays, history and all, until the integration is back.
		now, err := db.Sources(ctx)
		must(t, err)
		id := func(s domain.Source) string { return s.ID + string(s.Kind) }
		if len(now) != len(sources) || !slices.EqualFunc(now, sources, func(a, b domain.Source) bool { return id(a) == id(b) }) {
			t.Error("sources changed", now)
		}
		left, err := db.Channels(ctx, me.ID)
		must(t, err)
		if len(left) != 2 || left[0].ID != channels[0].ID || left[0].ConfigEnc != channels[0].ConfigEnc || left[1].ConfigEnc == channels[1].ConfigEnc {
			t.Error("channels", left)
		}

		hosts, err := db.Repositories(ctx)
		must(t, err)
		if !reflect.DeepEqual(hosts, repositories) {
			t.Error("repositories", hosts)
		}
		// Whoever answered before goes on doing it.
		if raw, _, err := db.Setting(ctx, "responder"); err != nil || !bytes.Equal(raw, responder) {
			t.Errorf("responder %s %v", raw, err)
		}
		raw, _, err := db.Setting(ctx, "publish")
		must(t, err)
		var publish domain.PublishSettings
		must(t, json.Unmarshal(raw, &publish))
		if !slices.Equal(publish.Targets, []domain.PublishTarget{{ID: "site", Kind: "directory", Path: "new"}, {ID: "copy", Kind: "s3", Bucket: "copy"}}) {
			t.Error("publish", publish.Targets)
		}

		// A mistake elsewhere doesn't hide what's skipped, and the next good apply clears both.
		s.Load(ctx, f.write(strings.Replace(next, "slug: web, ", "", 1)).dir)
		if s.Problem() == "" || s.Skipped() == "" {
			t.Errorf("problem %q, skipped %q", s.Problem(), s.Skipped())
		}
		s.Load(ctx, f.write(text).dir)
		if s.Problem() != "" || s.Skipped() != "" {
			t.Errorf("problem %q, skipped %q", s.Problem(), s.Skipped())
		}
	})
}

// Leaving a kind out is a mistake, and no sign of another version. Applying the rest would remove
// what the item replaces.
func TestAMissingKindStopsTheServerToo(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		f := newFolder(t, fixture(db, clk))
		text := `sources: [{name: Pager, kind: webhook, token: "${ONE}"}]
users: [{email: me@example.org, role: admin, channels: [{name: Phone, kind: ntfy, config: {topic: phone}}]}]
settings: {publish: {targets: [{id: site, kind: directory, path: site}]}}
secretStores: [{name: keys, kind: infisical, config: {projectId: jobs, environment: prod, clientId: "${ID}", clientSecret: "${PASSWORD}"}}]
`
		f.apply(text)
		me, err := db.UserByEmail(ctx, "me@example.org")
		must(t, err)
		for want, next := range map[string]string{
			"firstline.yaml:1: Source \"New\"":  strings.Replace(text, `{name: Pager, kind: webhook, token: "${ONE}"}`, `{name: New, token: "${TWO}"}`, 1),
			"firstline.yaml:2: Channel \"New\"": strings.Replace(text, "{name: Phone, kind: ntfy,", `{name: New, kind: "",`, 1),
			"firstline.yaml:3: publish":         strings.Replace(text, "{id: site, kind: directory,", "{id: new,", 1),
			"firstline.yaml:4: Secret store":    strings.Replace(text, "{name: keys, kind: infisical,", "{name: new,", 1),
		} {
			s := New(f.d)
			s.Load(ctx, f.write(next).dir)
			if !strings.Contains(s.Problem(), want) || !strings.Contains(s.Problem(), "kind") || s.Skipped() != "" {
				t.Errorf("want %s: problem %q, skipped %q", want, s.Problem(), s.Skipped())
			}
			sources, err := db.Sources(ctx)
			must(t, err)
			channels, err := db.Channels(ctx, me.ID)
			must(t, err)
			publish, _, err := db.Setting(ctx, "publish")
			must(t, err)
			named, err := requests.Service{DB: db, Box: f.d.Box}.Load(ctx)
			must(t, err)
			if len(named.Stores) != 1 || named.Stores[0].Name != "keys" {
				t.Errorf("%s: the secret store was removed: %v", want, named.Stores)
			}
			if len(sources) != 1 || sources[0].Name != "Pager" || len(channels) != 1 || channels[0].Name != "Phone" || !strings.Contains(string(publish), `"site"`) {
				t.Errorf("%s: something was removed: %v %v %s", want, sources, channels, publish)
			}
		}
	})
}

// Secrets in a store of such a kind stay with it, and so do the requests that send them.
func TestUnknownSecretStoresAreSkipped(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		f := newFolder(t, fixture(db, clk))
		const text = `secretStores:
  - {name: keys, kind: infisical, config: {projectId: jobs, environment: prod, clientId: "${ID}", clientSecret: "${PASSWORD}"}}
  - {name: spare, kind: infisical, config: {projectId: jobs, environment: prod, clientId: "${ID}", clientSecret: "${PASSWORD}"}}
secrets:
  - {name: queue, store: keys, key: QUEUE, hosts: [app.example]}
  - {name: moved, store: keys, key: MOVED, hosts: [app.example]}
  - {name: lost, store: spare, key: LOST, hosts: [app.example]}
requests:
  - {name: jobs, description: Jobs, method: GET, url: "https://app.example/", headers: {X-Key: "{{secret.queue}}"}, class: read}
  - {name: moved, description: Moved, method: GET, url: "https://app.example/", headers: {X-Key: "{{secret.moved}}"}, class: read}
  - {name: lost, description: Lost, method: GET, url: "https://app.example/", headers: {X-Key: "{{secret.lost}}"}, class: read}
`
		f.apply(text)
		s := requests.Service{DB: db, Box: f.d.Box}
		before, err := s.Load(ctx)
		must(t, err)
		// This is what a newer version would have left here.
		before.Stores[0].Kind = "gone"
		must(t, db.PutSetting(ctx, "namedRequests", before, false))

		next := strings.NewReplacer(
			"name: keys, kind: infisical", "name: keys, kind: gone",
			"name: spare, kind: infisical", "name: vault, kind: gone",
			"name: moved, store: keys", "name: moved, store: vault",
			"name: lost, store: spare", "name: lost, store: vault",
			"description: Jobs", "description: All jobs",
			"description: Moved", "description: Moved with its key",
			"requests:\n", `  - {name: door, store: vault, key: DOOR, hosts: [app.example]}
requests:
  - {name: early, description: Early, method: GET, url: "https://app.example/early", headers: {X-Key: "{{secret.moved}}"}, class: read}
  - {name: open, description: Open, method: POST, url: "https://app.example/", headers: {X-Key: "{{secret.door}}"}, class: operate}
  - {name: plain, description: Plain, method: GET, url: "https://app.example/", class: read}
`,
		).Replace(text)
		wants := []string{
			`firstline.yaml:2: Secret store "keys": this version of Firstline has no secret store called "gone"`,
			`firstline.yaml:3: Secret store "vault": this version of Firstline has no secret store called "gone"`,
		}
		f.refuse(next, wants...)

		c := New(f.d)
		c.Load(ctx, f.write(next).dir)
		if c.Problem() != "" || c.Skipped() != strings.Join(wants, "\n") {
			t.Fatalf("problem %q, skipped %q", c.Problem(), c.Skipped())
		}
		now, err := s.Load(ctx)
		must(t, err)
		if len(now.Stores) != 1 || !requests.Same(now.Stores[0], before.Stores[0]) || now.LoginEnc["keys"] != before.LoginEnc["keys"] || !now.Managed["store/keys"] {
			t.Error("the store changed", now.Stores)
		}
		if !requests.Same(now.Secrets, before.Secrets[:2]) {
			t.Error("want the secrets whose store is still here, as they were:", now.Secrets)
		}
		var names []string
		for _, r := range now.Requests {
			names = append(names, r.Name+" "+r.Description)
		}
		if !slices.Equal(names, []string{"plain Plain", "jobs All jobs", "moved Moved"}) {
			t.Error("requests", names)
		}
		c.Load(ctx, f.dir)
		if again, err := s.Load(ctx); err != nil || again.Revision != now.Revision {
			t.Error("not idempotent", err)
		}

		// The other way round, the files are ahead of the store that's here.
		f.apply(text)
		before, err = s.Load(ctx)
		must(t, err)
		c.Load(ctx, f.write(strings.NewReplacer("name: keys, kind: infisical", "name: keys, kind: gone", "key: QUEUE", "key: jobs/queue@3").Replace(text)).dir)
		if now, err = s.Load(ctx); err != nil || c.Problem() != "" || c.Skipped() != wants[0] || !requests.Same(now, before) {
			t.Errorf("problem %q, skipped %q, %v", c.Problem(), c.Skipped(), now.Catalog)
		}

		// Whether the responder may ask for other keys in a store changes nothing about a secret in it.
		c.Load(ctx, f.write(strings.NewReplacer(
			"name: keys, kind: infisical", "name: keys, askForKeys: true, kind: infisical",
			"name: spare, kind: infisical", "name: vault, kind: gone",
			"name: moved, store: keys", "name: moved, store: vault",
			"name: lost, store: spare", "name: lost, store: vault",
		).Replace(text)).dir)
		if now, err = s.Load(ctx); err != nil || c.Problem() != "" || !now.Stores[0].AskForKeys || !requests.Same(now.Secrets, before.Secrets[:2]) || len(now.Requests) != 2 {
			t.Errorf("problem %q, %v", c.Problem(), now.Catalog)
		}

		// A secret that would move isn't left with a store that's somewhere else by then.
		c.Load(ctx, f.write(strings.NewReplacer(
			"name: spare, kind: infisical", "name: vault, kind: gone",
			"name: moved, store: keys", "name: moved, store: vault",
			"name: lost, store: spare", "name: lost, store: vault",
			"name: keys, kind: infisical, config: {projectId: jobs", "name: keys, kind: infisical, config: {projectId: other",
		).Replace(text)).dir)
		if now, err = s.Load(ctx); err != nil || c.Problem() != "" || len(now.Secrets) != 1 || now.Secrets[0].Name != "queue" || len(now.Requests) != 1 {
			t.Errorf("problem %q, %v", c.Problem(), now.Catalog)
		}

		c.Load(ctx, f.write(text).dir)
		if now, err = s.Load(ctx); err != nil || c.Problem() != "" || c.Skipped() != "" || len(now.Stores) != 2 || len(now.Secrets) != 3 || len(now.Requests) != 3 {
			t.Errorf("problem %q, skipped %q, %v", c.Problem(), c.Skipped(), now.Catalog)
		}
	})
}

// Files are read again when a plugin comes or goes, and its kinds are asked for each time.
func TestFilesCanNameAPluginsKind(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		// Both databases are tested at once, in one program.
		plugin := "acme-" + path.Base(t.Name())
		kind := plugin + ".bell"
		info := integration.Info{Kind: kind, Name: "Acme bell", Description: "A test.", Plugin: &integration.PluginRef{ID: plugin, Name: "Acme", By: "Acme", Version: "1.0.0"}}
		leave := func() {
			must(t, sources.Providers.Replace(plugin, nil))
			must(t, targets.Providers.Replace(plugin, nil))
		}
		t.Cleanup(leave)
		must(t, sources.Providers.Replace(plugin, []integration.Entry[sources.Definition]{{Info: info, Provider: sources.Definition{Info: info}}}))
		must(t, targets.Providers.Replace(plugin, []integration.Entry[targets.Definition]{{Info: info, Provider: targets.Definition{Info: info}}}))

		f := newFolder(t, fixture(db, clk))
		text := strings.ReplaceAll(`components: [{slug: web, name: Web}]
sources: [{name: Door, kind: KIND, token: "${ONE}"}]
settings: {publish: {targets: [{id: copy, kind: KIND}]}}
`, "KIND", kind)
		f.apply(text)
		before, err := db.Sources(ctx)
		must(t, err)
		if len(before) != 1 || string(before[0].Kind) != kind {
			t.Fatal(before)
		}

		leave()
		what := func(family string) string {
			return `no plugin here has the ` + family + ` "` + kind + `". Check that the plugin "` + plugin + `" is installed and switched on`
		}
		wants := []string{`firstline.yaml:3: publish: ` + what("publish target"), `firstline.yaml:2: Source "Door": ` + what("alert source")}
		f.refuse(text, wants...)
		s := New(f.d)
		s.Load(ctx, f.write(strings.Replace(text, "name: Web", "name: Website", 1)).dir)
		if s.Problem() != "" || s.Skipped() != strings.Join(wants, "\n") {
			t.Errorf("problem %q, skipped %q", s.Problem(), s.Skipped())
		}
		if c, err := db.ComponentBySlug(ctx, "web"); err != nil || c.Name != "Website" {
			t.Error("the rest wasn't applied", c, err)
		}
		if after, err := db.Sources(ctx); err != nil || len(after) != 1 || after[0].ID != before[0].ID {
			t.Error("the source didn't wait for its plugin", after, err)
		}
	})
}
