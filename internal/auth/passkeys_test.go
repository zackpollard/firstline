package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/config"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/passkey"
	"github.com/zackpollard/firstline/internal/passkey/passkeytest"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/vault"
)

const (
	phone  = "Mozilla/5.0 (iPhone; CPU iPhone OS 26_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.1 Mobile/15E148 Safari/604.1"
	laptop = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/156.0.0.0 Safari/537.36"
)

func made(d *passkeytest.Device, q PasskeyQuestion) (a NewPasskey) {
	a.ClientData, a.AuthData, a.PublicKey = d.Create(q.Challenge)
	return a
}

func used(d *passkeytest.Device, u domain.User, q PasskeyQuestion) PasskeyAnswer {
	a := PasskeyAnswer{Key: d.ID, User: []byte(u.ID)}
	a.ClientData, a.AuthData, a.Signature = d.Use(q.Challenge)
	return a
}

func (f *fixture) device() *passkeytest.Device { return passkeytest.New(f.site()) }

// add adds a passkey in the browser with this session.
func (f *fixture) add(t *testing.T, c *http.Cookie, d *passkeytest.Device) domain.Passkey {
	t.Helper()
	ctx := f.as(t, c)
	u := From(ctx).User
	if must, err := f.MustSign(ctx, u.ID); err == nil && must {
		ctx = context.WithValue(ctx, confirmedKey{}, true) // the API asked for one that they have
	}
	q, err := f.AskForNewPasskey(ctx, u.ID)
	must(t, err)
	k, err := f.AddPasskey(ctx, u.ID, q.ID, "Laptop", made(d, q))
	must(t, err)
	return *k
}

// ask is the login page of a browser.
func (f *fixture) question(t *testing.T) (PasskeyQuestion, string) {
	t.Helper()
	q, c, err := f.AskWhoItIs(f.ctx)
	must(t, err)
	return q, c.Name + "=" + c.Value
}

func (f *fixture) loginWith(t *testing.T, d *passkeytest.Device, u domain.User, agent string) (*http.Cookie, error) {
	t.Helper()
	q, cookies := f.question(t)
	_, c, err := f.LoginWithPasskey(f.ctx, cookies, used(d, u, q), agent, "192.0.2.1:456")
	f.clk.Advance(10 * time.Second) // so that a refusal doesn't slow down the next
	return c, err
}

func (f *fixture) sessions(t *testing.T, u domain.User) int {
	t.Helper()
	list, err := f.store.ActiveSessions(f.ctx, u.ID, f.clk.Now())
	must(t, err)
	return len(list)
}

func TestSigningInWithAPasskey(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		u := f.seed(t, "ada", domain.RoleResponder, true)
		address, any, err := f.Passkeys(f.ctx)
		must(t, err)
		if address != "http://localhost:8080" || any {
			t.Fatalf("%q %v before anybody has one", address, any)
		}
		c, d := f.login(t, u), f.device()
		k := f.add(t, c, d)
		if k.Name != "Laptop" || !k.Works || k.Synced || k.LastUsedAt != nil || k.PhoneUsedAt != nil || string(k.Credential) != string(d.ID) {
			t.Fatalf("%+v", k)
		}
		if _, any, _ = f.Passkeys(f.ctx); !any {
			t.Error("nobody has one")
		}

		at := f.clk.Now()
		q, cookies := f.question(t)
		if len(q.Challenge) != 32 || q.Domain != "localhost" || q.ID != "" || q.Exclude != nil {
			t.Fatalf("%+v", q)
		}
		got, next, err := f.LoginWithPasskey(f.ctx, "theme=dark; "+cookies+"; other=1", used(d, u, q), laptop, "192.0.2.1:456")
		must(t, err)
		if got.ID != u.ID || got.PasswordHash != "" || !got.LastLoginAt.Equal(at) || next.Name != "firstline_session" {
			t.Fatalf("%+v %v", got, next)
		}
		must(t, f.fresh(f.as(t, next)))
		if log := f.audit(t, next.Value, c.Value); log[0].Action != "session.create" || string(log[0].Data) != `{"passkey":"Laptop"}` || log[1].Action != "passkey.add" || log[1].ObjectName != "Laptop" {
			t.Errorf("%+v", log[:2])
		}

		// It can be synced later, and then no longer. A phone counts apart.
		d.Flags |= passkeytest.CanSync | passkeytest.IsSynced
		f.clk.Advance(time.Hour)
		_, err = f.loginWith(t, d, u, phone)
		must(t, err)
		keys, err := f.PasskeysOf(f.ctx, u.ID)
		must(t, err)
		onPhone := at.Add(time.Hour)
		if k := keys[0]; len(keys) != 1 || !k.Synced || !k.LastUsedAt.Equal(onPhone) || !k.PhoneUsedAt.Equal(onPhone) {
			t.Errorf("%+v", keys)
		}
		d.Flags &^= passkeytest.IsSynced
		f.clk.Advance(time.Hour)
		_, err = f.loginWith(t, d, u, laptop)
		must(t, err)
		keys, err = f.PasskeysOf(f.ctx, u.ID)
		must(t, err)
		if k := keys[0]; k.Synced || !k.LastUsedAt.After(onPhone) || !k.PhoneUsedAt.Equal(onPhone) {
			t.Errorf("%+v", keys)
		}
	})
}

// Signing in again in the same browser ends the session that it had, like a password does.
func TestAPasskeyReplacesTheSession(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		u, d := f.seed(t, "ada", domain.RoleAdmin, true), f.device()
		c := f.login(t, u)
		f.add(t, c, d)
		f.clk.Advance(time.Hour)
		wantError(t, f.fresh(f.as(t, c)), domain.ErrSignInAgain)
		q, cookies := f.question(t)
		_, next, err := f.LoginWithPasskey(f.as(t, c), cookies, used(d, u, q), laptop, "")
		must(t, err)
		must(t, f.fresh(f.as(t, next)))
		if f.who(c) != nil || f.sessions(t, u) != 1 {
			t.Error("the old session goes on")
		}
	})
}

// Whoever saw an answer, or sent it twice, gets nothing from it.
func TestAnAnswerCountsOnceOverAllReplicas(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		u, d := f.seed(t, "ada", domain.RoleAdmin, true), f.device()
		f.add(t, f.login(t, u), d)
		before := f.sessions(t, u)
		q, cookies := f.question(t)
		answer := used(d, u, q)
		const replicas = 4
		results := make(chan error, replicas)
		start := make(chan struct{})
		for range replicas {
			replica := New(f.deps)
			go func() {
				<-start
				_, _, err := replica.LoginWithPasskey(f.ctx, cookies, answer, laptop, "192.0.2.1:456")
				results <- err
			}()
		}
		close(start)
		worked := 0
		for range replicas {
			if err := <-results; err == nil {
				worked++
			} else {
				invalid(t, err, "passkey")
			}
		}
		if worked != 1 || f.sessions(t, u) != before+1 {
			t.Errorf("%d replicas took it, and there are %d more sessions", worked, f.sessions(t, u)-before)
		}
	})
}

func TestWhatDoesNotSignIn(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		u, other := f.seed(t, "ada", domain.RoleAdmin, true), f.seed(t, "grace", domain.RoleAdmin, true)
		disabled, moved := f.seed(t, "hank", domain.RoleAdmin, true), f.seed(t, "ines", domain.RoleAdmin, true)
		d, theirs, hanks, old, removed := f.device(), f.device(), f.device(), f.device(), f.device()
		c := f.login(t, u)
		f.add(t, c, d)
		gone := f.add(t, c, removed)
		must(t, f.RemovePasskey(f.as(t, c), u.ID, gone.ID))
		f.add(t, f.login(t, other), theirs)
		f.add(t, f.login(t, disabled), hanks)
		f.add(t, f.login(t, moved), old)
		disabled.Disabled = true
		must(t, f.store.PutUser(f.ctx, &disabled))
		// What if it was made for an address that Firstline had before?
		keys, err := f.store.DeletePasskeys(f.ctx, moved.ID, "")
		must(t, err)
		keys[0].Domain = "old.example.com"
		must(t, f.store.InsertPasskey(f.ctx, keys[0]))

		_, err = f.loginWith(t, d, u, laptop) // what works
		must(t, err)
		entries, sessions := len(f.audit(t)), f.sessions(t, u)

		later := func(by time.Duration) func(*testing.T, *PasskeyAnswer, *string) {
			return func(*testing.T, *PasskeyAnswer, *string) { f.clk.Advance(by) }
		}
		site := f.site()
		at := func(origin string) *passkeytest.Device {
			copied := *d
			copied.Site = passkey.Site{Domain: site.Domain, Origin: origin}
			return &copied
		}
		unknown, unverified := f.device(), *d
		unverified.Flags = passkeytest.Present
		impostor := f.device()
		impostor.ID = d.ID // it knows which key to name, and hasn't got it
		for _, tc := range []struct {
			name   string
			device *passkeytest.Device
			user   domain.User
			change func(*testing.T, *PasskeyAnswer, *string)
			says   string
		}{
			{"a passkey that nobody added", unknown, u, nil, "doesn't sign anybody in"},
			{"one that was removed", removed, u, nil, "doesn't sign anybody in"},
			{"somebody else's", theirs, u, nil, "doesn't sign anybody in"},
			{"one without saying whose", d, domain.User{}, nil, "doesn't sign anybody in"},
			{"the ID of one, with another key", impostor, u, nil, "doesn't sign anybody in"},
			{"one of a disabled account", hanks, disabled, nil, "doesn't sign anybody in"},
			{"one for the old address", old, moved, nil, "doesn't sign anybody in"},
			{"one used at another site", at("https://evil.example"), u, nil, "only work at http://localhost:8080"},
			{"one used at another port", at("http://localhost:9090"), u, nil, "only work at http://localhost:8080"},
			{"one that didn't check who it is", &unverified, u, nil, "didn't check who you are"},
			{"an answer after five minutes", d, u, later(5 * time.Minute), "longer than five minutes"},
			{"no cookie", d, u, func(_ *testing.T, _ *PasskeyAnswer, c *string) { *c = "" }, "longer than five minutes"},
			{"a cookie that somebody made up", d, u, func(_ *testing.T, _ *PasskeyAnswer, c *string) { *c = "firstline_passkey=v1.bm9wZQ" }, "longer than five minutes"},
			{"the cookie of another browser", d, u, func(t *testing.T, _ *PasskeyAnswer, c *string) { _, *c = f.question(t) }, "longer than five minutes"},
			{"another signature", d, u, func(_ *testing.T, a *PasskeyAnswer, _ *string) { a.Signature[len(a.Signature)-1] ^= 1 }, "doesn't sign anybody in"},
			{"nothing at all", d, u, func(_ *testing.T, a *PasskeyAnswer, _ *string) { *a = PasskeyAnswer{} }, "doesn't sign anybody in"},
		} {
			q, cookies := f.question(t)
			a := used(tc.device, tc.user, q)
			if tc.change != nil {
				tc.change(t, &a, &cookies)
			}
			got, c, err := f.LoginWithPasskey(f.ctx, cookies, a, laptop, "192.0.2.1:456")
			var e *domain.InvalidError
			if !errors.As(err, &e) || !strings.Contains(e.Message, tc.says) || got != nil || c != nil {
				t.Errorf("%s: %v", tc.name, err)
			}
			f.clk.Advance(10 * time.Second)
		}

		// Four and a half minutes are fine.
		q, cookies := f.question(t)
		answer := used(d, u, q)
		later(5*time.Minute-time.Millisecond)(t, nil, nil)
		if len(f.audit(t)) != entries || f.sessions(t, u) != sessions {
			t.Error("a refused passkey left something behind")
		}
		_, _, err = f.LoginWithPasskey(f.ctx, cookies, answer, laptop, "192.0.2.1:456")
		must(t, err)
		_, _, err = f.LoginWithPasskey(f.ctx, cookies, answer, laptop, "192.0.2.1:456")
		invalid(t, err, "passkey")
	})
}

// Somebody can remove the passkey, end the session or disable the account while an answer is being checked.
func TestWhatChangesWhileAPasskeyIsChecked(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		u, d := f.seed(t, "ada", domain.RoleAdmin, true), f.device()
		f.add(t, f.login(t, u), d)
		q, cookies := f.question(t)
		result := make(chan error, 1)
		must(t, f.store.AuthTx(f.ctx, func(ctx context.Context) error {
			if _, err := f.store.DeletePasskeys(ctx, u.ID, ""); err != nil {
				return err
			}
			go func() {
				_, _, err := f.LoginWithPasskey(f.ctx, cookies, used(d, u, q), laptop, "192.0.2.1:456")
				result <- err
			}()
			time.Sleep(200 * time.Millisecond) // it still sees the passkey, and then waits for this transaction
			return nil
		}))
		invalid(t, <-result, "passkey")

		for what, change := range map[string]func(){
			"the session ends":        func() { must(t, f.store.DeleteOtherSessions(f.ctx, u.ID, "")) },
			"the account is disabled": func() { u.Disabled = true; must(t, f.store.PutUser(f.ctx, &u)) },
		} {
			u.Disabled = false
			must(t, f.store.PutUser(f.ctx, &u))
			ctx := f.as(t, f.login(t, u))
			q, err := f.AskForNewPasskey(ctx, u.ID)
			must(t, err)
			deps := f.deps
			deps.Clock = &interrupted{Clock: f.clk, by: change}
			_, err = New(deps).AddPasskey(ctx, u.ID, q.ID, "Laptop", made(f.device(), q))
			wantError(t, err, domain.ErrForbidden)
			if keys, err := f.store.Passkeys(f.ctx, u.ID); err != nil || len(keys) != 0 {
				t.Errorf("%s, and a passkey was added: %v", what, err)
			}
		}
	})
}

// interrupted is a clock that changes something between the first look at it and the second.
type interrupted struct {
	clock.Clock
	by   func()
	seen int
}

func (i *interrupted) Now() time.Time {
	if i.seen++; i.seen == 2 {
		i.by()
	}
	return i.Clock.Now()
}

func TestPasskeyLimits(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		u, d := f.seed(t, "ada", domain.RoleAdmin, true), f.device()
		f.add(t, f.login(t, u), d)
		try := func(d *passkeytest.Device, addr string) error {
			q, cookies := f.question(t)
			_, _, err := f.LoginWithPasskey(f.ctx, cookies, used(d, u, q), laptop, addr)
			return err
		}
		// Somebody who guesses passwords from the same network doesn't get in the way.
		_, _, err := f.Login(f.ctx, u.Email, "wrong", "", "192.0.2.1:1")
		invalid(t, err, "password")
		must(t, try(d, "192.0.2.1:1"))

		invalid(t, try(f.device(), "192.0.2.1:1"), "passkey")
		if err := try(d, "192.0.2.1:2"); err == nil || !strings.Contains(err.Error(), "too many attempts") {
			t.Error("not slowed down:", err)
		}
		must(t, try(d, "192.0.2.2:1"))
		f.clk.Advance(250 * time.Millisecond)
		must(t, try(d, "192.0.2.1:1"))
		must(t, try(d, "192.0.2.1:1"))
	})
}

func TestAddingAPasskey(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		u, other := f.seed(t, "ada", domain.RoleViewer, true), f.seed(t, "grace", domain.RoleAdmin, true)
		c, elsewhere, graces := f.login(t, u), f.login(t, u), f.login(t, other)
		ask := func() PasskeyQuestion {
			t.Helper()
			q, err := f.AskForNewPasskey(f.as(t, c), u.ID)
			must(t, err)
			if q.ID == "" || len(q.Challenge) != 32 || q.Domain != "localhost" {
				t.Fatalf("%+v", q)
			}
			return q
		}
		first := f.device()
		f.add(t, c, first)
		if q := ask(); len(q.Exclude) != 1 || string(q.Exclude[0]) != string(first.ID) {
			t.Errorf("the browser isn't told what there is: %+v", q.Exclude)
		}
		count := func() int {
			t.Helper()
			keys, err := f.PasskeysOf(f.ctx, u.ID)
			must(t, err)
			return len(keys)
		}

		// Only the session that was asked, only that person, once and in time.
		q := ask()
		_, err := f.AddPasskey(f.as(t, elsewhere), u.ID, q.ID, "x", made(f.device(), q))
		invalid(t, err, "passkey")
		_, err = f.AddPasskey(f.as(t, graces), other.ID, q.ID, "x", made(f.device(), q))
		invalid(t, err, "passkey")
		_, err = f.store.TakePasskeyRequest(f.ctx, q.ID, other.ID, From(f.as(t, c)).SessionID, f.clk.Now())
		wantError(t, err, domain.ErrNotFound)
		_, err = f.AddPasskey(f.as(t, graces), u.ID, q.ID, "x", made(f.device(), q))
		wantError(t, err, domain.ErrForbidden)
		_, err = f.AddPasskey(f.as(t, c), u.ID, q.ID, " ", made(f.device(), q))
		invalid(t, err, "name")
		if count() != 1 {
			t.Fatal("one of them worked")
		}
		_, err = f.AddPasskey(f.as(t, c), u.ID, q.ID, " Second ", made(f.device(), q))
		must(t, err)
		_, err = f.AddPasskey(f.as(t, c), u.ID, q.ID, "x", made(f.device(), q))
		invalid(t, err, "passkey")
		q = ask()
		f.clk.Advance(5 * time.Minute)
		_, err = f.AddPasskey(f.as(t, c), u.ID, q.ID, "x", made(f.device(), q))
		invalid(t, err, "passkey")

		// A question is used up by a wrong answer too.
		c = f.again(t, u, c)
		evil := f.device()
		evil.Site.Origin = "https://evil.example"
		q = ask()
		_, err = f.AddPasskey(f.as(t, c), u.ID, q.ID, "x", made(evil, q))
		invalid(t, err, "passkey")
		_, err = f.AddPasskey(f.as(t, c), u.ID, q.ID, "x", made(f.device(), q))
		invalid(t, err, "passkey")
		if count() != 2 {
			t.Fatal("one of them worked")
		}

		// Nobody can add somebody else's again, which would sign that person out of it.
		graces = f.again(t, other, graces)
		q, err = f.AskForNewPasskey(f.as(t, graces), other.ID)
		must(t, err)
		_, err = f.AddPasskey(f.as(t, graces), other.ID, q.ID, "x", made(first, q))
		wantError(t, err, domain.ErrConflict)

		// It takes a recent sign-in to ask. Whoever was asked has five minutes, however old it gets.
		f.clk.Advance(10*time.Minute - time.Second)
		q = ask()
		f.clk.Advance(time.Second)
		_, err = f.AskForNewPasskey(f.as(t, c), u.ID)
		wantError(t, err, domain.ErrSignInAgain)
		_, err = f.AddPasskey(f.as(t, c), u.ID, q.ID, "Third", made(f.device(), q))
		must(t, err)

		c = f.again(t, u, c)
		for i := count(); i < maxPasskeys-1; i++ {
			f.add(t, c, f.device())
		}
		a, b := ask(), ask()
		_, err = f.AddPasskey(f.as(t, c), u.ID, a.ID, "x", made(f.device(), a))
		must(t, err)
		_, err = f.AddPasskey(f.as(t, c), u.ID, b.ID, "x", made(f.device(), b))
		wantError(t, err, domain.ErrConflict)
		_, err = f.AskForNewPasskey(f.as(t, c), u.ID)
		wantError(t, err, domain.ErrConflict)
		if count() != maxPasskeys {
			t.Error(count())
		}
	})
}

// Neither a token nor nobody can do anything with passkeys, also one that an admin made.
func TestPasskeysAreForPeople(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		admin, d := f.seed(t, "ada", domain.RoleAdmin, true), f.device()
		grace := f.seed(t, "grace", domain.RoleViewer, true)
		c := f.login(t, admin)
		k := f.add(t, c, d)
		q, cookies := f.question(t)
		token := f.as(t, c)
		p := *From(token)
		p.Token, p.SessionID = &domain.APIToken{ID: "tok_1", Scope: domain.ScopeAdmin}, ""
		for name, ctx := range map[string]context.Context{"a token": WithPrincipal(f.ctx, &p), "somebody else": f.as(t, f.login(t, grace))} {
			for what, err := range map[string]error{
				"list":   second(f.PasskeysOf(ctx, admin.ID)),
				"ask":    second(f.AskForNewPasskey(ctx, admin.ID)),
				"add":    second(f.AddPasskey(ctx, admin.ID, "pkr_1", "x", NewPasskey{})),
				"rename": second(f.RenamePasskey(ctx, admin.ID, k.ID, "x")),
				"remove": f.RemovePasskey(ctx, admin.ID, k.ID),
				"reset":  second(f.RemovePasskeys(ctx, domain.UserActor(admin.ID), grace.ID)),
			} {
				if !errors.Is(err, domain.ErrForbidden) {
					t.Errorf("%s can %s: %v", name, what, err)
				}
			}
		}
		ctx := WithPrincipal(f.ctx, &p)
		_, _, err := f.AskWhoItIs(ctx)
		wantError(t, err, domain.ErrForbidden)
		_, _, err = f.LoginWithPasskey(ctx, cookies, used(d, admin, q), laptop, "")
		wantError(t, err, domain.ErrForbidden)
		// The command line has no session to add one in.
		_, err = f.AskForNewPasskey(f.ctx, admin.ID)
		wantError(t, err, domain.ErrForbidden)
	})
}

func second[T any](_ T, err error) error { return err }

func TestRemovingAPasskey(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		admin, u := f.seed(t, "ada", domain.RoleAdmin, true), f.seed(t, "grace", domain.RoleResponder, true)
		c, d, lost := f.login(t, u), f.device(), f.device()
		kept := f.add(t, c, d)
		k := f.add(t, c, lost)
		stolen, err := f.loginWith(t, lost, u, phone)
		must(t, err)
		admins := f.login(t, admin)
		f.add(t, admins, f.device())

		got, err := f.RenamePasskey(f.as(t, c), u.ID, k.ID, " Pixel 9 ")
		must(t, err)
		if got.Name != "Pixel 9" || got.LastUsedAt == nil {
			t.Errorf("%+v", got)
		}
		_, err = f.RenamePasskey(f.as(t, c), u.ID, k.ID, "two\nlines")
		invalid(t, err, "name")
		_, err = f.RenamePasskey(f.as(t, admins), admin.ID, k.ID, "mine")
		wantError(t, err, domain.ErrNotFound)

		wantError(t, f.RemovePasskey(f.as(t, admins), admin.ID, k.ID), domain.ErrNotFound)
		wantError(t, f.RemovePasskey(f.as(t, c), u.ID, ""), domain.ErrNotFound)
		must(t, f.RemovePasskey(f.as(t, c), u.ID, k.ID))
		if f.who(stolen) != nil {
			t.Error("the lost phone is still signed in")
		}
		if f.who(c) == nil || f.who(admins) == nil {
			t.Error("somebody was signed out who shouldn't be")
		}
		_, err = f.loginWith(t, lost, u, phone)
		invalid(t, err, "passkey")
		if log := f.audit(t); log[0].Action != "passkey.remove" || log[0].ObjectName != "Pixel 9" || log[0].Actor != domain.UserActor(u.ID) || string(log[0].Data) != "{}" {
			t.Errorf("%+v", log[0])
		}
		again, err := f.loginWith(t, d, u, laptop)
		must(t, err)
		f.clk.Advance(10 * time.Minute)
		wantError(t, f.RemovePasskey(f.as(t, again), u.ID, kept.ID), domain.ErrSignInAgain)

		// An admin's reset.
		by := domain.UserActor(admin.ID)
		_, err = f.RemovePasskeys(f.as(t, admins), by, u.ID)
		wantError(t, err, domain.ErrSignInAgain)
		admins = f.again(t, admin, admins)
		_, err = f.RemovePasskeys(f.as(t, admins), by, admin.ID)
		wantError(t, err, domain.ErrConflict)
		_, err = f.RemovePasskeys(f.as(t, admins), by, "usr_nobody")
		wantError(t, err, domain.ErrNotFound)
		_, err = f.RemovePasskeys(f.as(t, again), domain.UserActor(u.ID), admin.ID)
		wantError(t, err, domain.ErrForbidden)
		n, err := f.RemovePasskeys(f.as(t, admins), by, u.ID)
		must(t, err)
		if n != 1 || f.who(c) != nil || f.who(again) != nil || f.who(admins) == nil {
			t.Errorf("removed %d, and left the wrong sessions", n)
		}
		if log := f.audit(t); log[0].Action != "passkey.remove" || log[0].Actor != by || string(log[0].Data) != `{"account":"grace"}` {
			t.Errorf("%+v", log[0])
		}
		// Without any, nobody is signed out for nothing.
		c = f.login(t, u)
		n, err = f.RemovePasskeys(f.as(t, admins), by, u.ID)
		must(t, err)
		if n != 0 || f.who(c) == nil {
			t.Error("removed what isn't there")
		}
		// The command line removes anybody's, also the only admin's.
		n, err = f.RemovePasskeys(f.ctx, domain.System, admin.ID)
		must(t, err)
		if n != 1 || f.who(admins) != nil {
			t.Errorf("the command removed %d", n)
		}
	})
}

// hears are the titles of what waits to be told, and whom, since the last look.
func (f *fixture) hears(t *testing.T, u domain.User) []string {
	t.Helper()
	list, err := f.store.AccountNotices(f.ctx)
	must(t, err)
	var got []string
	for _, v := range list {
		if v.UserID != u.ID {
			t.Errorf("%s hears it: %+v", v.UserID, v)
		}
		if v.Title == "" || v.Body == "" {
			t.Errorf("%+v", v)
		}
		got = append(got, v.Title+": "+strings.SplitAfter(v.Body, ".")[0])
		must(t, f.store.EndAccountNotice(f.ctx, v.ID, f.clk.Now()))
	}
	return got
}

// Somebody else could be in their session.
func TestPeopleHearWhatChangesAboutTheirPasskeys(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		must(t, f.store.TouchReplica(f.ctx, "rep_1", "1.0.0"))
		admin, u := f.seed(t, "ada", domain.RoleAdmin, true), f.seed(t, "grace", domain.RoleResponder, true)
		c := f.login(t, u)
		hears := func(want ...string) {
			t.Helper()
			if got := f.hears(t, u); !slices.Equal(got, want) {
				t.Errorf("hears %q, want %q", got, want)
			}
		}
		k := f.add(t, c, f.device())
		hears("A passkey was added to your account: “Laptop” can sign in as you now.")
		_, err := f.RenamePasskey(f.as(t, c), u.ID, k.ID, "Pixel 9")
		must(t, err)
		must(t, f.turn(t, c, true, true))
		hears()
		must(t, f.turn(t, c, false, true))
		hears("Approving doesn’t ask for your passkey any more: That was turned off in your profile.")
		must(t, f.turn(t, c, false, true))
		hears()
		wantError(t, f.RemovePasskey(f.as(t, c), u.ID, "pky_nobody"), domain.ErrNotFound)
		hears()
		must(t, f.RemovePasskey(f.as(t, c), u.ID, k.ID))
		hears("A passkey was removed from your account: “Pixel 9” can’t sign in as you any more, and other browsers were signed out.")

		// An admin's reset is one message, also for several keys and with the switch on.
		f.add(t, c, f.device())
		f.add(t, c, f.device())
		must(t, f.turn(t, c, true, true))
		f.hears(t, u)
		_, err = f.RemovePasskeys(f.as(t, f.login(t, admin)), domain.UserActor(admin.ID), u.ID)
		must(t, err)
		hears("Your passkeys were removed: An admin did that.")

		// Without any there's nothing to remove, and the switch stays for when there's a new one.
		must(t, f.store.SetSignsApprovals(f.ctx, u.ID, true))
		n, err := f.RemovePasskeys(f.ctx, domain.System, u.ID)
		must(t, err)
		if on, _, err := f.Signs(f.ctx, u.ID); err != nil || n != 0 || !on {
			t.Errorf("removed %d, and it's on: %v %v", n, on, err)
		}
		hears()
		must(t, f.store.SetSignsApprovals(f.ctx, u.ID, false))

		// So is a new password that takes them along. Without any there's nothing to say.
		c = f.login(t, u)
		f.add(t, c, f.device())
		f.hears(t, u)
		for _, want := range [][]string{{"Your passkeys were removed: An admin did that."}, nil} {
			ctx := f.as(t, f.login(t, admin))
			before, err := f.store.User(ctx, u.ID)
			must(t, err)
			_, err = f.UpdateUserWithPassword(ctx, domain.UserActor(admin.ID), before, password, true)
			must(t, err)
			hears(want...)
		}
	})
}

// An admin who sets a password because somebody's provider is down leaves the passkeys alone. For a lost
// phone they go too, in one step.
func TestANewPasswordAndThePasskeys(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		admin, u := f.seed(t, "ada", domain.RoleAdmin, true), f.seed(t, "grace", domain.RoleResponder, true)
		c, d := f.login(t, u), f.device()
		f.add(t, c, d)
		for _, remove := range []bool{false, true} {
			f.clk.Advance(time.Hour)
			ctx := f.as(t, f.login(t, admin))
			before, err := f.store.User(ctx, u.ID)
			must(t, err)
			_, err = f.UpdateUserWithPassword(ctx, domain.UserActor(admin.ID), before, password, remove)
			must(t, err)
			if f.who(c) != nil {
				t.Error("still signed in")
			}
			c, err = f.loginWith(t, d, u, laptop)
			if (err != nil) != remove {
				t.Errorf("with removing %v: %v", remove, err)
			}
			if remove {
				continue
			}
		}
		must(t, f.ResetPassword(f.ctx, domain.System, admin.ID, password))
	})
}

// A passkey can disappear without Firstline knowing, so it doesn't count for the last way in.
func TestTheLastAdminNeedsMoreThanAPasskey(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		p := newIssuer(t, f)
		c := p.signOn(t, map[string]any{"realm": map[string]any{"groups": "firstline-admin"}}, "/app/")
		admin := f.who(c).User
		f.add(t, c, f.device())
		_, err := f.UnlinkSSO(f.as(t, c), domain.UserActor(admin.ID), admin.ID)
		wantError(t, err, domain.ErrConflict)

		f.cfg.OIDC.Issuer = ""
		f.Service = New(f.deps)
		needed, err := f.SetupNeeded(f.ctx)
		must(t, err)
		if !needed {
			t.Error("an admin with only a passkey counts as one who can sign in")
		}
	})
}

// Somebody whose only way in is a passkey has their account. A provider that vouches for the same email
// address doesn't get it, just like one with a password.
func TestAnAccountWithAPasskeyIsTaken(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		p := newIssuer(t, f)
		u, d := f.seed(t, "a", domain.RoleViewer, true), f.device()
		f.add(t, f.login(t, u), d)
		u.PasswordHash = ""
		must(t, f.store.PutUser(f.ctx, &u))
		p.signOn(t, nil, "/app/login?error=account")
		// They can link it themselves.
		c, err := f.loginWith(t, d, u, laptop)
		must(t, err)
		h := p.startFlow(t, "link=1", c, nil)
		p.finish(t, h, c, "/app/")
	})
}

func TestPasskeysAtAnotherAddress(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		u, d := f.seed(t, "ada", domain.RoleAdmin, true), f.device()
		k := f.add(t, f.login(t, u), d)
		move := func(address string) {
			t.Helper()
			public, err := url.Parse(address)
			must(t, err)
			*f.cfg.PublicURL = *public
			f.Service = New(f.deps)
		}

		move("https://firstline.example.com")
		address, any, err := f.Passkeys(f.ctx)
		must(t, err)
		counts, err := f.CountPasskeys(f.ctx)
		must(t, err)
		keys, err := f.PasskeysOf(f.ctx, u.ID)
		must(t, err)
		if address != "https://firstline.example.com" || any || len(counts) != 0 || len(keys) != 1 || keys[0].Works || keys[0].Domain != "localhost" {
			t.Errorf("%q %v %v %+v", address, any, counts, keys)
		}
		_, err = f.loginWith(t, d, u, laptop)
		invalid(t, err, "passkey")
		// The same device makes a new one here, so the old one isn't among those it's told about.
		ctx := f.as(t, f.login(t, u))
		q, err := f.AskForNewPasskey(ctx, u.ID)
		must(t, err)
		if q.Domain != "firstline.example.com" || len(q.Exclude) != 0 {
			t.Errorf("%+v", q)
		}
		must(t, f.RemovePasskey(ctx, u.ID, k.ID))

		for _, none := range []string{"http://firstline.lan", "https://192.0.2.10", "http://192.0.2.10:8080"} {
			move(none)
			if address, any, err := f.Passkeys(f.ctx); err != nil || address != "" || any {
				t.Errorf("%s: %q %v %v", none, address, any, err)
			}
			_, _, err = f.AskWhoItIs(f.ctx)
			wantError(t, err, domain.ErrConflict)
			_, err = f.AskForNewPasskey(f.as(t, f.login(t, u)), u.ID)
			wantError(t, err, domain.ErrConflict)
		}
	})
}

// A cookie can only be used over HTTPS where there is any, and no other page can set it.
func TestThePasskeyCookie(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		public, err := url.Parse("https://firstline.example.com")
		must(t, err)
		*f.cfg.PublicURL = *public
		q, c, err := f.AskWhoItIs(f.ctx)
		must(t, err)
		if c.Name != "__Host-firstline_passkey" || !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.MaxAge != 300 || c.Path != "/" {
			t.Errorf("%+v", c)
		}
		if strings.Contains(c.Value, id.Hint(string(q.Challenge))) {
			t.Error("it isn't sealed")
		}
		// Another site could otherwise sign somebody in as the attacker.
		for _, path := range []string{"/api/v1/auth/passkey", "/api/v1/auth/passkey/options"} {
			for origin, ok := range map[string]bool{"https://firstline.example.com": true, "https://evil.example": false, "": false} {
				r := httptest.NewRequest("POST", path, nil)
				if origin != "" {
					r.Header.Set("Origin", origin)
				}
				if _, w := f.request(r); (w.Code == http.StatusNoContent) != ok {
					t.Errorf("%s from %q: %d", path, origin, w.Code)
				}
			}
		}
	})
}

// upgraded is an installation of 0.12.1 with somebody in it, in this version.
func upgraded(t *testing.T, test func(t *testing.T, f *fixture, u domain.User, db *sql.DB)) {
	t.Helper()
	hash, err := testHash()
	must(t, err)
	rows := fmt.Sprintf(`INSERT INTO users (id, email, name, role, password_hash, created_at, updated_at) VALUES ('usr_1', 'ada@example.org', 'Ada', 'admin', '%s', 1, 1);
		INSERT INTO sessions (id, token_hash, user_id, user_agent, created_at, last_seen_at, expires_at) VALUES ('ses_1', '%s', 'usr_1', '', %d, %[3]d, %d);`,
		hash, id.Hash("before"), storetest.Start.UnixMilli(), storetest.Start.Add(24*time.Hour).UnixMilli())
	storetest.UpgradedSQL(t, 11, rows, func(t *testing.T, s *store.Store, clk *clock.Fake, db *sql.DB) {
		cfg, err := config.Load(func(string) (string, bool) { return "", false })
		must(t, err)
		box, err := secretbox.New(id.Token(""))
		must(t, err)
		log := slog.New(slog.DiscardHandler)
		f := &fixture{Service: New(Deps{Store: s, Config: cfg, Secrets: vault.New(s, box, nil), Clock: clk, Log: log}), ctx: t.Context(), clk: clk, cfg: cfg}
		u, err := s.User(t.Context(), "usr_1")
		must(t, err)
		test(t, f, u, db)
	})
}

func TestPasskeysAfterTheUpgrade(t *testing.T) {
	upgraded(t, func(t *testing.T, f *fixture, u domain.User, _ *sql.DB) {
		if address, any, err := f.Passkeys(f.ctx); err != nil || address == "" || any {
			t.Errorf("%q %v %v", address, any, err)
		}
		before := &http.Cookie{Name: "firstline_session", Value: "before"}
		_, err := f.AskForNewPasskey(f.as(t, before), u.ID)
		wantError(t, err, domain.ErrSignInAgain)
		d := f.device()
		f.add(t, f.again(t, u, before), d)
		_, err = f.loginWith(t, d, u, laptop)
		must(t, err)
	})
}

// Strangers can send what they like to the login page.
func TestNonsenseLeavesNoRow(t *testing.T) {
	upgraded(t, func(t *testing.T, f *fixture, u domain.User, db *sql.DB) {
		d := f.device()
		f.add(t, f.login(t, u), d)
		f.question(t) // makes the secret that seals the cookies, once
		before := storetest.Dump(t, db)
		impostor := f.device()
		impostor.ID = d.ID
		for i := range 1000 {
			q, cookies := f.question(t)
			var a PasskeyAnswer
			switch i % 4 {
			case 0:
				a = PasskeyAnswer{Key: []byte("nonsense"), User: []byte(u.ID), ClientData: []byte("{}"), AuthData: make([]byte, 40), Signature: []byte("x")}
			case 1:
				a = used(impostor, u, q)
			case 2:
				a = used(d, domain.User{ID: "usr_2"}, q)
			case 3:
				cookies = "firstline_passkey=nonsense"
				a = used(d, u, q)
			}
			_, _, err := f.LoginWithPasskey(f.ctx, cookies, a, laptop, "192.0.2.1:456")
			invalid(t, err, "passkey")
			f.clk.Advance(10 * time.Second)
		}
		after := storetest.Dump(t, db)
		for _, table := range slices.Sorted(maps.Keys(after)) {
			if after[table] != before[table] {
				t.Errorf("%s changed:\n%s", table, after[table])
			}
		}
		if len(before["passkeys"]) == 0 || before["secrets"] == "" {
			t.Error("the dump has nothing to compare")
		}
	})
}

func TestPruningPasskeys(t *testing.T) {
	upgraded(t, func(t *testing.T, f *fixture, u domain.User, db *sql.DB) {
		c, d := f.login(t, u), f.device()
		f.add(t, c, d)
		_, err := f.AskForNewPasskey(f.as(t, c), u.ID)
		must(t, err)
		f.clk.Advance(time.Minute)
		_, err = f.loginWith(t, d, u, laptop)
		must(t, err)
		left := func(leases, requests int) {
			t.Helper()
			must(t, f.Prune(f.ctx))
			tables := storetest.Dump(t, db)
			if got, asked := strings.Count(tables["leases"], "passkey:"), strings.Count(tables["passkey_requests"], "add a passkey"); got != leases || asked != requests {
				t.Errorf("%d used answers and %d questions are left, want %d and %d", got, asked, leases, requests)
			}
		}
		left(1, 1)
		f.clk.Advance(4*time.Minute - 10*time.Second)
		left(1, 0)
		f.clk.Advance(time.Minute)
		left(0, 0)
		// A question goes with its session.
		c = f.again(t, u, c)
		_, err = f.AskForNewPasskey(f.as(t, c), u.ID)
		must(t, err)
		left(0, 1)
		// Whoever asks again and again doesn't fill the table, and the newest question still works.
		var q PasskeyQuestion
		for range 30 {
			q, err = f.AskForNewPasskey(f.as(t, c), u.ID)
			must(t, err)
		}
		left(0, 20)
		_, err = f.AddPasskey(f.as(t, c), u.ID, q.ID, "Newest", made(f.device(), q))
		must(t, err)
		left(0, 19)
		_, err = f.Logout(f.as(t, c), From(f.as(t, c)).SessionID)
		must(t, err)
		left(0, 0)
	})
}
