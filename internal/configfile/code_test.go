package configfile

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/plugin/file"
	"github.com/zackpollard/firstline/internal/plugin/run"
	plugins "github.com/zackpollard/firstline/internal/plugin/service"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/vault"
)

func TestMain(m *testing.M) {
	// A plugin's code runs in this binary, started again.
	if len(os.Args) > 1 && os.Args[1] == run.Command {
		os.Exit(run.Child(os.Args[2:]))
	}
	os.Exit(m.Run())
}

// A process has one list of plugins' providers, so one test at a time can use it.
var running sync.Mutex

// withCode lets a folder's plugins have code.
func withCode(t *testing.T, d *Deps) requests.Service {
	t.Helper()
	running.Lock()
	t.Cleanup(running.Unlock)
	s := plugins.Service{Store: d.Store, Box: d.Box, Clock: d.Clock, Publisher: d.Publisher, Vault: vault.New(d.Store, d.Box, nil), Requests: d.requestService(), Code: plugins.NewCode("", slog.New(slog.DiscardHandler))}
	t.Cleanup(s.Code.Close)
	must(t, s.AllowUnlocked(t.Context(), domain.System, true)) // a test binary with cgo can't lock itself
	d.Plugins = &s
	named := s.Requests
	named.Log, named.Plugin = slog.New(slog.DiscardHandler), s.Running
	return named
}

func codeFile(t *testing.T, changes ...string) string {
	t.Helper()
	raw, err := os.ReadFile("../plugin/file/testdata/1/code/lockers-1.0.0.json")
	must(t, err)
	text := string(raw)
	for i := 0; i < len(changes); i += 2 {
		if !strings.Contains(text, changes[i]) {
			t.Fatal("not in the file:", changes[i])
		}
		text = strings.Replace(text, changes[i], changes[i+1], 1)
	}
	return text
}

// One apply installs a plugin, sets up a store of its kind and points a request at a key in it. A later one updates it.
func TestAStoreOfAPinnedPlugin(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer secret-LOCKERS" {
				w.WriteHeader(401)
			} else if r.URL.Path != "/lockers" {
				fmt.Fprint(w, "{}")
			} else {
				fmt.Fprint(w, `[{"number": "12"}]`)
			}
		}))
		defer srv.Close()
		ctx := t.Context()
		f := newFolder(t, fixture(db, clk))
		named := withCode(t, &f.d)
		put := func(raw string) string {
			t.Helper()
			must(t, os.WriteFile(filepath.Join(f.dir, "lockers.json"), []byte(raw), 0600))
			return pin("lockers.json", raw)
		}
		rest := "secretStores: [{name: keys, kind: acme.lockers, config: {address: \"" + srv.URL + "\", token: \"${LOCKERS}\"}}]\n" +
			"secrets: [{name: cellar, store: keys, key: \"12\", hosts: [api.example.com]}]\n" +
			"requests: [{name: open, description: Opens, method: POST, url: \"https://api.example.com/open\", headers: {X-Key: \"{{secret.cellar}}\"}, class: write}]\n"
		text := put(codeFile(t)) + rest

		dry, err := New(f.d).Apply(ctx, f.write(text).dir, true)
		must(t, err)
		if list, _ := db.Plugins(ctx); len(list) != 0 || secretstores.Providers.Known("acme.lockers") {
			t.Fatal("a preview installed it")
		}
		if p := f.apply(text); strings.Join(p, "\n") != strings.Join(dry, "\n") || strings.Join(p, ", ") != "Create plugin acme, Create request open, Create secret cellar, Create store keys" {
			t.Fatal(p, dry)
		}
		if keys, err := named.Test(ctx, domain.System, "keys"); err != nil || len(keys) != 1 {
			t.Fatal(keys, err)
		}
		if p := f.apply(text); len(p) != 0 {
			t.Fatal("not idempotent", p)
		}

		// The new version has another field, which the files fill in at once.
		second := codeFile(t, `"version": "1.0.0"`, `"version": "1.1.0"`, `"fields": [`, `"fields": [{"name": "hall", "label": "Hall", "type": "text", "required": true},`, `"example": {`, `"example": {"hall": "north",`)
		if p := f.apply(put(second) + strings.Replace(rest, "config: {", "config: {hall: south, ", 1)); strings.Join(p, ", ") != "Update plugin acme, Update store keys" {
			t.Fatal(p)
		}
		if keys, err := named.Test(ctx, domain.System, "keys"); err != nil || len(keys) != 1 {
			t.Fatal(keys, err)
		}
		// A wrong key is found with the new version's pattern.
		f.refuse(put(second)+strings.NewReplacer("config: {", "config: {hall: south, ", `key: "12"`, `key: "012"`).Replace(rest), "cellar")

		// It goes with its store.
		if p := f.apply(nothing); len(p) != 4 {
			t.Fatal(p)
		}
		if err := f.d.Plugins.Running(ctx, "acme"); err != nil || secretstores.Providers.Known("acme.lockers") {
			t.Fatal("it's still running", err)
		}
	})
}

// What somebody set up in the console with a plugin that the files have can hold up an update, and isn't broken by one.
func TestAPinnedPluginSuitsTheConsole(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		f := newFolder(t, fixture(db, clk))
		withCode(t, &f.d)
		first := codeFile(t)
		must(t, os.WriteFile(filepath.Join(f.dir, "1.json"), []byte(first), 0600))
		f.apply(pin("1.json", first))
		s := f.d.requestService()
		old, err := s.Load(ctx)
		must(t, err)
		_, err = s.Save(ctx, domain.System, old, requests.Catalog{Stores: []requests.SecretStore{{Name: "mine", Kind: "acme.lockers", Config: map[string]string{"address": "https://lockers.example.com", "token": "a-login"}}}})
		must(t, err)
		second := codeFile(t, `"version": "1.0.0"`, `"version": "1.1.0"`, `"fields": [`, `"fields": [{"name": "hall", "label": "Hall", "type": "text", "required": true},`, `"example": {`, `"example": {"hall": "north",`)
		must(t, os.WriteFile(filepath.Join(f.dir, "2.json"), []byte(second), 0600))
		f.refuse(pin("2.json", second), "firstline.yaml:2: The secret store mine can't go on with this version. hall: is required. Change that store first, or remove it.")
		if p, err := db.Plugin(ctx, "acme"); err != nil || p.Version != "1.0.0" {
			t.Fatal(p.Version, err)
		}
		// Without the plugin the store stays, for whenever the file is back.
		if p := f.apply(nothing); len(p) != 1 {
			t.Fatal(p)
		}
		if removed, err := db.RemovedPlugins(ctx, "acme"); err != nil || len(removed) != 1 {
			t.Fatal(removed, err)
		}
		f.apply(pin("1.json", first))
		if v, err := s.Load(ctx); err != nil || len(s.OfPlugin(v, "acme", "")) != 1 {
			t.Fatal(err)
		} else if d, err := f.d.Plugins.Get(ctx, "acme"); err != nil || len(d.Uses) != 1 || d.Uses[0].Again {
			t.Fatalf("%+v %v", d.Uses, err)
		}
	})
}

// Whoever reads the files knows what a plugin's code may do.
func TestAllow(t *testing.T) {
	db, clk := storetest.New(t)
	f := newFolder(t, fixture(db, clk))
	raw := codeFile(t, `"network": [`, `"network": [{"host": "api.example.com"},`, `"type": "secret",`, `"type": "secret", "read": true,`)
	must(t, os.WriteFile(filepath.Join(f.dir, "lockers.json"), []byte(raw), 0600))
	const line = `could send what it's told to more than the addresses that you enter, or reads a login. If that's fine, write allow: ["api.example.com", "read acme.lockers.token"]`
	f.refuse(pin("lockers.json", raw), "firstline.yaml:2: \"Acme lockers\" "+line)
	f.refuse(pin("lockers.json", raw)+"    allow: [api.example.com]\n", "firstline.yaml:4: \"Acme lockers\" "+line)
	allow := `    allow: ["api.example.com", "read acme.lockers.token"]` + "\n"
	f.refuse(pin("lockers.json", raw)+strings.Replace(allow, "]", ", www.example.com]", 1), `doesn't ask for "www.example.com", so take that out of allow`)

	f.refuse(pin("lockers.json", raw)+allow, "Plugins with code don't run here")
	withCode(t, &f.d)
	if p := f.apply(pin("lockers.json", raw) + allow); len(p) != 1 {
		t.Fatal(p)
	}
	broken := codeFile(t, "exports.lockers = {", "exports.lockers = {{")
	must(t, os.WriteFile(filepath.Join(f.dir, "broken.json"), []byte(broken), 0600))
	f.refuse(pin("broken.json", broken), "firstline.yaml:2: The plugin at broken.json can't be used.", "has a mistake in it")
	if p, err := db.Plugin(t.Context(), "acme"); err != nil || p.SHA256 != file.Digest([]byte(raw)) {
		t.Fatal(err)
	}
}

// The files can have a store of a kind that a plugin from the console adds, also right after a start.
func TestAStoreOfAConsolePlugin(t *testing.T) {
	db, clk := storetest.New(t)
	ctx := t.Context()
	f := newFolder(t, fixture(db, clk))
	withCode(t, &f.d)
	raw := codeFile(t)
	must(t, os.WriteFile(filepath.Join(f.dir, "1.json"), []byte(raw), 0600))
	f.apply(pin("1.json", raw))
	p, err := db.Plugin(ctx, "acme")
	must(t, err)
	p.Managed = false // as if somebody had installed it
	must(t, db.PutPlugin(ctx, &p))
	service := *f.d.Plugins
	service.Code.Close()
	service.Code = plugins.NewCode("", slog.New(slog.DiscardHandler))
	t.Cleanup(service.Code.Close)
	f.d.Plugins = &service
	if plan := f.apply("secretStores: [{name: keys, kind: acme.lockers, config: {address: \"https://lockers.example.com\", token: \"${LOCKERS}\"}}]\n"); !slices.Contains(plan, "Create store keys") {
		t.Fatal(plan)
	}
}

func TestTheAuditLogHasAPinThatEnded(t *testing.T) {
	db, clk := storetest.New(t)
	f := newFolder(t, fixture(db, clk))
	withCode(t, &f.d)
	raw := codeFile(t)
	must(t, os.WriteFile(filepath.Join(f.dir, "1.json"), []byte(raw), 0600))
	f.apply(pin("1.json", raw))
	f.apply(nothing)
	log, err := db.Audit(t.Context(), 0, 50)
	must(t, err)
	i := slices.IndexFunc(log, func(e domain.AuditEntry) bool { return e.Action == "plugin.remove" })
	if i < 0 || log[i].ObjectID != "acme" || log[i].Actor != domain.System || !strings.Contains(string(log[i].Data), file.Digest([]byte(raw))) {
		t.Fatalf("%+v", log)
	}
}
