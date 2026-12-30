package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/secretbox"
)

const (
	oidcPath     = "/api/v1/auth/oidc/"
	flowName     = "firstline_oidc"
	flowLifetime = 10 * time.Minute
	home         = "/app/"
)

type provider struct {
	remote   *oidc.Provider
	oauth    oauth2.Config
	verifier *oidc.IDTokenVerifier
	box      *secretbox.Box
}

func (s *Service) discover(ctx context.Context) (*provider, error) {
	s.discovery.Lock()
	defer s.discovery.Unlock()
	if s.provider != nil {
		return s.provider, nil
	}
	cfg := s.deps.Config.OIDC
	if !cfg.Enabled() || cfg.ClientSecret == "" {
		return nil, errors.New("single sign-on is unavailable")
	}
	remote, err := oidc.NewProvider(oidc.ClientContext(ctx, s.client), cfg.Issuer)
	if err != nil {
		return nil, err
	}
	// The client secret is shared across replicas, including when the local
	// secretbox key was loaded from disk and is absent from Config.
	box, err := secretbox.New(id.Hash("firstline oidc cookie\x00" + cfg.ClientSecret))
	if err != nil {
		return nil, err
	}
	scopes := cfg.Scopes
	if !slices.Contains(scopes, oidc.ScopeOpenID) {
		scopes = append([]string{oidc.ScopeOpenID}, scopes...)
	}
	s.provider = &provider{
		remote: remote,
		oauth: oauth2.Config{ClientID: cfg.ClientID, ClientSecret: cfg.ClientSecret, Endpoint: remote.Endpoint(), Scopes: scopes,
			RedirectURL: s.deps.Config.PublicURL.JoinPath(oidcPath + "callback").String()},
		verifier: remote.Verifier(&oidc.Config{ClientID: cfg.ClientID, Now: s.deps.Clock.Now}),
		box:      box,
	}
	return s.provider, nil
}

type flow struct {
	State       string    `json:"state"`
	Nonce       string    `json:"nonce"`
	Verifier    string    `json:"verifier"`
	Expires     time.Time `json:"expires"`
	Next        string    `json:"next"`
	LinkUser    string    `json:"linkUser,omitempty"`
	LinkSession string    `json:"linkSession,omitempty"`
	Again       bool      `json:"again,omitempty"` // the provider is to ask who it is, whatever it remembers
}

func (s *Service) OIDCHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+oidcPath+"start", s.start)
	mux.HandleFunc("GET "+oidcPath+"callback", s.callback)
	return mux
}

// oidcError sends the browser back with a short code. The log has the reason. The next try goes on to
// the same place.
func (s *Service) oidcError(w http.ResponseWriter, r *http.Request, f flow, code string, err error) {
	s.deps.Log.WarnContext(r.Context(), "single sign-on failed", "step", code, "error", err)
	q := url.Values{"error": {code}}
	if f.Next != "" && f.Next != home {
		q.Set("next", f.Next)
	}
	if f.Again {
		q.Set("again", "1")
	}
	http.Redirect(w, r, home+"login?"+q.Encode(), http.StatusFound)
}

func nextPath(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 1536 || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") ||
		strings.HasPrefix(u.Path, "//") || strings.ContainsAny(u.Path, "\\") || strings.IndexFunc(u.Path, unicode.IsControl) >= 0 {
		return home
	}
	return raw
}

func (s *Service) start(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	f := flow{State: id.Token(""), Nonce: id.Token(""), Verifier: oauth2.GenerateVerifier(),
		Expires: s.deps.Clock.Now().Add(flowLifetime), Next: nextPath(r.URL.Query().Get("next")), Again: r.URL.Query().Get("again") == "1"}
	if r.URL.Query().Get("link") == "1" {
		p := From(r.Context())
		if p == nil || p.Token != nil || p.User == nil || p.SessionID == "" {
			s.oidcError(w, r, f, "link", errors.New("linking needs a signed-in person"))
			return
		}
		// Without this, another site could sign someone's browser in to the attacker's
		// provider account and then link that account to theirs.
		if !s.fromConsole(r) {
			s.oidcError(w, r, f, "link", errors.New("linking has to start from the console's own pages"))
			return
		}
		if err := s.fresh(r.Context()); err != nil {
			f.Again = true
			s.oidcError(w, r, f, "recent", err)
			return
		}
		f.LinkUser, f.LinkSession = p.User.ID, p.SessionID
	}
	provider, err := s.discover(r.Context())
	if err != nil {
		s.oidcError(w, r, f, "provider", err)
		return
	}
	sealed, err := provider.box.SealJSON(provider.oauth.RedirectURL, f)
	if err != nil {
		s.oidcError(w, r, f, "state", err)
		return
	}
	http.SetCookie(w, s.cookie(flowName, sealed, flowLifetime))
	options := []oauth2.AuthCodeOption{oidc.Nonce(f.Nonce), oauth2.S256ChallengeOption(f.Verifier)}
	if f.Again {
		options = append(options, askAgain...)
	}
	http.Redirect(w, r, provider.oauth.AuthCodeURL(f.State, options...), http.StatusFound)
}

func (s *Service) callback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.SetCookie(w, s.cookie(flowName, "", 0))
	var f flow
	cookie, err := r.Cookie(s.cookieName(flowName))
	if err != nil {
		s.oidcError(w, r, f, "state", fmt.Errorf("this browser has no sign-in in progress; it took over %s, was already finished, or began at an address other than %s",
			flowLifetime, s.deps.Config.PublicURL))
		return
	}
	ctx := oidc.ClientContext(r.Context(), s.client)
	provider, err := s.discover(ctx)
	if err != nil {
		s.oidcError(w, r, f, "provider", err)
		return
	}
	q := r.URL.Query()
	if provider.box.OpenJSON(provider.oauth.RedirectURL, cookie.Value, &f) != nil || f.State == "" ||
		q.Get("state") != f.State || !s.deps.Clock.Now().Before(f.Expires) {
		s.oidcError(w, r, f, "state", errors.New("the sign-in took too long, or came back to a different browser"))
		return
	}
	claimed, err := s.store.ConsumeSignIn(ctx, "oidc", id.Hash(f.State), f.Expires)
	if err == nil && !claimed {
		err = errors.New("this sign-in was already used")
	}
	if err != nil {
		s.oidcError(w, r, f, "state", err)
		return
	}
	if f.LinkUser != "" {
		p := From(ctx)
		if p == nil || p.User == nil || p.Token != nil || p.User.ID != f.LinkUser || p.SessionID != f.LinkSession {
			s.oidcError(w, r, f, "link", errors.New("the session that started linking has ended"))
			return
		}
	}
	if q.Get("code") == "" || q.Has("error") {
		s.oidcError(w, r, f, "code", fmt.Errorf("the provider answered %q", q.Get("error")))
		return
	}
	token, err := provider.oauth.Exchange(ctx, q.Get("code"), oauth2.VerifierOption(f.Verifier))
	if err != nil {
		s.oidcError(w, r, f, "exchange", err)
		return
	}
	raw, _ := token.Extra("id_token").(string)
	identity, err := provider.verifier.Verify(ctx, raw)
	if err == nil && (identity.Subject == "" || identity.Nonce != f.Nonce || !identity.Expiry.After(s.deps.Clock.Now())) {
		err = errors.New("the identity token has no subject, the wrong nonce, or has expired")
	}
	if err != nil {
		s.oidcError(w, r, f, "identity", err)
		return
	}
	var claims map[string]any
	if err := identity.Claims(&claims); err != nil {
		s.oidcError(w, r, f, "identity", err)
		return
	}
	at, err := s.signedInAt(ctx, claims, f.Again)
	if err != nil {
		s.oidcError(w, r, f, "unasked", err)
		return
	}
	if err := s.addUserInfo(ctx, provider, token, identity.Subject, claims); err != nil {
		s.oidcError(w, r, f, "identity", err)
		return
	}
	session, err := s.oidcLogin(ctx, f, identity.Subject, claims, at, r.UserAgent())
	if err != nil {
		s.oidcError(w, r, f, "account", err)
		return
	}
	if session != nil {
		http.SetCookie(w, session)
	}
	http.Redirect(w, r, nextPath(f.Next), http.StatusFound)
}

// addUserInfo fills in what the ID token left out. Providers may hand over the
// email and groups only through userinfo (OpenID Connect Core, section 5.4).
func (s *Service) addUserInfo(ctx context.Context, p *provider, token *oauth2.Token, subject string, claims map[string]any) error {
	roleClaim := s.deps.Config.OIDC.RoleClaim
	complete := claims["email"] != nil && claimValue(claims, roleClaim) != nil
	if complete || p.remote.UserInfoEndpoint() == "" {
		return nil
	}
	info, err := p.remote.UserInfo(ctx, oauth2.StaticTokenSource(token))
	var unreachable *url.Error
	if errors.As(err, &unreachable) {
		return fmt.Errorf("read userinfo: %w", err)
	}
	if err != nil {
		// The library's other errors quote the answer, which describes a person.
		return errors.New("the provider's userinfo endpoint refused, or sent something unreadable")
	}
	if info.Subject != subject {
		return errors.New("userinfo describes someone other than the identity token does")
	}
	var more map[string]any
	if err := info.Claims(&more); err != nil {
		return errors.New("the provider's userinfo isn't an object")
	}
	if claims["email"] == nil {
		// Together, so one address never counts as verified on the word of another.
		claims["email"], claims["email_verified"] = more["email"], more["email_verified"]
	}
	if claims["name"] == nil {
		claims["name"] = more["name"]
	}
	if claimValue(claims, roleClaim) == nil {
		claims[roleClaim] = claimValue(more, roleClaim)
	}
	return nil
}
