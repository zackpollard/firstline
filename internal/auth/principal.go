// Package auth signs people and tokens in and says what they may do.
package auth

import (
	"context"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

// Principal is who is behind a request: a signed-in user, or an API token.
type Principal struct {
	// FreshUntil is how long a session counts as a recent sign-in, see fresh.
	FreshUntil time.Time

	User      *domain.User
	SessionID string
	// SignInEnds is when a session is over, however often it's used.
	SignInEnds *time.Time
	Token      *domain.APIToken
}

// Actor is how the principal is named in timelines and the audit log.
func (p *Principal) Actor() domain.Actor {
	if p.Token != nil {
		return domain.Actor{Kind: domain.ActorToken, ID: p.Token.ID}
	}
	return domain.UserActor(p.User.ID)
}

// Can reports whether the principal may do what role may do. A read token is a
// viewer and an admin token an admin; other scopes only work on their own endpoints.
func (p *Principal) Can(role domain.Role) bool {
	if p.Token != nil {
		switch p.Token.Scope {
		case domain.ScopeAdmin:
			return true
		case domain.ScopeRead:
			return role == domain.RoleViewer
		default:
			return false
		}
	}
	return p.User != nil && p.User.Role.Can(role)
}

type principalKey struct{}

func WithPrincipal(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// From returns the request's principal, or nil.
func From(ctx context.Context) *Principal {
	p, _ := ctx.Value(principalKey{}).(*Principal)
	return p
}
