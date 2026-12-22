package configfile

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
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
`
		f.apply(text)
		me, err := db.UserByEmail(ctx, "me@example.org")
		must(t, err)
		for want, next := range map[string]string{
			"firstline.yaml:1: Source \"New\"":  strings.Replace(text, `{name: Pager, kind: webhook, token: "${ONE}"}`, `{name: New, token: "${TWO}"}`, 1),
			"firstline.yaml:2: Channel \"New\"": strings.Replace(text, "{name: Phone, kind: ntfy,", `{name: New, kind: "",`, 1),
			"firstline.yaml:3: publish":         strings.Replace(text, "{id: site, kind: directory,", "{id: new,", 1),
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
			if len(sources) != 1 || sources[0].Name != "Pager" || len(channels) != 1 || channels[0].Name != "Phone" || !strings.Contains(string(publish), `"site"`) {
				t.Errorf("%s: something was removed: %v %v %s", want, sources, channels, publish)
			}
		}
	})
}
