package auth

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

const (
	sessionLife = 30 * 24 * time.Hour
	sessionName = "firstline_session"
)

func (s *Service) cookieName(name string) string {
	if s.deps.Config.Secure() {
		return "__Host-" + name
	}
	return name
}

func (s *Service) cookie(name, value string, ttl time.Duration) *http.Cookie {
	c := &http.Cookie{ //nolint:gosec // Secure follows the configured public URL.
		Name: s.cookieName(name), Value: value, Path: "/", HttpOnly: true,
		Secure: s.deps.Config.Secure(), SameSite: http.SameSiteLaxMode, MaxAge: int(ttl / time.Second),
	}
	if ttl <= 0 {
		c.MaxAge = -1
		c.Expires = time.Unix(1, 0).UTC()
	} else {
		c.Expires = s.deps.Clock.Now().Add(ttl)
	}
	return c
}

// signIn joins the transaction that checked or provisioned the account. The person proved who they are
// at the given time. The audit log gets what they used, if there's more to say about it.
func (s *Service) signIn(ctx context.Context, u *domain.User, agent string, at time.Time, with any) (*http.Cookie, error) {
	now := s.deps.Clock.Now()
	// The browser is about to forget the session it has, so whoever else has it must not go on with it.
	if p := From(ctx); p != nil && p.SessionID != "" {
		if err := s.endSession(ctx, "", p.SessionID); err != nil && !errors.Is(err, domain.ErrNotFound) {
			return nil, err
		}
	}
	// Headers may hold any bytes and Postgres only takes UTF-8.
	agent = strings.ToValidUTF8(agent[:min(len(agent), 512)], "?")
	token := id.Token("")
	session := domain.Session{
		ID: id.New("ses"), UserID: u.ID, TokenHash: id.Hash(token), UserAgent: agent,
		CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(sessionLife), SignedInAt: at,
	}
	if err := s.store.InsertSession(ctx, session); err != nil {
		return nil, err
	}
	if err := s.store.TouchUserLogin(ctx, u.ID, now); err != nil {
		return nil, err
	}
	u.LastLoginAt = &now
	if err := s.store.AppendAudit(ctx, domain.UserActor(u.ID), "session.create", "session", session.ID, "", with); err != nil {
		return nil, err
	}
	return s.cookie(sessionName, token, sessionLife), nil
}

func (s *Service) session(ctx context.Context, token string) (*Principal, *domain.Session, error) {
	v, err := s.store.SessionByHash(ctx, id.Hash(token))
	if err != nil {
		return nil, nil, err
	}
	now := s.deps.Clock.Now()
	hard := v.CreatedAt.Add(domain.SessionMax)
	if !now.Before(v.ExpiresAt) || !now.Before(hard) {
		return nil, nil, nil
	}
	u, err := s.store.User(ctx, v.UserID)
	if err != nil || u.Disabled {
		return nil, nil, err
	}
	return &Principal{User: publicUser(u), SessionID: v.ID, SignInEnds: &hard, FreshUntil: v.SignedInAt.Add(freshFor)}, &v, nil
}

func (s *Service) renew(w http.ResponseWriter, r *http.Request, v domain.Session) {
	now := s.deps.Clock.Now()
	if now.Sub(v.LastSeenAt) < 5*time.Minute {
		return
	}
	ttl := min(sessionLife, v.CreatedAt.Add(domain.SessionMax).Sub(now))
	if err := s.store.TouchSession(r.Context(), v, now, now.Add(ttl)); err != nil {
		s.logError(r.Context(), "couldn't extend a session", err)
		return
	}
	c, err := r.Cookie(s.cookieName(sessionName))
	if err == nil {
		http.SetCookie(w, s.cookie(sessionName, c.Value, ttl))
	}
}

func (s *Service) Sessions(ctx context.Context, userID string) ([]domain.Session, error) {
	if !isPerson(ctx, userID) {
		return nil, domain.ErrForbidden
	}
	sessions, err := s.store.ActiveSessions(ctx, userID, s.deps.Clock.Now())
	for i := range sessions {
		sessions[i].TokenHash = ""
	}
	return sessions, err
}

func (s *Service) endSession(ctx context.Context, userID, sessionID string) error {
	return s.store.Tx(ctx, func(ctx context.Context) error {
		owner, err := s.store.DeleteSession(ctx, userID, sessionID)
		if err != nil {
			return err
		}
		return s.store.AppendAudit(ctx, domain.UserActor(owner), "session.end", "session", sessionID, "", nil)
	})
}

func (s *Service) EndSession(ctx context.Context, userID, sessionID string) error {
	if !isPerson(ctx, userID) {
		return domain.ErrForbidden
	}
	return s.endSession(ctx, userID, sessionID)
}

func (s *Service) Logout(ctx context.Context, sessionID string) (*http.Cookie, error) {
	if p := From(ctx); p != nil && (p.Token != nil || p.SessionID != sessionID) {
		return nil, domain.ErrForbidden
	}
	if sessionID != "" {
		if err := s.endSession(ctx, "", sessionID); err != nil && !errors.Is(err, domain.ErrNotFound) {
			return nil, err
		}
	}
	return s.cookie(sessionName, "", 0), nil
}

func (s *Service) Prune(ctx context.Context) error {
	return s.store.PruneAuth(ctx, s.deps.Clock.Now())
}
