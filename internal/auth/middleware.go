package auth

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
)

func (s *Service) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), clientKey{}, ClientIP(r, s.deps.Config.TrustedProxies))
		p, session, err := s.authenticate(r)
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			s.deps.Log.ErrorContext(ctx, "Could not check sign-in")
		}
		if needsOrigin(r, p) && !s.sameOrigin(r) {
			http.Error(w, "A matching Origin header is required", http.StatusForbidden)
			return
		}
		if session != nil && !strings.HasPrefix(r.URL.Path, "/api/v1/auth/") {
			s.renew(w, r, *session)
		}
		next.ServeHTTP(w, r.WithContext(WithPrincipal(ctx, p)))
	})
}

func (s *Service) authenticate(r *http.Request) (*Principal, *domain.Session, error) {
	// An explicit credential never falls back to the browser's session.
	if headers := r.Header.Values("Authorization"); len(headers) > 0 {
		parts := strings.Fields(headers[0])
		if len(headers) != 1 || len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
			return nil, nil, nil
		}
		p, err := s.bearer(r.Context(), parts[1])
		return p, nil, err
	}
	c, err := r.Cookie(s.cookieName(sessionName))
	if errors.Is(err, http.ErrNoCookie) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	return s.session(r.Context(), c.Value)
}

func needsOrigin(r *http.Request, p *Principal) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	}
	if p != nil {
		return p.User != nil
	}
	switch r.URL.Path {
	case "/api/v1/auth/login", "/api/v1/auth/setup", "/api/v1/auth/logout":
		return true
	}
	return false
}

func (s *Service) sameOrigin(r *http.Request) bool {
	origins := r.Header.Values("Origin")
	if len(origins) != 1 {
		return false
	}
	public := s.deps.Config.PublicURL
	scheme := "http"
	if r.TLS != nil || s.deps.Config.Secure() {
		scheme = "https"
	}
	return strings.EqualFold(origins[0], public.Scheme+"://"+public.Host) ||
		r.Host != "" && strings.EqualFold(origins[0], scheme+"://"+r.Host)
}

func parseAddr(value string) netip.Addr {
	if ap, err := netip.ParseAddrPort(value); err == nil {
		return ap.Addr().Unmap()
	}
	a, _ := netip.ParseAddr(value)
	return a.Unmap()
}

// ClientIP walks back through trusted hops, stopping at the first address
// whose sender cannot vouch for earlier entries.
func ClientIP(r *http.Request, trusted []netip.Prefix) netip.Addr {
	addr := parseAddr(r.RemoteAddr)
	if len(trusted) == 0 {
		return addr
	}
	chain := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for _, raw := range slices.Backward(chain) {
		if !slices.ContainsFunc(trusted, func(p netip.Prefix) bool { return p.Contains(addr) }) {
			break
		}
		next := parseAddr(strings.TrimSpace(raw))
		if !next.IsValid() || next.Zone() != "" {
			break
		}
		addr = next
	}
	return addr
}
