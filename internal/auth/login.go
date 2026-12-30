package auth

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"slices"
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
	account, address := "email:"+id.Hash(email), "ip:"+clientNetwork(ctx, remoteAddr)
	keys := []string{account + "/" + address, address}
	if err := s.limit.begin(ctx, keys, s.deps.Clock); err != nil {
		return nil, nil, tooMany("password", err)
	}
	result := unchecked
	defer func() { s.limit.finish(keys, account, s.deps.Clock.Now(), result) }()
	if delay := s.limit.delay(account, s.deps.Clock.Now()); delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
	}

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
		cookie, err = s.signIn(ctx, &u, userAgent, s.deps.Clock.Now(), nil)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	result = right
	return publicUser(u), cookie, nil
}

// errTooMany is the same for every email, so it doesn't tell whether an account exists.
var errTooMany = errors.New("too many attempts, so this one wasn't checked; wait 10 seconds and try again")

// tooMany says about which field it is.
func tooMany(field string, err error) error {
	if errors.Is(err, errTooMany) {
		return domain.Invalid(field, "%s", errTooMany)
	}
	return err
}

func badLogin() error { return domain.Invalid("password", "the email or password is incorrect") }

func clientNetwork(ctx context.Context, remoteAddr string) string {
	addr, ok := ctx.Value(clientKey{}).(netip.Addr)
	if !ok {
		addr = parseAddr(remoteAddr)
	}
	return network(addr)
}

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

// Limits are local to each replica. An attempt holds its keys while it's
// checked, and others for the same address wait for the outcome, so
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
	unchecked outcome = iota // it ended early, which says nothing about what was sent
	wrong
	right
)

func (l *loginLimit) begin(ctx context.Context, keys []string, clk clock.Clock) error {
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

// reserve takes all keys, or returns the attempt to wait for.
func (l *loginLimit) reserve(keys []string, now time.Time) (<-chan struct{}, error) {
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
			return nil, errTooMany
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

// Wait once, without reserving the account. A stream of failures from other
// addresses must never keep the owner from signing in.
func (l *loginLimit) delay(account string, now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	return min(time.Second, l.entries[account].next.Sub(now))
}

// finish counts the attempt. Without an account it's only about the keys.
func (l *loginLimit) finish(keys []string, account string, now time.Time, result outcome) {
	l.mu.Lock()
	defer l.mu.Unlock()
	close(l.entries[keys[0]].busy) // all keys share it
	if account != "" {
		keys = append(slices.Clone(keys), account)
	}
	for _, k := range keys {
		a := l.entries[k]
		a.busy = nil
		switch result {
		case right:
			a = attempt{}
		case wrong:
			a.delay = min(max(250*time.Millisecond, 2*a.delay), 8*time.Second)
			if k == account {
				a.delay = min(a.delay, time.Second)
			}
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
