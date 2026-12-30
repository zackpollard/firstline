package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/bus"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/mcp"
	"github.com/zackpollard/firstline/internal/plugin/content"
	"github.com/zackpollard/firstline/internal/plugin/file"
	plugins "github.com/zackpollard/firstline/internal/plugin/service"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/vault"
)

const lockerLogin = "a-very-private-token"

func pluginConsole(t *testing.T, db *store.Store, clk *clock.Fake) console {
	t.Helper()
	box, err := secretbox.New(strings.Repeat("k", 32))
	must(t, err)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	pub, secrets := bus.New(db, log), vault.New(db, box, nil)
	c := newConsole(db, clk)
	c.Requests = &requests.Service{DB: db, Box: box, Secrets: secrets, Clock: clk, Log: log}
	c.Plugins = &plugins.Service{
		Store: db, Box: box, Vault: secrets, Requests: *c.Requests, Publisher: pub, Clock: clk,
		Servers:    mcp.NewClient(mcp.ClientDeps{Store: db, Publisher: pub, Box: box, Clock: clk, Log: log}).Admin(),
		ApplyRules: c.Signals.ApplyRules,
	}
	must(t, db.EnsureBuiltinSource(t.Context()))
	return c
}

func lockers(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("../plugin/file/testdata/1/whole.json")
	must(t, err)
	return string(raw)
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	must(t, err)
	return string(raw)
}

// agree is what the console sends for a file that somebody looked at.
func agree(v PluginLook, picks ...plugins.Pick) plugins.Order {
	return plugins.Order{
		File: v.File, SHA256: v.SHA256, Agreement: v.Agreement, Origin: v.Origin, Picks: picks,
		Values:  map[string]string{"url": "https://lockers.example.com"},
		Secrets: map[string]plugins.SecretAnswer{"token": {Value: lockerLogin}},
	}
}

func add(kind, name string) plugins.Pick {
	return plugins.Pick{Key: content.Key{Kind: kind, Name: name}, Do: plugins.Add}
}

// The whole life of a plugin, as the page asks for it.
func TestPluginFromFileToRemoval(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		c := pluginConsole(t, db, clk)
		// The way the file was written has to survive: its digest is over these exact bytes.
		text := lockers(t) + "\r\n\n"
		var v PluginLook
		c.request(t, domain.RoleAdmin, "POST", "/plugins/look", asJSON(t, pluginLookBody{File: text, Name: "acme.json"}), 200, &v)
		if v.File != text || v.SHA256 != file.Digest([]byte(text)) || v.Origin != "acme.json" || len(v.Items) != 5 || len(v.Lines) == 0 {
			t.Fatalf("%+v", v)
		}
		var list []plugins.Summary
		if c.request(t, domain.RoleViewer, "GET", "/plugins", "", 200, &list); len(list) != 0 {
			t.Fatal("looking installed it", list)
		}
		var d plugins.Detail
		c.request(t, domain.RoleAdmin, "POST", "/plugins", asJSON(t, agree(v, add(content.Request, "lockers"), add(content.Runbook, "locker-stuck"))), 200, &d)
		if d.ID != "acme" || !d.Enabled || d.AgreedBy.ID != "ada" || d.Before != "" {
			t.Fatalf("%+v", d)
		}
		if c.request(t, domain.RoleViewer, "GET", "/plugins", "", 200, &list); len(list) != 1 || list[0].Items != 2 || len(list[0].Requests) != 1 || list[0].Requests[0] != "lockers" {
			t.Fatal(list)
		}

		next := strings.Replace(text, `"version": "1.0.0"`, `"version": "1.1.0"`, 1)
		c.request(t, domain.RoleAdmin, "POST", "/plugins/look", asJSON(t, pluginLookBody{File: next, Name: "acme.json"}), 200, &v)
		if v.Installed != "1.0.0" || v.InstalledSHA256 != d.SHA256 {
			t.Fatalf("%+v", v)
		}
		c.request(t, domain.RoleAdmin, "PUT", "/plugins/acme", asJSON(t, pluginUpdate{agree(v), strings.Repeat("0", 64)}), 409, nil)
		c.request(t, domain.RoleAdmin, "PUT", "/plugins/acme", asJSON(t, pluginUpdate{agree(v), v.InstalledSHA256}), 200, &d)
		if d.Version != "1.1.0" || d.Before != "1.0.0" {
			t.Fatalf("%+v", d)
		}
		var source PluginSource
		if c.request(t, domain.RoleAdmin, "GET", "/plugins/acme/source", "", 200, &source); source.File != next {
			t.Fatal(source)
		}
		var changed plugins.Changed
		c.request(t, domain.RoleAdmin, "POST", "/plugins/acme/back", asJSON(t, pluginBack{d.SHA256, strings.Repeat("0", 64)}), 409, nil)
		c.request(t, domain.RoleAdmin, "POST", "/plugins/acme/back", asJSON(t, pluginBack{d.SHA256, d.BeforeSHA256}), 200, &changed)
		c.request(t, domain.RoleAdmin, "POST", "/plugins/acme/enabled", `{"enabled":false}`, 204, nil)
		if c.request(t, domain.RoleAdmin, "GET", "/plugins/acme", "", 200, &d); d.Version != "1.0.0" || d.Enabled {
			t.Fatalf("%+v", d)
		}

		// Somebody rewrote the runbook, so removing the plugin leaves it to them.
		book, err := db.RunbookBySlug(t.Context(), "locker-stuck")
		must(t, err)
		book.Body = "Call the locksmith."
		must(t, db.PutRunbook(t.Context(), &book))
		updated := "&updated=" + url.QueryEscape(d.UpdatedAt.Format(time.RFC3339Nano))
		c.request(t, domain.RoleAdmin, "DELETE", "/plugins/acme?installed="+d.SHA256+"&updated=2020-01-01T00:00:00Z", "", 409, nil)
		c.request(t, domain.RoleAdmin, "DELETE", "/plugins/acme?installed="+d.SHA256+updated+"&delete=request/lockers&delete=runbook/locker-stuck", "", 200, &changed)
		if len(changed.Kept) != 1 || changed.Kept[0].Name != "locker-stuck" || changed.Kept[0].Title != "A locker is stuck" || changed.Kept[0].Why != "somebody changed it" {
			t.Fatal(changed)
		}
		if catalog, err := c.Requests.Load(t.Context()); err != nil || len(catalog.Requests) != 0 {
			t.Fatal(catalog, err)
		}
		c.request(t, domain.RoleAdmin, "GET", "/plugins/acme", "", 404, nil)
	})
}

// A stored login never comes back, whoever asks.
func TestPluginAnswersHoldNoLogin(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		c := pluginConsole(t, db, clk)
		var v PluginLook
		c.request(t, domain.RoleAdmin, "POST", "/plugins/look", asJSON(t, pluginLookBody{File: lockers(t)}), 200, &v)
		var d json.RawMessage
		c.request(t, domain.RoleAdmin, "POST", "/plugins", asJSON(t, agree(v, add(content.Request, "lockers"))), 200, &d)
		answers := string(d)
		for _, ask := range [][2]string{{"GET", "/plugins"}, {"GET", "/plugins/acme"}, {"GET", "/plugins/acme/source"}} {
			c.request(t, domain.RoleAdmin, ask[0], ask[1], "", 200, &d)
			answers += string(d)
		}
		c.request(t, domain.RoleAdmin, "POST", "/plugins/look", asJSON(t, pluginLookBody{File: lockers(t)}), 200, &d)
		answers += string(d)
		if strings.Contains(answers, lockerLogin) || !strings.Contains(answers, "acme_token") {
			t.Fatal(answers)
		}
	})
}

// What a plugin brings can end up in front of the responder. So only a person may look at a file or
// change one, and that person is an admin. A token isn't one, whatever its scope.
func TestPluginsAreForSignedInAdmins(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		c := pluginConsole(t, db, clk)
		var v PluginLook
		look := asJSON(t, pluginLookBody{File: lockers(t)})
		c.request(t, domain.RoleAdmin, "POST", "/plugins/look", look, 200, &v)
		order := agree(v, add(content.Request, "lockers"))
		install := asJSON(t, order)
		// The second plugin is there for a token that tries to change it.
		var other PluginLook
		c.request(t, domain.RoleAdmin, "POST", "/plugins/look", asJSON(t, pluginLookBody{File: strings.Replace(lockers(t), `"id": "acme"`, `"id": "zeta"`, 1)}), 200, &other)
		c.request(t, domain.RoleAdmin, "POST", "/plugins", asJSON(t, agree(other)), 200, nil)
		update := asJSON(t, pluginUpdate{agree(other), other.SHA256})
		writes := []struct{ method, path, body string }{
			{"POST", "/plugins/look", look}, {"POST", "/plugins", install}, {"PUT", "/plugins/zeta", update},
			{"POST", "/plugins/zeta/back", `{"installed":"","before":""}`}, {"POST", "/plugins/zeta/enabled", `{"enabled":false}`}, {"DELETE", "/plugins/zeta?updated=2020-01-01T00:00:00Z&installed=" + other.SHA256, ""},
		}
		token := auth.WithPrincipal(t.Context(), &auth.Principal{Token: &domain.APIToken{ID: "tok_1", Scope: domain.ScopeAdmin}})
		for _, w := range writes {
			c.request(t, domain.RoleResponder, w.method, w.path, w.body, 403, nil)
			if got := c.ask(token, w.method, w.path, w.body); got.Code != http.StatusForbidden {
				t.Errorf("a token on %s %s: %d %s", w.method, w.path, got.Code, got.Body)
			}
		}
		for _, path := range []string{"/plugins/zeta", "/plugins/zeta/source"} {
			c.request(t, domain.RoleResponder, "GET", path, "", 403, nil)
		}
		var list []plugins.Summary
		if c.request(t, domain.RoleViewer, "GET", "/plugins", "", 200, &list); len(list) != 1 || list[0].ID != "zeta" || !list[0].Enabled {
			t.Fatal(list)
		}
	})
}

func (c console) ask(ctx context.Context, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequestWithContext(ctx, method, "/api/v1"+path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	c.mux.ServeHTTP(w, r)
	return w
}

func TestLookingAtSomethingElse(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		c := pluginConsole(t, db, clk)
		admin := auth.WithPrincipal(t.Context(), &auth.Principal{User: &domain.User{ID: "ada", Role: domain.RoleAdmin}})
		for name, test := range map[string]struct {
			body pluginLookBody
			code int
			says string
		}{
			"nothing":         {pluginLookBody{}, 422, "not both"},
			"both":            {pluginLookBody{File: "{}", Address: "https://example.com/p.json"}, 422, "not both"},
			"not a plugin":    {pluginLookBody{File: "hello"}, 422, "JSON"},
			"too large":       {pluginLookBody{File: strings.Repeat(" ", file.MaxSize+1)}, 422, "up to 256 KB"},
			"a plain page":    {pluginLookBody{Address: "http://example.com/p.json"}, 422, "https://"},
			"nothing there":   {pluginLookBody{Address: "https://nothing-here.invalid/p.json"}, 422, "address"},
			"brings a script": {pluginLookBody{File: strings.Replace(lockers(t), `"content":`, `"code": "x", "content":`, 1)}, 422, "code"},
		} {
			got := c.ask(admin, "POST", "/plugins/look", asJSON(t, test.body))
			if got.Code != test.code || !strings.Contains(got.Body.String(), test.says) {
				t.Errorf("%s: %d %.400s", name, got.Code, got.Body)
			}
		}
	})
}

// Whoever has a form open while a plugin is replaced would enter a login for another one than they see.
func TestAFormOlderThanItsPlugin(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		c := pluginConsole(t, db, clk)
		// The way that a program sends back what it read.
		save := func(version string, want int) string {
			t.Helper()
			var v requests.Catalog
			c.request(t, domain.RoleAdmin, "GET", "/requests", "", 200, &v)
			return c.requestVersion(t, domain.RoleAdmin, "PUT", "/requests", version, asJSON(t, v), want, nil)
		}
		read := func() string {
			t.Helper()
			return c.requestVersion(t, domain.RoleAdmin, "GET", "/requests", "", "", 200, nil)
		}
		if first := read(); first != read() {
			t.Fatal("it changes by itself")
		}
		save(read(), 200)
		p := &domain.Plugin{ID: "acme", Version: "1.0.0", SHA256: "file 1", GrantEnc: "agreed 1", Enabled: true}
		must(t, db.PutPlugin(t.Context(), p))
		opened := read()
		opened = save(opened, 200)
		if opened != read() {
			t.Fatal("somebody who saved can't save again")
		}
		// Another file, and the same one again after a removal, when it can have another number for its logins.
		p.SHA256 = "file 2"
		must(t, db.PutPlugin(t.Context(), p))
		save(opened, 409)
		opened = read()
		must(t, db.DeletePlugin(t.Context(), "acme"))
		clk.Advance(time.Second)
		must(t, db.PutPlugin(t.Context(), &domain.Plugin{ID: "acme", Version: "1.0.0", SHA256: "file 2", GrantEnc: "agreed 2", Enabled: true}))
		save(opened, 409)
		save(read(), 200)
		if raw, _, err := db.Setting(t.Context(), "namedRequests"); err != nil || raw == nil || strings.Contains(string(raw), `"installed"`) {
			t.Fatalf("%s %v", raw, err)
		}
	})
}
