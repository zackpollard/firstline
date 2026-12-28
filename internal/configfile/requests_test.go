package configfile

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
	"github.com/zackpollard/firstline/internal/runnerproto"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func TestRequestFiles(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := newFolder(t, fixture(db, clk))
		const file = `secretStores:
  - name: keys
    kind: infisical
    config:
      projectId: jobs
      environment: prod
      folder: /worker
      clientId: ${CLIENT}
      clientSecret: ${PASSWORD}
secrets:
  - name: queue
    store: keys
    key: QUEUE
    hosts: [app.example]
    runners: [worker]
requests:
  - name: jobs
    description: Read ${JOBS}
    method: POST
    url: https://app.example/jobs
    headers:
      X-Key: "{{secret.queue}}"
    body: {name: "jobs", account: 9007199254740993}
    class: read
    runner: worker
    answer:
      fields: [{name: Count, path: count}]
`
		ctx := t.Context()
		s := requests.Service{DB: db, Box: f.d.Box}
		plan, err := New(f.d).Apply(ctx, f.write(file).dir, true)
		must(t, err)
		if len(plan) != 3 || strings.Contains(strings.Join(plan, " "), "secret-PASSWORD") {
			t.Fatal(plan)
		}
		v, err := s.Load(ctx)
		must(t, err)
		if len(v.Requests) != 0 {
			t.Fatal("dry run saved settings")
		}
		f.apply(file)
		if p := f.apply(file); len(p) != 0 {
			t.Fatalf("not idempotent: %v", p)
		}
		v, err = s.Load(ctx)
		must(t, err)
		if a, err := s.CommandAccess(ctx, v, "worker", runnerproto.Arguments{"secrets": "TOKEN=queue"}); err != nil || len(a.OneTime) != 0 {
			t.Fatal(a, err)
		}
		if len(v.Managed) != 3 || v.Requests[0].Description != "Read ${JOBS}" || v.Stores[0].Config["clientSecret"] != "" || v.Requests[0].Body != `{"account":9007199254740993,"name":"jobs"}` || v.Requests[0].Runner != "worker" {
			t.Fatal("wrong settings")
		}
		if v.Stores[0].AskForKeys {
			t.Error("the responder may ask for any key without anybody having said so")
		}
		ask := strings.Replace(file, "    kind: infisical\n", "    kind: infisical\n    askForKeys: true\n", 1)
		if p := f.apply(ask); len(p) != 1 {
			t.Error(p)
		}
		if v, err = s.Load(ctx); err != nil || !v.Stores[0].AskForKeys || len(v.Asking()) != 1 {
			t.Error("the switch in the file does nothing", err)
		}
		f.refuse(strings.Replace(ask, "askForKeys: true", "askForKeys: sometimes", 1), "askForKeys")
		f.apply(file)
		if v, err = s.Load(ctx); err != nil || len(v.Asking()) != 0 {
			t.Error("the switch stayed on", err)
		}
		f.refuse(strings.Replace(file, "[app.example]", "[]", 1), "isn't allowed")
		f.refuse(strings.Replace(file, "runner: worker", "runner: other", 1), "isn't allowed on the runner other")
		f.refuse(strings.Replace(file, "kind: infisical", "kind: cupboard", 1), `firstline.yaml:3: Secret store "keys": this version of Firstline has no secret store called "cupboard"`)
		f.refuse(strings.Replace(file, "      clientId: ${CLIENT}\n", "", 1), `firstline.yaml:4: Secret store "keys": clientId: `)
		f.refuse(strings.Replace(file, "- name: keys\n    kind: infisical", "- kind: cupboard", 1), "firstline.yaml:2: secret store name is required")
		f.refuse(strings.Replace(file, "key: QUEUE", "key: jobs/QUEUE", 1), "secrets: queue: key: ")
		if p := f.apply(nothing); len(p) != 3 {
			t.Fatal(p)
		}
	})
}

// A kind of store can ask for the time while it's made, both when files are checked and when
// they're saved.
func init() {
	secretstores.Register(secretstores.Definition{
		Info: integration.Info{Kind: "clocked", Name: "Clocked", Description: "A test.", Docs: "docs/integrations.md",
			Display: integration.Display{Key: &integration.Field{Name: "key", Label: "Key", Type: "text", Required: true}}},
		Build: func(rt integration.Runtime, _ map[string]string) (secretstores.Store, error) {
			_ = rt.Now()
			return nil, nil
		},
	})
}

func TestStoreKindsGetAClock(t *testing.T) {
	db, clk := storetest.New(t)
	if p := newFolder(t, fixture(db, clk)).apply("secretStores: [{name: keys, kind: clocked}]"); len(p) != 1 {
		t.Fatal(p)
	}
}

func TestEmptyListsAreNoChange(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := newFolder(t, fixture(db, clk))
		const file = `secrets: [{name: spare, hosts: []}]
requests:
  - {name: jobs, description: Read, method: GET, url: "https://app.example/", headers: {}, args: {}, answer: {fields: []}, class: read}
`
		revision := func() string {
			v, err := (requests.Service{DB: db}).Load(t.Context())
			must(t, err)
			return v.Revision
		}
		f.apply(file)
		before := revision()
		if p := f.apply(file); len(p) != 0 || revision() != before {
			t.Fatal("saved again without a change", p)
		}
	})
}

// What a rule let run in an open incident counts by its ID.
func TestRulesKeepTheirIdentity(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := newFolder(t, fixture(db, clk))
		rules := func() []domain.PolicyRule {
			list, err := db.PolicyRules(t.Context())
			must(t, err)
			return list
		}
		const pools = "  - {name: Pools, tools: [run_command], runners: ['*'], args: {command: zpool status, container: ''}, effect: allow, maxPerIncident: 1}\n"
		f.apply("policyRules:\n" + pools)
		before := rules()[0]
		clk.Advance(time.Hour)
		f.apply("policyRules:\n  - {name: Logs, tools: [docker_logs], effect: allow}\n" + pools)
		if got := rules(); len(got) != 2 || got[1].ID != before.ID || !got[1].CreatedAt.Equal(before.CreatedAt) || got[0].ID == before.ID {
			t.Errorf("%+v", got)
		}
		f.apply("policyRules:\n" + strings.Replace(pools, "1}", "2}", 1))
		if got := rules(); len(got) != 1 || got[0].ID != before.ID || *got[0].MaxPerIncident != 2 {
			t.Errorf("%+v", got)
		}
		f.apply("policyRules:\n" + strings.Replace(pools, "Pools", "Other pools", 1))
		if got := rules(); len(got) != 1 || got[0].ID == before.ID {
			t.Errorf("another rule took its place: %+v", got)
		}
	})
}

func TestRequestExample(t *testing.T) {
	db, clk := storetest.New(t)
	doc, err := os.ReadFile("../../docs/config-files.md")
	must(t, err)
	_, after, _ := strings.Cut(string(doc), "```yaml\nsecretStores:")
	body, _, ok := strings.Cut(after, "```")
	if !ok {
		t.Fatal("no example")
	}
	if p := newFolder(t, fixture(db, clk)).apply("secretStores:" + body); len(p) != 3 {
		t.Fatal(p)
	}
}
