package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/config"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// as is a request from whoever has this session.
func (f *fixture) as(t *testing.T, c *http.Cookie) context.Context {
	t.Helper()
	p := f.who(c)
	if p == nil {
		t.Fatal("the session is over")
	}
	return WithPrincipal(f.ctx, p)
}

// again signs in in the browser that has this session.
func (f *fixture) again(t *testing.T, u domain.User, c *http.Cookie) *http.Cookie {
	t.Helper()
	_, next, err := f.Login(f.as(t, c), u.Email, password, "Browser", "192.0.2.1:456")
	must(t, err)
	return next
}

// Whoever has an admin's session, and not the password, can't use it to get in some other way.
func TestWhatNeedsAFreshSignIn(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		admin := f.seed(t, "admin", domain.RoleAdmin, true)
		by := domain.UserActor(admin.ID)
		subject := "https://provider.example.org#grace"
		grace := f.seed(t, "grace", domain.RoleResponder, true)
		grace.OIDCSubject = &subject
		must(t, f.store.PutUser(f.ctx, &grace))
		hank := f.seed(t, "hank", domain.RoleViewer, true)
		hank.Disabled = true
		must(t, f.store.PutUser(f.ctx, &hank))

		change := func(who domain.User, edit func(*domain.User)) func(context.Context) error {
			return func(ctx context.Context) error {
				u, err := f.store.User(ctx, who.ID)
				must(t, err)
				edit(&u)
				_, err = f.UpdateUser(ctx, by, u)
				return err
			}
		}
		needs := []struct {
			what string
			do   func(context.Context) error
		}{
			{"add a person", func(ctx context.Context) error {
				_, err := f.CreateUser(ctx, by, domain.User{Name: "New", Email: "new@example.org", Role: domain.RoleAdmin}, password)
				return err
			}},
			{"set a password", func(ctx context.Context) error {
				u, err := f.store.User(ctx, grace.ID)
				must(t, err)
				_, err = f.UpdateUserWithPassword(ctx, by, u, "another long password", false)
				return err
			}},
			{"change a role", change(grace, func(u *domain.User) { u.Role = domain.RoleAdmin })},
			{"change an address", change(grace, func(u *domain.User) { u.Email = "thief@example.org" })},
			{"disable an account", change(grace, func(u *domain.User) { u.Disabled = true })},
			{"enable an account", change(hank, func(u *domain.User) { u.Disabled = false })},
			{"unlink single sign-on", func(ctx context.Context) error { _, err := f.UnlinkSSO(ctx, by, grace.ID); return err }},
		}

		// Somebody at the command line has the server. A request from nobody isn't one of them.
		must(t, f.fresh(f.ctx))
		wantError(t, f.fresh(WithPrincipal(f.ctx, nil)), domain.ErrSignInAgain)

		c := f.login(t, admin)
		// Being there doesn't make a sign-in any younger.
		f.clk.Advance(6 * time.Minute)
		must(t, f.fresh(f.as(t, c)))
		f.clk.Advance(4*time.Minute - time.Millisecond)
		must(t, f.fresh(f.as(t, c)))
		f.clk.Advance(time.Millisecond)
		before := len(f.audit(t))
		for _, tc := range needs {
			if err := tc.do(f.as(t, c)); !errors.Is(err, domain.ErrSignInAgain) {
				t.Errorf("%s with an old sign-in: %v", tc.what, err)
			}
		}
		got, err := f.store.User(f.ctx, grace.ID)
		must(t, err)
		if !got.UpdatedAt.Equal(grace.UpdatedAt) || len(f.audit(t)) != before {
			t.Error("something was changed all the same")
		}
		// Neither does it take one to change what lets nobody in, nor to take something away.
		must(t, change(grace, func(u *domain.User) { u.Name = "Grace" })(f.as(t, c)))
		gone := f.seed(t, "gone", domain.RoleViewer, true)
		must(t, f.DeleteUser(f.as(t, c), by, gone.ID))

		fresh := f.again(t, admin, c)
		if f.who(c) != nil {
			t.Error("the session that was replaced goes on")
		}
		for _, tc := range needs {
			if err := tc.do(f.as(t, fresh)); err != nil {
				t.Errorf("%s right after signing in: %v", tc.what, err)
			}
		}
		f.audit(t, fresh.Value, c.Value)
	})
}

// Under People, admins would get around having to know their password. That's so however fresh they are.
func TestYourOwnPasswordTakesTheCurrentOne(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		admin := f.seed(t, "admin", domain.RoleAdmin, true)
		c := f.login(t, admin)
		_, err := f.UpdateUserWithPassword(f.as(t, c), domain.UserActor(admin.ID), admin, "another long password", false)
		invalid(t, err, "password")
		f.clk.Advance(time.Hour)
		invalid(t, f.SetPassword(f.as(t, c), admin.ID, "wrong", "another long password"), "current")
		f.clk.Advance(time.Second)
		must(t, f.SetPassword(f.as(t, c), admin.ID, password, "another long password"))
	})
}

func TestTheFirstPasswordNeedsAFreshSignIn(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		p := newIssuer(t, f)
		c := p.signOn(t, nil, "/app/")
		id := f.who(c).User.ID
		f.clk.Advance(10 * time.Minute)
		wantError(t, f.SetPassword(f.as(t, c), id, "", password), domain.ErrSignInAgain)
		u, err := f.store.User(f.ctx, id)
		must(t, err)
		if u.HasPassword {
			t.Fatal("set it all the same")
		}
		fresh := p.finish(t, p.startFlow(t, "again=1", c, nil), c, "/app/")
		if f.who(c) != nil {
			t.Error("the session that was replaced goes on")
		}
		must(t, f.SetPassword(f.as(t, fresh), id, "", password))
	})
}

// It starts by following a link, so there's no page to say no to. The browser comes back to the login page.
func TestLinkingNeedsAFreshSignIn(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		p := newIssuer(t, f)
		u := f.seed(t, "a", domain.RoleAdmin, true)
		c := f.login(t, u)
		f.clk.Advance(10 * time.Minute)
		w := p.get("start?link=1&next=/app/me", c)
		if got := w.Header().Get("Location"); got != "/app/login?again=1&error=recent&next=%2Fapp%2Fme" || len(w.Result().Cookies()) != 0 {
			t.Fatal(got, w.Result().Cookies())
		}
		c = f.again(t, u, c)
		p.finish(t, p.startFlow(t, "link=1&next=/app/me", c, nil), c, "/app/me")
		if !f.who(c).User.SSOLinked {
			t.Fatal("not linked right after signing in")
		}
	})
}

func TestWhenTheProviderLastAsked(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		p := newIssuer(t, f)
		now := f.clk.Now()
		never := time.Time{}
		for _, tc := range []struct {
			name     string
			authTime any
			// When it counts as having been, for a sign-in and for signing in again. The zero time isn't known.
			usual, again time.Time
			refused      bool
		}{
			{"just now", now.Unix(), now, now, false},
			{"five minutes ago", now.Add(-5 * time.Minute).Unix(), now.Add(-5 * time.Minute), now.Add(-5 * time.Minute), false},
			{"ten minutes ago", now.Add(-10 * time.Minute).Unix(), now.Add(-10 * time.Minute), never, true},
			{"yesterday", now.Add(-24 * time.Hour).Unix(), now.Add(-24 * time.Hour), never, true},
			{"in the future", now.Add(24 * time.Hour).Unix(), now, now, false},
			{"never, for all we can read", 1e300, now, now, false},
			{"not said", nil, never, now, false},
			{"zero", 0, never, now, false},
			{"in words", "yesterday", never, now, false},
		} {
			claims := map[string]any{"auth_time": tc.authTime}
			sessionAt := func(c *http.Cookie) time.Time {
				v, err := f.store.SessionByHash(f.ctx, id.Hash(c.Value))
				must(t, err)
				if want := now.Before(v.SignedInAt.Add(10 * time.Minute)); (f.fresh(f.as(t, c)) == nil) != want {
					t.Errorf("%s: fresh is %v", tc.name, !want)
				}
				return v.SignedInAt
			}
			c := p.signOn(t, claims, "/app/")
			if got := sessionAt(c); !got.Equal(tc.usual) {
				t.Errorf("%s: signed in at %s, want %s", tc.name, got, tc.usual)
			}
			f.logs.Reset()
			h := p.startFlow(t, "again=1&next="+url.QueryEscape("/app/me#password"), c, claims)
			if tc.refused {
				if p.finish(t, h, c, "/app/login?again=1&error=unasked&next=%2Fapp%2Fme%23password"); f.who(c) == nil {
					t.Errorf("%s: the refusal ended the session", tc.name)
				}
				continue
			}
			next := p.finish(t, h, c, "/app/me#password")
			if got := sessionAt(next); !got.Equal(tc.again) {
				t.Errorf("%s: signed in again at %s, want %s", tc.name, got, tc.again)
			}
			if said := strings.Contains(f.logs.String(), "left out auth_time"); said != tc.usual.IsZero() {
				t.Errorf("%s: the log says that it's missing: %v", tc.name, said)
			}
		}
	})
}

// The identity token is signed. What userinfo says about the time isn't taken for it.
func TestTheTimeOnlyComesFromTheToken(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		p := newIssuer(t, f)
		p.userinfo = map[string]any{"sub": "subject", "email": "a@example.org", "email_verified": true, "auth_time": f.clk.Now().Unix()}
		c := p.signOn(t, map[string]any{"auth_time": nil, "email": nil}, "/app/")
		wantError(t, f.fresh(f.as(t, c)), domain.ErrSignInAgain)
	})
}

// A provider that remembers the browser would let whoever has it through.
func TestSigningInAgainMakesTheProviderAsk(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		p := newIssuer(t, f)
		for params, asks := range map[string]bool{"": false, "again=1": true} {
			dest, err := url.Parse(p.get("start?" + params).Header().Get("Location"))
			must(t, err)
			q := dest.Query()
			if got := q.Get("prompt") == "login" && q.Get("max_age") == "600"; got != asks || q.Has("max_age") != asks || q.Has("prompt") != asks {
				t.Errorf("%q leads to %s", params, dest.RawQuery)
			}
		}
	})
}

// Whoever is signed in during the upgrade stays so, and proves who they are when it matters.
func TestSessionsFromBeforeAreNotFresh(t *testing.T) {
	for name, version := range map[string]int{"0.12.1": 11, "0.14.0": 12} {
		t.Run(name, func(t *testing.T) {
			now := storetest.Start.UnixMilli()
			insert := func(token string) string {
				return fmt.Sprintf(`INSERT INTO sessions (id, token_hash, user_id, user_agent, created_at, last_seen_at, expires_at)
					VALUES ('%s', '%s', 'usr_1', '', %d, %d, %d);`, token, id.Hash(token), now, now, now+time.Hour.Milliseconds())
			}
			rows := `INSERT INTO users (id, email, name, role, password_hash, created_at, updated_at) VALUES ('usr_1', 'a@example.org', 'A', 'admin', 'x', 1, 1);` + insert("before")
			storetest.UpgradedSQL(t, version, rows, func(t *testing.T, s *store.Store, clk *clock.Fake, db *sql.DB) {
				// A replica of the older version still runs, and signs somebody in.
				_, err := db.Exec(insert("during"))
				must(t, err)
				cfg, err := config.Load(func(string) (string, bool) { return "", false })
				must(t, err)
				f := &fixture{Service: New(Deps{Store: s, Config: cfg, Clock: clk}), ctx: t.Context(), clk: clk, cfg: cfg}
				for _, token := range []string{"before", "during"} {
					c := &http.Cookie{Name: "firstline_session", Value: token}
					wantError(t, f.fresh(f.as(t, c)), domain.ErrSignInAgain)
				}
			})
		})
	}
}
