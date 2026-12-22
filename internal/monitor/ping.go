package monitor

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/redact"
)

const (
	bodyLimit = 100_000
	// clientLimit is how many addresses a network can try that don't exist.
	clientLimit    = 600
	heartbeatLimit = 60
	// createLimit is how many monitors there can be before a ping no longer makes another.
	createLimit = 500
)

// limiter counts by the minute, in memory.
type limiter struct {
	mu     sync.Mutex
	minute int64
	counts map[string]int
}

func (l *limiter) allow(now time.Time, key string, limit int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if minute := now.Unix() / 60; l.counts == nil || l.minute != minute {
		l.minute, l.counts = minute, map[string]int{}
	}
	l.counts[key]++
	return l.counts[key] <= limit
}

// Handler takes what jobs report, at our own addresses and at those of Healthchecks.
func (s *Service) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("Content-Type", "text/plain; charset=utf-8")
		h.Set("Ping-Body-Limit", strconv.Itoa(bodyLimit))
		code, answer := http.StatusOK, "OK"
		created, err := s.ping(w, r)
		// Only requests that find nothing count here, so they can't take the place of real reports.
		if errors.Is(err, domain.ErrNotFound) && !s.clients.allow(s.Clock.Now(), s.client(r), clientLimit) {
			err = errTooMany
		}
		switch {
		case errors.Is(err, errMethod):
			h.Set("Allow", "GET, HEAD, POST")
			code, answer = http.StatusMethodNotAllowed, errMethod.Error()
		case errors.Is(err, errBadAddress):
			code, answer = http.StatusBadRequest, errBadAddress.Error()
		case errors.Is(err, errTooMany):
			code, answer = http.StatusTooManyRequests, errTooMany.Error()
		case errors.Is(err, domain.ErrNotFound):
			code, answer = http.StatusNotFound, "not found"
		case err != nil:
			s.Log.Error("Could not record heartbeat", "error", err)
			code, answer = http.StatusInternalServerError, "Could not record the heartbeat"
		case created:
			code, answer = http.StatusCreated, "Created"
		}
		w.WriteHeader(code)
		_, _ = io.WriteString(w, answer)
	})
}

// address is one that a job reports to: by a token, or by the ping key and a slug.
type address struct{ token, key, slug string }

var (
	slugPattern = regexp.MustCompile(`^[a-z0-9_-]{1,100}$`)
	digits      = regexp.MustCompile(`^[0-9]+$`)

	errMethod     = errors.New("method not allowed")
	errBadAddress = errors.New("invalid url format")
	errTooMany    = errors.New("rate limit exceeded")
)

func readAddress(r *http.Request) (address, report, error) {
	var to address
	var what report
	path, ours := strings.CutPrefix(r.URL.Path, "/hb/")
	if !ours {
		path = strings.TrimPrefix(path, "/ping/")
	}
	parts := strings.Split(strings.TrimSuffix(path, "/"), "/")
	switch {
	case domain.IsUUID(parts[0]):
		to.token, parts = strings.ToLower(parts[0]), parts[1:]
	case ours:
		to.token, parts = parts[0], parts[1:]
	case len(parts) > 1:
		to.key, to.slug, parts = parts[0], parts[1], parts[2:]
		if !slugPattern.MatchString(to.slug) {
			return to, what, errBadAddress
		}
	default:
		return to, what, domain.ErrNotFound
	}
	action := strings.Join(parts, "/")
	switch action {
	case "":
		what.state = domain.JobOK
	case "start":
		what.state = domain.JobRunning
	case "fail":
		what.state = domain.JobFailed
	case "log":
		what.state = domain.JobLogged
	default:
		if !digits.MatchString(action) {
			return to, what, domain.ErrNotFound
		}
		code, err := strconv.Atoi(action)
		if err != nil || code > 255 {
			return to, what, errBadAddress
		}
		what.state, what.exitCode = domain.JobOK, &code
		if code != 0 {
			what.state = domain.JobFailed
		}
	}
	if query := r.URL.Query(); query.Has("rid") {
		if what.rid = strings.ToLower(query.Get("rid")); !domain.IsUUID(what.rid) {
			return to, what, errBadAddress
		}
	}
	return to, what, nil
}

func (s *Service) client(r *http.Request) string {
	if s.Client == nil {
		return r.RemoteAddr
	}
	return s.Client(r)
}

func (s *Service) ping(w http.ResponseWriter, r *http.Request) (created bool, err error) {
	get := r.Method == http.MethodGet || r.Method == http.MethodHead
	if strings.HasPrefix(r.URL.Path, "/ping/") && !get && r.Method != http.MethodPost {
		return false, errMethod
	}
	to, what, err := readAddress(r)
	if err != nil {
		return false, err
	}
	// A job that has stopped waiting for the answer has still reported.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), time.Minute)
	defer cancel()
	m, created, err := s.find(ctx, to, r.URL.Query().Get("create") == "1")
	if err != nil {
		return false, err
	}
	if !s.heartbeats.allow(s.Clock.Now(), m.ID, heartbeatLimit) {
		return false, errTooMany
	}
	if !m.Enabled { // which isn't a reason for the job to fail
		return false, nil
	}
	what.output = s.readOutput(w, r, to)
	return created, s.Store.RetryTx(ctx, func(ctx context.Context) error {
		m, err := s.Store.LockMonitor(ctx, m.ID)
		if err != nil || !m.Enabled {
			return err
		}
		return s.report(ctx, m, what)
	})
}

// readOutput takes what arrives in time. A slow or broken body doesn't lose the ping. The server
// sets another deadline for the next request. A script that shows what it runs also sends the
// address that it reports to.
func (s *Service) readOutput(w http.ResponseWriter, r *http.Request, to address) string {
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(s.bodyTime))
	body, _ := io.ReadAll(io.LimitReader(r.Body, bodyLimit))
	own := redact.Spellings(to.key, to.token, strings.ToUpper(to.token))
	return redact.Secrets(own.Mask(redact.Storable(string(body))))
}

func (s *Service) find(ctx context.Context, to address, create bool) (m domain.Monitor, created bool, err error) {
	if to.token != "" {
		m, err = s.Store.HeartbeatByHash(ctx, id.Hash(to.token))
		return m, false, err
	}
	_, hash, err := s.Store.PingKey(ctx)
	if err != nil {
		return m, false, err
	}
	if subtle.ConstantTimeCompare([]byte(hash), []byte(id.Hash(to.key))) != 1 {
		return m, false, domain.ErrNotFound
	}
	m, err = s.Store.HeartbeatBySlug(ctx, to.slug)
	if !create || !errors.Is(err, domain.ErrNotFound) {
		return m, false, err
	}
	return s.firstPing(ctx, to.slug)
}

// firstPing makes the heartbeat that a job reports to. It's named after the slug, with a number
// when a monitor has that name already, and gets no address of its own, which nobody would see.
func (s *Service) firstPing(ctx context.Context, slug string) (m domain.Monitor, created bool, err error) {
	err = s.Store.RetryTx(ctx, func(ctx context.Context) error {
		created = false
		// Two of them can arrive at once. The second finds what the first one made.
		if err := s.Store.LockConfigApply(ctx); err != nil {
			return err
		}
		m, err = s.Store.HeartbeatBySlug(ctx, slug)
		if !errors.Is(err, domain.ErrNotFound) {
			return err
		}
		list, err := s.Store.Monitors(ctx)
		if err != nil {
			return err
		}
		if len(list) >= createLimit {
			return domain.ErrNotFound
		}
		name := slug
		for n := 2; slices.ContainsFunc(list, func(other domain.Monitor) bool { return other.Name == name }); n++ {
			name = fmt.Sprintf("%s %d", slug, n)
		}
		made, err := s.create(ctx, domain.System, domain.Monitor{
			Kind: domain.MonitorHeartbeat, Name: name, Slug: slug, Enabled: true, IntervalSeconds: 24 * 60 * 60,
			Config: domain.MonitorConfig{HeartbeatGrace: 60 * 60},
		}, core.CheckSettings{}, "")
		if err != nil {
			return err
		}
		m, created = *made, true
		return nil
	})
	return m, created, err
}

// PingKey describes the key that opens every heartbeat with a slug.
func (s *Service) PingKey(ctx context.Context) (domain.PingKey, error) {
	key, _, err := s.Store.PingKey(ctx)
	return key, err
}

// SetPingKey replaces the ping key with one that jobs use already, or with a new one when it's
// empty. It returns the key, which isn't stored.
func (s *Service) SetPingKey(ctx context.Context, key string) (string, error) {
	if key == "" {
		key = id.Token("flpk_")
	} else if err := domain.ValidatePingKey(key); err != nil {
		return "", err
	}
	return key, s.Store.PutPingKey(ctx, key, false)
}
