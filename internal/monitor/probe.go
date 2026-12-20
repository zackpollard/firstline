package monitor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/outbound"
)

func (s *Service) probe(ctx context.Context, m domain.Monitor) error {
	setDefaults(&m) // config files store monitors as they're written
	timeout := time.Duration(m.TimeoutSeconds) * time.Second
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := m.Config
	options := outbound.Options{Timeout: timeout}
	switch m.Kind {
	case domain.MonitorHTTP:
		headers, err := s.fillSecrets(ctx, c.Headers)
		if err != nil {
			return err
		}
		options.Redirects, options.NoRedirects, options.SkipTLSVerify, options.Headers = true, c.NoRedirects, c.SkipTLSVerify, headers
		return s.httpProbe(ctx, c, outbound.Client(options), timeout)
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

var secretRef = regexp.MustCompile(`\{\{\s*secret\.([a-z0-9_]{1,64})\s*\}\}`)

// fillSecrets replaces {{secret.name}} with stored secrets, so a monitor's settings
// never hold a credential.
func (s *Service) fillSecrets(ctx context.Context, headers map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(headers))
	for name, value := range headers {
		for _, ref := range secretRef.FindAllStringSubmatch(value, -1) {
			// Monitors from config files don't pass through validate.
			if slices.Contains(core.GeneratedSecrets, ref[1]) {
				return nil, fmt.Errorf("%s belongs to Firstline and can't be sent anywhere", ref[1])
			}
			secret, err := s.Secrets.Secret(ctx, ref[1])
			if err != nil {
				return nil, err
			}
			if secret == "" {
				return nil, fmt.Errorf("there's no stored secret called %s", ref[1])
			}
			value = strings.ReplaceAll(value, ref[0], secret)
		}
		out[name] = value
	}
	return out, nil
}

func (s *Service) httpProbe(ctx context.Context, c domain.MonitorConfig, client *http.Client, timeout time.Duration) error {
	req, err := http.NewRequestWithContext(ctx, c.Method, c.URL, nil)
	if err != nil {
		return errors.New("could not create the HTTP request")
	}
	resp, err := client.Do(req)
	if err != nil {
		if slow, ok := errors.AsType[net.Error](err); ctx.Err() != nil || ok && slow.Timeout() {
			return fmt.Errorf("no answer within %s", timeout)
		}
		// The outer error repeats the whole URL, which may hold a token.
		var request *url.Error
		if errors.As(err, &request) {
			err = request.Err
		}
		return err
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
			return fmt.Errorf("the certificate expires on %s, in less than %d days", resp.TLS.PeerCertificates[0].NotAfter.UTC().Format(time.DateOnly), c.CertDaysLeft)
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
