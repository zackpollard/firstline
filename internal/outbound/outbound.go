// Package outbound makes every connection to an address somebody configured, so
// the rules about where the server may connect live in one place.
package outbound

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"syscall"
	"time"
)

// ErrPrivate means the address isn't one this caller may reach.
var ErrPrivate = errors.New("that address is on a private network, and FIRSTLINE_OUTBOUND_ALLOW doesn't list its host")

// ErrLocal means that a name leads back to this host, or to something only its network has.
var ErrLocal = errors.New("the name leads to a loopback, link-local or cloud metadata address")

// Options shapes a client or dialer.
type Options struct {
	Timeout time.Duration
	// PublicOnly refuses loopback, link-local, private, unspecified and multicast
	// addresses, checked on the resolved IP at the moment of dialling.
	PublicOnly bool
	// Allow lists host names that PublicOnly lets through.
	Allow []string
	// NoLocalNames refuses a name that resolves to an address of this host or one that only its
	// network has, at the moment of dialling. An address in numbers is what it says, and
	// localhost may lead to loopback.
	NoLocalNames bool
	// Redirects follows redirects to other hosts too, without Headers once the host changes.
	Redirects bool
	// Downgrades follows them from https to http too. Leave it out when there's anything to
	// protect in the request or the answer.
	Downgrades bool
	// NoRedirects returns redirect responses as they are.
	NoRedirects   bool
	SkipTLSVerify bool
	// Once uses a fresh HTTP/1 connection so the transport cannot replay a request.
	Once bool
	// Headers are added to every request that stays on the original host.
	Headers map[string]string
}

// Dialer returns a dialer that follows the options.
func Dialer(o Options) func(ctx context.Context, network, address string) (net.Conn, error) {
	if o.Timeout == 0 {
		o.Timeout = 15 * time.Second
	}
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		d := &net.Dialer{Timeout: o.Timeout, KeepAlive: 30 * time.Second}
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		if o.PublicOnly && !slices.ContainsFunc(o.Allow, func(a string) bool { return strings.EqualFold(a, host) }) {
			// Control runs after the name is resolved, for each address tried, so a name
			// that resolves differently the second time can't slip through.
			d.ControlContext = func(_ context.Context, _, resolved string, _ syscall.RawConn) error {
				ap, err := netip.ParseAddrPort(resolved)
				if err != nil || !Public(ap.Addr()) {
					return ErrPrivate
				}
				return nil
			}
		}
		if _, err := netip.ParseAddr(host); err != nil && o.NoLocalNames {
			name := "." + strings.ToLower(strings.TrimSuffix(host, "."))
			d.ControlContext = func(_ context.Context, _, resolved string, _ syscall.RawConn) error {
				ap, err := netip.ParseAddrPort(resolved)
				if err != nil {
					return ErrLocal
				}
				if ap.Addr().Unmap().IsLoopback() && strings.HasSuffix(name, ".localhost") {
					return nil
				}
				if local(ap.Addr()) {
					return ErrLocal
				}
				return nil
			}
		}
		return d.DialContext(ctx, network, address)
	}
}

// Public reports whether an address belongs to the open internet.
func Public(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsGlobalUnicast() || a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsUnspecified() {
		return false
	}
	for _, p := range reserved {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

var reserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), // carrier NAT, and Tailscale
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"), // NAT64 can wrap a private IPv4 address
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2002::/16"), // so can 6to4
}

func local(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsLoopback() || a.IsUnspecified() || a.IsLinkLocalUnicast() || a.IsMulticast() ||
		slices.ContainsFunc(metadata, func(p netip.Prefix) bool { return p.Contains(a) })
}

// metadata is where clouds hand out credentials, besides 169.254.169.254.
var metadata = []netip.Prefix{
	netip.MustParsePrefix("fd00:ec2::/32"),      // AWS
	netip.MustParsePrefix("fd20:ce::254/128"),   // Google
	netip.MustParsePrefix("168.63.129.16/32"),   // Azure
	netip.MustParsePrefix("192.0.0.192/32"),     // Oracle
	netip.MustParsePrefix("100.100.100.200/32"), // Alibaba
}

// Client returns an HTTP client that follows the options. It ignores proxy
// environment variables, which would move the address check elsewhere.
func Client(o Options) *http.Client {
	if o.Timeout == 0 {
		o.Timeout = 15 * time.Second
	}
	transport := &http.Transport{
		DialContext:           Dialer(o),
		TLSClientConfig:       &tls.Config{InsecureSkipVerify: o.SkipTLSVerify, MinVersion: tls.VersionTLS12}, //nolint:gosec // an operator's choice for their own monitor
		TLSHandshakeTimeout:   o.Timeout,
		ResponseHeaderTimeout: o.Timeout,
		ForceAttemptHTTP2:     !o.Once,
		DisableKeepAlives:     o.Once,
		MaxIdleConnsPerHost:   2,
		IdleConnTimeout:       30 * time.Second,
		// Go takes 10 MB, and short headers need thirty times their size in memory. A few such answers
		// would end a server with 512 MB. No app sends more than some kilobytes.
		MaxResponseHeaderBytes: 128 << 10,
	}
	return &http.Client{
		Timeout:   o.Timeout,
		Transport: &headerTransport{next: transport, headers: o.Headers},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if o.NoRedirects {
				return http.ErrUseLastResponse
			}
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			if !sameOrigin(req.URL, via[0].URL) && !o.Redirects {
				return fmt.Errorf("it redirected to another host, %s", req.URL.Host)
			}
			if req.URL.Scheme == "http" && via[0].URL.Scheme == "https" && !o.Downgrades {
				return errors.New("it redirected from https to http")
			}
			return nil
		},
	}
}

// headerTransport adds headers only while a request is on its first host.
type headerTransport struct {
	next    http.RoundTripper
	headers map[string]string
}

func (t *headerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
		return nil, errors.New("only http and https addresses work")
	}
	if sameOrigin(firstURL(req), req.URL) {
		req = req.Clone(req.Context())
		for k, v := range t.headers {
			if strings.EqualFold(k, "Host") {
				req.Host = v
				continue
			}
			req.Header.Set(k, v)
		}
	}
	return t.next.RoundTrip(req)
}

// firstURL walks back through redirects to the original request. Response is set
// only on requests that follow a redirect.
func firstURL(req *http.Request) *url.URL {
	for req.Response != nil && req.Response.Request != nil {
		req = req.Response.Request
	}
	return req.URL
}

func sameOrigin(a, b *url.URL) bool {
	return a.Scheme == b.Scheme && strings.EqualFold(a.Hostname(), b.Hostname()) && port(a) == port(b)
}

func port(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
}
