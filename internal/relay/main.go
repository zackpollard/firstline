package relay

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/config"
	"github.com/zackpollard/firstline/internal/limit"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/secretbox"
)

// Main is `firstline relay`.
func Main(ctx context.Context, args []string, lookup config.Lookup, log *slog.Logger) error {
	if len(args) > 0 {
		return errors.New("firstline relay takes no arguments; its settings are the FIRSTLINE_RELAY_ variables in docs/configuration.md")
	}
	cfg, err := config.LoadRelay(lookup)
	if err != nil {
		return err
	}
	r, err := open(cfg, clock.System, log)
	if err != nil {
		return err
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.Listen)
	if err != nil {
		return err
	}
	server := &http.Server{Handler: r.Handler(), ReadTimeout: 10 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 16 << 10}
	stopped := make(chan error, 1)
	go func() { stopped <- server.Serve(ln) }()
	log.Info("The relay is ready", "address", cfg.URL.String(), "app", cfg.App)
	timer := time.NewTicker(time.Minute)
	defer timer.Stop()
	for {
		r.ask(ctx)
		select {
		case <-ctx.Done():
			// A page that's halfway to Apple still gets there.
			closing, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			defer cancel()
			return server.Shutdown(closing)
		case err := <-stopped:
			return err
		case <-timer.C:
		}
	}
}

// answers is how long Apple has. A server waits 10 seconds for the relay, and has to hear what's wrong before that.
const answers = 8 * time.Second

func open(cfg *config.Relay, clk clock.Clock, log *slog.Logger) (*Relay, error) {
	box, err := secretbox.New(cfg.Secret)
	if err != nil {
		return nil, err
	}
	key, err := readKey(cfg.AppleKey)
	if err != nil {
		return nil, err
	}
	return &Relay{
		url: cfg.URL, box: box, clock: clk, log: log,
		client: func(r *http.Request) string { return auth.ClientNetwork(r, cfg.TrustedProxies) },
		apple: &apple{client: outbound.Client(outbound.Options{Timeout: answers, NoRedirects: true}), production: production, sandbox: sandbox,
			clock: clk, key: key, keyID: cfg.AppleKeyID, team: cfg.AppleTeam, app: cfg.App},
		today: limit.Counter{Every: 24 * time.Hour}, nobody: limit.Counter{Every: 24 * time.Hour}, asked: limit.Counter{Every: time.Hour},
	}, nil
}

// HealthURL is where the relay using this environment answers its health check.
func HealthURL(lookup config.Lookup) (string, error) {
	cfg, err := config.LoadRelay(lookup)
	if err != nil {
		return "", err
	}
	_, port, err := net.SplitHostPort(cfg.Listen)
	return "http://127.0.0.1:" + port + "/healthz", err
}
