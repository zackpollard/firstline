package runner

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

var (
	errRejected = errors.New("runner is unknown or revoked")
	errConflict = errors.New("a runner with that name already exists")
	errBadToken = errors.New("runner token is unknown, expired or already used")
)

type client struct {
	host    host
	url     string
	state   *state
	clock   clock.Clock
	log     *slog.Logger
	workers sync.WaitGroup
	ready   chan struct{}
	slots   chan struct{}
}

func Main(ctx context.Context, args []string, lookup func(string) (string, bool), log *slog.Logger) error {
	if len(args) != 0 {
		return errors.New("runner takes no arguments")
	}
	get := func(key string) string { v, _ := lookup("FIRSTLINE_RUNNER_" + key); return strings.TrimSpace(v) }
	base, err := serverURL(get("URL"))
	if err != nil {
		return err
	}
	h := newHost(get("HOST_ROOT"), get("CONFIG"))
	if _, err := loadConfig(h.configFile); err != nil {
		return err
	}
	dir := get("DATA")
	if dir == "" {
		dir = "/data"
	}
	s, err := openState(dir)
	if err != nil {
		return err
	}
	defer func() { _ = s.dir.Close() }()
	token := ""
	if s.ID == "" {
		token = get("TOKEN")
		if file := get("TOKEN_FILE"); file != "" {
			if token != "" {
				return errors.New("set only one runner token source")
			}
			data, err := os.ReadFile(file)
			if err != nil {
				return err
			}
			token = strings.TrimSpace(string(data))
		}
		if token == "" {
			return errors.New("FIRSTLINE_RUNNER_TOKEN or FIRSTLINE_RUNNER_TOKEN_FILE is required for enrolment")
		}
	}
	c := &client{host: h, url: base, state: s, clock: clock.System, log: log, ready: make(chan struct{}, 1), slots: make(chan struct{}, 8)}
	return c.run(ctx, token)
}

func serverURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("set FIRSTLINE_RUNNER_URL to the core URL")
	}
	switch u.Scheme {
	case "https", "wss":
		u.Scheme = "https"
	case "http", "ws":
		addr, _ := netip.ParseAddr(u.Hostname())
		if !addr.IsLoopback() && u.Hostname() != "localhost" {
			return "", errors.New("runner connections require HTTPS outside loopback")
		}
		u.Scheme = "http"
	default:
		return "", errors.New("invalid runner URL scheme")
	}
	return strings.TrimSuffix(strings.TrimSuffix(u.String(), "/"), "/runner/ws"), nil
}

func (c *client) enroll(ctx context.Context, token string) error {
	private := ed25519.NewKeyFromSeed(c.state.Seed)
	body, err := json.Marshal(runnerproto.Enrollment{Version: runnerproto.Version, Token: token, PublicKey: private.Public().(ed25519.PublicKey)})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url+"/runner/enroll", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := outbound.Client(outbound.Options{NoRedirects: true}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusConflict:
		return errConflict
	case http.StatusForbidden:
		return errBadToken
	case http.StatusOK:
	default:
		return errors.New("runner enrolment failed")
	}
	var identity runnerproto.Identity
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
	if err != nil || len(b) > 4096 || json.Unmarshal(b, &identity) != nil || identity.Version != runnerproto.Version || !runnerproto.ValidID(identity.RunnerID) || len(identity.PublicKey) != ed25519.PublicKeySize {
		return errors.New("invalid enrolment response")
	}
	c.state.ID = identity.RunnerID
	c.state.CoreKey = identity.PublicKey
	return c.state.save()
}

func backoff(attempt int) time.Duration {
	base := min(time.Second<<min(attempt, 6), time.Minute)
	n, err := rand.Int(rand.Reader, big.NewInt(int64(base/2)))
	if err != nil {
		return base
	}
	return min(time.Minute, max(time.Second, base*3/4+time.Duration(n.Int64())))
}

func (c *client) run(ctx context.Context, token string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer c.workers.Wait()
	defer cancel()
	var warned error
	for attempt := 0; ctx.Err() == nil; attempt++ {
		var err error
		if c.state.ID == "" {
			err = c.enroll(ctx, token)
			if errors.Is(err, errConflict) || errors.Is(err, errBadToken) || err != nil && c.state.ID != "" {
				return err
			}
		}
		if err == nil {
			var connected bool
			connected, err = c.session(ctx)
			if connected {
				attempt = 0
				warned = nil
			}
		}
		if ctx.Err() != nil {
			return nil
		}
		delay := backoff(attempt)
		if errors.Is(err, errRejected) {
			if !errors.Is(warned, errRejected) {
				c.log.Warn("Runner is unknown or revoked. Retrying in one minute")
			}
			warned = errRejected
			delay = time.Minute
		} else if errors.Is(err, errConfigChanged) {
			continue
		} else if warned == nil {
			c.log.Warn("Runner connection lost. Retrying")
			warned = err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
		}
	}
	return nil
}
