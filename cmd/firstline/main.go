// Command firstline is the server, the host runner, the watchdog, the relay and their tools.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata" // time zones work in any image

	"github.com/zackpollard/firstline/internal/app"
	"github.com/zackpollard/firstline/internal/config"
	"github.com/zackpollard/firstline/internal/core"
	plugin "github.com/zackpollard/firstline/internal/plugin/run"
	"github.com/zackpollard/firstline/internal/relay"
	"github.com/zackpollard/firstline/internal/responder/engines/claudecode"
	"github.com/zackpollard/firstline/internal/runner"
	"github.com/zackpollard/firstline/internal/version"
	"github.com/zackpollard/firstline/internal/watchdog"
)

const usage = `Firstline: AI-first incident response.

Usage: firstline <command>

  serve            run the server (the default)
  runner           run on a host, so the responder can look at it and act on it
  responder        off, on or status for the command-line switch
  watchdog         watch a Firstline server from another machine
  relay            pass pages on to the iPhone app for its publisher
  apply            apply config files now; --dry-run shows what would change
  plugin           write a plugin: new, test, try, show and pack
  reset-password   set a new password for an account: reset-password <email>
  remove-passkeys  remove all passkeys of an account: remove-passkeys <email>
  claude           run the installed Claude Code; "claude login" signs it in
  healthcheck      exit 0 when the server, runner, watchdog or relay here is healthy
  version          print the version

Settings come from FIRSTLINE_* environment variables; see docs/configuration.md.
`

var errOff = errors.New("responder off")

func main() {
	// A plugin's process reads no settings and hears no signals. Its server starts it, and nobody
	// else has a use for it, so the usage doesn't mention it.
	if len(os.Args) > 1 && os.Args[1] == plugin.Command {
		os.Exit(plugin.Child(os.Args[2:]))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		if errors.Is(err, errOff) {
			os.Exit(2)
		}
		fmt.Fprintln(os.Stderr, "firstline:", err)
		os.Exit(1) //nolint:gocritic // nothing left to clean up
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	command := "serve"
	if len(args) > 0 {
		command, args = args[0], args[1:]
	}
	switch command {
	case "responder", "apply", "reset-password", "healthcheck":
		_ = app.HideMemory() // these run beside the server with its environment. It says so itself if this fails
	}
	switch command {
	case "responder":
		return responderCommand(ctx, args, out)
	case "serve":
		cfg, log, err := load()
		if err != nil {
			return err
		}
		server, err := app.New(ctx, cfg, log)
		if err != nil {
			return untilStopped(err)
		}
		defer server.Close()
		return untilStopped(server.Run(ctx))
	case "runner":
		return untilStopped(runner.Main(ctx, args, os.LookupEnv, logger(os.Getenv("FIRSTLINE_LOG_LEVEL"), os.Getenv("FIRSTLINE_LOG_FORMAT"))))
	case "relay":
		return untilStopped(relay.Main(ctx, args, os.LookupEnv, logger(os.Getenv("FIRSTLINE_LOG_LEVEL"), os.Getenv("FIRSTLINE_LOG_FORMAT"))))
	case "watchdog":
		return untilStopped(watchdog.Main(ctx, args, os.LookupEnv, logger(os.Getenv("FIRSTLINE_LOG_LEVEL"), os.Getenv("FIRSTLINE_LOG_FORMAT"))))
	case "apply", "reset-password", "remove-passkeys":
		cfg, log, err := load()
		if err != nil {
			return err
		}
		switch command {
		case "apply":
			return app.ApplyCommand(ctx, cfg, log, args, out)
		case "remove-passkeys":
			return app.RemovePasskeysCommand(ctx, cfg, log, args, out)
		}
		return app.ResetPasswordCommand(ctx, cfg, log, args, os.Stdin, out)
	case "plugin":
		return pluginCommand(ctx, args, out)
	case "claude":
		return claudecode.Main(ctx, args, os.LookupEnv)
	case "healthcheck":
		return healthcheck(ctx)
	case "version", "--version", "-v":
		_, err := fmt.Fprintln(out, version.Version)
		return err
	case "help", "--help", "-h":
		_, err := fmt.Fprint(out, usage)
		return err
	default:
		return fmt.Errorf("unknown command %q\n\n%s", command, usage)
	}
}

// untilStopped is for commands that run until they're told to stop, which is then how
// they succeed. Any other command that's interrupted hasn't done what it was asked to.
func untilStopped(err error) error {
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

func load() (*config.Config, *slog.Logger, error) {
	cfg, err := config.Load(os.LookupEnv)
	if err != nil {
		return nil, nil, fmt.Errorf("settings need fixing:\n%w", err)
	}
	return cfg, logger(cfg.LogLevel, cfg.LogFormat), nil
}

func logger(level, format string) *slog.Logger {
	var l slog.Level
	if err := l.UnmarshalText([]byte(level)); err != nil {
		l = slog.LevelInfo
	}
	options := &slog.HandlerOptions{Level: l}
	if format == "json" {
		return slog.New(slog.NewJSONHandler(os.Stderr, options))
	}
	return slog.New(slog.NewTextHandler(os.Stderr, options))
}

// healthcheck asks the process in this container how it is. The settings say which
// one that is.
func healthcheck(ctx context.Context) error {
	set := func(name string) bool { return os.Getenv(name) != "" }
	if set("FIRSTLINE_RUNNER_URL") {
		return runner.Healthcheck(os.LookupEnv)
	}
	listen := os.Getenv("FIRSTLINE_LISTEN")
	if listen == "" {
		listen = ":8080"
	}
	_, port, err := net.SplitHostPort(listen)
	target := "http://127.0.0.1:" + port + "/readyz"
	if set("FIRSTLINE_WATCHDOG_CORE") || set("FIRSTLINE_WATCHDOG_CONFIG") {
		target, err = watchdog.HealthURL(os.LookupEnv)
	}
	if set("FIRSTLINE_RELAY_URL") || set("FIRSTLINE_RELAY_URL_FILE") {
		target, err = relay.HealthURL(os.LookupEnv)
	}
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil) //nolint:gosec // the operator names the address
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req) //nolint:gosec // as above
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unhealthy: %s", resp.Status)
	}
	return nil
}

func responderCommand(ctx context.Context, args []string, out io.Writer) error {
	if len(args) != 1 || args[0] != "on" && args[0] != "off" && args[0] != "status" {
		return errors.New("usage: firstline responder off|on|status")
	}
	cfg, log, err := load()
	if err != nil {
		return err
	}
	c, err := app.Open(ctx, cfg, log)
	if err != nil {
		return err
	}
	defer c.Store.Close()
	if args[0] != "status" {
		if err := c.Store.Tx(ctx, func(ctx context.Context) error {
			if err := c.Store.SwitchResponder(ctx, args[0] == "off"); err != nil {
				return err
			}
			return c.Bus.Publish(ctx, core.EventSettingsChanged, "", "", nil)
		}); err != nil {
			return err
		}
	}
	sw, err := c.Store.ResponderSwitch(ctx)
	if err != nil {
		return err
	}
	if sw.OffAt != nil {
		if _, err := fmt.Fprintln(out, "off since", sw.OffAt.Format(time.RFC3339)); err != nil {
			return err
		}
		if args[0] == "status" {
			return errOff
		}
	} else {
		_, err = fmt.Fprintln(out, "on")
		return err
	}
	return nil
}
