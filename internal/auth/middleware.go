package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
)

// Middleware finds out who is behind a request and leaves what they may do to
// the handler. It rejects blocked tokens, cross-site writes and requests
// whose identity could not be checked.
func (s *Service) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), clientKey{}, ClientIP(r, s.deps.Config.TrustedProxies))
		p, session, err := s.authenticate(r)
		if reason, ok := errors.AsType[blockedToken](err); ok {
			refuse(w, http.StatusUnauthorized, reason.Error())
			return
		}
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			s.logError(ctx, "couldn't check who is signed in", err)
			// Carrying on as nobody would answer 401, which signs out every open console.
			refuse(w, http.StatusServiceUnavailable, "couldn't check your sign-in, because the database didn't answer; try again in a moment")
			return
		}
		if needsOrigin(r, p) && !s.sameOrigin(r) {
			refuse(w, http.StatusForbidden, "this didn't come from the console at "+s.deps.Config.PublicURL.String()+
				"; open it there, or set FIRSTLINE_PUBLIC_URL to the address you use")
			return
		}
		if session != nil && !strings.HasPrefix(r.URL.Path, "/api/v1/auth/") {
			s.renew(w, r, *session)
		}
		ctx, err = s.readAnswer(WithPrincipal(ctx, p), p, r)
		if err != nil {
			s.logError(ctx, "couldn't check what a passkey signed", err)
			refuse(w, http.StatusServiceUnavailable, "couldn't check your passkey, because the database didn't answer; try again in a moment")
			return
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// logError skips requests whose client has gone, which fail through no fault here.
func (s *Service) logError(ctx context.Context, msg string, err error) {
	if ctx.Err() == nil {
		s.deps.Log.ErrorContext(ctx, msg, "error", err)
	}
}

// refuse answers in the same form as the API's own errors.
func refuse(w http.ResponseWriter, status int, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"status": status, "title": http.StatusText(status), "detail": detail})
}

func (s *Service) authenticate(r *http.Request) (*Principal, *domain.Session, error) {
	// Everything else is public or carries a token of its own. A session there would
	// put its cookie in pages that shared caches keep, and refuse the buttons on pages
	// that send no Origin, such as /ack/. A blocked token would lose an alert.
	console := strings.HasPrefix(r.URL.Path, "/api/")
	if !console && r.URL.Path != "/mcp" {
		return nil, nil, nil
	}
	// A bearer token never falls back to the browser's session. Other schemes
	// are for a proxy in front, and say nothing about who this is.
	headers := r.Header.Values("Authorization")
	if slices.ContainsFunc(headers, isBearer) {
		parts := strings.Fields(headers[0])
		if len(headers) != 1 || len(parts) != 2 {
			return nil, nil, nil
		}
		p, err := s.bearer(r.Context(), parts[1])
		return p, nil, err
	}
	if !console {
		return nil, nil, nil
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

func isBearer(header string) bool {
	parts := strings.Fields(header)
	return len(parts) > 0 && strings.EqualFold(parts[0], "Bearer")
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
	case "/api/v1/auth/login", "/api/v1/auth/setup", "/api/v1/auth/logout", "/api/v1/auth/passkey", "/api/v1/auth/passkey/options":
		return true
	}
	return false
}

func (s *Service) sameOrigin(r *http.Request) bool {
	origins := r.Header.Values("Origin")
	return len(origins) == 1 && s.ownOrigin(r, origins[0])
}

// fromConsole is sameOrigin for following a link, which sends no Origin.
// Browsers leave out Sec-Fetch-Site on plain HTTP, so there the Referer decides.
func (s *Service) fromConsole(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" {
		return site == "same-origin"
	}
	from, err := url.Parse(r.Referer())
	return err == nil && from.Host != "" && s.ownOrigin(r, from.Scheme+"://"+from.Host)
}

// ownOrigin accepts the public URL, and the address this request was sent to.
func (s *Service) ownOrigin(r *http.Request, origin string) bool {
	public := s.deps.Config.PublicURL
	scheme := "http"
	if r.TLS != nil || s.deps.Config.Secure() {
		scheme = "https"
	}
	return strings.EqualFold(origin, public.Scheme+"://"+public.Host) ||
		r.Host != "" && strings.EqualFold(origin, scheme+"://"+r.Host)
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

// ClientNetwork names whoever sent a request, for limits on what one visitor may do.
func ClientNetwork(r *http.Request, trusted []netip.Prefix) string {
	return network(ClientIP(r, trusted))
}
