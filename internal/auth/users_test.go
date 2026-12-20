package auth

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

func TestSetup(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		u := f.seed(t, "managed", domain.RoleAdmin, false)
		u.Managed = true
		must(t, f.store.PutUser(f.ctx, &u))
		needed, err := f.SetupNeeded(f.ctx)
		must(t, err)
		if !needed {
			t.Fatal("passwordless admin prevented setup")
		}
		must(t, f.AnnounceSetup(f.ctx))
		token, err := f.deps.Secrets.Secret(f.ctx, core.SecretSetupToken)
		must(t, err)
		if token == "" || !strings.Contains(f.logs.String(), token) || !strings.Contains(f.logs.String(), "http://localhost:8080/app/setup") {
			t.Fatal("missing setup instructions")
		}
		f.logs.Reset()
		must(t, New(f.deps).AnnounceSetup(f.ctx))
		if !strings.Contains(f.logs.String(), token) {
			t.Fatal("replica used a different token")
		}
		f.cfg.SetupToken = "configured"
		_, err = f.Setup(f.ctx, "", u, password)
		wantError(t, err, domain.ErrForbidden)
		for _, bad := range []string{token, "wrong"} {
			_, err = f.Setup(f.ctx, bad, u, password)
			invalid(t, err, "token")
		}
		results := make(chan error, 2)
		for _, email := range []string{"a@example.org", "b@example.org"} {
			go func() {
				_, err := New(f.deps).Setup(f.ctx, "configured", domain.User{ID: u.ID, Managed: true, Disabled: true, Email: email, Name: "A", Role: domain.RoleViewer}, password)
				results <- err
			}()
		}
		a, b := <-results, <-results
		if a != nil {
			a, b = b, a
		}
		must(t, a)
		wantError(t, b, domain.ErrConflict)
		f.Service = New(f.deps)
		users, err := f.store.Users(f.ctx)
		must(t, err)
		if len(users) != 2 || users[0].Role != domain.RoleAdmin || !users[0].HasPassword || users[0].Managed || users[0].Disabled {
			t.Fatal("first admin was not created exactly once")
		}
		needed, err = f.SetupNeeded(f.ctx)
		must(t, err)
		f.logs.Reset()
		must(t, f.AnnounceSetup(f.ctx))
		if needed || f.logs.Len() != 0 {
			t.Fatal("setup still active")
		}
		_, err = f.Setup(f.ctx, "configured", u, password)
		wantError(t, err, domain.ErrConflict)
		if entries := f.audit(t, token, "configured"); len(entries) != 1 || entries[0].Actor.ID != users[0].ID {
			t.Fatal(entries)
		}
	})
}

func TestLastAdmin(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		a := f.seed(t, "a", domain.RoleAdmin, true)
		by := domain.UserActor(a.ID)
		b := f.seed(t, "b", domain.RoleAdmin, false)
		c := f.seed(t, "c", domain.RoleAdmin, true)
		c.Disabled = true
		must(t, f.store.PutUser(f.ctx, &c))
		for _, field := range []string{"role", "disabled", "delete"} {
			var err error
			change := a
			switch field {
			case "role":
				change.Role = domain.RoleViewer
			case "disabled":
				change.Disabled = true
			case "delete":
				err = f.DeleteUser(f.ctx, by, a.ID)
			}
			if field != "delete" {
				_, err = f.UpdateUser(f.ctx, by, change)
			}
			wantError(t, err, domain.ErrConflict)
		}
		f.cfg.OIDC.Issuer = "https://issuer.example.org"
		sub := f.cfg.OIDC.Issuer + "#b"
		b.OIDCSubject = &sub
		must(t, f.store.PutUser(f.ctx, &b))
		results := make(chan error, 2)
		for _, u := range []domain.User{a, b} {
			go func() {
				u.Role = domain.RoleViewer
				_, err := New(f.deps).UpdateUser(f.ctx, domain.UserActor(u.ID), u)
				results <- err
			}()
		}
		first, second := <-results, <-results
		if first != nil {
			first, second = second, first
		}
		must(t, first)
		wantError(t, second, domain.ErrConflict)
		got, err := f.store.User(f.ctx, b.ID)
		must(t, err)
		if got.Role != domain.RoleAdmin {
			got.Role = domain.RoleAdmin
			must(t, f.store.PutUser(f.ctx, &got))
			must(t, f.DeleteUser(f.ctx, by, a.ID))
		}
		_, err = f.UnlinkSSO(f.ctx, domain.UserActor(b.ID), b.ID)
		wantError(t, err, domain.ErrConflict)
	})
}

func TestProfileAndManaged(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		admin := f.seed(t, "admin", domain.RoleAdmin, true)
		by := domain.UserActor(admin.ID)
		u, err := f.CreateUser(f.ctx, by, domain.User{Name: "User", Email: "Test@Example.org", Role: domain.RoleViewer, PasswordHash: "bad", Managed: true}, "")
		must(t, err)
		if u.Managed || u.HasPassword || u.Email != "test@example.org" || u.Timezone != "UTC" {
			t.Fatal("creation trusted protected fields")
		}
		self := domain.UserActor(u.ID)
		_, err = f.UpdateUser(f.ctx, self, admin)
		wantError(t, err, domain.ErrForbidden)
		_, err = f.CreateUser(f.ctx, self, *u, "")
		wantError(t, err, domain.ErrForbidden)
		u.Name = "Edited"
		u.Timezone = "Europe/London"
		u.Hours = []domain.HoursWindow{{Days: []int{0, 6}, Start: "23:00", End: "02:00"}}
		u.PasswordHash = "injected"
		u.OIDCSubject = &u.Email
		u, err = f.UpdateUser(f.ctx, self, *u)
		must(t, err)
		if u.Name != "Edited" || u.HasPassword || u.SSOLinked {
			t.Fatal("profile changed credentials")
		}
		for _, edit := range []func(*domain.User){
			func(u *domain.User) { u.Email = "new@example.org" },
			func(u *domain.User) { u.Role = domain.RoleAdmin },
			func(u *domain.User) { u.Disabled = true },
		} {
			changed := *u
			edit(&changed)
			_, err = f.UpdateUser(f.ctx, self, changed)
			wantError(t, err, domain.ErrForbidden)
		}
		u.Managed = true
		u.ManagedFields.Name = true
		must(t, f.store.PutUser(f.ctx, u))
		u.Name = "Forbidden"
		_, err = f.UpdateUser(f.ctx, by, *u)
		wantError(t, err, domain.ErrManaged)
		wantError(t, f.DeleteUser(f.ctx, by, u.ID), domain.ErrManaged)
		_, err = f.UnlinkSSO(f.ctx, by, u.ID)
		wantError(t, err, domain.ErrManaged)
		u.Name = "Edited"
		u.Hours = nil
		u.Timezone = "UTC"
		_, err = f.UpdateUser(f.ctx, self, *u)
		must(t, err)
		must(t, f.ResetPassword(f.ctx, by, u.ID, password))
		got, err := f.store.User(f.ctx, u.ID)
		must(t, err)
		if !got.Managed || !got.HasPassword || got.Timezone != "UTC" || len(got.Hours) != 0 {
			t.Fatal("managed preferences")
		}
		entries := f.audit(t)
		if len(entries) != 4 || entries[0].Actor != by || entries[1].Actor != self {
			t.Fatal(entries)
		}
	})
}

func TestUserValidation(t *testing.T) {
	base := domain.User{Name: "A", Email: "a@example.org", Timezone: "UTC", Role: domain.RoleViewer}
	for _, w := range []domain.HoursWindow{
		{Days: nil, Start: "09:00", End: "10:00"},
		{Days: []int{0, 0}, Start: "09:00", End: "10:00"},
		{Days: []int{-1}, Start: "09:00", End: "10:00"},
		{Days: []int{7}, Start: "09:00", End: "10:00"},
		{Days: []int{0}, Start: "9:00", End: "10:00"},
		{Days: []int{0}, Start: "24:00", End: "10:00"},
		{Days: []int{0}, Start: "00:00", End: "24:01"},
		{Days: []int{0}, Start: "00:00", End: "23:60"},
	} {
		u := base
		u.Hours = []domain.HoursWindow{w}
		invalid(t, validateUser(&u), "hours")
	}
	u := base
	u.Hours = []domain.HoursWindow{{Days: []int{0}, Start: "00:00", End: "24:00"}}
	must(t, validateUser(&u))
	for _, zone := range []string{"", "Mars/West"} {
		u.Timezone = zone
		invalid(t, validateUser(&u), "timezone")
	}
	u = base
	u.Email = "Display <a@example.org>"
	invalid(t, validateUser(&u), "email")
	u = base
	u.Role = "owner"
	invalid(t, validateUser(&u), "role")
	u = base
	u.Name = " "
	invalid(t, validateUser(&u), "name")
}

func TestAccountAndAuditRollback(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		a := f.seed(t, "a", domain.RoleAdmin, true)
		err := f.store.Tx(f.ctx, func(ctx context.Context) error {
			_, err := f.CreateUser(ctx, domain.UserActor(a.ID), domain.User{Email: "lost@example.org", Name: "Lost", Role: domain.RoleViewer}, "")
			must(t, err)
			return context.Canceled
		})
		wantError(t, err, context.Canceled)
		f.Service = New(f.deps)
		_, err = f.store.UserByEmail(f.ctx, "lost@example.org")
		wantError(t, err, domain.ErrNotFound)
		if len(f.audit(t)) != 0 {
			t.Fatal("audit survived rollback")
		}
	})
}

func TestGeneratedSetupToken(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		must(t, f.AnnounceSetup(f.ctx))
		token, err := f.deps.Secrets.Secret(f.ctx, core.SecretSetupToken)
		must(t, err)
		u, err := New(f.deps).Setup(f.ctx, token, domain.User{Email: "admin@example.org", Name: "Admin"}, password)
		must(t, err)
		if u.Role != domain.RoleAdmin || !u.HasPassword || u.PasswordHash != "" {
			t.Fatal("setup result")
		}
		f.logs.Reset()
		f.audit(t, token)
	})
}

func TestAwkwardProfileText(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		by := domain.UserActor(f.seed(t, "owner", domain.RoleAdmin, true).ID)
		for _, tc := range []struct {
			field string
			edit  func(*domain.User)
		}{
			{"name", func(u *domain.User) { u.Name = "A\x00" }},
			{"name", func(u *domain.User) { u.Name = "A\r\nBcc: b@example.org" }},
			{"timezone", func(u *domain.User) { u.Timezone = "Local" }}, // differs between replicas
			{"email", func(u *domain.User) { u.Email = strings.Repeat("a", 300) + "@example.org" }},
		} {
			u := domain.User{Name: "A", Email: "a@example.org", Role: domain.RoleViewer}
			tc.edit(&u)
			_, err := f.CreateUser(f.ctx, by, u, "")
			invalid(t, err, tc.field)
		}
		_, _, err := f.CreateToken(f.ctx, by, "ci\x00", domain.ScopeRead, nil)
		invalid(t, err, "name")
	})
}

// The API reads a person, applies the edit and writes the whole row back.
func TestStaleEditDoesNotRestoreARole(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		p := newIssuer(t, f)
		by := domain.UserActor(f.seed(t, "owner", domain.RoleAdmin, true).ID)
		groups := func(v string) map[string]any { return map[string]any{"realm": map[string]any{"groups": v}} }
		p.signOn(t, groups("firstline-admin"), "/app/")
		loaded, err := f.store.UserByOIDCSubject(f.ctx, p.url+"#subject")
		must(t, err)
		p.signOn(t, groups("firstline-viewer"), "/app/") // the provider takes admin away, in the same millisecond
		loaded.Name = "Renamed"
		_, err = f.UpdateUser(f.ctx, by, loaded)
		wantError(t, err, domain.ErrConflict)
		got, err := f.store.User(f.ctx, loaded.ID)
		must(t, err)
		if got.Role != domain.RoleViewer || !got.RoleFromSSO {
			t.Fatalf("a rename left them %s, following the provider: %t", got.Role, got.RoleFromSSO)
		}
	})
}

func TestConfiguredSetupTokenIsNotLogged(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		f.cfg.SetupToken = "chosen by the operator"
		must(t, f.AnnounceSetup(f.ctx))
		if logs := f.logs.String(); strings.Contains(logs, f.cfg.SetupToken) || !strings.Contains(logs, "FIRSTLINE_SETUP_TOKEN") {
			t.Fatal(logs)
		}
	})
}

func TestSetupNeedsUsableAdmin(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		u := f.seed(t, "admin", domain.RoleAdmin, true)
		u.Disabled = true
		check := func(want bool) {
			t.Helper()
			must(t, f.store.PutUser(f.ctx, &u))
			got, err := f.SetupNeeded(f.ctx)
			must(t, err)
			if got != want {
				t.Fatalf("setup needed = %v, want %v", got, want)
			}
		}
		check(true)
		subject := "https://sso#admin"
		u.Disabled, u.PasswordHash, u.OIDCSubject = false, "", &subject
		check(true)
		f.cfg.OIDC.Issuer = "https://sso"
		check(false)
	})
}

func TestManagedFieldsComeFromStoredUser(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		u := f.seed(t, "ada", domain.RoleViewer, true)
		u.Managed = true
		u.ManagedFields = domain.ManagedFields{Timezone: true, Hours: true}
		must(t, f.store.PutUser(f.ctx, &u))
		self := domain.UserActor(u.ID)
		for _, edit := range []func(*domain.User){
			func(v *domain.User) { v.Timezone = "Europe/London" },
			func(v *domain.User) { v.Hours = []domain.HoursWindow{{Days: []int{1}, Start: "09:00", End: "17:00"}} },
		} {
			v := u
			v.ManagedFields = domain.ManagedFields{}
			edit(&v)
			_, err := f.UpdateUser(f.ctx, self, v)
			wantError(t, err, domain.ErrManaged)
		}
		v, err := f.store.User(f.ctx, u.ID)
		must(t, err)
		v.Name = "Ada"
		_, err = f.UpdateUser(f.ctx, self, v)
		must(t, err)
		c := f.login(t, u)
		must(t, f.SetPassword(WithPrincipal(f.ctx, f.who(c)), u.ID, password, "new long test password"))
	})
}

func TestSetupWithTheEmailOfAnAdminFromAFile(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		u := f.seed(t, "ada", domain.RoleAdmin, false)
		u.Managed = true
		must(t, f.store.PutUser(f.ctx, &u))
		f.cfg.SetupToken = "configured"
		_, err := f.Setup(f.ctx, "configured", domain.User{Name: "Ada", Email: u.Email}, password)
		invalid(t, err, "email")
		if !strings.Contains(err.Error(), "firstline reset-password "+u.Email) {
			t.Fatal(err)
		}
	})
}

// The page tells a new owner which line of the log to look for.
func TestGettingStartedFindsTheSetupToken(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		doc, err := os.ReadFile("../../docs/getting-started.md")
		must(t, err)
		_, rest, _ := strings.Cut(string(doc), `docker compose logs firstline | grep -F '`)
		words, _, found := strings.Cut(rest, "'")
		must(t, f.AnnounceSetup(f.ctx))
		if !found || words == "" || !strings.Contains(f.logs.String(), words) {
			t.Fatalf("the documented grep for %q missed the setup message", words)
		}
		if !strings.Contains(f.logs.String(), "url="+f.cfg.PublicURL.JoinPath("app/setup").String()+" token=fls_") {
			t.Fatal("expected separate setup URL and token fields")
		}
	})
}

func TestDeleteUserNamesReferences(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		admin := f.seed(t, "admin", domain.RoleAdmin, true)
		u := f.seed(t, "Grace", domain.RoleResponder, false)
		ctx := f.ctx
		rota := domain.Rota{Slug: "east", Name: "East", Members: []string{u.ID}, StartsAt: f.clk.Now(), Timezone: "UTC", ShiftDays: 1}
		must(t, f.store.PutRota(ctx, &rota))
		policy := domain.EscalationPolicy{Slug: "ops", Name: "Operations", Repeat: 1, Steps: []domain.EscalationStep{{WaitMinutes: 5, Targets: []domain.PageTarget{{Kind: "user", ID: u.ID}}}}}
		must(t, f.store.PutEscalationPolicy(ctx, &policy))
		by := domain.UserActor(admin.ID)
		err := f.DeleteUser(ctx, by, u.ID)
		wantError(t, err, domain.ErrConflict)
		if !strings.Contains(err.Error(), "Operations") || !strings.Contains(err.Error(), "East") {
			t.Fatal(err)
		}
		must(t, f.store.DeleteRota(ctx, rota.ID))
		must(t, f.store.DeleteEscalationPolicy(ctx, policy.ID))
		must(t, f.DeleteUser(ctx, by, u.ID))
	})
}
