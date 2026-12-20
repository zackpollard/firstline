package auth

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

type clientKey struct{}

func (s *Service) Login(ctx context.Context, email, password, userAgent, remoteAddr string) (*domain.User, *http.Cookie, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	addr, ok := ctx.Value(clientKey{}).(netip.Addr)
	if !ok {
		addr = parseAddr(remoteAddr)
	}
	keys := [2]string{"email:" + id.Hash(email), "ip:" + addr.String()}
	if !s.limit.begin(keys, s.deps.Clock.Now()) {
		return nil, nil, badLogin()
	}
	failed := false
	defer func() { s.limit.finish(keys, s.deps.Clock.Now(), failed) }()

	u, err := s.store.UserByEmail(ctx, email)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return nil, nil, err
	}
	matches, err := checkPassword(ctx, u.PasswordHash, password)
	if err != nil {
		return nil, nil, err
	}
	if !matches || u.Disabled {
		failed = true
		return nil, nil, badLogin()
	}
	var cookie *http.Cookie
	err = s.store.AuthTx(ctx, func(ctx context.Context) error {
		fresh, err := s.store.User(ctx, u.ID)
		if errors.Is(err, domain.ErrNotFound) {
			return badLogin()
		}
		if err != nil {
			return err
		}
		if fresh.Disabled || fresh.Email != email || fresh.PasswordHash != u.PasswordHash {
			return badLogin()
		}
		u = fresh
		cookie, err = s.signIn(ctx, &u, userAgent)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	return publicUser(u), cookie, nil
}

func badLogin() error { return domain.Invalid("password", "the email or password is incorrect") }

// Limits are local to each replica. Reserve both keys before hashing so a
// burst of concurrent attempts cannot all pass the same check.
type loginLimit struct {
	mu      sync.Mutex
	entries map[string]attempt
	sweep   time.Time
}

type attempt struct {
	busy  bool
	delay time.Duration
	next  time.Time
}

func (l *loginLimit) begin(keys [2]string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.entries == nil {
		l.entries = make(map[string]attempt)
	}
	if !now.Before(l.sweep) {
		for k, v := range l.entries {
			if !v.busy && now.Sub(v.next) >= 10*time.Minute {
				delete(l.entries, k)
			}
		}
		l.sweep = now.Add(time.Minute)
	}
	for _, k := range keys {
		if a := l.entries[k]; a.busy || now.Before(a.next) {
			return false
		}
	}
	for _, k := range keys {
		a := l.entries[k]
		a.busy = true
		l.entries[k] = a
	}
	return true
}

func (l *loginLimit) finish(keys [2]string, now time.Time, failed bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, k := range keys {
		if !failed {
			delete(l.entries, k)
			continue
		}
		delay := min(max(250*time.Millisecond, 2*l.entries[k].delay), 8*time.Second)
		l.entries[k] = attempt{delay: delay, next: now.Add(delay)}
	}
}
