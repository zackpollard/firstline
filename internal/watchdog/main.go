// Package watchdog runs independently of the database and the Firstline server.
package watchdog

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/mail"
	"github.com/zackpollard/firstline/internal/outbound"
	_ "github.com/zackpollard/firstline/internal/providers" // the channels it can use
	"github.com/zackpollard/firstline/internal/version"
)

type watch struct {
	cfg    settings
	state  state
	clk    clock.Clock
	client *http.Client
	mail   core.Mailer
	log    *slog.Logger
}

func Main(ctx context.Context, args []string, lookup func(string) (string, bool), log *slog.Logger) error {
	cfg, err := load(args, lookup)
	if err != nil {
		return err
	}
	w := open(cfg, clock.System, log)
	for _, why := range cfg.skipped {
		w.log.Warn("Skipped a part of the watchdog's settings. The rest still works", "problem", why)
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.Listen)
	if err != nil {
		return err
	}
	server := &http.Server{Handler: health(), ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second}
	stopped := make(chan error, 1)
	go func() { stopped <- server.Serve(ln) }()
	defer func() { _ = server.Close() }()
	timer := time.NewTicker(cfg.Interval)
	defer timer.Stop()
	quick := time.NewTicker(pressEvery)
	defer quick.Stop()
	w.tick(ctx)
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-stopped:
			return err
		case <-timer.C:
			w.tick(ctx)
		case <-quick.C:
			if len(cfg.Actions) > 0 {
				w.presses(ctx, true)
			}
		}
	}
}

// HealthURL is where the watchdog using this environment answers its health check.
func HealthURL(lookup func(string) (string, bool)) (string, error) {
	cfg, err := load(nil, lookup)
	if err != nil {
		return "", err
	}
	_, port, err := net.SplitHostPort(cfg.Listen)
	return "http://127.0.0.1:" + port + "/healthz", err
}

func health() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	return mux
}

func open(cfg settings, clk clock.Clock, log *slog.Logger) *watch {
	if log == nil {
		log = slog.Default()
	}
	st, err := readState(cfg.State)
	if err != nil {
		log.Error("Could not read the watchdog state, so it starts afresh", "file", cfg.State, "error", err)
	}
	w := &watch{cfg: cfg, state: st, clk: clk, log: log, mail: mail.New(cfg.SMTP, clk), client: outbound.Client(outbound.Options{Timeout: cfg.Timeout, NoRedirects: true})}
	w.save() // say now, not during an outage, that the state can't be kept
	return w
}

type report struct {
	OK     bool `json:"ok"`
	Leader struct {
		Held bool `json:"held"`
	} `json:"leader"`
	// Loops is null from a replica that isn't the leader.
	Loops map[string]struct {
		LastOK    time.Time `json:"lastOk"`
		Failures  int       `json:"failures"`
		LastError string    `json:"lastError"`
	} `json:"loops"`
	Paging   string `json:"paging"`
	Monitors string `json:"monitors"` // empty from an older server
}

// A loop runs at least every 30 seconds, so one that hasn't finished for this long is stuck.
const stuckAfter = 3 * time.Minute

// poll returns what's wrong now, each with when it began as far as this poll can tell.
func (w *watch) poll(ctx context.Context) map[string]time.Time {
	now := w.clk.Now()
	problem := func(text string) map[string]time.Time { return map[string]time.Time{text: now} }
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(w.cfg.Core, "/")+"/watch", nil)
	if err != nil {
		return problem(unavailable)
	}
	req.Header.Set("User-Agent", "Firstline-Watchdog/"+version.Version)
	req.Header.Set("Authorization", "Bearer "+w.cfg.Token)
	resp, err := w.client.Do(req)
	if err != nil {
		w.log.Warn("Could not reach Firstline", "error", err)
		return problem(unavailable)
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return problem("Firstline refuses the watchdog's token")
	}
	var r report
	if (resp.StatusCode != 200 && resp.StatusCode != 503) || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&r) != nil || r.Paging != "ok" && r.Paging != "failing" {
		w.log.Warn("Firstline sent no usable report", "status", resp.StatusCode)
		return problem(unavailable)
	}
	issues := map[string]time.Time{}
	if !r.Leader.Held {
		issues["Firstline has no active leader"] = now
	}
	if r.Paging == "failing" {
		issues[pagingProblem] = now
	}
	if r.Monitors == "late" {
		issues["Firstline's own monitors are running late"] = now
	}
	for _, text := range w.loops(r, resp.Header.Get("Date")) {
		issues[text] = now
	}
	if (!r.OK || resp.StatusCode != 200) && len(issues) == 0 {
		return problem("Firstline says it isn't healthy")
	}
	return issues
}

// loops names the loops in trouble. Only the leader knows, so another replica's
// answer leaves the leader's last one standing for a while.
func (w *watch) loops(r report, date string) []string {
	st, now := &w.state, w.clk.Now()
	if r.Loops == nil {
		if waiting(now, st.LoopsAt.Add(w.cfg.After), w.cfg.After) {
			return st.Loops
		}
		return nil
	}
	st.Loops, st.LoopsAt = nil, now
	at := now // judged by the server's clock when it sent it
	if t, err := http.ParseTime(date); err == nil {
		at = t
	}
	for name, loop := range r.Loops {
		switch {
		case loop.Failures > 0 || loop.LastError != "":
			st.Loops = append(st.Loops, "The "+name+" loop is failing")
		case !loop.LastOK.IsZero() && at.Sub(loop.LastOK) > stuckAfter:
			st.Loops = append(st.Loops, "The "+name+" loop is stuck")
		}
	}
	return st.Loops
}

func (w *watch) tick(ctx context.Context) {
	issues := w.poll(ctx)
	if ctx.Err() != nil {
		return
	}
	if len(issues) == 0 && w.cfg.Ping != "" {
		if err := w.ping(ctx); err != nil {
			w.log.Warn("Watchdog heartbeat failed", "error", err)
		}
	}
	w.reconcile(ctx, issues)
}
