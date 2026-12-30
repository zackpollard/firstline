package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/config"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/loop"
	"github.com/zackpollard/firstline/internal/store"
)

// Surface is every handler that isn't a console operation.
type Surface struct {
	Config     *config.Config
	Clock      clock.Clock
	Log        *slog.Logger
	Store      *store.Store
	Subscriber core.Subscriber
	Middleware func(http.Handler) http.Handler // signs people and tokens in

	Console   http.Handler // /app/
	Status    http.Handler // public pages
	Subscribe http.Handler
	OIDC      http.Handler
	Ingest    http.Handler
	Heartbeat http.Handler
	Ack       http.Handler
	Hooks     http.Handler
	Device    http.Handler
	Runner    http.Handler
	MCP       http.Handler

	Watch   func(r *http.Request) (WatchReport, error)
	Alive   func(ctx context.Context) bool // false when only a restart can help
	Metrics http.Handler
}

// WatchReport is what the watchdog reads.
type WatchReport struct {
	OK     bool `json:"ok"`
	Leader struct {
		Held           bool  `json:"held"`
		HeldForSeconds int64 `json:"heldForSeconds"`
	} `json:"leader"`
	Loops    map[string]loop.State `json:"loops"`
	Paging   string                `json:"paging"`   // ok or failing
	Monitors string                `json:"monitors"` // ok, or late when checks of ours should have run long ago
	Version  string                `json:"version"`
}

// Mount adds the surface to the mux that already has the console operations, and
// returns the complete server handler.
func (s *Surface) Mount(mux *http.ServeMux) http.Handler {
	mux.Handle("/app/", consoleHeaders(s.Console))
	mux.Handle("GET /app", http.RedirectHandler("/app/", http.StatusPermanentRedirect))
	mux.Handle("/api/v1/auth/oidc/", s.OIDC)
	mux.HandleFunc("GET /api/v1/stream", s.stream)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) { problem(w, http.StatusNotFound, "no such endpoint") })
	mux.Handle("/ingest/", s.Ingest)
	mux.Handle("/hb/", s.Heartbeat)
	mux.Handle("/ping/", s.Heartbeat)
	mux.Handle("/ack/", s.Ack)
	mux.Handle("/hooks/", s.Hooks)
	mux.Handle("/device/", s.Device)
	mux.Handle("/runner/", s.Runner)
	mux.Handle("/mcp", s.MCP)
	mux.HandleFunc("GET /healthz", s.alive)
	mux.HandleFunc("GET /readyz", s.ready)
	mux.HandleFunc("GET /watch", s.watch)
	mux.HandleFunc("GET /metrics", s.metrics)
	mux.Handle("/subscribe", s.Subscribe)
	mux.Handle("/subscribe/", s.Subscribe)
	mux.Handle("/", s.root())

	statusOnly := http.NewServeMux()
	statusOnly.Handle("/subscribe", s.Subscribe)
	statusOnly.Handle("/subscribe/", s.Subscribe)
	statusOnly.HandleFunc("GET /healthz", s.alive)
	statusOnly.Handle("/", s.Status)

	signedIn := s.Middleware(mux)
	return s.recover(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.Config.StatusHost != "" && strings.EqualFold(hostOnly(r.Host), hostOnly(s.Config.StatusHost)) {
			statusOnly.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store") // the answer depends on who asks
		}
		signedIn.ServeHTTP(w, r)
	}))
}

// root is the status page, or the console when the status page has a host of its own.
func (s *Surface) root() http.Handler {
	if s.Config.StatusHost == "" {
		return s.Status
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, "/app/", http.StatusFound)
	})
}

// hostOnly leaves out the port, and the final dot that a full DNS name may end in.
func hostOnly(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.TrimSuffix(host, ".")
}

func consoleHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		// The console's page carries the rest of its policy, with hashes of its own
		// scripts. frame-ancestors only works as a header.
		h.Set("Content-Security-Policy", "frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

func (s *Surface) recover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			v := recover()
			if err, ok := v.(error); ok && errors.Is(err, http.ErrAbortHandler) {
				panic(v) // net/http cuts the connection, so a half-sent answer isn't taken for a whole one
			}
			if v != nil {
				// The path may hold a token, so only its first part is logged.
				s.Log.Error("request panicked", "area", area(r.URL.Path), "panic", v, "stack", string(debug.Stack()))
				problem(w, http.StatusInternalServerError, "something went wrong; the server log has the details")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func area(path string) string {
	first, _, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	return "/" + first
}

func problem(w http.ResponseWriter, status int, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"status": status, "title": http.StatusText(status), "detail": detail})
}

func (s *Surface) alive(w http.ResponseWriter, r *http.Request) {
	if !s.Alive(r.Context()) {
		problem(w, http.StatusServiceUnavailable, "the built-in checks have stopped, and only a restart can help")
		return
	}
	_, _ = w.Write([]byte("ok\n"))
}

func (s *Surface) ready(w http.ResponseWriter, r *http.Request) {
	if err := s.Store.Ping(r.Context()); err != nil {
		s.Log.Warn("not ready", "error", err)
		problem(w, http.StatusServiceUnavailable, "can't reach the database")
		return
	}
	_, _ = w.Write([]byte("ok\n"))
}

func (s *Surface) watch(w http.ResponseWriter, r *http.Request) {
	if !bearer(r, s.Config.WatchToken) {
		problem(w, http.StatusUnauthorized, "needs the watch token")
		return
	}
	report, err := s.Watch(r)
	if err != nil {
		s.Log.Error("couldn't report health", "error", err)
		problem(w, http.StatusInternalServerError, "couldn't work out its own health")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(report)
}

func (s *Surface) metrics(w http.ResponseWriter, r *http.Request) {
	if !s.Config.MetricsPublic && !bearer(r, s.Config.MetricsToken) {
		problem(w, http.StatusUnauthorized, "needs the metrics token")
		return
	}
	s.Metrics.ServeHTTP(w, r)
}

// bearer compares a token in constant time. An empty token never matches.
func bearer(r *http.Request, want string) bool {
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return ok && want != "" && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

const (
	streamPing = 20 * time.Second
	// Streams end now and then, so a session that has ended stops seeing events. So does
	// one whose client has stopped reading, which would otherwise wait forever.
	streamLife  = 10 * time.Minute
	streamBatch = 500
)

// stream sends events as they commit. A client that reconnects with Last-Event-ID
// gets what it missed, or a "reset" when that's no longer kept.
func (s *Surface) stream(w http.ResponseWriter, r *http.Request) {
	p := auth.From(r.Context())
	if p == nil || !p.Can(domain.RoleViewer) {
		problem(w, http.StatusUnauthorized, "sign in first")
		return
	}
	ctx := r.Context()
	out := http.NewResponseController(w)
	// Subscribe before reading the backlog, so nothing falls between the two.
	live, cancel := s.Subscriber.Subscribe()
	defer cancel()
	last, err := s.resumeFrom(r)
	if err != nil {
		s.Log.Error("couldn't start a stream", "error", err)
		problem(w, http.StatusInternalServerError, "couldn't read events")
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("X-Accel-Buffering", "no")
	_ = out.SetWriteDeadline(time.Now().Add(streamLife + streamPing))
	end := time.NewTimer(streamLife)
	defer end.Stop()
	if last < 0 {
		if last, err = s.Store.LastEventSeq(ctx); err != nil {
			return
		}
		if !send(w, out, last, "reset", []byte("{}")) {
			return
		}
	}
	for {
		batch, err := s.Store.EventsAfter(ctx, last, streamBatch)
		if err != nil {
			return
		}
		for _, e := range batch {
			if !sendEvent(w, out, e) {
				return
			}
			last = e.Seq
		}
		if len(batch) < streamBatch {
			break
		}
	}
	// The ID is for a client that hears nothing before it has to reconnect.
	if _, err := w.Write([]byte(": ready\nid: " + strconv.FormatInt(last, 10) + "\n\n")); err != nil || out.Flush() != nil {
		return
	}
	ping := time.NewTicker(streamPing)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-end.C:
			return
		case <-ping.C:
			if _, err := w.Write([]byte(": ping\n\n")); err != nil || out.Flush() != nil {
				return
			}
		case e, open := <-live:
			if !open {
				return // fell behind; the client reconnects and catches up
			}
			if e.Seq <= last {
				continue
			}
			if !sendEvent(w, out, e) {
				return
			}
			last = e.Seq
		}
	}
}

// resumeFrom is the last event the client saw; the newest one for a first visit;
// or -1 when what it missed is gone.
func (s *Surface) resumeFrom(r *http.Request) (int64, error) {
	var seen int64
	id := r.Header.Get("Last-Event-ID")
	if id == "" {
		id = r.URL.Query().Get("after")
	}
	if id == "" {
		return s.Store.LastEventSeq(r.Context())
	}
	if err := json.Unmarshal([]byte(id), &seen); err != nil || seen < 0 {
		return -1, nil //nolint:nilerr // a bad ID is answered with a reset
	}
	first, err := s.Store.FirstEventSeq(r.Context())
	if err != nil {
		return 0, err
	}
	newest, err := s.Store.LastEventSeq(r.Context())
	if err != nil {
		return 0, err
	}
	if seen > newest || first > seen+1 {
		return -1, nil
	}
	return seen, nil
}

func sendEvent(w http.ResponseWriter, out *http.ResponseController, e domain.Event) bool {
	data, err := json.Marshal(e)
	return err == nil && send(w, out, e.Seq, "", data)
}

func send(w http.ResponseWriter, out *http.ResponseController, seq int64, name string, data []byte) bool {
	var b strings.Builder
	id, _ := json.Marshal(seq)
	b.WriteString("id: " + string(id) + "\n")
	if name != "" {
		b.WriteString("event: " + name + "\n")
	}
	b.WriteString("data: " + string(data) + "\n\n")
	if _, err := w.Write([]byte(b.String())); err != nil {
		return false
	}
	return out.Flush() == nil
}
