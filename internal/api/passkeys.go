package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/domain"
)

type passkeyAsked struct {
	SetCookie http.Cookie `header:"Set-Cookie"`
	Body      auth.PasskeyQuestion
}

type passkeyLogin struct {
	UserAgent           string `header:"User-Agent"`
	cookies, remoteAddr string
	Body                auth.PasskeyAnswer
}

func (i *passkeyLogin) Resolve(ctx huma.Context) []error {
	i.cookies, i.remoteAddr = ctx.Header("Cookie"), ctx.RemoteAddr()
	return nil
}

type passkeyCreate struct {
	ID   string `json:"id" maxLength:"64" doc:"The one that came with the question"`
	Name string `json:"name" minLength:"1" maxLength:"100"`
	auth.NewPasskey
}

type passkeyApprovals struct {
	On bool `json:"on" doc:"Ask for your passkey before you approve, run something yourself, or change who and what may act"`
}

type passkeyEdit struct {
	Name string `json:"name" minLength:"1" maxLength:"100"`
}

func (a *API) registerPasskeys() {
	cookieOp := func(id, path, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: http.MethodPost, Path: "/api/v1" + path, Summary: summary, Tags: []string{tagAuth}, MaxBodyBytes: 32 << 10}
	}
	huma.Register(a.huma, cookieOp("askWhoItIs", "/auth/passkey/options", "Start to sign in with a passkey"), func(ctx context.Context, _ *struct{}) (*passkeyAsked, error) {
		q, cookie, err := a.Accounts.AskWhoItIs(ctx)
		if err != nil {
			return nil, a.httpError(ctx, "askWhoItIs", err)
		}
		return &passkeyAsked{SetCookie: *cookie, Body: q}, nil
	})
	huma.Register(a.huma, cookieOp("loginWithPasskey", "/auth/passkey", "Sign in with a passkey"), func(ctx context.Context, in *passkeyLogin) (*signedIn, error) {
		u, cookie, err := a.Accounts.LoginWithPasskey(ctx, in.cookies, in.Body, in.UserAgent, in.remoteAddr)
		if err != nil {
			return nil, a.httpError(ctx, "loginWithPasskey", err)
		}
		return &signedIn{SetCookie: *cookie, Body: *u}, nil
	})

	handle(a, domain.RoleViewer, tagAuth, http.MethodGet, "/me/passkeys", "listPasskeys", "Your passkeys", func(ctx context.Context, _ *None) ([]domain.Passkey, error) {
		u, err := person(ctx)
		if err != nil {
			return nil, err
		}
		return a.Accounts.PasskeysOf(ctx, u.ID)
	})
	handle(a, domain.RoleViewer, tagAuth, http.MethodPost, "/me/passkeys/options", "askForNewPasskey", "Start to add a passkey", func(ctx context.Context, _ *None) (auth.PasskeyQuestion, error) {
		u, err := person(ctx)
		if err != nil {
			return auth.PasskeyQuestion{}, err
		}
		return a.Accounts.AskForNewPasskey(ctx, u.ID)
	})
	handle(a, domain.RoleViewer, tagAuth, http.MethodPost, "/me/passkeys", "addPasskey", "Add a passkey", func(ctx context.Context, in *Sent[passkeyCreate]) (*domain.Passkey, error) {
		u, err := person(ctx)
		if err != nil {
			return nil, err
		}
		return a.Accounts.AddPasskey(ctx, u.ID, in.Body.ID, in.Body.Name, in.Body.NewPasskey)
	})
	handle(a, domain.RoleViewer, tagAuth, http.MethodPatch, "/me/passkeys/{id}", "renamePasskey", "Rename a passkey", func(ctx context.Context, in *ByIDSent[passkeyEdit]) (*domain.Passkey, error) {
		u, err := person(ctx)
		if err != nil {
			return nil, err
		}
		return a.Accounts.RenamePasskey(ctx, u.ID, in.ID, in.Body.Name)
	})
	handle(a, domain.RoleViewer, tagAuth, http.MethodDelete, "/me/passkeys/{id}", "removePasskey", "Remove a passkey, and sign out everywhere else", func(ctx context.Context, in *ByID) (None, error) {
		u, err := person(ctx)
		if err != nil {
			return None{}, err
		}
		return None{}, a.Accounts.RemovePasskey(ctx, u.ID, in.ID)
	})
	handle(a, domain.RoleViewer, tagAuth, http.MethodPost, "/me/passkeys/try", "tryPasskey", "Try your passkey", func(ctx context.Context, _ *None) (None, error) {
		u, err := person(ctx)
		if err != nil {
			return None{}, err
		}
		// Whoever has one was asked for it on the way here.
		if can, err := a.Accounts.CanSign(ctx, u.ID); err != nil || can {
			return None{}, err
		}
		return None{}, domain.Conflict("You have no passkey for this address yet. Add one first.")
	})
	handle(a, domain.RoleViewer, tagAuth, http.MethodPut, "/me/passkeys/approvals", "signApprovals", "Ask for your passkey before you approve", func(ctx context.Context, in *Sent[passkeyApprovals]) (None, error) {
		u, err := person(ctx)
		if err != nil {
			return None{}, err
		}
		return None{}, a.Accounts.SignApprovals(ctx, u.ID, in.Body.On)
	})
	handle(a, domain.RoleAdmin, tagAuth, http.MethodDelete, "/users/{id}/passkeys", "removePasskeys", "Remove all of someone's passkeys, and sign them out everywhere", func(ctx context.Context, in *ByID) (None, error) {
		if err := adminPerson(ctx); err != nil {
			return None{}, err
		}
		_, err := a.Accounts.RemovePasskeys(ctx, actor(ctx), in.ID)
		return None{}, err
	})
}
