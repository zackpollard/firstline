// Package app puts the services together and runs them.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zackpollard/firstline/internal/api"
	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/bus"
	"github.com/zackpollard/firstline/internal/chat"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/config"
	"github.com/zackpollard/firstline/internal/configfile"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/correlate"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/incident"
	"github.com/zackpollard/firstline/internal/ingest"
	"github.com/zackpollard/firstline/internal/leader"
	"github.com/zackpollard/firstline/internal/loop"
	"github.com/zackpollard/firstline/internal/mail"
	"github.com/zackpollard/firstline/internal/mcp"
	"github.com/zackpollard/firstline/internal/monitor"
	"github.com/zackpollard/firstline/internal/paging"
	plugins "github.com/zackpollard/firstline/internal/plugin/service"
	"github.com/zackpollard/firstline/internal/policy"
	_ "github.com/zackpollard/firstline/internal/providers" // everything it can work with
	"github.com/zackpollard/firstline/internal/publish"
	"github.com/zackpollard/firstline/internal/repository"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/responder"
	"github.com/zackpollard/firstline/internal/responder/engines"
	"github.com/zackpollard/firstline/internal/runnerhub"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/status"
	"github.com/zackpollard/firstline/internal/statuspage"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/subscribe"
	"github.com/zackpollard/firstline/internal/tools"
	"github.com/zackpollard/firstline/internal/vault"
	"github.com/zackpollard/firstline/internal/version"
	"github.com/zackpollard/firstline/internal/web"
	"github.com/zackpollard/firstline/internal/webui"
)

// App is one running Firstline server.
type App struct {
	cfg     *config.Config
	log     *slog.Logger
	clock   clock.Clock
	store   *store.Store
	bus     *bus.Bus
	elector *leader.Elector
	health  *loop.Health
	tickers []core.Ticker
	handler http.Handler
	unlock  func()

	replica      string
	leadingSince atomic.Pointer[time.Time] // nil while another replica leads

	auth    *auth.Service
	sources *ingest.Service
	policy  *policy.Engine
	hub     *runnerhub.Hub
	remote  *monitor.Remote
	files   *configfile.Service
	plugins *plugins.Service
	chat    *chat.Service
	paging  *paging.Service
	agent   *responder.Service

	subscribers *subscribe.Service
}

// The responder, paging and tools all call each other. These are filled in once
// everything exists.
type lateConversation struct{ core.Conversation }
type lateRunners struct{ core.Runners }
type lateAppReports struct{ core.AppReports }

// Core is the part of the app that commands such as `apply` need too.
type Core struct {
	Config *config.Config
	Log    *slog.Logger
	Clock  clock.Clock
	Store  *store.Store
	Bus    *bus.Bus
	Box    *secretbox.Box
	Vault  *vault.Vault
}

// Open connects to the database, brings its schema up to date and loads the key.
func Open(ctx context.Context, cfg *config.Config, log *slog.Logger) (*Core, error) {
	return openCore(ctx, cfg, log, false)
}

// openCore creates and migrates nothing when readOnly is set, and fails if that's needed.
func openCore(ctx context.Context, cfg *config.Config, log *slog.Logger, readOnly bool) (*Core, error) {
	clk := clock.System
	schema, key := (*store.Store).Migrate, secretbox.LoadOrCreate
	if readOnly {
		schema, key = (*store.Store).CheckSchema, secretbox.Load
		if path, ok := isSQLite(cfg.DatabaseURL); ok {
			if _, err := os.Stat(path); err != nil {
				return nil, fmt.Errorf("there's no database to compare with: %w", err)
			}
		}
	}
	s, err := store.Open(ctx, cfg.DatabaseURL, clk)
	if err != nil {
		return nil, err
	}
	if err := schema(s, ctx); err != nil {
		_ = s.Close()
		return nil, err
	}
	var box *secretbox.Box
	if cfg.SecretKey != "" {
		box, err = secretbox.New(cfg.SecretKey)
	} else {
		box, err = key(filepath.Join(cfg.DataDir, "secret.key"))
	}
	if err != nil {
		_ = s.Close()
		return nil, err
	}
	return &Core{
		Config: cfg, Log: log, Clock: clk, Store: s, Bus: bus.New(s, log), Box: box,
		Vault: vault.New(s, box, map[string]string{core.SecretAnthropicAPIKey: cfg.AnthropicAPIKey, core.SecretSetupToken: cfg.SetupToken}),
	}, nil
}

// New builds a server. Call Close when Run returns.
func New(ctx context.Context, cfg *config.Config, log *slog.Logger) (*App, error) {
	return NewWithReader(ctx, cfg, log, web.New(web.Options{}))
}

// NewWithReader lets a game day serve its own documentation.
func NewWithReader(ctx context.Context, cfg *config.Config, log *slog.Logger, pages *web.Reader) (*App, error) {
	if err := HideMemory(); err != nil {
		log.Warn("other processes of this user can read the server's memory", "error", err)
	}
	unlock, err := lockData(cfg)
	if err != nil {
		return nil, err
	}
	c, err := Open(ctx, cfg, log)
	if err != nil {
		unlock()
		return nil, err
	}
	a := &App{cfg: cfg, log: log, clock: c.Clock, store: c.Store, bus: c.Bus, health: loop.NewHealth(), unlock: unlock, replica: id.New("rep")}
	a.elector = leader.New(c.Store, a.replica, log)
	a.build(c, pages)
	if err := a.prepare(ctx); err != nil {
		a.Close()
		return nil, err
	}
	return a, nil
}

func (a *App) build(c *Core, pages *web.Reader) {
	cfg, log, clk, s := a.cfg, a.log, a.clock, c.Store
	conversation, runners, apps := &lateConversation{}, &lateRunners{}, &lateAppReports{}
	mailer := mail.New(cfg.SMTP, clk)
	statusURL := cfg.LiveStatusURL()

	projector := status.New(status.Deps{Store: s, Publisher: c.Bus, Settings: c.Vault, Clock: clk, Log: log})
	incidentDeps := incident.Deps{Store: s, Publisher: c.Bus, Projector: projector, Settings: c.Vault, Clock: clk, Log: log, AllowedHosts: []string{statusURL.Hostname(), cfg.StatusPageURL().Hostname()}}
	incidents := incident.New(incidentDeps)
	maintenance := incident.NewMaintenance(incidentDeps)

	client := func(r *http.Request) string { return auth.ClientNetwork(r, cfg.TrustedProxies) }
	a.sources = ingest.New(ingest.Deps{Store: s, Publisher: c.Bus, Projector: projector, Settings: c.Vault, Clock: clk, Log: log, PublicURL: cfg.PublicURL})
	monitors := monitor.New(monitor.Deps{Store: s, Sink: a.sources, Publisher: c.Bus, Secrets: c.Vault, Clock: clk, Log: log, PublicURL: cfg.PublicURL, Client: client, DataDir: cfg.DataDir, Apps: apps})
	if err := monitors.RemoveUploads(); err != nil {
		log.Error("Could not remove an uploaded file", "error", err)
	}
	correlator := correlate.New(correlate.Deps{Store: s, Incidents: incidents, Projector: projector, Settings: c.Vault, Publisher: c.Bus, Clock: clk, Log: log})

	var agent *responder.Service
	a.paging = paging.New(paging.Deps{
		ChatReader: true,
		Store:      s, Publisher: c.Bus, Incidents: incidents, Conversation: conversation, Settings: c.Vault, Secrets: c.Vault, Box: c.Box, Mailer: mailer,
		Clock: clk, Log: log, PublicURL: cfg.PublicURL, OutboundAllow: cfg.OutboundAllow, Client: client,
		ResponderReady: func(ctx context.Context) bool { return agent.Ready(ctx) },
	})

	a.policy = policy.New(policy.Deps{Store: s, Clock: clk, Log: log})
	external := mcp.NewClient(mcp.ClientDeps{Store: s, Publisher: c.Bus, Box: c.Box, Clock: clk, Log: log})
	repos := repository.New(s, c.Box, clk, cfg.DataDir)
	named := &requests.Service{DB: s, Box: c.Box, Secrets: c.Vault, Runners: runners, Clock: clk, Log: log}
	apps.AppReports = named
	a.plugins = &plugins.Service{
		Store: s, Box: c.Box, Vault: c.Vault, Requests: *named, Servers: external.Admin(), Publisher: c.Bus, Clock: clk, Code: plugins.NewCode(a.replica, log),
		ApplyRules: func(ctx context.Context) error {
			if err := a.sources.ApplyRules(ctx); err != nil {
				return err
			}
			if err := incidents.RefreshComponents(ctx, nil); err != nil {
				return err
			}
			return projector.Recompute(ctx)
		},
	}
	named.Plugin = a.plugins.Running
	toolbox := tools.New(tools.Deps{
		Requests: named, Pages: pages, SecretSpellings: c.Vault.SecretSpellings,
		Store: s, Publisher: c.Bus, Policy: a.policy, Runners: runners, External: external, Repositories: repos, Box: c.Box, PublicURL: cfg.PublicURL, Incidents: incidents, Pager: a.paging,
		OwnPages: []*url.URL{cfg.PublicURL, cfg.LiveStatusURL(), cfg.StatusPageURL()}, Conversation: conversation, Settings: c.Vault, Clock: clk, Log: log,
	})
	a.hub = runnerhub.New(runnerhub.Deps{Requests: named, Ready: toolbox.Ready, Store: s, Publisher: c.Bus, Subscriber: c.Bus, Secrets: c.Vault, Clock: clk, Log: log, ReplicaID: a.replica})
	runners.Runners, monitors.Runners = a.hub, a.hub
	a.remote = monitor.NewRemote(monitors)

	opened := engines.Open(engines.Setup{Secrets: c.Vault, Tools: toolbox, Store: s, DataDir: cfg.DataDir, Program: cfg.ClaudeBin, Version: cfg.ClaudeVersion, Log: log})
	toolbox.Searchers = map[string]engines.Searcher{}
	for _, e := range opened.List() {
		if searcher, ok := e.Provider.(engines.Searcher); ok {
			toolbox.Searchers[e.Kind] = searcher
		}
	}
	agent = responder.New(responder.Deps{
		Store: s, Publisher: c.Bus, Incidents: incidents, Pager: a.paging, Tools: toolbox, Settings: c.Vault, Clock: clk, Log: log,
		Engines: opened,
		MCPURL:  loopback(cfg.Listen) + "/mcp", Host: cfg.ReplicaID,
	})
	conversation.Conversation = agent
	incidents.OnSeparate = agent.Separate
	incidents.OnMerge = func(ctx context.Context, source, keeper domain.Incident, reason string) (func(context.Context) error, error) {
		if err := agent.Merge(ctx, source, keeper, reason); err != nil {
			return nil, err
		}
		if err := toolbox.WithdrawMerged(ctx, source, keeper); err != nil {
			return nil, err
		}
		return a.paging.Merge(ctx, source, keeper)
	}

	subscribers := subscribe.New(subscribe.Deps{
		Store: s, Settings: c.Vault, Mailer: mailer, Box: c.Box, Clock: clk, Log: log, StatusURL: statusURL, PublishedURL: cfg.StatusURL,
		Client: client,
	})
	page := statuspage.New(statuspage.Deps{
		Store: s, Uptime: projector, Settings: c.Vault, Clock: clk, Log: log, BaseURL: statusURL, PublishedURL: cfg.StatusURL,
		SubscribeEnabled: func(ctx context.Context) bool {
			v, err := c.Vault.Settings(ctx)
			return err == nil && v.StatusPage.Subscriptions && mailer.Enabled()
		},
	})
	publisher := publish.New(publish.Deps{Store: s, Renderer: page, Settings: c.Vault, Secrets: c.Vault, Clock: clk, Log: log})
	a.auth = auth.New(auth.Deps{Store: s, Config: cfg, Secrets: c.Vault, Clock: clk, Log: log})
	a.files = configFiles(c, projector, a.sources, incidents, a.plugins)
	a.agent, a.subscribers = agent, subscribers

	chatRooms := &chat.Service{DB: s, Bus: c.Bus, Paging: a.paging, Tools: toolbox, Incidents: incidents, Conversation: agent, URL: cfg.PublicURL, Box: c.Box, Clock: clk, Log: log, Ready: agent.Ready}
	a.chat = chatRooms
	a.tickers = []core.Ticker{chatRooms, projector, maintenance, monitors, correlator, a.paging, a.paging.Notices(), toolbox, agent, subscribers, publisher, &housekeeping{store: s, auth: a.auth, settings: c.Vault, clock: clk}}

	mux := http.NewServeMux()
	api.New(mux, api.Deps{
		Requests:      named,
		Plugins:       a.plugins,
		ConfigProblem: a.files.Problem, ConfigSkipped: a.files.Skipped, MonitorConfig: a.files.Monitors, Box: c.Box, TestRepository: repos.Test,
		Config: cfg, Clock: clk, Log: log, Store: s, Publisher: c.Bus, Signals: a.sources, Settings: c.Vault,
		Incidents: incidents, Projector: projector, Pager: a.paging, Tools: toolbox, Policy: a.policy, Conversation: agent,
		Accounts: a.auth, Maintenance: maintenance, Monitors: monitors, Sources: a.sources, Channels: a.paging.Channels(), OnCall: a.paging,
		RunnerAdmin: a.hub, Responder: agent, MCP: external.Admin(), Vault: c.Vault, Publish: publisher, Subscribers: subscribers, Uptime: projector,
	})
	surface := api.Surface{
		Config: cfg, Clock: clk, Log: log, Store: s, Subscriber: c.Bus, Middleware: a.auth.Middleware,
		Console: webui.Handler("/app"), Status: page.Handler(), Subscribe: subscribers.Handler(), OIDC: a.auth.OIDCHandler(),
		Ingest: a.sources.Handler(), Heartbeat: monitors.Handler(), Ack: a.paging.AckHandler(), Hooks: a.paging.HookHandler(), Device: a.paging.DeviceHandler(),
		Runner: a.hub.Handler(), MCP: mcp.NewServer(mcp.ServerDeps{Store: s, Tools: toolbox, Log: log, Version: version.Version}),
		Watch: a.watch, Alive: a.alive, Metrics: http.HandlerFunc(a.metrics),
	}
	a.handler = surface.Mount(mux)
}

func configFiles(c *Core, projector core.Projector, signals core.SignalSink, incidents core.Incidents, installed *plugins.Service) *configfile.Service {
	issuer := ""
	if c.Config.OIDC.Enabled() {
		issuer = c.Config.OIDC.Issuer
	}
	return configfile.New(configfile.Deps{
		Store: c.Store, Publisher: c.Bus, Projector: projector, Signals: signals, Incidents: incidents, Box: c.Box, Clock: c.Clock, Log: c.Log,
		Plugins: installed, PublicURL: c.Config.PublicURL, Lookup: os.LookupEnv, OIDCIssuer: issuer,
		ValidateMonitor: monitor.Validate, ValidateSource: ingest.ValidateSource, ValidateChannel: paging.ValidateChannel,
	})
}

// loopback is how a process on this machine reaches the server.
func loopback(listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "http://" + listen
	}
	if ip := net.ParseIP(host); host == "" || ip != nil && ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}

// prepare writes what a new installation starts with.
func (a *App) prepare(ctx context.Context) error {
	if err := a.bus.Start(ctx); err != nil {
		return err
	}
	if err := a.store.TouchReplica(ctx, a.replica, version.Version); err != nil {
		return err
	}
	if err := a.sources.EnsureBuiltin(ctx); err != nil {
		return fmt.Errorf("built-in source: %w", err)
	}
	if err := a.policy.EnsureDefaults(ctx); err != nil {
		return fmt.Errorf("default policy: %w", err)
	}
	// The files may set up what a plugin has. One that doesn't run says so on its page, and stops nothing else.
	if err := a.plugins.Sync(ctx); err != nil {
		return fmt.Errorf("plugins: %w", err)
	}
	if a.cfg.ConfigDir != "" {
		// A mistake in a file, or a folder that isn't mounted yet, must not stop paging.
		// The last good configuration is still in the database, and Watch tries again.
		a.files.Load(ctx, a.cfg.ConfigDir)
	}
	if err := a.auth.AnnounceSigning(ctx); err != nil {
		return fmt.Errorf("passkeys: %w", err)
	}
	return a.auth.AnnounceSetup(ctx)
}

// Handler is the whole HTTP surface, for tests.
func (a *App) Handler() http.Handler { return a.handler }

// Run serves until the context ends, then shuts down cleanly.
func (a *App) Run(ctx context.Context) error {
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", a.cfg.Listen)
	if err != nil {
		return err
	}
	return a.Serve(ctx, listener)
}

// Serve is Run on a listener that's already open.
func (a *App) Serve(ctx context.Context, listener net.Listener) error {
	server := &http.Server{Handler: a.handler, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, ErrorLog: slog.NewLogLogger(a.log.Handler(), slog.LevelDebug)}
	background, stop := context.WithCancel(context.WithoutCancel(ctx))
	defer stop()
	var wg sync.WaitGroup
	run := func(name string, f func(ctx context.Context) error) {
		wg.Go(func() {
			if err := f(background); err != nil && background.Err() == nil {
				a.log.Error("background work stopped", "what", name, "error", err)
			}
		})
	}
	run("events", a.bus.Run)
	run("runners", a.hub.Run)
	run("checks from runners", func(ctx context.Context) error {
		loop.Run(ctx, a.clock, a.bus, a.log, loop.NewHealth(), a.remote)
		return nil
	})
	run("presence", a.presence)
	run("plugins", func(ctx context.Context) error {
		changed, cancel := a.bus.Subscribe(core.EventSettingsChanged)
		defer cancel()
		return a.plugins.Run(ctx, changed)
	})
	run("leader", func(ctx context.Context) error { return a.elector.Run(ctx, a.lead) })
	if a.cfg.ConfigDir != "" {
		run("config files", func(ctx context.Context) error { return a.files.Watch(ctx, a.cfg.ConfigDir) })
	}

	failed := make(chan error, 1)
	go func() { failed <- server.Serve(listener) }()
	a.log.Info("Firstline is up", "version", version.Version, "listening", listener.Addr().String(), "url", a.cfg.PublicURL.String())

	var result error
	select {
	case <-ctx.Done():
		a.log.Info("shutting down")
	case err := <-failed:
		if !errors.Is(err, http.ErrServerClosed) {
			result = err
		}
	}
	// Background work goes first, while the server can still answer an engine's last calls.
	stop()
	wg.Wait()
	grace, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := server.Shutdown(grace); err != nil {
		_ = server.Close() // live streams and runner connections don't end by themselves
	}
	// A message whose result isn't written down is sent again after the restart. Each
	// has its own time limit.
	a.paging.Wait()
	a.subscribers.Wait()
	return result
}

// lead runs the reconcilers while this replica is the leader.
func (a *App) lead(ctx context.Context, _ int64) {
	now := a.clock.Now()
	a.leadingSince.Store(&now)
	defer a.leadingSince.Store(nil)
	if a.chat != nil {
		done := make(chan struct{})
		go func() { defer close(done); a.chat.Readers(ctx) }()
		defer func() { <-done }()
	}
	loop.Run(ctx, a.clock, a.bus, a.log, a.health, a.tickers...)
	// Turns and slow chats run beside the loop, and must be over before another replica leads.
	a.agent.Wait()
	if a.chat != nil {
		a.chat.Wait()
	}
}

// presence tells the other replicas this one is alive.
func (a *App) presence(ctx context.Context) error {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			gone, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			defer cancel()
			return a.store.RemoveReplica(gone, a.replica)
		case <-ticker.C:
			if err := a.store.TouchReplica(ctx, a.replica, version.Version); err != nil && ctx.Err() == nil {
				a.log.Warn("couldn't report presence", "error", err)
			}
		}
	}
}

func (a *App) Close() {
	a.plugins.Code.Close()
	if err := a.store.Close(); err != nil {
		a.log.Warn("closing the database", "error", err)
	}
	a.unlock()
}

// Actor for changes made from the command line.
var commandLine = domain.Actor{Kind: domain.ActorSystem, ID: "command-line"}

func isSQLite(databaseURL string) (path string, ok bool) {
	return strings.CutPrefix(databaseURL, "sqlite://")
}
