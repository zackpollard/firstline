package api

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/version"
)

type SignInOptions struct {
	SetupNeeded bool   `json:"setupNeeded" doc:"No enabled admin can sign in"`
	Password    bool   `json:"password"`
	OIDC        bool   `json:"oidc"`
	OIDCName    string `json:"oidcName"`

	PasskeyAddress string `json:"passkeyAddress" doc:"The only address where passkeys work. Empty when they can't work anywhere, because that takes HTTPS and a name"`
	Passkeys       bool   `json:"passkeys" doc:"Somebody can sign in with a passkey there"`
}

type Me struct {
	User        *domain.User      `json:"user"`
	FreshUntil  *time.Time        `json:"freshUntil,omitempty" doc:"Until when this is a recent sign-in, which it takes to change how anybody signs in"`
	TokenScope  domain.TokenScope `json:"tokenScope,omitempty"`
	Version     string            `json:"version"`
	StatusTitle string            `json:"statusTitle"`
	StatusURL   string            `json:"statusUrl"`
	SignInEnds  *time.Time        `json:"signInEnds,omitempty" doc:"When this sign-in ends, however often it's used"`

	SignsApprovals bool `json:"signsApprovals" doc:"You turned on that your passkey is asked for before you approve"`
	SigningInForce bool `json:"signingInForce" doc:"And you have a passkey for this address, so it is asked for"`
	// The page of an approval needs it, and has no other reason to load the ways to sign in.
	PasskeyAddress string `json:"passkeyAddress,omitempty" doc:"The only address where passkeys work"`
}

type signedIn struct {
	SetCookie http.Cookie `header:"Set-Cookie"`
	Body      domain.User
}

type signedOut struct {
	SetCookie http.Cookie `header:"Set-Cookie"`
}

type setupInput struct {
	UserAgent  string `header:"User-Agent"`
	remoteAddr string
	Body       struct {
		Token    string `json:"token" doc:"The setup token from the server log"`
		Name     string `json:"name" minLength:"1" maxLength:"100"`
		Email    string `json:"email" format:"email"`
		Password string `json:"password" minLength:"12" maxLength:"256"`
		Timezone string `json:"timezone,omitempty"`
	}
}

func (i *setupInput) Resolve(ctx huma.Context) []error { i.remoteAddr = ctx.RemoteAddr(); return nil }

type loginInput struct {
	UserAgent  string `header:"User-Agent"`
	remoteAddr string
	Body       struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
}

func (i *loginInput) Resolve(ctx huma.Context) []error { i.remoteAddr = ctx.RemoteAddr(); return nil }

type passwordChange struct {
	Current string `json:"current"`
	Next    string `json:"next" minLength:"12" maxLength:"256"`
}

type ProfileEdit struct {
	Name     *string               `json:"name,omitempty" minLength:"1" maxLength:"100"`
	Timezone *string               `json:"timezone,omitempty"`
	Hours    *[]domain.HoursWindow `json:"hours,omitempty"`
}

type userCreate struct {
	Name     string      `json:"name" minLength:"1" maxLength:"100"`
	Email    string      `json:"email" format:"email"`
	Role     domain.Role `json:"role" enum:"viewer,responder,admin"`
	Password string      `json:"password,omitempty" doc:"Leave out for people who only use single sign-on" maxLength:"256"`
	Timezone string      `json:"timezone,omitempty"`
}

type userEdit struct {
	ProfileEdit              // huma leaves out the fields of an embedded type that isn't exported
	Email       *string      `json:"email,omitempty" format:"email"`
	Role        *domain.Role `json:"role,omitempty" enum:"viewer,responder,admin"`
	Disabled    *bool        `json:"disabled,omitempty"`
	Password    *string      `json:"password,omitempty" minLength:"12" maxLength:"256"`

	RemovePasskeys bool `json:"removePasskeys,omitempty" doc:"With a new password: also remove their passkeys, which otherwise keep working"`
}

type tokenCreate struct {
	Name      string            `json:"name" minLength:"1" maxLength:"100"`
	Scope     domain.TokenScope `json:"scope" enum:"read,changes,agent,admin"`
	ExpiresAt *time.Time        `json:"expiresAt,omitempty"`
}

// CreatedToken carries a secret that's shown once.
type CreatedToken struct {
	Token  domain.APIToken `json:"token"`
	Secret string          `json:"secret"`
}

func (a *API) registerAuth() {
	handle(a, anyone, tagAuth, http.MethodGet, "/auth/options", "signInOptions", "How people can sign in", func(ctx context.Context, _ *None) (SignInOptions, error) {
		needed, err := a.Accounts.SetupNeeded(ctx)
		if err != nil {
			return SignInOptions{}, err
		}
		address, passkeys, err := a.Accounts.Passkeys(ctx)
		return SignInOptions{SetupNeeded: needed, Password: true, OIDC: a.Config.OIDC.Enabled(), OIDCName: a.Config.OIDC.Name,
			PasskeyAddress: address, Passkeys: passkeys}, err
	})

	// These set cookies, so they register with huma directly.
	cookieOp := func(id, path, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: http.MethodPost, Path: "/api/v1" + path, Summary: summary, Tags: []string{tagAuth}, MaxBodyBytes: 16 << 10}
	}
	huma.Register(a.huma, cookieOp("setup", "/auth/setup", "Set up an admin account"), func(ctx context.Context, in *setupInput) (*signedIn, error) {
		b := in.Body
		if _, err := a.Accounts.Setup(ctx, b.Token, domain.User{Name: b.Name, Email: b.Email, Timezone: b.Timezone, Role: domain.RoleAdmin}, b.Password); err != nil {
			return nil, a.httpError(ctx, "setup", err)
		}
		return a.login(ctx, b.Email, b.Password, in.UserAgent, in.remoteAddr)
	})
	huma.Register(a.huma, cookieOp("login", "/auth/login", "Sign in with a password"), func(ctx context.Context, in *loginInput) (*signedIn, error) {
		return a.login(ctx, in.Body.Email, in.Body.Password, in.UserAgent, in.remoteAddr)
	})
	huma.Register(a.huma, cookieOp("logout", "/auth/logout", "Sign out"), func(ctx context.Context, _ *struct{}) (*signedOut, error) {
		sessionID := ""
		if p := auth.From(ctx); p != nil {
			sessionID = p.SessionID
		}
		cookie, err := a.Accounts.Logout(ctx, sessionID)
		if err != nil {
			return nil, a.httpError(ctx, "logout", err)
		}
		return &signedOut{SetCookie: *cookie}, nil
	})

	handle(a, domain.RoleViewer, tagAuth, http.MethodGet, "/me", "getMe", "Who is signed in", func(ctx context.Context, _ *None) (Me, error) {
		s, err := a.Settings.Settings(ctx)
		if err != nil {
			return Me{}, err
		}
		p := auth.From(ctx)
		me := Me{User: p.User, Version: version.Version, StatusTitle: s.StatusPage.Title, StatusURL: a.StatusURL(), SignInEnds: p.SignInEnds}
		if p.Token != nil {
			me.TokenScope = p.Token.Scope
		} else {
			me.FreshUntil = &p.FreshUntil
			if me.SignsApprovals, me.SigningInForce, err = a.Accounts.Signs(ctx, p.User.ID); err == nil {
				me.PasskeyAddress, _, err = a.Accounts.Passkeys(ctx)
			}
		}
		return me, err
	})
	handle(a, domain.RoleViewer, tagAuth, http.MethodPatch, "/me", "updateMe", "Change your name, time zone or hours", func(ctx context.Context, in *Sent[ProfileEdit]) (*domain.User, error) {
		u, err := person(ctx)
		if err != nil {
			return nil, err
		}
		edited := *u
		in.Body.apply(&edited)
		return a.Accounts.UpdateUser(ctx, actor(ctx), edited)
	})
	handle(a, domain.RoleViewer, tagAuth, http.MethodPost, "/me/password", "changePassword", "Change your password", func(ctx context.Context, in *Sent[passwordChange]) (None, error) {
		u, err := person(ctx)
		if err != nil {
			return None{}, err
		}
		return None{}, a.Accounts.SetPassword(ctx, u.ID, in.Body.Current, in.Body.Next)
	})
	handle(a, domain.RoleViewer, tagAuth, http.MethodGet, "/me/sessions", "listSessions", "Where you're signed in", func(ctx context.Context, _ *None) ([]domain.Session, error) {
		u, err := person(ctx)
		if err != nil {
			return nil, err
		}
		sessions, err := a.Accounts.Sessions(ctx, u.ID)
		current := auth.From(ctx).SessionID
		for i := range sessions {
			sessions[i].Current = sessions[i].ID == current
		}
		return sessions, err
	})
	handle(a, domain.RoleViewer, tagAuth, http.MethodDelete, "/me/sessions/{id}", "endSession", "Sign out somewhere else", func(ctx context.Context, in *ByID) (None, error) {
		u, err := person(ctx)
		if err != nil {
			return None{}, err
		}
		return None{}, a.Accounts.EndSession(ctx, u.ID, in.ID)
	})

	handle(a, domain.RoleViewer, tagAuth, http.MethodGet, "/users", "listUsers", "Everyone with an account", func(ctx context.Context, _ *None) ([]domain.User, error) {
		users, err := a.Store.Users(ctx)
		if err != nil || !auth.From(ctx).Can(domain.RoleAdmin) {
			return users, err
		}
		passkeys, err := a.Accounts.CountPasskeys(ctx)
		for i := range users {
			users[i].Passkeys = passkeys[users[i].ID]
		}
		if err != nil {
			return users, err
		}
		signs, err := a.Accounts.WhoSigns(ctx)
		for i := range users {
			users[i].Signs = slices.Contains(signs, users[i].ID)
		}
		return users, err
	})
	handle(a, domain.RoleAdmin, tagAuth, http.MethodPost, "/users", "createUser", "Add a person", func(ctx context.Context, in *Sent[userCreate]) (*domain.User, error) {
		if err := adminPerson(ctx); err != nil {
			return nil, err
		}
		b := in.Body
		return a.Accounts.CreateUser(ctx, actor(ctx), domain.User{Name: b.Name, Email: b.Email, Role: b.Role, Timezone: b.Timezone}, b.Password)
	})
	handle(a, domain.RoleAdmin, tagAuth, http.MethodPatch, "/users/{id}", "updateUser", "Change a person", func(ctx context.Context, in *ByIDSent[userEdit]) (*domain.User, error) {
		if err := adminPerson(ctx); err != nil {
			return nil, err
		}
		u, err := a.Store.User(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		b := in.Body
		if b.RemovePasskeys && b.Password == nil {
			return nil, domain.Invalid("removePasskeys", "goes with a new password; to only remove them, send DELETE to /api/v1/users/{id}/passkeys")
		}
		b.ProfileEdit.apply(&u)
		set(&u.Email, b.Email)
		set(&u.Role, b.Role)
		set(&u.Disabled, b.Disabled)
		save := func(ctx context.Context) (*domain.User, error) {
			if b.Password != nil {
				return a.Accounts.UpdateUserWithPassword(ctx, actor(ctx), u, *b.Password, b.RemovePasskeys)
			}
			return a.Accounts.UpdateUser(ctx, actor(ctx), u)
		}
		if !u.Disabled {
			return save(ctx)
		}
		var updated *domain.User
		err = a.changeOwnerAccount(ctx, u.ID, func(ctx context.Context) error {
			var err error
			updated, err = save(ctx)
			return err
		})
		return updated, err
	})
	handle(a, domain.RoleAdmin, tagAuth, http.MethodDelete, "/users/{id}", "deleteUser", "Remove a person", func(ctx context.Context, in *ByID) (None, error) {
		if err := adminPerson(ctx); err != nil {
			return None{}, err
		}
		return None{}, a.changeOwnerAccount(ctx, in.ID, func(ctx context.Context) error {
			return a.Accounts.DeleteUser(ctx, actor(ctx), in.ID)
		})
	})

	handle(a, domain.RoleAdmin, tagAuth, http.MethodDelete, "/users/{id}/sso", "unlinkSso", "Remove someone's single sign-on link", func(ctx context.Context, in *ByID) (*domain.User, error) {
		if err := adminPerson(ctx); err != nil {
			return nil, err
		}
		return a.Accounts.UnlinkSSO(ctx, actor(ctx), in.ID)
	})

	handle(a, domain.RoleAdmin, tagAuth, http.MethodGet, "/tokens", "listTokens", "API tokens", func(ctx context.Context, _ *None) ([]domain.APIToken, error) {
		return a.Accounts.Tokens(ctx)
	})
	handle(a, domain.RoleAdmin, tagAuth, http.MethodPost, "/tokens", "createToken", "Create an API token", func(ctx context.Context, in *Sent[tokenCreate]) (CreatedToken, error) {
		if err := adminPerson(ctx); err != nil {
			return CreatedToken{}, err
		}
		t, secret, err := a.Accounts.CreateToken(ctx, actor(ctx), in.Body.Name, in.Body.Scope, in.Body.ExpiresAt)
		if err != nil {
			return CreatedToken{}, err
		}
		return CreatedToken{Token: *t, Secret: secret}, nil
	})
	handle(a, domain.RoleAdmin, tagAuth, http.MethodDelete, "/tokens/{id}", "revokeToken", "Revoke an API token", func(ctx context.Context, in *ByID) (None, error) {
		if err := adminPerson(ctx); err != nil {
			return None{}, err
		}
		return None{}, a.Accounts.RevokeToken(ctx, actor(ctx), in.ID)
	})
}

func (a *API) login(ctx context.Context, email, password, userAgent, remoteAddr string) (*signedIn, error) {
	u, cookie, err := a.Accounts.Login(ctx, email, password, userAgent, remoteAddr)
	if err != nil {
		return nil, a.httpError(ctx, "login", err)
	}
	return &signedIn{SetCookie: *cookie, Body: *u}, nil
}

func (e ProfileEdit) apply(u *domain.User) {
	set(&u.Name, e.Name)
	set(&u.Timezone, e.Timezone)
	set(&u.Hours, e.Hours)
}

// set copies an optional edit onto a field.
func set[T any](field *T, value *T) {
	if value != nil {
		*field = *value
	}
}
