package configfile

import (
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/plugin/file"
	plugins "github.com/zackpollard/firstline/internal/plugin/service"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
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
		service := plugins.Service{Store: db, Box: f.d.Box, Clock: clk, Requests: requests.Service{DB: db}}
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
	code := strings.Replace(first, `"format": 1`, `"format": 1, "code": "x"`, 1)
	for name, text := range map[string]string{"acme.json": first, "acme2.json": second, "code.json": code, "big.json": strings.Repeat("x", file.MaxSize+10)} {
		must(t, os.WriteFile(filepath.Join(f.dir, name), []byte(text), 0600))
	}
	outside := filepath.Join(filepath.Dir(f.dir), "outside.json")
	must(t, os.WriteFile(outside, []byte(first), 0600))
	for text, want := range map[string]string{
		"plugins: [{from: acme.json}]\n":                          "Pin the plugin's file with its sha256",
		"plugins: [{from: acme.json, sha256: latest}]\n":          "Pin the plugin's file with its sha256",
		"plugins: [{sha256: " + file.Digest(nil) + "}]\n":         "Say where the plugin's file is",
		pin("missing.json", first):                                "There's no plugin at missing.json",
		pin("../outside.json", first):                             "Name a file inside this folder",
		pin(outside, first):                                       "Name a file inside this folder",
		pin("http://example.com/acme.json", first):                "must start with https://",
		pin("https://nothing.invalid/acme.json?key=quiet", first): "didn't answer",
		pin("code.json", code):                                    "brings code",
		pin("acme.json", first) + "    allow: [example.com]\n":    "Unknown key allow",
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
