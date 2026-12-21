package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func TestRepositoryAdmin(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		c := newConsole(db, clk)
		c.Box, _ = secretbox.New(strings.Repeat("x", 32))
		const root = "/repositories"
		const body = `{"name":"ops","branch":"main","url":"https://git.example.invalid/ops"`
		const full = body + `,"credential":{"token":"private-value"}}`
		c.request(t, domain.RoleResponder, "GET", root, "", 403, nil)
		c.request(t, domain.RoleResponder, "POST", root, full, 403, nil)
		var raw json.RawMessage
		c.request(t, domain.RoleAdmin, "POST", root, full, 200, &raw)
		if strings.Contains(string(raw), "credential") || strings.Contains(string(raw), "private-value") {
			t.Fatal("credential returned")
		}
		var v domain.Repository
		must(t, json.Unmarshal(raw, &v))
		url := root + "/" + v.ID
		c.requestVersion(t, domain.RoleAdmin, "PUT", url, "*", strings.Replace(body, "git.", "another.", 1)+"}", 422, nil)
		c.requestVersion(t, domain.RoleAdmin, "PUT", url, "*", body+"}", 200, nil)
		stored, err := db.Repository(t.Context(), v.ID)
		must(t, err)
		if stored.CredentialEnc == "" || strings.Contains(stored.CredentialEnc, "private-value") {
			t.Fatal("credential was lost or stored in clear")
		}
		tested := false
		c.TestRepository = func(_ context.Context, r domain.Repository) error {
			tested = r.CredentialEnc == stored.CredentialEnc
			return nil
		}
		c.request(t, domain.RoleResponder, "POST", url+"/test", "", 403, nil)
		c.request(t, domain.RoleAdmin, "POST", url+"/test", "", 204, nil)
		if !tested {
			t.Fatal("test did not use stored credential")
		}
		stored.Managed = true
		must(t, db.PutRepository(t.Context(), stored))
		c.requestVersion(t, domain.RoleAdmin, "PUT", url, "*", full, 409, nil)
		c.request(t, domain.RoleAdmin, "DELETE", url, "", 409, nil)
	})
}

func TestPublicRepositoryIsSaidOutLoud(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		c := newConsole(db, clk)
		c.Box, _ = secretbox.New(strings.Repeat("x", 32))
		const root = "/repositories"
		body := func(url, more string) string { return `{"name":"ops","branch":"main","url":"` + url + `"` + more + `}` }
		const here, there, ssh = "https://git.example.invalid/ops", "https://another.example.invalid/ops", "ssh://git@git.example.invalid/ops"
		const public, token = `,"public":true`, `,"credential":{"token":"private-value"}`
		for _, bad := range []string{
			body(here, ""), body(here, `,"public":false`), body(here, `,"credential":{}`), body(here, `,"credential":{"token":""}`),
			body(here, public+token), body(ssh, public), body(ssh, ""),
		} {
			c.request(t, domain.RoleAdmin, "POST", root, bad, 422, nil)
		}
		var v domain.Repository
		c.request(t, domain.RoleAdmin, "POST", root, body(here, public), 200, &v)
		url := root + "/" + v.ID
		put := func(body string, want int, public bool) {
			t.Helper()
			c.requestVersion(t, domain.RoleAdmin, "PUT", url, "*", body, want, nil)
			stored, err := db.Repository(t.Context(), v.ID)
			must(t, err)
			if stored.Public != public || public != (stored.CredentialEnc == "") {
				t.Fatalf("after %s: %+v", body, stored)
			}
		}
		if !v.Public {
			t.Fatal("not marked as public")
		}
		put(body(here, ""), 422, true)
		put(body(there, public), 200, true)
		put(body(here, token), 200, false)
		put(body(here, ""), 200, false)
		// A credential never goes to a new address, and nobody loses it without saying so.
		put(body(there, ""), 422, false)
		put(body(there, `,"credential":{"token":""}`), 422, false)
		put(body(there, public), 200, true)
	})
}

func TestAStaleRepositoryEditIsRefused(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		c := newConsole(db, clk)
		c.Box, _ = secretbox.New(strings.Repeat("x", 32))
		const root = "/repositories"
		body := func(more string) string {
			return `{"name":"ops","branch":"main","url":"https://git.example.invalid/ops"` + more + `}`
		}
		var v domain.Repository
		created := c.requestVersion(t, domain.RoleAdmin, "POST", root, "", body(`,"credential":{"token":"private-value"}`), 200, &v)
		url := root + "/" + v.ID
		loaded := c.requestVersion(t, domain.RoleAdmin, "GET", url, "", "", 200, nil)
		if created == "" || created != loaded {
			t.Fatalf("versions %q and %q", created, loaded)
		}
		// Two admins opened the same settings. The first hides more files.
		saved := c.requestVersion(t, domain.RoleAdmin, "PUT", url, loaded, body(`,"hidden":["private*"]`), 200, nil)
		for _, stale := range []string{loaded, "W/" + loaded, `"old"`} {
			c.requestVersion(t, domain.RoleAdmin, "PUT", url, stale, body(`,"description":"Photos"`), 409, nil)
		}
		c.requestVersion(t, domain.RoleAdmin, "PUT", url, "", body(`,"description":"Photos"`), 422, nil)
		stored, err := db.Repository(t.Context(), v.ID)
		must(t, err)
		if len(stored.Hidden) != 1 || stored.Description != "" {
			t.Fatalf("a stale edit was saved: %+v", stored)
		}
		if saved == loaded || saved != c.requestVersion(t, domain.RoleAdmin, "GET", url, "", "", 200, nil) {
			t.Fatalf("versions %q and %q", loaded, saved)
		}
		// A new credential doesn't show in the settings, but whoever changes it next has to know.
		rotated := c.requestVersion(t, domain.RoleAdmin, "PUT", url, saved, body(`,"hidden":["private*"],"credential":{"token":"newer-value"}`), 200, nil)
		c.requestVersion(t, domain.RoleAdmin, "PUT", url, saved, body(`,"public":true`), 409, nil)
		if saved = c.requestVersion(t, domain.RoleAdmin, "GET", url, "", "", 200, nil); saved != rotated {
			t.Fatalf("versions %q and %q", rotated, saved)
		}
		c.requestVersion(t, domain.RoleAdmin, "PUT", url, strings.TrimSuffix(saved, `"`)+`-gzip"`, body(`,"hidden":["private*"],"description":"Photos"`), 200, nil)
	})
}

// A form that's refused before its handler sees it must not come back with the credential.
func TestErrorsLeaveOutWhatWasSent(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		c := newConsole(db, clk)
		const credential = `"credential":{"token":"private-value"}`
		for name, body := range map[string]string{
			"broken JSON":      `{"name":"ops",` + credential,
			"no branch":        `{"name":"ops","url":"https://git.example.invalid/ops",` + credential + `}`,
			"an unknown field": `{"name":"ops","branch":"main","url":"https://git.example.invalid/ops","extra":1,` + credential + `}`,
			"the wrong type":   `{"name":"ops","branch":"main","url":"https://git.example.invalid/ops","credential":["private-value"]}`,
		} {
			for method, path := range map[string]string{"POST": "/repositories", "PUT": "/repositories/any"} {
				want := 422
				if name == "broken JSON" {
					want = 400
				}
				var raw json.RawMessage
				c.requestVersion(t, domain.RoleAdmin, method, path, "*", body, want, &raw)
				if strings.Contains(string(raw), "private-value") || !strings.Contains(string(raw), `"message"`) {
					t.Errorf("%s with %s: %s", method, name, raw)
				}
			}
		}
		const token = "ghp_0123456789abcdefghijklmnopqrstuvwxyz"
		for body, want := range map[string]string{
			`{"slug":"a","name":"a","class":"read","url":"https://ada:private-value@example.invalid:port/?key=private-value"}`: `"expected string to be RFC 3986 uri","location":"body.url"`,
			`{"slug":"a","name":"a","class":"read","url":"https://example.invalid","` + token + `":1}`:                         `"unexpected property","location":"body.[redacted]"`,
		} {
			var raw json.RawMessage
			c.request(t, domain.RoleAdmin, "POST", "/mcp-servers", body, 422, &raw)
			if strings.Contains(string(raw), "private-value") || strings.Contains(string(raw), token) || !strings.Contains(string(raw), want) {
				t.Errorf("%s", raw)
			}
		}
	})
}

func TestRepositoryWorkflowSettings(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		c := newConsole(db, clk)
		c.Box, _ = secretbox.New(strings.Repeat("x", 32))
		const settings = `{"name":"deploy","url":"https://git.invalid/team/deploy","public":true,"branch":"read","changes":{"branch":"main","workflow":"apply.yml","paths":["apps/*.yaml"]`
		const full = settings + `,"token":"dispatch-only"}}`
		for _, bad := range []string{settings + "}}", strings.Replace(full, "apply.yml", "../apply.yml", 1), strings.Replace(full, `["apps/*.yaml"]`, "[]", 1), strings.Replace(full, "apps/*.yaml", "../apps/*", 1), strings.Replace(full, "main", "-wrong", 1)} {
			c.request(t, domain.RoleAdmin, "POST", "/repositories", bad, 422, nil)
		}
		var raw json.RawMessage
		tag := c.requestVersion(t, domain.RoleAdmin, "POST", "/repositories", "", full, 200, &raw)
		var repo domain.Repository
		must(t, json.Unmarshal(raw, &repo))
		if repo.Changes == nil || repo.Changes.Branch != "main" || strings.Contains(string(raw), "token") || strings.Contains(string(raw), "dispatch-only") {
			t.Fatal("wrong public settings")
		}
		path := "/repositories/" + repo.ID
		c.requestVersion(t, domain.RoleAdmin, "PUT", path, tag, strings.Replace(settings, "team/", "other/", 1)+"}}", 422, nil)
		if got := c.requestVersion(t, domain.RoleAdmin, "PUT", path, tag, settings+"}}", 200, nil); tag != got {
			t.Fatal("lost workflow credential")
		}
		if got := c.requestVersion(t, domain.RoleAdmin, "PUT", path, tag, strings.Replace(full, "dispatch-only", "new-token", 1), 200, nil); tag == got {
			t.Fatal("token change kept the version")
		}
	})
}
