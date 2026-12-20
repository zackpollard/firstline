package monitor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/outbound"
)

func (s *Service) probe(ctx context.Context, m domain.Monitor) error {
	timeout := time.Duration(m.TimeoutSeconds) * time.Second
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := m.Config
	options := outbound.Options{Timeout: timeout}
	switch m.Kind {
	case domain.MonitorHTTP:
		options.Redirects, options.NoRedirects, options.SkipTLSVerify, options.Headers = true, c.NoRedirects, c.SkipTLSVerify, c.Headers
		return s.httpProbe(ctx, c, outbound.Client(options))
	case domain.MonitorTCP:
		conn, err := outbound.Dialer(options)(ctx, "tcp", c.Address)
		if err != nil {
			return err
		}
		return conn.Close()
	case domain.MonitorDNS:
		return dnsProbe(ctx, c, options)
	default:
		return errors.New("unsupported monitor type")
	}
}

func (s *Service) httpProbe(ctx context.Context, c domain.MonitorConfig, client *http.Client) error {
	req, err := http.NewRequestWithContext(ctx, c.Method, c.URL, nil)
	if err != nil {
		return errors.New("could not create the HTTP request")
	}
	resp, err := client.Do(req)
	if err != nil {
		// Transport errors can include the URL, its query and redirect targets.
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("HTTP request failed")
	}
	defer resp.Body.Close()
	if !accepted(resp.StatusCode, c.ExpectStatus) {
		return fmt.Errorf("unexpected HTTP status %d", resp.StatusCode)
	}
	if c.CertDaysLeft > 0 {
		if resp.TLS == nil || len(resp.TLS.PeerCertificates) == 0 {
			return errors.New("server did not provide a certificate")
		}
		if resp.TLS.PeerCertificates[0].NotAfter.Sub(s.Clock.Now()) < time.Duration(c.CertDaysLeft)*24*time.Hour {
			return fmt.Errorf("certificate expires in fewer than %d days", c.CertDaysLeft)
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
		low, high, ok := statusRange(status)
		if ok && code >= low && code <= high {
			return true
		}
	}
	return false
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
