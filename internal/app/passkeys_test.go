package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/api"
	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/passkey"
	"github.com/zackpollard/firstline/internal/passkey/passkeytest"
)

// browser keeps its cookies, unlike server.call. It can also claim another address, and hold a token.
type browser struct {
	s           *server
	cookies     map[string]string
	host, token string
	version     string // goes along as If-Match
	answer      string // what a passkey signed, for the next request
}

func (s *server) browser(session string) *browser {
	return &browser{s: s, cookies: map[string]string{"firstline_session": session}, host: "localhost:8080"}
}

func (b *browser) call(method, path string, body, out any) *httptest.ResponseRecorder {
	b.s.t.Helper()
	raw, err := json.Marshal(body)
	must(b.s.t, err)
	r := httptest.NewRequest(method, "/api/v1"+path, bytes.NewReader(raw))
	r.Host = b.host
	r.Header.Set("Origin", "http://localhost:8080")
	r.Header.Set("Content-Type", "application/json")
	if b.token != "" {
		r.Header.Set("Authorization", "Bearer "+b.token)
	}
	if b.version != "" {
		r.Header.Set("If-Match", b.version)
	}
	if b.answer != "" {
		r.Header.Set(auth.PasskeyHeader, b.answer)
		b.answer = ""
	}
	for name, value := range b.cookies {
		r.AddCookie(&http.Cookie{Name: name, Value: value})
	}
	w := httptest.NewRecorder()
	b.s.app.Handler().ServeHTTP(w, r)
	for _, c := range w.Result().Cookies() {
		b.cookies[c.Name] = c.Value
	}
	if out != nil {
		if w.Code != http.StatusOK {
			b.s.t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		must(b.s.t, json.Unmarshal(w.Body.Bytes(), out))
	}
	return w
}

func (b *browser) add(d *passkeytest.Device) (k domain.Passkey) {
	b.s.t.Helper()
	var q auth.PasskeyQuestion
	b.call("POST", "/me/passkeys/options", nil, &q)
	client, data, public := d.Create(q.Challenge)
	b.call("POST", "/me/passkeys", map[string]any{"id": q.ID, "name": "Laptop", "clientData": client, "authData": data, "publicKey": public}, &k)
	return k
}

func (b *browser) signIn(d *passkeytest.Device, u domain.User) *httptest.ResponseRecorder {
	b.s.t.Helper()
	var q auth.PasskeyQuestion
	b.call("POST", "/auth/passkey/options", nil, &q)
	client, data, signature := d.Use(q.Challenge)
	return b.call("POST", "/auth/passkey", map[string]any{"key": d.ID, "user": []byte(u.ID), "clientData": client, "authData": data, "signature": signature}, nil)
}

var here = passkey.Site{Domain: "localhost", Origin: "http://localhost:8080"}

func TestPasskeysOnTheWire(t *testing.T) {
	servers(t, func(s *server) {
		grace, session := s.person("grace@example.com", domain.RoleViewer)
		d, b, stranger := passkeytest.New(here), s.browser(session), s.browser("")
		options := func() (o api.SignInOptions) {
			stranger.call("GET", "/auth/options", nil, &o)
			return o
		}
		if o := options(); o.PasskeyAddress != here.Origin || o.Passkeys {
			s.t.Errorf("%+v", o)
		}
		k := b.add(d)
		if !options().Passkeys {
			s.t.Error("the login page doesn't know that somebody has one")
		}
		var list []domain.Passkey
		b.call("GET", "/me/passkeys", nil, &list)
		if len(list) != 1 || list[0].ID != k.ID || !list[0].Works || !bytes.Equal(list[0].Credential, d.ID) {
			s.t.Errorf("%+v", list)
		}
		if raw, err := json.Marshal(list); err != nil || strings.Contains(string(raw), "ublicKey") {
			s.t.Errorf("%s %v", raw, err)
		}

		w := stranger.signIn(d, grace)
		var u domain.User
		must(s.t, json.Unmarshal(w.Body.Bytes(), &u))
		if w.Code != http.StatusOK || u.ID != grace.ID || stranger.cookies["firstline_session"] == "" {
			s.t.Fatal(w.Code, w.Body)
		}
		var me api.Me
		stranger.call("GET", "/me", nil, &me)
		if me.User.ID != grace.ID || me.FreshUntil == nil || !me.FreshUntil.After(s.app.clock.Now()) {
			s.t.Errorf("%+v", me)
		}

		// Only admins see who has any.
		count := func(b *browser) int {
			var users []domain.User
			b.call("GET", "/users", nil, &users)
			for _, u := range users {
				if u.ID == grace.ID {
					return u.Passkeys
				}
			}
			return -1
		}
		admin := s.browser(s.cookie)
		if count(admin) != 1 || count(b) != 0 {
			s.t.Error("an admin sees", count(admin), "and a viewer", count(b))
		}

		b.call("PATCH", "/me/passkeys/"+k.ID, map[string]any{"name": "Work laptop"}, &k)
		if k.Name != "Work laptop" {
			s.t.Error(k.Name)
		}
		if w := b.call("DELETE", "/me/passkeys/"+k.ID, nil, nil); w.Code >= 300 {
			s.t.Error(w.Code, w.Body)
		}
		if w := stranger.call("GET", "/me", nil, nil); w.Code != http.StatusUnauthorized {
			s.t.Error("signed in with what's removed:", w.Code)
		}
		if w := stranger.signIn(d, grace); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "doesn't sign anybody in") {
			s.t.Error(w.Code, w.Body)
		}
	})
}

// A request can claim any address. Only the settings say where passkeys work.
func TestTheHostHeaderDoesNotCount(t *testing.T) {
	servers(t, func(s *server) {
		b := s.browser(s.cookie)
		b.host = "evil.example"
		evil := passkeytest.New(passkey.Site{Domain: "evil.example", Origin: "http://evil.example"})
		var q auth.PasskeyQuestion
		b.call("POST", "/me/passkeys/options", nil, &q)
		if q.Domain != "localhost" {
			s.t.Error("asked for", q.Domain)
		}
		client, data, public := evil.Create(q.Challenge)
		w := b.call("POST", "/me/passkeys", map[string]any{"id": q.ID, "name": "Laptop", "clientData": client, "authData": data, "publicKey": public}, nil)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "only work at http://localhost:8080") {
			s.t.Error(w.Code, w.Body)
		}
		var o api.SignInOptions
		b.call("GET", "/auth/options", nil, &o)
		if o.PasskeyAddress != here.Origin {
			s.t.Error(o.PasskeyAddress)
		}
	})
}

func TestWhoGetsNearPasskeys(t *testing.T) {
	servers(t, func(s *server) {
		grace, theirs := s.person("grace@example.com", domain.RoleViewer)
		d := passkeytest.New(here)
		k := s.browser(theirs).add(d)
		own := s.browser(s.cookie).add(passkeytest.New(here))
		_, secret, err := s.app.auth.CreateToken(s.t.Context(), domain.UserActor(s.admin.ID), "script", domain.ScopeAdmin, nil)
		must(s.t, err)
		token := s.browser("")
		token.token = secret
		if w := token.call("GET", "/users", nil, nil); w.Code != http.StatusOK {
			s.t.Fatal("the token doesn't work at all:", w.Code, w.Body)
		}
		old := s.browser(s.session(s.admin, s.app.clock.Now().Add(-10*time.Minute)))
		answer := map[string]any{"key": d.ID, "user": []byte(grace.ID), "clientData": []byte("{}"), "authData": []byte("x"), "signature": []byte("x")}
		created := map[string]any{"id": "pkr_1", "name": "x", "clientData": []byte("{}"), "authData": []byte("x"), "publicKey": []byte("x")}
		for _, c := range []struct {
			method, path  string
			body          any
			fresh, admins bool
		}{
			{"GET", "/me/passkeys", nil, false, false},
			{"POST", "/me/passkeys/options", nil, true, false},
			{"POST", "/me/passkeys", created, false, false},
			{"PATCH", "/me/passkeys/" + own.ID, map[string]any{"name": "x"}, false, false},
			{"DELETE", "/me/passkeys/" + own.ID, nil, true, false},
			{"DELETE", "/users/" + grace.ID + "/passkeys", nil, true, true},
			{"PATCH", "/users/" + grace.ID, map[string]any{"password": "a long enough one", "removePasskeys": true}, true, true},
			{"POST", "/auth/passkey/options", nil, false, false},
			{"POST", "/auth/passkey", answer, false, false},
		} {
			if w := token.call(c.method, c.path, c.body, nil); w.Code != http.StatusForbidden {
				s.t.Errorf("a token: %s %s: %d %s", c.method, c.path, w.Code, w.Body)
			}
			if !strings.HasPrefix(c.path, "/auth/") {
				if w := s.browser("").call(c.method, c.path, c.body, nil); w.Code != http.StatusUnauthorized {
					s.t.Errorf("nobody: %s %s: %d %s", c.method, c.path, w.Code, w.Body)
				}
			}
			if c.admins {
				if w := s.browser(theirs).call(c.method, c.path, c.body, nil); w.Code != http.StatusForbidden {
					s.t.Errorf("a viewer: %s %s: %d %s", c.method, c.path, w.Code, w.Body)
				}
			}
			if c.fresh {
				if w := old.call(c.method, c.path, c.body, nil); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), `"signInAgain":true`) {
					s.t.Errorf("an old sign-in: %s %s: %d %s", c.method, c.path, w.Code, w.Body)
				}
			}
		}
		// Somebody else's isn't found, whoever asks.
		if w := s.browser(s.cookie).call("DELETE", "/me/passkeys/"+k.ID, nil, nil); w.Code != http.StatusNotFound {
			s.t.Error(w.Code, w.Body)
		}
		keys, err := s.app.store.CountPasskeys(s.t.Context(), "localhost")
		if err != nil || keys[grace.ID] != 1 || keys[s.admin.ID] != 1 {
			s.t.Error("something is gone:", keys, err)
		}
	})
}

func TestAdminsRemoveSomebodysPasskeys(t *testing.T) {
	servers(t, func(s *server) {
		grace, theirs := s.person("grace@example.com", domain.RoleViewer)
		admin, path := s.browser(s.cookie), "/users/"+grace.ID
		d := passkeytest.New(here)
		s.browser(theirs).add(d)
		if w := admin.call("PATCH", path, map[string]any{"removePasskeys": true}, nil); w.Code != http.StatusUnprocessableEntity {
			s.t.Error("without a password:", w.Code, w.Body)
		}
		var u domain.User
		admin.call("PATCH", path, map[string]any{"password": "correct horse battery"}, &u)
		b := s.browser("")
		if w := b.signIn(d, grace); w.Code != http.StatusOK {
			s.t.Error("a new password took the passkey away:", w.Code, w.Body)
		}
		admin.call("PATCH", path, map[string]any{"password": "another long enough one", "removePasskeys": true}, &u)
		if w := b.call("GET", "/me", nil, nil); w.Code != http.StatusUnauthorized {
			s.t.Error("still signed in:", w.Code)
		}
		if w := b.signIn(d, grace); w.Code != http.StatusUnprocessableEntity {
			s.t.Error("still there:", w.Code, w.Body)
		}
		w := b.call("POST", "/auth/login", map[string]any{"email": grace.Email, "password": "another long enough one"}, nil)
		if w.Code != http.StatusOK {
			s.t.Fatal(w.Code, w.Body)
		}
		b.add(d)
		if w := admin.call("DELETE", path+"/passkeys", nil, nil); w.Code >= 300 {
			s.t.Error(w.Code, w.Body)
		}
		if w := b.call("GET", "/me", nil, nil); w.Code != http.StatusUnauthorized {
			s.t.Error("still signed in:", w.Code)
		}
	})
}
