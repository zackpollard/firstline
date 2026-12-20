package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/config"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/vault"
)

const password = "a long test password"

type fixture struct {
	*Service
	ctx  context.Context
	clk  *clock.Fake
	cfg  *config.Config
	logs *bytes.Buffer
}

func each(t *testing.T, test func(*testing.T, *fixture)) {
	t.Helper()
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		cfg, err := config.Load(func(string) (string, bool) { return "", false })
		must(t, err)
		box, err := secretbox.New(id.Token(""))
		must(t, err)
		logs := new(bytes.Buffer)
		d := Deps{Store: db, Config: cfg, Secrets: vault.New(db, box, nil), Clock: clk, Log: slog.New(slog.NewTextHandler(logs, nil))}
		test(t, &fixture{New(d), t.Context(), clk, cfg, logs})
	})
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func wantError(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("got %v, want %v", err, want)
	}
}

func invalid(t *testing.T, err error, field string) {
	t.Helper()
	var e *domain.InvalidError
	if !errors.As(err, &e) || e.Field != field {
		t.Fatalf("got %v, want invalid %s", err, field)
	}
}

var testHash = sync.OnceValues(func() (string, error) { return hashPassword(context.Background(), password) })

func (f *fixture) seed(t *testing.T, name string, role domain.Role, local bool) domain.User {
	t.Helper()
	u := domain.User{Name: name, Email: name + "@example.org", Role: role}
	if local {
		hash, err := testHash()
		must(t, err)
		u.PasswordHash = hash
	}
	must(t, f.store.PutUser(f.ctx, &u))
	return u
}

func (f *fixture) login(t *testing.T, u domain.User) *http.Cookie {
	t.Helper()
	got, c, err := f.Login(f.ctx, strings.ToUpper(u.Email), password, "Browser", "192.0.2.1:456")
	must(t, err)
	if got.ID != u.ID || !got.HasPassword || got.PasswordHash != "" || got.LastLoginAt == nil || !got.LastLoginAt.Equal(f.clk.Now()) {
		t.Fatalf("bad login for %s", u.ID)
	}
	return c
}

func (f *fixture) request(r *http.Request) (*Principal, *httptest.ResponseRecorder) {
	var p *Principal
	w := httptest.NewRecorder()
	f.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p = From(r.Context())
		w.WriteHeader(http.StatusNoContent)
	})).ServeHTTP(w, r)
	return p, w
}

func (f *fixture) who(c *http.Cookie) *Principal {
	r := httptest.NewRequest("GET", "/api/v1/me", nil)
	r.AddCookie(c)
	p, _ := f.request(r)
	return p
}

func (f *fixture) audit(t *testing.T, secret ...string) []domain.AuditEntry {
	t.Helper()
	entries, err := f.store.Audit(f.ctx, 0, 100)
	must(t, err)
	b, err := json.Marshal(entries)
	must(t, err)
	for _, v := range append(secret, password, "$argon2id$") {
		if strings.Contains(string(b), v) || strings.Contains(f.logs.String(), v) {
			t.Fatal("secret in audit or server log")
		}
	}
	for _, a := range entries {
		if a.Actor.ID == "" || a.ObjectID == "" || a.Action == "" {
			t.Fatal("incomplete audit", a)
		}
	}
	return entries
}
