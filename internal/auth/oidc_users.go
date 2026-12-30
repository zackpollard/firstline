package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/config"
	"github.com/zackpollard/firstline/internal/domain"
)

// claimValue finds a claim by its whole name, which can be a URL with dots of
// its own, and otherwise follows the dots into nested claims.
func claimValue(claims map[string]any, name string) any {
	if value, ok := claims[name]; ok {
		return value
	}
	var value any = claims
	for key := range strings.SplitSeq(name, ".") {
		obj, _ := value.(map[string]any)
		value = obj[key]
	}
	return value
}

func claimRole(cfg config.OIDC, claims map[string]any) domain.Role {
	value := claimValue(claims, cfg.RoleClaim)
	roles, _ := value.([]any)
	if role, ok := value.(string); ok {
		roles = []any{role}
	}
	for _, mapping := range []struct {
		name string
		role domain.Role
	}{
		{cfg.AdminRole, domain.RoleAdmin}, {cfg.ResponderRole, domain.RoleResponder}, {cfg.ViewerRole, domain.RoleViewer},
	} {
		if mapping.name != "" && slices.Contains(roles, any(mapping.name)) {
			return mapping.role
		}
	}
	return domain.Role(cfg.DefaultRole)
}

func (s *Service) oidcLogin(ctx context.Context, f flow, sub string, claims map[string]any, at time.Time, agent string) (*http.Cookie, error) {
	subject := s.deps.Config.OIDC.Issuer + "#" + sub
	var cookie *http.Cookie
	err := s.store.AuthTx(ctx, func(ctx context.Context) error {
		if f.LinkUser != "" {
			if err := s.store.CheckSession(ctx, f.LinkUser, f.LinkSession, s.deps.Clock.Now()); err != nil {
				return err
			}
			u, err := s.store.User(ctx, f.LinkUser)
			if err != nil {
				return err
			}
			if u.Managed {
				return domain.ErrManaged
			}
			if u.Disabled || u.OIDCSubject != nil {
				return domain.ErrForbidden
			}
			u.OIDCSubject = &subject
			return s.saveUser(ctx, domain.UserActor(u.ID), "user.oidc.link", &u)
		}
		u, err := s.resolveIdentity(ctx, subject, claims)
		if err != nil {
			return err
		}
		cookie, err = s.signIn(ctx, &u, agent, at, nil)
		return err
	})
	return cookie, err
}

func (s *Service) resolveIdentity(ctx context.Context, subject string, claims map[string]any) (domain.User, error) {
	u, err := s.store.UserByOIDCSubject(ctx, subject)
	role := claimRole(s.deps.Config.OIDC, claims)
	if errors.Is(err, domain.ErrNotFound) {
		return s.provision(ctx, subject, claims, role)
	}
	if err != nil {
		return u, err
	}
	if u.Disabled {
		return u, domain.ErrForbidden
	}
	if !u.RoleFromSSO || u.Managed {
		return u, nil
	}
	if !role.Valid() {
		return u, fmt.Errorf("%w: %s grants no role", domain.ErrForbidden, s.deps.Config.OIDC.RoleClaim)
	}
	if role != u.Role {
		next := u
		next.Role = role
		if err := s.keepAdmin(ctx, u, next); err != nil {
			return u, err
		}
		if err := s.saveUser(ctx, domain.Actor{Kind: domain.ActorProvider, ID: s.deps.Config.OIDC.Issuer}, "user.oidc.role", &next); err != nil {
			return u, err
		}
		u = next
	}
	return u, nil
}

func (s *Service) provision(ctx context.Context, subject string, claims map[string]any, role domain.Role) (domain.User, error) {
	email, _ := claims["email"].(string)
	verified, _ := claims["email_verified"].(bool)
	email = strings.TrimSpace(email)
	if email == "" {
		return domain.User{}, fmt.Errorf("%w: the provider sent no email address", domain.ErrForbidden)
	}
	u, err := s.store.UserByEmail(ctx, email)
	if err == nil {
		passkeys, err := s.CountPasskeys(ctx)
		if err != nil {
			return u, err
		}
		switch {
		case u.Disabled:
			return u, fmt.Errorf("%w: the account is disabled", domain.ErrForbidden)
		case u.HasPassword || u.SSOLinked || passkeys[u.ID] > 0:
			return u, fmt.Errorf("%w: an account with that email exists; its owner has to link it from their profile", domain.ErrForbidden)
		case !verified && !s.deps.Config.OIDC.TrustEmail:
			return u, fmt.Errorf("%w: an account with that email exists and the provider hasn't verified the address", domain.ErrForbidden)
		}
		u.OIDCSubject = &subject
		return u, s.saveUser(ctx, domain.UserActor(u.ID), "user.oidc.link", &u)
	}
	if !errors.Is(err, domain.ErrNotFound) {
		return u, err
	}
	if !role.Valid() {
		return u, fmt.Errorf("%w: %s grants no role", domain.ErrForbidden, s.deps.Config.OIDC.RoleClaim)
	}
	name, _ := claims["name"].(string)
	if checkName(strings.TrimSpace(name)) != nil {
		name = email
	}
	u, err = newUser(domain.User{Name: name, Email: email, Role: role})
	if err != nil {
		return u, err
	}
	u.OIDCSubject, u.RoleFromSSO = &subject, true
	by := domain.Actor{Kind: domain.ActorProvider, ID: s.deps.Config.OIDC.Issuer}
	err = s.saveUser(ctx, by, "user.oidc.create", &u)
	return u, err
}
