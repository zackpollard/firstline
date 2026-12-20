package auth

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

const tokenPrefix = "flt_"

func (s *Service) Tokens(ctx context.Context) ([]domain.APIToken, error) {
	if p := From(ctx); p != nil {
		if p.User == nil || p.Token != nil {
			return nil, domain.ErrForbidden
		}
		if err := s.authorize(ctx, p.Actor(), ""); err != nil {
			return nil, err
		}
	}
	tokens, err := s.store.APITokens(ctx)
	if err != nil {
		return nil, err
	}
	reasons := make(map[string]string)
	for i := range tokens {
		token := &tokens[i]
		token.TokenHash = ""
		if token.CreatedBy == nil {
			token.Blocked = creatorDeleted
			continue
		}
		key := *token.CreatedBy
		if _, ok := reasons[key]; !ok {
			reasons[key], err = s.creatorProblem(ctx, key)
			if err != nil {
				return nil, err
			}
		}
		token.Blocked = reasons[key]
	}
	return tokens, nil
}

func (s *Service) CreateToken(ctx context.Context, by domain.Actor, name string, scope domain.TokenScope, expiresAt *time.Time) (*domain.APIToken, string, error) {
	name = strings.TrimSpace(name)
	if err := checkName(name); err != nil {
		return nil, "", err
	}
	if !scope.Valid() {
		return nil, "", domain.Invalid("scope", "choose read, changes, agent or admin")
	}
	now := s.deps.Clock.Now()
	if expiresAt != nil {
		at := expiresAt.UTC().Truncate(time.Millisecond)
		if !at.After(now) {
			return nil, "", domain.Invalid("expiresAt", "choose a time in the future")
		}
		expiresAt = &at
	}
	secret := id.Token(tokenPrefix)
	token := domain.APIToken{
		ID: id.New("tok"), Name: name, Scope: scope, TokenHash: id.Hash(secret),
		Hint: id.Hint(secret), CreatedBy: &by.ID, CreatedAt: now, ExpiresAt: expiresAt,
	}
	err := s.adminTx(ctx, by, func(ctx context.Context) error {
		if err := s.store.InsertAPIToken(ctx, token); err != nil {
			return err
		}
		return s.store.AppendAudit(ctx, by, "token.create", "token", token.ID, token.Name, map[string]any{"scope": scope})
	})
	if err != nil {
		return nil, "", err
	}
	token.TokenHash = ""
	return &token, secret, nil
}

func (s *Service) RevokeToken(ctx context.Context, by domain.Actor, tokenID string) error {
	return s.adminTx(ctx, by, func(ctx context.Context) error {
		name, err := s.store.DeleteAPIToken(ctx, tokenID)
		if err != nil {
			return err
		}
		return s.store.AppendAudit(ctx, by, "token.revoke", "token", tokenID, name, nil)
	})
}

func (s *Service) bearer(ctx context.Context, secret string) (*Principal, error) {
	if !strings.HasPrefix(secret, tokenPrefix) {
		return nil, nil
	}
	token, err := s.store.APITokenByHash(ctx, id.Hash(secret))
	if err != nil {
		return nil, err
	}
	now := s.deps.Clock.Now()
	if !token.Scope.Valid() || token.ExpiresAt != nil && !now.Before(*token.ExpiresAt) {
		return nil, nil
	}
	if token.CreatedBy == nil {
		return nil, blockedToken(creatorDeleted)
	}
	reason, err := s.creatorProblem(ctx, *token.CreatedBy)
	if err != nil {
		return nil, err
	}
	if reason != "" {
		return nil, blockedToken(reason)
	}
	if token.LastUsedAt == nil || now.Sub(*token.LastUsedAt) >= time.Minute {
		if err := s.store.TouchAPIToken(ctx, token.ID, now); err != nil {
			return nil, err
		}
		token.LastUsedAt = &now
	}
	token.TokenHash = ""
	return &Principal{Token: &token}, nil
}

// Deleting the creator sets created_by to NULL. Config files don't create API tokens.
const creatorDeleted = "The account that created this token was deleted."

type blockedToken string

func (e blockedToken) Error() string { return string(e) }

func (s *Service) creatorProblem(ctx context.Context, userID string) (string, error) {
	u, err := s.store.User(ctx, userID)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return creatorDeleted, nil
	case err != nil:
		return "", err
	case u.Disabled:
		return "The account that created this token is disabled.", nil
	case u.Role != domain.RoleAdmin:
		return "The account that created this token is no longer an admin.", nil
	default:
		return "", nil
	}
}
