package auth

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

type clientKey struct{}

func (s *Service) Login(ctx context.Context, email, password, userAgent, remoteAddr string) (*domain.User, *http.Cookie, error) {
	// Postgres refuses a null character, and no account has one.
	email = strings.ToLower(strings.TrimSpace(strings.ReplaceAll(email, "\x00", "")))
	addr, ok := ctx.Value(clientKey{}).(netip.Addr)
	if !ok {
		addr = parseAddr(remoteAddr)
	}
	keys := [2]string{"email:" + id.Hash(email), "ip:" + network(addr)}
	if err := s.limit.begin(ctx, keys, s.deps.Clock); err != nil {
		return nil, nil, err
	}
	result := unchecked
	defer func() { s.limit.finish(keys, s.deps.Clock.Now(), result) }()

	u, err := s.store.UserByEmail(ctx, email)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return nil, nil, err
	}
	matches, err := checkPassword(ctx, u.PasswordHash, password)
	if err != nil {
		return nil, nil, err
	}
	if !matches || u.Disabled {
		result = wrong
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
	result = right
	return publicUser(u), cookie, nil
}

func badLogin() error { return domain.Invalid("password", "the email or password is incorrect") }

// network is the part of an address that one host can't change at will: a
// single IPv6 host usually has a whole /64.
func network(addr netip.Addr) string {
	if addr.Is6() {
		if p, err := addr.Prefix(64); err == nil {
			return p.String()
		}
	}
	return addr.String()
}

// Limits are local to each replica. An attempt holds its keys while the password
// is hashed, and others for the same account or address wait for the outcome, so
// a burst of guesses can't all pass before the first one counts.
type loginLimit struct {
	mu      sync.Mutex
	entries map[string]attempt
	sweep   time.Time
}

type attempt struct {
	busy  chan struct{} // closed when the attempt in progress ends
	delay time.Duration
	next  time.Time
}

type outcome int

const (
	unchecked outcome = iota // it ended early, which says nothing about the password
	wrong
	right
)

func (l *loginLimit) begin(ctx context.Context, keys [2]string, clk clock.Clock) error {
	for {
		busy, err := l.reserve(keys, clk.Now())
		if err != nil || busy == nil {
			return err
		}
		select {
		case <-busy:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// reserve takes both keys, or returns the attempt to wait for.
func (l *loginLimit) reserve(keys [2]string, now time.Time) (<-chan struct{}, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.entries == nil {
		l.entries = make(map[string]attempt)
	}
	if !now.Before(l.sweep) {
		for k, v := range l.entries {
			if v.busy == nil && now.Sub(v.next) >= 10*time.Minute {
				delete(l.entries, k)
			}
		}
		l.sweep = now.Add(time.Minute)
	}
	for _, k := range keys {
		if now.Before(l.entries[k].next) {
			// The same for every email, so it doesn't tell whether an account exists.
			return nil, domain.Invalid("password", "too many attempts, so this one wasn't checked; wait 10 seconds and try again")
		}
	}
	for _, k := range keys {
		if busy := l.entries[k].busy; busy != nil {
			return busy, nil
		}
	}
	busy := make(chan struct{})
	for _, k := range keys {
		a := l.entries[k]
		a.busy = busy
		l.entries[k] = a
	}
	return nil, nil
}

func (l *loginLimit) finish(keys [2]string, now time.Time, result outcome) {
	l.mu.Lock()
	defer l.mu.Unlock()
	close(l.entries[keys[0]].busy) // both keys share it
	for _, k := range keys {
		a := l.entries[k]
		a.busy = nil
		switch result {
		case right:
			a = attempt{}
		case wrong:
			a.delay = min(max(250*time.Millisecond, 2*a.delay), 8*time.Second)
			a.next = now.Add(a.delay)
		case unchecked:
		}
		if a == (attempt{}) {
			delete(l.entries, k)
			continue
		}
		l.entries[k] = a
	}
}
