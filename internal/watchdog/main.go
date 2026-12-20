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
	w, err := open(cfg, clock.System, log)
	if err != nil {
		return err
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
	for {
		if err := w.tick(ctx); err != nil && ctx.Err() == nil {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case err := <-stopped:
			return err
		case <-timer.C:
		}
	}
}

func health() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	return mux
}

func open(cfg settings, clk clock.Clock, log *slog.Logger) (*watch, error) {
	st, err := readState(cfg.State)
	if err != nil {
		return nil, err
	}
	if log == nil {
		log = slog.Default()
	}
	return &watch{cfg: cfg, state: st, clk: clk, log: log, mail: mail.New(cfg.SMTP, clk), client: outbound.Client(outbound.Options{Timeout: cfg.Timeout, NoRedirects: true})}, nil
}

type report struct {
	OK     bool `json:"ok"`
	Leader struct {
		Held bool `json:"held"`
	} `json:"leader"`
	Loops map[string]struct {
		LastOK    time.Time `json:"lastOk"`
		Failures  int       `json:"failures"`
		LastError string    `json:"lastError"`
	} `json:"loops"`
	Paging string `json:"paging"`
}

func (w *watch) poll(ctx context.Context) map[string]time.Time {
	now := w.clk.Now()
	unavailable := map[string]time.Time{"Firstline is not responding": now}
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(w.cfg.Core, "/")+"/watch", nil)
	if err != nil {
		return unavailable
	}
	req.Header.Set("Authorization", "Bearer "+w.cfg.Token)
	resp, err := w.client.Do(req)
	if err != nil {
		return unavailable
	}
	defer resp.Body.Close()
	var r report
	if (resp.StatusCode != 200 && resp.StatusCode != 503) || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&r) != nil || r.Paging != "ok" && r.Paging != "failing" {
		return unavailable
	}
	issues := map[string]time.Time{}
	if !r.Leader.Held {
		issues["Firstline has no active leader"] = now
	}
	if r.Paging == "failing" {
		issues[pagingProblem] = now
	}
	for name, loop := range r.Loops {
		if loop.Failures == 0 && loop.LastError == "" {
			continue
		}
		since := loop.LastOK
		if since.IsZero() || since.After(now) {
			since = now
		}
		issues["The "+name+" loop is failing"] = since
	}
	if (!r.OK || resp.StatusCode != 200) && len(issues) == 0 {
		return unavailable
	}
	return issues
}

func (w *watch) tick(ctx context.Context) error {
	issues := w.poll(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(issues) == 0 && w.cfg.Ping != "" {
		if err := w.request(ctx, "GET", w.cfg.Ping, "", nil, "", nil); err != nil {
			w.log.Warn("Watchdog heartbeat failed")
		}
	}
	return w.reconcile(ctx, issues)
}
