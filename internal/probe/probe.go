// Package probe looks at an address once and says what's wrong with it. It's one package so that
// a check means the same wherever it runs from.
package probe

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/outbound"
)

type Options struct {
	Timeout time.Duration
	// Headers are the monitor's own with its secrets filled in.
	Headers map[string]string
	// Allow refuses hosts and ports that may not be asked, those of redirects included. The port
	// is empty for a ping, and both are for a DNS check that names no resolver. A URL can't hold a
	// login then either. Nil allows all.
	Allow func(host, port string) error
	Now   func() time.Time
}

// refusal is why nobody looks at an address, which says nothing about it.
type refusal struct{ error }

func (o Options) allow(host, port string) error {
	if o.Allow == nil {
		return nil
	}
	if err := o.Allow(host, port); err != nil {
		return refusal{err}
	}
	return nil
}

var ping = outbound.Ping // tests replace it

// Run is one look. The monitor's settings have their defaults filled in already.
func Run(ctx context.Context, kind domain.MonitorKind, c domain.MonitorConfig, o Options) domain.ProbeResult {
	ctx, cancel := context.WithTimeout(ctx, o.Timeout)
	defer cancel()
	var result domain.ProbeResult
	start := o.Now()
	took := func() time.Duration { return o.Now().Sub(start) }
	var err error
	switch kind {
	case domain.MonitorHTTP:
		result.Certificate, err = o.http(ctx, c)
	case domain.MonitorTCP:
		err = o.tcp(ctx, c.Address)
	case domain.MonitorDNS:
		err = o.dns(ctx, c)
	case domain.MonitorPing:
		var trip time.Duration
		if err = o.allow(c.Hostname, ""); err == nil {
			trip, err = ping(ctx, c.Hostname)
		}
		if err == nil { // without what a lost echo before it cost
			took = func() time.Duration { return trip }
		} else if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
			err = o.silence()
		}
	default:
		err = errors.New("unsupported monitor type")
	}
	result.LatencyMS = took().Milliseconds()
	if _, refused := errors.AsType[refusal](err); refused || errors.Is(err, outbound.ErrPingRefused) {
		result.NotChecked = err.Error()
	} else if err != nil {
		result.Problem = err.Error()
	}
	return result
}

func (o Options) silence() error { return fmt.Errorf("no answer within %s", o.Timeout) }

func (o Options) tcp(ctx context.Context, address string) error {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	if err := o.allow(host, port); err != nil {
		return err
	}
	conn, err := outbound.Dialer(outbound.Options{Timeout: o.Timeout})(ctx, "tcp", address)
	if err != nil {
		return err
	}
	return conn.Close()
}

func (o Options) allowURL(u *url.URL) error {
	if o.Allow != nil && u.User != nil {
		return refusal{errors.New("a check from a runner can't sign in with a URL")}
	}
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	return o.allow(u.Hostname(), port)
}

func (o Options) http(ctx context.Context, c domain.MonitorConfig) (*domain.Certificate, error) {
	req, err := http.NewRequestWithContext(ctx, c.Method, c.URL, nil)
	if err != nil {
		return nil, errors.New("could not create the HTTP request")
	}
	client := outbound.Client(outbound.Options{
		Timeout: o.Timeout, Redirects: true, NoRedirects: c.NoRedirects, SkipTLSVerify: c.SkipTLSVerify, Headers: o.Headers,
		// Browsers follow these too, and without a login or headers nothing is given away.
		Downgrades: len(o.Headers) == 0 && req.URL.User == nil,
	})
	follow := client.CheckRedirect
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if err := follow(next, via); err != nil {
			return err
		}
		return o.allowURL(next.URL)
	}
	if err := o.allowURL(req.URL); err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		if slow, ok := errors.AsType[net.Error](err); ctx.Err() != nil || ok && slow.Timeout() {
			err = o.silence()
		}
		// The outer error repeats the whole URL, which may hold a token.
		var request *url.Error
		if errors.As(err, &request) {
			err = request.Err
		}
		return firstCertificate(resp), err // there's an answer when it's the redirect that failed
	}
	defer resp.Body.Close()
	return firstCertificate(resp), o.answer(resp, c)
}

// firstCertificate is that of the address itself, not of one it sent us on to.
func firstCertificate(resp *http.Response) *domain.Certificate {
	for resp != nil && resp.Request != nil && resp.Request.Response != nil {
		resp = resp.Request.Response
	}
	return certificate(resp)
}

func certificate(resp *http.Response) *domain.Certificate {
	if resp == nil || resp.TLS == nil || len(resp.TLS.PeerCertificates) == 0 {
		return nil
	}
	shown := resp.TLS.PeerCertificates[0]
	return &domain.Certificate{NotBefore: shown.NotBefore, NotAfter: shown.NotAfter}
}

func (o Options) answer(resp *http.Response, c domain.MonitorConfig) error {
	if !accepted(resp.StatusCode, c.ExpectStatus) {
		return fmt.Errorf("unexpected HTTP status %d", resp.StatusCode)
	}
	if c.CertDaysLeft > 0 {
		shown := cmp.Or(certificate(resp), firstCertificate(resp)) // it can have sent us on to http
		if shown == nil {
			return errors.New("server did not provide a certificate")
		}
		if shown.NotAfter.Sub(o.Now()) < time.Duration(c.CertDaysLeft)*24*time.Hour {
			return fmt.Errorf("the certificate expires on %s, in less than %d days", shown.NotAfter.UTC().Format(time.DateOnly), c.CertDaysLeft)
		}
	}
	if c.ExpectBody != "" {
		return findText(resp.Body, []byte(c.ExpectBody))
	}
	return nil
}

func accepted(code int, statuses []string) bool {
	if len(statuses) == 0 {
		return code >= 200 && code < 300
	}
	for _, status := range statuses {
		low, high, ok := StatusRange(status)
		if ok && code >= low && code <= high {
			return true
		}
	}
	return false
}

// StatusRange reads a status code or a range of them, such as 200-299.
func StatusRange(status string) (int, int, bool) {
	low, high, both := strings.Cut(status, "-")
	if !both {
		high = low
	}
	a, err1 := strconv.Atoi(low)
	b, err2 := strconv.Atoi(high)
	return a, b, err1 == nil && err2 == nil && a >= 100 && a <= b && b <= 599
}

// Keep enough overlap for a match split across reads.
func findText(r io.Reader, text []byte) error {
	buf := make([]byte, len(text)+32*1024)
	kept := 0
	for {
		n, err := r.Read(buf[kept:])
		data := buf[:kept+n]
		if bytes.Contains(data, text) {
			return nil
		}
		if errors.Is(err, io.EOF) {
			return errors.New("response did not contain the expected text")
		}
		if err != nil {
			return errors.New("could not read the HTTP response")
		}
		kept = copy(buf, data[max(0, len(data)-len(text)+1):])
	}
}
