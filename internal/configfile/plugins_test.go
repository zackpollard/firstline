package configfile

import (
	"bytes"
	"encoding/pem"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/plugin/content"
	"github.com/zackpollard/firstline/internal/plugin/file"
	plugins "github.com/zackpollard/firstline/internal/plugin/service"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/vault"
)

func acme(t *testing.T) (first, second string) {
	t.Helper()
	raw, err := os.ReadFile("../plugin/file/testdata/1/whole.json")
	must(t, err)
	return string(raw), strings.Replace(string(raw), `"version": "1.0.0"`, `"version": "1.1.0"`, 1)
}

func pin(from, raw string) string {
	return "plugins:\n  - from: " + from + "\n    sha256: " + file.Digest([]byte(raw)) + "\n"
}

func TestPinnedPlugin(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		f := newFolder(t, fixture(db, clk))
		first, second := acme(t)
		at := filepath.Join(f.dir, "plugins", "acme.json")
		must(t, os.Mkdir(filepath.Dir(at), 0700))
		must(t, os.WriteFile(at, []byte(first), 0600))
		installed := func() domain.Plugin {
			t.Helper()
			p, err := db.Plugin(ctx, "acme")
			must(t, err)
			return p
		}

		if p, err := New(f.d).Apply(ctx, f.write(pin("plugins/acme.json", first)).dir, true); err != nil || len(p) != 1 {
			t.Fatal(p, err)
		}
		if list, _ := db.Plugins(ctx); len(list) != 0 {
			t.Fatal("a preview installed it")
		}
		if p := f.apply(pin("plugins/acme.json", first)); len(p) != 1 || p[0] != "Create plugin acme" {
			t.Fatal(p)
		}
		if p := installed(); !p.Managed || !p.Enabled || p.Version != "1.0.0" || p.Origin != "plugins/acme.json" {
			t.Fatalf("%+v", p)
		}
		service := plugins.Service{Store: db, Box: f.d.Box, Clock: clk, Requests: requests.Service{DB: db}, Vault: vault.New(db, f.d.Box, nil)}
		if d, err := service.Get(ctx, "acme"); err != nil || d.Problem != "" || d.AgreedBy != domain.System {
			t.Fatalf("%+v %v", d, err)
		}
		// Its content isn't added.
		if books, _ := db.Runbooks(ctx); len(books) != 0 {
			t.Fatal(books)
		}

		// Another file in the same place isn't what somebody read. Nothing of this apply happens.
		must(t, os.WriteFile(at, []byte(second), 0600))
		if p := f.apply(pin("plugins/acme.json", first)); len(p) != 0 {
			t.Fatal("the installed one is still the pinned one", p)
		}
		other := strings.Replace(second, "1.1.0", "1.2.0", 1)
		f.refuse(pin("plugins/acme.json", other)+"components: [{slug: web, name: Web}]\n", "firstline.yaml:3", "The file at plugins/acme.json isn't the one that was pinned. Nothing changed.", file.Digest([]byte(second)))
		if _, err := db.ComponentBySlug(ctx, "web"); err == nil || installed().Version != "1.0.0" {
			t.Fatal("something changed")
		}

		if p := f.apply(pin("plugins/acme.json", second)); len(p) != 1 || p[0] != "Update plugin acme" || installed().Version != "1.1.0" {
			t.Fatal(p, installed())
		}
		// Somebody changed the row, which the next look at the files puts right.
		p := installed()
		p.File = first
		must(t, db.PutPlugin(ctx, &p))
		if plan := f.apply(pin("plugins/acme.json", second)); len(plan) != 1 || installed().File != second {
			t.Fatal(plan)
		}
		if plan := f.apply(nothing); len(plan) != 1 || plan[0] != "Remove plugin acme" {
			t.Fatal(plan)
		}
		if list, _ := db.Plugins(ctx); len(list) != 0 {
			t.Fatal(list)
		}
	})
}

// One that somebody installed in the console goes back to them, with what they picked from it.
func TestAdoptedPlugin(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		f := newFolder(t, fixture(db, clk))
		first, _ := acme(t)
		must(t, os.WriteFile(filepath.Join(f.dir, "acme.json"), []byte(first), 0600))
		service := plugins.Service{Store: db, Box: f.d.Box, Clock: clk}
		off, err := file.Read([]byte(first), "dev")
		must(t, err)
		must(t, service.Pin(ctx, []byte(first), off, "upload"))
		p, err := db.Plugin(ctx, "acme")
		must(t, err)
		p.Managed, p.Enabled = false, false
		must(t, db.PutPlugin(ctx, &p))
		book := domain.Runbook{Slug: "locker-stuck", Title: "Stuck", Draft: true}
		must(t, db.PutRunbook(ctx, &book))
		must(t, db.PutPluginItem(ctx, domain.PluginItem{PluginID: "acme", Kind: "runbook", Name: "locker-stuck", ItemID: book.ID}))

		if plan := f.apply(pin("acme.json", first)); len(plan) != 1 || plan[0] != "Adopt plugin acme" {
			t.Fatal(plan)
		}
		if got, err := db.Runbook(ctx, book.ID); err != nil || got.Plugin != "acme" || got.Paused || !got.Draft {
			t.Fatal(got, err)
		}
		if plan := f.apply(nothing); len(plan) != 1 || plan[0] != "Keep plugin acme and stop managing it" {
			t.Fatal(plan)
		}
		if p, err := db.Plugin(ctx, "acme"); err != nil || p.Managed {
			t.Fatal(p, err)
		}
		// A runbook in the files with the same slug is one that somebody stands behind.
		must(t, os.MkdirAll(filepath.Join(f.dir, "runbooks"), 0700))
		must(t, os.WriteFile(filepath.Join(f.dir, "runbooks", "stuck.md"), []byte("---\nslug: locker-stuck\ntitle: Stuck\n---\nOpen it."), 0600))
		f.apply(nothing)
		if got, err := db.Runbook(ctx, book.ID); err != nil || got.Draft || !got.Managed || got.Plugin != "" {
			t.Fatal(got, err)
		}
	})
}

func TestPluginsThatCannotBePinned(t *testing.T) {
	db, clk := storetest.New(t)
	f := newFolder(t, fixture(db, clk))
	first, second := acme(t)
	lockers, err := os.ReadFile("../plugin/file/testdata/1/code/lockers-1.0.0.json")
	must(t, err)
	code := string(lockers)
	for name, text := range map[string]string{"acme.json": first, "acme2.json": second, "code.json": code, "big.json": strings.Repeat("x", file.MaxSize+10)} {
		must(t, os.WriteFile(filepath.Join(f.dir, name), []byte(text), 0600))
	}
	outside := filepath.Join(filepath.Dir(f.dir), "outside.json")
	must(t, os.WriteFile(outside, []byte(first), 0600))
	for text, want := range map[string]string{
		"plugins: [{from: acme.json}]\n":                          "Pin the plugin's file with its sha256",
		"plugins: [{from: acme.json, sha256: latest}]\n":          "This isn't a sha256",
		pin("acme.json", first)[:90] + "\n":                       "This isn't a sha256",
		"plugins: [{sha256: " + file.Digest(nil) + "}]\n":         "Say where the plugin's file is",
		pin("missing.json", first):                                "There's no plugin at missing.json",
		pin("../outside.json", first):                             "Name a file inside this folder",
		pin(outside, first):                                       "Name a file inside this folder",
		pin("http://example.com/acme.json", first):                "must start with https://",
		pin("https://nothing.invalid/acme.json?key=quiet", first): "didn't answer",
		pin("code.json", code):                                    "Plugins with code don't run here",
		pin("acme.json", first) + "    allow: [example.com]\n":    "doesn't ask for \"example.com\", so take that out of allow",
		pin("acme.json", first) + pin("acme2.json", second)[9:]:   "The plugin acme is there twice",
	} {
		f.refuse(text, want)
	}
	if p, _ := db.Plugins(t.Context()); len(p) != 0 {
		t.Fatal(p)
	}
}

// An address is asked once. After that the file is in the database, whatever happens to the address.
func TestPluginFromAnAddress(t *testing.T) {
	first, _ := acme(t)
	asked := 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { asked++; w.Write([]byte(first)) }))
	defer srv.Close()
	cert := filepath.Join(t.TempDir(), "root.crt")
	must(t, os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0600))
	t.Setenv("SSL_CERT_FILE", cert)
	db, clk := storetest.New(t)
	f := newFolder(t, fixture(db, clk))
	text := pin(srv.URL+"/acme.json?token=quiet", first)
	f.apply(text)
	srv.Close()
	if p := f.apply(text); len(p) != 0 || asked != 1 {
		t.Fatal(p, asked)
	}
	if p, err := db.Plugin(t.Context(), "acme"); err != nil || p.Origin != srv.URL+"/acme.json" {
		t.Fatal(p.Origin, err)
	}
}

// The console shows the digest in groups, and tools on Windows print it in capitals.
func TestSpellingsOfADigest(t *testing.T) {
	db, clk := storetest.New(t)
	f := newFolder(t, fixture(db, clk))
	first, _ := acme(t)
	must(t, os.WriteFile(filepath.Join(f.dir, "acme.json"), []byte(first), 0600))
	want := file.Digest([]byte(first))
	f.apply("plugins:\n  - from: acme.json\n    sha256: " + strings.ToUpper(want) + "\n")
	if plan := f.apply("plugins:\n  - from: acme.json\n    sha256: " + want[:4] + " " + want[4:8] + " " + want[8:] + "\n"); len(plan) != 0 {
		t.Fatal(plan)
	}
	if p, err := db.Plugin(t.Context(), "acme"); err != nil || p.SHA256 != want {
		t.Fatal(p.SHA256, err)
	}
}

// An address can hold a login. It has to be in the config file, and stays out of everything else.
func TestAPinnedAddressKeepsItsToken(t *testing.T) {
	first, second := acme(t)
	broken := strings.Replace(first, `"format": 1`, `"format": 1, "code": "x"`, 1)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/first":
			w.Write([]byte(first))
		case "/broken":
			w.Write([]byte(broken))
		default:
			http.Error(w, "", http.StatusForbidden)
		}
	}))
	defer srv.Close()
	cert := filepath.Join(t.TempDir(), "root.crt")
	must(t, os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0600))
	t.Setenv("SSL_CERT_FILE", cert)
	db, clk := storetest.New(t)
	d := fixture(db, clk)
	var log bytes.Buffer
	d.Log = slog.New(slog.NewTextHandler(&log, nil))
	f := newFolder(t, d)
	s := New(d)
	named := strings.Replace(srv.URL, "https://", "https://ada:quiet@", 1)
	for text, want := range map[string]string{
		pin(srv.URL+"/first?token=quiet", second):              srv.URL + "/first isn't the one",
		pin(srv.URL+"/first?token=quiet#quiet", second):        srv.URL + "/first isn't the one",
		pin(srv.URL+"/broken?token=quiet", broken):             srv.URL + "/broken can't be used",
		pin(srv.URL+"/other?token=quiet", second):              "status 403",
		pin(named+"/first", first):                             "without a name or password",
		pin("https:/example.com/acme.json?token=quiet", first): "There's no plugin at https:/example.com/acme.json in",
		pin("https://ada:quiet/x@example.com/a.json", first):   "must start with https://",
	} {
		s.Load(t.Context(), f.write(text).dir)
		if !strings.Contains(s.Problem(), want) {
			t.Errorf("%q isn't %q", s.Problem(), want)
		}
		if all := s.Problem() + log.String(); strings.Contains(all, "quiet") {
			t.Fatal("the token got out:", all)
		}
	}
	// With the file in place already, nobody asks the address, so nothing else checks it either.
	f.apply(pin(srv.URL+"/first", first))
	for _, from := range []string{named + "/first?token=quiet", srv.URL + "/first#quiet"} {
		if plan := f.apply(pin(from, first)); len(plan) != 0 {
			t.Error(plan)
		}
		if p, err := db.Plugin(t.Context(), "acme"); err != nil || p.Origin != srv.URL+"/first" {
			t.Error(p.Origin, err)
		}
	}
	f.apply(pin("https://ada:quiet/x@example.com/a.json", first))
	if p, err := db.Plugin(t.Context(), "acme"); err != nil || strings.Contains(p.Origin, "quiet") {
		t.Error(p.Origin, err)
	}
}

// What show --content prints can go into the files as it is, once its fields are replaced.
func TestPluginContentLoads(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		f := newFolder(t, fixture(db, clk))
		packed, err := filepath.Glob("../plugin/file/testdata/1/*.json")
		must(t, err)
		text, books, slugs := "secrets:\n  - {name: login, hosts: [app.example.com]}\n", []string{}, []string{}
		var offered []file.Content
		merged := map[string]string{}
		for _, name := range packed {
			raw, err := os.ReadFile(name)
			must(t, err)
			p, err := file.Read(raw, "dev")
			must(t, err)
			offered = append(offered, p.Content)
			out, err := PluginContent(p.Content)
			must(t, err)
			out = strings.NewReplacer("${url}", "https://app.example.com", "${room}", "north", "${site}", "default", "{{secret.token}}", "{{secret.login}}", "{{secret.key}}", "{{secret.login}}").Replace(out)
			parts := strings.Split(out, "\n# The rest goes into runbooks/")
			for _, list := range []string{"requests", "checkRules", "monitors"} {
				_, items, found := strings.Cut(parts[0], "\n"+list+":\n")
				if !found {
					continue
				}
				items, _, _ = strings.Cut(items, "\ncheckRules:")
				items, _, _ = strings.Cut(items, "\nmonitors:")
				merged[list] += strings.TrimRight(items, "\n") + "\n"
			}
			for _, part := range parts[1:] {
				file, book, _ := strings.Cut(part, ".md\n")
				book, _, _ = strings.Cut(book, "\n# These files can't hold a tool server.")
				slugs, books = append(slugs, file), append(books, book)
			}
		}
		text += "requests:\n" + merged["requests"] + "checkRules:\n" + merged["checkRules"] + "monitors:\n" + merged["monitors"]
		must(t, os.MkdirAll(filepath.Join(f.dir, "runbooks"), 0700))
		for i, slug := range slugs {
			must(t, os.WriteFile(filepath.Join(f.dir, "runbooks", slug+".md"), []byte(books[i]), 0600))
		}
		must(t, db.PutSealedSecret(ctx, "login", "sealed"))
		f.apply(text)

		catalog, err := (requests.Service{DB: db}).Load(ctx)
		must(t, err)
		rules, err := db.CheckRules(ctx)
		must(t, err)
		monitors, err := db.Monitors(ctx)
		must(t, err)
		var reports []string
		for _, m := range monitors {
			reports = append(reports, fmt.Sprint(m.Config.Request, " ", m.Config.Read.List, " ", m.Enabled))
		}
		if !slices.Equal(reports, []string{"unifi-devices data false", "scrutiny-drives data.summary false", "unifi-lines data.uptime_stats false"}) {
			t.Fatal(reports)
		}
		for _, c := range offered {
			for _, want := range c.Monitors {
				i := slices.IndexFunc(monitors, func(m domain.Monitor) bool { return m.Config.Request == want.Request })
				if i < 0 || !reflect.DeepEqual(*monitors[i].Config.Read, want.Read) {
					t.Errorf("%+v isn't read as written", want)
				}
			}
		}
		n, r := 0, 0
		fill := file.Filling{Values: map[string]string{"url": "https://app.example.com", "room": "north", "site": "default"}, Secrets: map[string]string{"token": "login", "key": "login"}}
		for _, c := range offered {
			for _, want := range c.Requests {
				filled, err := fill.Request(want)
				must(t, err)
				if content.Sum(catalog.Requests[n]) != content.Sum(content.ToRequest(filled)) {
					t.Errorf("%+v\n%+v", catalog.Requests[n], content.ToRequest(filled))
				}
				n++
			}
			for _, want := range c.CheckRules {
				if content.Sum(rules[r]) != content.Sum(content.ToRule(want)) {
					t.Errorf("%+v\n%+v", rules[r], want)
				}
				r++
			}
			for _, want := range c.Runbooks {
				got, err := db.RunbookBySlug(ctx, want.Slug)
				must(t, err)
				if filled := content.ToRunbook(fill.Runbook(want)); strings.TrimSpace(got.Body) != strings.TrimSpace(filled.Body) || got.Title != want.Title || len(got.Checks) != len(want.Checks) {
					t.Errorf("%+v\n%+v", got, filled)
				}
			}
		}
		if n < 9 || n != len(catalog.Requests) {
			t.Error(n, len(catalog.Requests))
		}
	})
}

// Taking a commit back and putting it in again doesn't cut what was picked off from its plugin.
func TestAPluginThatLeavesTheFilesForAWhile(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		f := newFolder(t, fixture(db, clk))
		first, _ := acme(t)
		must(t, os.WriteFile(filepath.Join(f.dir, "acme.json"), []byte(first), 0600))
		f.apply(pin("acme.json", first))
		book := domain.Runbook{Slug: "locker-stuck", Title: "Stuck", Draft: true}
		must(t, db.PutRunbook(ctx, &book))
		must(t, db.PutPluginItem(ctx, domain.PluginItem{PluginID: "acme", Kind: "runbook", Name: "locker-stuck", ItemID: book.ID}))
		if plan := f.apply(nothing); len(plan) != 1 || plan[0] != "Keep plugin acme and stop managing it" {
			t.Fatal(plan)
		}
		if plan := f.apply(pin("acme.json", first)); len(plan) != 1 || plan[0] != "Adopt plugin acme" {
			t.Fatal(plan)
		}
		p, err := db.Plugin(ctx, "acme")
		must(t, err)
		if got, err := db.Runbook(ctx, book.ID); err != nil || got.Plugin != "acme" || !p.Managed {
			t.Fatal(got, p.Managed, err)
		}
	})
}

func TestAdoptPluginMonitor(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		f := newFolder(t, fixture(db, clk))
		must(t, db.EnsureBuiltinSource(ctx))
		raw, err := os.ReadFile("../plugin/file/testdata/1/scrutiny-1.0.0.json")
		must(t, err)
		secrets := vault.New(db, f.d.Box, nil)
		service := plugins.Service{Store: db, Clock: clk, Box: f.d.Box, Vault: secrets, Publisher: f.d.Publisher, Requests: requests.Service{DB: db, Clock: clk, Box: f.d.Box, Secrets: secrets}}
		look, err := service.Look(ctx, raw, "upload")
		must(t, err)
		order := plugins.Order{File: string(raw), SHA256: look.SHA256, Agreement: look.Agreement, Values: map[string]string{"url": "https://drives.example.com"}}
		for _, it := range look.Items {
			if it.Kind != content.Runbook {
				order.Picks = append(order.Picks, plugins.Pick{Key: it.Key, Do: plugins.Add})
			}
		}
		_, err = service.Install(ctx, domain.System, order)
		must(t, err)
		ms, err := db.Monitors(ctx)
		must(t, err)
		if len(ms) != 1 || ms[0].Plugin != "scrutiny" {
			t.Fatal(ms)
		}
		f.apply(`monitors:
  - name: Drives in Scrutiny
    kind: app
    intervalSeconds: 900
    config:
      request: scrutiny-drives
      read: {list: data.summary, text: [device.serial_number]}
`)
		from, err := db.FromPlugins(ctx, content.Monitor)
		must(t, err)
		if len(from) > 0 {
			t.Fatal(from)
		}
		f.apply(nothing)
		m, err := db.Monitor(ctx, ms[0].ID)
		must(t, err)
		if m.Managed || m.Plugin != "" || m.IntervalSeconds != 900 {
			t.Fatal(m)
		}
		look, err = service.Look(ctx, raw, "upload")
		must(t, err)
		for _, it := range look.Items {
			if it.Kind == content.Monitor && (it.ItemID != "" || it.Problem == "") {
				t.Fatal(it)
			}
		}
	})
}
