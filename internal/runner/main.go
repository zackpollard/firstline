package runner

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

var (
	errRejected = errors.New("this runner is unknown or revoked. To use it again, delete it in the console, empty its data directory and enrol it with a new token")
	errConflict = errors.New("a runner with this token's name already exists. Delete it in the console, or create a token with another name")
	errBadToken = errors.New("the enrolment token is unknown, expired or already used. Create a new one in the console")
)

// appReportSlots is how many app reports run at once on a runner. They have slots of
// their own, so that slow apps don't hold up the responder's calls, as probes don't.
const appReportSlots = 4

type client struct {
	commands sync.Map // call ID to activeCommand
	host     host
	url      string
	state    *state
	clock    clock.Clock
	log      *slog.Logger
	workers  sync.WaitGroup
	ready    chan struct{}
	slots    chan struct{}
	reports  chan struct{} // app reports, so that slow apps don't hold up other calls
	probes   chan struct{}
	hung     atomic.Int32 // tools still running after the runner stopped waiting for them
}

func Main(ctx context.Context, args []string, lookup func(string) (string, bool), log *slog.Logger) error {
	if len(args) != 0 {
		return errors.New("runner takes no arguments")
	}
	get := func(key string) string { v, _ := lookup("FIRSTLINE_RUNNER_" + key); return strings.TrimSpace(v) }
	allowHTTP := false
	if v := get("ALLOW_HTTP"); v != "" {
		var err error
		if allowHTTP, err = strconv.ParseBool(v); err != nil {
			return errors.New("FIRSTLINE_RUNNER_ALLOW_HTTP must be true or false")
		}
	}
	base, exposed, err := serverURL(get("URL"), allowHTTP)
	if err != nil {
		return err
	}
	if exposed {
		log.Warn("The connection to Firstline is not encrypted, because FIRSTLINE_RUNNER_ALLOW_HTTP is true. " +
			"Anyone on the network between this host and Firstline can read the logs, files and other output this runner sends, and can fake its answers. " +
			"Anyone there while it enrols can take control of it. Use https unless you trust that network")
	}
	h := newHost(get("HOST_ROOT"), get("CONFIG"), get("DOCKER_SOCKET"))
	server, _ := lookup("KUBERNETES_SERVICE_HOST")
	port, _ := lookup("KUBERNETES_SERVICE_PORT")
	h.cluster = inCluster(server, port, "/var/run/secrets/kubernetes.io/serviceaccount")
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
	c := &client{host: h, url: base, state: s, clock: clock.System, log: log, ready: make(chan struct{}, 1), slots: make(chan struct{}, 8), reports: make(chan struct{}, appReportSlots), probes: make(chan struct{}, 8)}
	return c.run(ctx, token)
}

// serverURL returns the core's base URL, and whether its traffic can be read on the way.
func serverURL(raw string, allowHTTP bool) (base string, exposed bool, err error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", false, errors.New("set FIRSTLINE_RUNNER_URL to Firstline's address, such as https://firstline.example.com")
	}
	switch u.Scheme {
	case "https", "wss":
		u.Scheme = "https"
	case "http", "ws":
		addr, _ := netip.ParseAddr(u.Hostname())
		exposed = !addr.IsLoopback() && u.Hostname() != "localhost"
		if exposed && !allowHTTP {
			return "", false, errors.New("FIRSTLINE_RUNNER_URL uses http, so anyone on the network in between could read this runner's output or take control of it while it enrols. " +
				"Use https, or set FIRSTLINE_RUNNER_ALLOW_HTTP=true if Firstline is on a private network you trust")
		}
		u.Scheme = "http"
	default:
		return "", false, errors.New("FIRSTLINE_RUNNER_URL must start with https://")
	}
	return strings.TrimSuffix(strings.TrimSuffix(u.String(), "/"), "/runner/ws"), exposed, nil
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
		return fmt.Errorf("enrolment failed: Firstline answered HTTP %d", resp.StatusCode)
	}
	var identity runnerproto.Identity
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
	if err != nil || len(b) > 4096 || json.Unmarshal(b, &identity) != nil || identity.Version != runnerproto.Version || !runnerproto.ValidID(identity.RunnerID) || len(identity.PublicKey) != ed25519.PublicKeySize {
		return errors.New("enrolment failed: the answer did not come from Firstline. Check FIRSTLINE_RUNNER_URL")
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
	logged := ""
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
				logged = ""
			}
		}
		if ctx.Err() != nil {
			return nil
		}
		if errors.Is(err, errConfigChanged) {
			c.log.Info("The runner configuration or the tools on this host changed. Reconnecting")
			continue
		}
		delay := backoff(attempt)
		if errors.Is(err, errRejected) {
			delay = time.Minute
		}
		// Say each reason once, not on every attempt.
		if reason := err.Error(); reason != logged {
			c.log.Warn("Not connected to Firstline. Retrying", "error", reason)
			logged = reason
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
		}
	}
	return nil
}
