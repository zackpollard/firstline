package auth

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/passkey/passkeytest"
)

// header is what a page sends along once a passkey has answered.
func header(d *passkeytest.Device, q PasskeyAsk) string {
	a := signedRequest{ID: q.ID, Key: d.ID}
	a.ClientData, a.AuthData, a.Signature = d.Use(q.Challenge)
	raw, _ := json.Marshal(a)
	return base64.RawURLEncoding.EncodeToString(raw)
}

// send is a request from the console, as its handler gets it.
func send(t *testing.T, s *Service, c *http.Cookie, answer, agent string) context.Context {
	t.Helper()
	r := httptest.NewRequest("POST", "/api/v1/anything", nil)
	r.Header.Set("Origin", s.deps.Config.PublicURL.String())
	r.Header.Set("User-Agent", agent)
	if c != nil {
		r.AddCookie(c)
	}
	if answer != "" {
		r.Header.Set(PasskeyHeader, answer)
	}
	var ctx context.Context
	w := httptest.NewRecorder()
	s.Middleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { ctx = context.WithoutCancel(r.Context()) })).ServeHTTP(w, r)
	if ctx == nil {
		t.Fatal(w.Code, w.Body)
	}
	return ctx
}

// toSign is what the console gets for a request that needs a passkey.
func (f *fixture) toSign(t *testing.T, ctx context.Context, action string) PasskeyAsk {
	t.Helper()
	q, err := f.AskToSign(ctx, &core.NeedsPasskey{Action: action, Shown: "shown"})
	must(t, err)
	return q
}

func TestAnAnswerComesWithItsRequest(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		u := f.seed(t, "ada", domain.RoleResponder, true)
		c, d := f.login(t, u), f.device()
		f.add(t, c, d)
		action := "approve tcl_1, once\ndocker_restart on web-1"
		q := f.toSign(t, send(t, f.Service, c, "", laptop), action)
		if q.Domain != "localhost" || len(q.Keys) != 1 || string(q.Keys[0]) != string(d.ID) || q.Action != "shown" || q.Why != "" {
			t.Fatalf("%+v", q)
		}
		f.clk.Advance(4 * time.Minute)
		ctx := send(t, f.Service, c, header(d, q), phone)
		got := SignedBy(ctx)
		if got == nil || got.UserID != u.ID || got.Action != action || got.Input != "" || got.Passkey.Name != "Laptop" || len(got.Passkey.PublicKey) == 0 {
			t.Fatalf("%+v", got)
		}
		lines := strings.Split(got.Statement, "\n")
		if len(lines) != 7 || lines[0] != "Firstline 1" || lines[1] != "at http://localhost:8080" || lines[2] != "by "+u.ID || !strings.HasPrefix(lines[3], "time 20") || len(lines[4]) != len("once ")+26 {
			t.Errorf("%q", lines)
		}
		keys, err := f.PasskeysOf(f.ctx, u.ID)
		must(t, err)
		if keys[0].PhoneUsedAt == nil || !keys[0].PhoneUsedAt.Equal(f.clk.Now()) || !keys[0].LastUsedAt.Equal(f.clk.Now()) {
			t.Errorf("%+v", keys[0])
		}
		// If that isn't enough, it was for something else.
		if again := f.toSign(t, ctx, "approve tcl_2, once"); again.Why != movedOn || again.ID == q.ID || string(again.Challenge) == string(q.Challenge) {
			t.Errorf("%+v", again)
		}
	})
}

func TestAnswersThatDoNotCount(t *testing.T) {
	const late, notYours = "That took longer than five minutes, or it was used before; try again.", "This passkey isn't one of yours here; use one from your profile."
	each(t, func(t *testing.T, f *fixture) {
		u, other := f.seed(t, "ada", domain.RoleAdmin, true), f.seed(t, "grace", domain.RoleAdmin, true)
		c, d, theirs, theirDevice := f.login(t, u), f.device(), f.login(t, other), f.device()
		f.add(t, c, d)
		f.add(t, theirs, theirDevice)
		second := f.login(t, u)
		ask := func(c *http.Cookie) PasskeyAsk {
			return f.toSign(t, send(t, f.Service, c, "", laptop), "approve tcl_1, once")
		}
		refused := func(what, why string, c *http.Cookie, answer string) {
			t.Helper()
			ctx := send(t, f.Service, c, answer, laptop)
			if got := SignedBy(ctx); got != nil {
				t.Errorf("%s: it counts: %+v", what, got)
			}
			if q := f.toSign(t, ctx, "approve tcl_1, once"); q.Why != why {
				t.Errorf("%s: %q", what, q.Why)
			}
		}
		once := header(d, ask(c))
		if SignedBy(send(t, f.Service, c, once, laptop)) == nil {
			t.Fatal("no answer counts")
		}
		refused("the same one twice", late, c, once)
		refused("another session of the same person", late, second, header(d, ask(c)))
		refused("another person", late, theirs, header(theirDevice, ask(c)))
		refused("another person's passkey", notYours, c, header(theirDevice, ask(c)))
		refused("a passkey that nobody has", notYours, c, header(f.device(), ask(c)))
		q := ask(c)
		f.clk.Advance(5 * time.Minute)
		refused("after five minutes", late, c, header(d, q))
		refused("nonsense", "That answer can't be read; try again.", c, "nonsense!")
		refused("a lot of it", "That answer can't be read; try again.", c, strings.Repeat("e30", 20000))

		q = ask(c)
		q.Challenge = append([]byte{q.Challenge[0] + 1}, q.Challenge[1:]...)
		refused("another challenge", late, c, header(d, q))
		lying := *d
		lying.Flags = passkeytest.Present
		refused("nobody checked who it was", "The passkey didn't check who you are; set a PIN for it, or use another one.", c, header(&lying, ask(c)))
		lying = *d
		lying.Signer = theirDevice.Signer
		refused("another key", "The passkey's signature is wrong.", c, header(&lying, ask(c)))
		lying = *d
		lying.Client = func(says map[string]any) { says["origin"] = "http://localhost:9000" }
		refused("another address with the same name", "Passkeys only work at http://localhost:8080.", c, header(&lying, ask(c)))

		// A token has nobody who could touch anything, and signing in has its own way.
		_, secret, err := f.CreateToken(f.as(t, c), domain.UserActor(u.ID), "script", domain.ScopeAdmin, nil)
		must(t, err)
		r := httptest.NewRequest("POST", "/api/v1/anything", nil)
		r.Header.Set("Authorization", "Bearer "+secret)
		r.Header.Set(PasskeyHeader, header(d, ask(c)))
		p, _ := f.request(r)
		if p == nil || p.Token == nil {
			t.Fatal("the token doesn't work")
		}
		if _, err := f.AskToSign(WithPrincipal(f.ctx, p), &core.NeedsPasskey{}); !errors.Is(err, domain.ErrForbidden) {
			t.Error(err)
		}
	})
}

// The row goes with the first request that has the answer, whichever replica gets it.
func TestASignatureCountsOnceOverAllReplicas(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		u, d := f.seed(t, "ada", domain.RoleAdmin, true), f.device()
		c := f.login(t, u)
		f.add(t, c, d)
		answer := header(d, f.toSign(t, send(t, f.Service, c, "", laptop), "approve tcl_1, once"))
		const replicas = 4
		counted, start := make(chan bool, replicas), make(chan struct{})
		for range replicas {
			replica := New(f.deps)
			go func() {
				<-start
				counted <- SignedBy(send(t, replica, c, answer, laptop)) != nil
			}()
		}
		close(start)
		n := 0
		for range replicas {
			if <-counted {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%d replicas took it", n)
		}
	})
}

// Whoever has a stolen session can start an approval. The question for it must not let them add a passkey.
func TestNoOtherQuestionAddsAPasskey(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		u := f.seed(t, "ada", domain.RoleAdmin, true)
		c := f.login(t, u)
		f.add(t, c, f.device())
		thief := f.device()
		for _, action := range []string{"approve tcl_1, once\nadd a passkey", "try my passkey"} {
			q := f.toSign(t, f.as(t, c), action)
			_, err := f.AddPasskey(f.as(t, c), u.ID, q.ID, "Mine", made(thief, PasskeyQuestion{Challenge: q.Challenge}))
			invalid(t, err, "passkey")
		}
		if keys, err := f.PasskeysOf(f.ctx, u.ID); err != nil || len(keys) != 1 {
			t.Errorf("%+v %v", keys, err)
		}
	})
}

// Somebody else signed in while the prompt was open, in another tab. What the first one agreed to isn't done
// in their name, and nobody would ask them.
func TestAnAnswerIsNotForWhoeverSignsInNext(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		must(t, f.store.TouchReplica(f.ctx, "rep_1", "1.0.0"))
		u, other := f.seed(t, "ada", domain.RoleAdmin, true), f.seed(t, "grace", domain.RoleAdmin, true)
		c, d, theirs := f.login(t, u), f.device(), f.login(t, other)
		f.add(t, c, d)
		must(t, f.turn(t, c, true, true))
		answer := func() string { return header(d, f.toSign(t, send(t, f.Service, c, "", laptop), "change it")) }
		if err := f.Unanswered(send(t, f.Service, theirs, answer(), laptop)); !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), "nothing was done") {
			t.Error(err)
		}
		must(t, f.Unanswered(send(t, f.Service, theirs, "", laptop)))
		must(t, f.Unanswered(send(t, f.Service, c, answer(), laptop)))
		// Whoever confirms with one is asked again, and hears why.
		must(t, f.Unanswered(send(t, f.Service, c, "nonsense", laptop)))
	})
}

func TestAPasskeyBegunBeforeItIsAskedFor(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		must(t, f.store.TouchReplica(f.ctx, "rep_1", "1.0.0"))
		u := f.seed(t, "ada", domain.RoleAdmin, true)
		c := f.login(t, u)
		f.add(t, c, f.device())
		thief := f.device()
		q, err := f.AskForNewPasskey(f.as(t, c), u.ID)
		must(t, err)
		must(t, f.turn(t, c, true, true))
		if _, err := f.AddPasskey(f.as(t, c), u.ID, q.ID, "Mine", made(thief, q)); !errors.Is(err, domain.ErrConflict) {
			t.Error("it was added:", err)
		}
		// With one that they have it works.
		confirmed := context.WithValue(f.as(t, c), confirmedKey{}, true)
		q, err = f.AskForNewPasskey(confirmed, u.ID)
		must(t, err)
		_, err = f.AddPasskey(f.as(t, c), u.ID, q.ID, "Spare", made(f.device(), q))
		must(t, err)
	})
}

func TestWhatPeopleHearWhenTheAddressChanges(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		must(t, f.store.TouchReplica(f.ctx, "rep_1", "1.0.0"))
		u := f.seed(t, "ada", domain.RoleAdmin, true)
		c := f.login(t, u)
		f.add(t, c, f.device())
		must(t, f.turn(t, c, true, true))
		f.hears(t, u)
		home := *f.cfg.PublicURL
		at := func(address string) []domain.AccountNotice {
			t.Helper()
			public := &home
			if address != "" {
				var err error
				public, err = url.Parse(address)
				must(t, err)
			}
			*f.cfg.PublicURL = *public
			f.Service = New(f.deps)
			must(t, f.AnnounceSigning(f.ctx))
			must(t, f.AnnounceSigning(f.ctx))
			list, err := f.store.AccountNotices(f.ctx)
			must(t, err)
			f.hears(t, u)
			return list
		}
		for range 2 { // back and forth, and each time they hear it once
			if got := at("https://new.example.com"); len(got) != 1 || !strings.Contains(got[0].Body, "it’s new.example.com now. Add one there") {
				t.Errorf("%+v", got)
			}
			// Another one at which there's no way to have any.
			for _, none := range []string{"http://firstline.lan:8080", "https://192.0.2.10"} {
				if got := at(none); len(got) != 1 || !strings.Contains(got[0].Body, none+" now, and browsers have no passkeys there") {
					t.Errorf("%+v", got)
				}
			}
			if got := at(""); len(got) != 0 {
				t.Errorf("%+v", got)
			}
		}
	})
}

func TestConfirmingAChange(t *testing.T) {
	const action = "Change a person: Sam (usr_2)\nPATCH /api/v1/users/usr_2"
	upgraded(t, func(t *testing.T, f *fixture, u domain.User, db *sql.DB) {
		c, d := f.login(t, u), f.device()
		f.add(t, c, d)
		_, err := f.Confirm(send(t, f.Service, c, "", laptop), action, []byte(`{"password":"hunter22hunter22"}`))
		needs, ok := errors.AsType[*core.NeedsPasskey](err)
		if !ok || needs.Action != action || needs.Shown != action || len(needs.Input) != 64 {
			t.Fatalf("%+v %v", needs, err)
		}
		sign := func() context.Context {
			q, err := f.AskToSign(send(t, f.Service, c, "", laptop), needs)
			must(t, err)
			return send(t, f.Service, c, header(d, q), laptop)
		}
		// The text is the same for every change to Sam. The hash isn't, and it says nothing about the password.
		_, err = f.Confirm(sign(), action, []byte(`{"password":"hunter22hunter22","role":"admin"}`))
		if again, ok := errors.AsType[*core.NeedsPasskey](err); !ok || again.Input == needs.Input {
			t.Errorf("%+v %v", again, err)
		}
		_, err = f.Confirm(sign(), "Change a person: Ada (usr_1)", []byte(`{"password":"hunter22hunter22"}`))
		if _, ok := errors.AsType[*core.NeedsPasskey](err); !ok {
			t.Error(err)
		}
		// An approval has no hash, and can't pass for a change either.
		q := f.toSign(t, f.as(t, c), action)
		_, err = f.Confirm(send(t, f.Service, c, header(d, q), laptop), action, []byte(`{"password":"hunter22hunter22"}`))
		if _, ok := errors.AsType[*core.NeedsPasskey](err); !ok {
			t.Error(err)
		}

		f.clk.Advance(time.Hour)
		ctx := sign()
		wantError(t, f.fresh(ctx), domain.ErrSignInAgain)
		ctx, err = f.Confirm(ctx, action, []byte(`{"password":"hunter22hunter22"}`))
		must(t, err)
		must(t, f.fresh(ctx))
		log, err := f.store.Audit(f.ctx, 0, 1)
		must(t, err)
		if a := log[0]; a.Action != "passkey.confirm" || a.ObjectName != "Laptop" || a.Actor != domain.UserActor(u.ID) || string(a.Data) != `{"change":"Change a person: Sam (usr_2)","request":"PATCH /api/v1/users/usr_2"}` {
			t.Errorf("%+v %s", a, a.Data)
		}
	})
}

func (f *fixture) turn(t *testing.T, c *http.Cookie, on, touched bool) error {
	t.Helper()
	ctx := f.as(t, c)
	if touched {
		ctx = context.WithValue(ctx, confirmedKey{}, true)
	}
	return f.SignApprovals(ctx, From(ctx).User.ID, on)
}

func TestTurningItOnAndOff(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		must(t, f.store.TouchReplica(f.ctx, "rep_1", "1.0.0"))
		u := f.seed(t, "ada", domain.RoleResponder, true)
		c := f.login(t, u)
		is := func(on, inForce bool) {
			t.Helper()
			gotOn, gotForce, err := f.Signs(f.ctx, u.ID)
			must(t, err)
			if gotOn != on || gotForce != inForce {
				t.Fatalf("on %v and in force %v, want %v and %v", gotOn, gotForce, on, inForce)
			}
		}
		is(false, false)
		if err := f.turn(t, c, true, false); !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), "Add a passkey first") {
			t.Error(err)
		}
		d := f.device()
		k := f.add(t, c, d)
		// A recent sign-in isn't enough for either.
		wantError(t, f.turn(t, c, true, false), domain.ErrForbidden)
		must(t, f.store.TouchReplica(f.ctx, "rep_2", "0.9.0"))
		if err := f.turn(t, c, true, true); !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), "being updated") {
			t.Error(err)
		}
		is(false, false)
		must(t, f.store.RemoveReplica(f.ctx, "rep_2"))
		must(t, f.turn(t, c, true, true))
		is(true, true)
		if log := f.audit(t); log[0].Action != "passkey.approvals" || log[0].ObjectID != u.ID || log[0].ObjectName != u.Name || string(log[0].Data) != `{"on":true}` {
			t.Errorf("%+v", log[0])
		}
		wantError(t, f.turn(t, c, false, false), domain.ErrForbidden)
		is(true, true)

		// Saving the account doesn't touch it, whoever does.
		saved, err := f.store.User(f.ctx, u.ID)
		must(t, err)
		saved.Name = "Ada L"
		must(t, f.store.PutUser(f.ctx, &saved))
		is(true, true)

		// The last one stays while it's on. One of several can go.
		confirmed := func() context.Context { return context.WithValue(f.as(t, c), confirmedKey{}, true) }
		if err := f.RemovePasskey(confirmed(), u.ID, k.ID); !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), "Turn off") {
			t.Error(err)
		}
		if keys, err := f.PasskeysOf(f.ctx, u.ID); err != nil || len(keys) != 1 {
			t.Errorf("%v %v", keys, err)
		}
		spare := f.add(t, c, f.device())
		must(t, f.RemovePasskey(confirmed(), u.ID, spare.ID))

		// One for an address that Firstline had before doesn't count.
		public, err := url.Parse("https://firstline.example.com")
		must(t, err)
		*f.cfg.PublicURL = *public
		f.Service = New(f.deps)
		c = f.login(t, u)
		is(true, false)
		f.logs.Reset()
		f.hears(t, u)
		must(t, f.AnnounceSigning(f.ctx))
		if !strings.Contains(f.logs.String(), "people=1 address=firstline.example.com") {
			t.Error(f.logs.String())
		}
		// They hear it once, not at every start.
		if got := f.hears(t, u); len(got) != 1 || !strings.HasPrefix(got[0], "Approving doesn’t ask for your passkey now: ") {
			t.Errorf("%q", got)
		}
		f.clk.Advance(40 * 24 * time.Hour)
		must(t, f.Prune(f.ctx))
		must(t, f.AnnounceSigning(f.ctx))
		if got := f.hears(t, u); len(got) != 0 {
			t.Errorf("told again: %q", got)
		}
		c = f.login(t, u)
		newer := f.add(t, c, f.device())
		is(true, true)
		f.logs.Reset()
		must(t, f.AnnounceSigning(f.ctx))
		if f.logs.Len() != 0 {
			t.Error(f.logs.String())
		}
		if err := f.RemovePasskey(confirmed(), u.ID, newer.ID); !errors.Is(err, domain.ErrConflict) {
			t.Error("the only one that works here went:", err)
		}
		must(t, f.RemovePasskey(confirmed(), u.ID, k.ID))
		must(t, f.turn(t, c, false, true))
		is(false, false)
		must(t, f.RemovePasskey(confirmed(), u.ID, newer.ID))
	})
}

// After the address changed nobody can sign, so a recent sign-in turns it off.
func TestTurningItOffWithoutAPasskeyForThisAddress(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		must(t, f.store.TouchReplica(f.ctx, "rep_1", "1.0.0"))
		u := f.seed(t, "ada", domain.RoleResponder, true)
		c := f.login(t, u)
		f.add(t, c, f.device())
		must(t, f.turn(t, c, true, true))
		*f.cfg.PublicURL = url.URL{Scheme: "https", Host: "firstline.example.com"}
		f.Service = New(f.deps)
		c = f.login(t, u)
		f.clk.Advance(10 * time.Minute)
		wantError(t, f.turn(t, c, false, false), domain.ErrSignInAgain)
		c = f.again(t, u, c)
		must(t, f.turn(t, c, false, false))
		if on, _, err := f.Signs(f.ctx, u.ID); err != nil || on {
			t.Error("still on", err)
		}
	})
}

// Whoever's passkeys are lost can't be asked for one.
func TestAResetTurnsItOff(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		must(t, f.store.TouchReplica(f.ctx, "rep_1", "1.0.0"))
		admin, u := f.seed(t, "ada", domain.RoleAdmin, true), f.seed(t, "grace", domain.RoleAdmin, true)
		for name, reset := range map[string]func(ctx context.Context) error{
			"an admin": func(ctx context.Context) error {
				_, err := f.RemovePasskeys(ctx, domain.UserActor(admin.ID), u.ID)
				return err
			},
			"a password": func(ctx context.Context) error { return f.resetWithPassword(ctx, admin, u) },
			"the server": func(context.Context) error { _, err := f.RemovePasskeys(f.ctx, domain.System, u.ID); return err },
		} {
			c := f.login(t, u)
			f.add(t, c, f.device())
			must(t, f.turn(t, c, true, true))
			must(t, reset(f.as(t, f.login(t, admin))))
			if on, _, err := f.Signs(f.ctx, u.ID); err != nil || on || f.who(c) != nil {
				t.Errorf("%s: on %v, signed in %v, %v", name, on, f.who(c) != nil, err)
			}
			// The server is nobody in particular, so this reads the log itself.
			entries, err := f.store.Audit(f.ctx, 0, 4)
			must(t, err)
			found := false
			for _, a := range entries {
				found = found || a.Action == "passkey.approvals" && a.ObjectID == u.ID && a.Actor != domain.UserActor(u.ID) && string(a.Data) == `{"on":false}`
			}
			if !found {
				t.Errorf("%s: %+v", name, entries)
			}
		}
	})
}

func (f *fixture) resetWithPassword(ctx context.Context, admin, u domain.User) error {
	now, err := f.store.User(ctx, u.ID)
	if err == nil {
		_, err = f.UpdateUserWithPassword(ctx, domain.UserActor(admin.ID), now, password, true)
	}
	return err
}
