package auth

import (
	"context"
	"crypto/subtle"
	"errors"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

func (s *Service) SetupNeeded(ctx context.Context) (bool, error) {
	exists, err := s.store.HasOtherAdmin(ctx, "", s.deps.Config.OIDC.Issuer)
	return !exists, err
}

func (s *Service) setupToken(ctx context.Context) (string, error) {
	if token := s.deps.Config.SetupToken; token != "" {
		return token, nil
	}
	return s.deps.Secrets.Ensure(ctx, core.SecretSetupToken, func() (string, error) { return id.Token("fls_"), nil })
}

func (s *Service) AnnounceSetup(ctx context.Context) error {
	needed, err := s.SetupNeeded(ctx)
	if err != nil || !needed {
		return err
	}
	token := "the value of FIRSTLINE_SETUP_TOKEN" // whoever set it knows it
	if s.deps.Config.SetupToken == "" {
		if token, err = s.setupToken(ctx); err != nil {
			return err
		}
	}
	s.deps.Log.InfoContext(ctx, "No enabled admin can sign in. Set up an admin account", "url", s.deps.Config.PublicURL.JoinPath("app/setup").String(), "token", token)
	return nil
}

func (s *Service) Setup(ctx context.Context, setupToken string, user domain.User, password string) (*domain.User, error) {
	if p := From(ctx); p != nil && p.Token != nil {
		return nil, domain.ErrForbidden
	}
	if setupToken == "" {
		return nil, domain.ErrForbidden
	}
	needed, err := s.SetupNeeded(ctx)
	if err != nil {
		return nil, err
	}
	if !needed {
		return nil, domain.Conflict("An enabled admin can already sign in.")
	}
	token, err := s.setupToken(ctx)
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare([]byte(id.Hash(token)), []byte(id.Hash(setupToken))) != 1 {
		return nil, domain.Invalid("token", "isn't the setup token. It's in the server's log, unless FIRSTLINE_SETUP_TOKEN sets it.")
	}
	user.Role = domain.RoleAdmin
	u, err := newUser(user)
	if err != nil {
		return nil, err
	}
	u.PasswordHash, err = hashPassword(ctx, password)
	if err != nil {
		return nil, err
	}
	err = s.store.AuthTx(ctx, func(ctx context.Context) error {
		needed, err := s.SetupNeeded(ctx)
		if err != nil {
			return err
		}
		if !needed {
			return domain.Conflict("An enabled admin can already sign in.")
		}
		err = s.store.PutUser(ctx, &u)
		if errors.Is(err, domain.ErrConflict) {
			return domain.Invalid("email", "belongs to an account that exists already. Use another address, or if that account is an admin, set its password with: firstline reset-password %s", u.Email)
		}
		if err != nil {
			return err
		}
		return s.store.AppendAudit(ctx, domain.UserActor(u.ID), "user.setup", "user", u.ID, u.Name, nil)
	})
	if err != nil {
		return nil, err
	}
	return publicUser(u), nil
}
