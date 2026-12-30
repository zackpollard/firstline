package service

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/plugin/file"
	"github.com/zackpollard/firstline/internal/plugin/fit"
	"github.com/zackpollard/firstline/internal/plugin/run"
)

// Code runs the code of the installed plugins in this process. Everything in a process shares one, because it
// also has one list of providers.
type Code struct {
	host    *run.Host
	log     *slog.Logger
	replica string

	// turn is for whoever compares this process with the database. What follows belongs to it.
	turn    sync.Mutex
	running map[string]running
}

// running is what this process made of an installed plugin.
type running struct {
	sha256, grantEnc string
	lineage          string
	revision         string
	name             string
	plugin           *fit.Plugin // nil if it's off, brings no code or has a problem
	off              bool
	problem          string
}

// NewCode starts nothing yet. replica is this server's among the others, or "" for a command.
func NewCode(replica string, log *slog.Logger) *Code {
	return &Code{host: run.NewHost(), log: log, replica: replica, running: map[string]running{}}
}

// Close ends whatever runs, and takes the plugins' providers out of the list.
func (c *Code) Close() {
	c.turn.Lock()
	defer c.turn.Unlock()
	for id := range c.running {
		c.drop(id)
	}
	c.host.Close()
}

func (c *Code) drop(id string) {
	if p := c.running[id].plugin; p != nil {
		if err := fit.Withdraw(id); err != nil {
			c.log.Error("Could not take a plugin's providers out", "plugin", id, "error", err)
		}
		p.Close()
	}
	delete(c.running, id)
}

// Sync makes this process run what's installed and switched on, each as somebody agreed to it, and nothing else.
// It's quick when nothing changed, so whoever is about to say that something isn't there can call it first. It must
// not be called in a transaction, which sees what may never be saved.
func (s *Service) Sync(ctx context.Context) error {
	c := s.Code
	if c == nil {
		return nil
	}
	c.turn.Lock()
	defer c.turn.Unlock()
	return s.sync(ctx)
}

func (s *Service) sync(ctx context.Context) error {
	c := s.Code
	without, err := s.withoutLock(ctx)
	if err != nil {
		return err
	}
	c.host.AllowUnlocked(without.Allowed)
	rows, err := s.Store.Plugins(ctx)
	if err != nil {
		return err
	}
	here := map[string]bool{}
	for _, row := range rows {
		here[row.ID] = true
		was, known := c.running[row.ID]
		if !known || was.sha256 != row.SHA256 || was.grantEnc != row.GrantEnc || was.off == row.Enabled || was.problem != "" {
			p, err := s.Store.Plugin(ctx, row.ID)
			if errors.Is(err, domain.ErrNotFound) {
				here[row.ID] = false
				continue
			}
			if err != nil {
				return err
			}
			s.follow(p)
		}
	}
	for id := range c.running {
		if !here[id] {
			c.drop(id)
		}
	}
	return nil
}

// follow runs an installed plugin the way that its row says.
func (s *Service) follow(p domain.Plugin) {
	c := s.Code
	o, was := s.open(p), c.running[p.ID]
	now := running{sha256: p.SHA256, grantEnc: p.GrantEnc, lineage: o.grant.Lineage, revision: domain.PluginRevision(p.SHA256, p.CreatedAt), name: o.grant.Name, off: !p.Enabled, problem: o.problem}
	switch {
	case o.problem != "" || !p.Enabled || o.file.Code == "":
		c.drop(p.ID)
	case was.plugin != nil && was.revision == now.revision && was.lineage == now.lineage:
		// Something else was agreed to again, such as what it brings besides its code.
		now.plugin = was.plugin
	default:
		next := fit.New(c.host, o.file, fit.Options{Lineage: now.lineage, Revision: now.revision, Ran: s.ran(p, now.revision)})
		if err := next.Provide(); err != nil {
			next.Close()
			c.drop(p.ID) // nobody agrees to the version before it any more
			now.problem = "Its code doesn't run. " + err.Error()
			c.log.Error("A plugin doesn't run", "plugin", p.ID, "error", err)
			break
		}
		now.plugin = next
		if was.plugin != nil {
			was.plugin.Close()
		}
	}
	c.running[p.ID] = now
}

// Running brings this process up to date, and says why a plugin that's installed doesn't provide anything. For one
// that isn't installed there's nothing to say.
func (s *Service) Running(ctx context.Context, id string) error {
	c := s.Code
	if c == nil {
		return nil
	}
	c.turn.Lock()
	defer c.turn.Unlock()
	if err := s.sync(ctx); err != nil {
		return err
	}
	switch v, here := c.running[id]; {
	case !here:
		return nil
	case v.off:
		return domain.Conflict("%s is switched off under Settings, Plugins", v.called(id))
	case v.problem != "":
		return domain.Conflict("%s doesn't run. Its page under Settings, Plugins says why", v.called(id))
	}
	return nil
}

func (v running) called(id string) string {
	if v.name == "" {
		return "the plugin " + id
	}
	return v.name
}

// problem is why an installed plugin's code doesn't run in this process.
func (c *Code) problem(id string) string {
	if c == nil {
		return ""
	}
	c.turn.Lock()
	defer c.turn.Unlock()
	return c.running[id].problem
}

// Run keeps this process up to date until ctx ends. changed says when it may be worth a look, and a slow pass
// catches what that missed.
func (s *Service) Run(ctx context.Context, changed <-chan domain.Event) error {
	pass := time.NewTicker(time.Minute)
	defer pass.Stop()
	var known lockState
	for {
		if err := s.Sync(ctx); err != nil && ctx.Err() == nil {
			s.Code.log.Warn("Could not look which plugins are installed", "error", err)
		}
		if s.Code.used() {
			s.canLock(ctx, &known)
		}
		select {
		case <-ctx.Done():
			return nil
		case _, open := <-changed:
			if !open {
				changed = nil // it fell behind. The passes go on
			}
		case <-pass.C:
		}
	}
}

// used says whether any plugin's code runs in this process.
func (c *Code) used() bool {
	c.turn.Lock()
	defer c.turn.Unlock()
	for _, v := range c.running {
		if v.plugin != nil {
			return true
		}
	}
	return false
}

// cannotRun is for whoever looks at a file that brings code.
const cannotRun = "This computer can't lock a plugin's process, so no plugin's code runs here unless an admin allows that."

// longestFit is how long the first run of a plugin's code may take, before anybody installs it.
const longestFit = 30 * time.Second

// fits finds out whether a file's code would work here. It takes a while, so it isn't for a transaction. An error is
// run.ErrUnlocked if this computer can't lock the code's process. Then nobody knows whether it would.
func (s *Service) fits(ctx context.Context, f *file.File) error {
	if f.Code == "" {
		return nil
	}
	if s.Code == nil {
		return domain.Conflict("Plugins with code don't run here.")
	}
	// Another replica may just have removed a plugin that has the same names.
	if err := s.Sync(ctx); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, longestFit)
	defer cancel()
	p := fit.New(s.Code.host, f, fit.Options{})
	defer p.Close()
	err := p.Check(ctx)
	if errors.Is(err, run.ErrUnlocked) {
		// So that the page with the plugins has the decision about it, also if this would be the first one with code.
		return errors.Join(err, s.Store.SetReplicaLocks(ctx, s.Code.replica, false))
	}
	if err == nil {
		return nil
	}
	return domain.Invalid("file", "%s", err)
}

// newest is how many runs of a plugin its page has, and longestSaid how much of what one wrote.
const (
	newest      = 20
	longestSaid = 8 << 10
)

// Run is what a plugin's code did once, if it stopped with a mistake or wrote something down.
type Run struct {
	At       time.Time `json:"at"`
	Version  string    `json:"version"`
	Other    bool      `json:"other" doc:"It was another file than the one that's installed now"`
	Kind     string    `json:"kind" doc:"Which of the things that the plugin adds"`
	Function string    `json:"function"`
	Crash    string    `json:"crash" doc:"How its code failed, or empty. The text is the plugin's own"`
	Said     string    `json:"said" doc:"What its code wrote with console.log"`
}

type runText struct {
	Crash string `json:"crash,omitempty"`
	Said  string `json:"said,omitempty"`
}

func runContext(id string) string { return "plugin-run/" + id }

// ran notes the runs that somebody may want to read about.
func (s *Service) ran(p domain.Plugin, revision string) func(fit.Ran) {
	id := p.ID
	return func(r fit.Ran) {
		if r.Crash == "" && strings.TrimSpace(r.Said) == "" {
			return
		}
		sealed, err := s.Box.SealJSON(runContext(id), runText{cut(r.Crash), cut(r.Said)})
		if err == nil {
			// Whoever asked the plugin waits, and may have given up already.
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			err = s.Store.AddPluginRun(ctx, domain.PluginRun{PluginID: id, Version: p.Version, SHA256: p.SHA256, Revision: revision, Kind: r.Kind, Function: r.Function, Crashed: r.Crash != "", TextEnc: sealed, At: s.Clock.Now()}, newest)
		}
		if err != nil {
			s.Code.log.Warn("Could not note what a plugin did", "plugin", id, "error", err)
		}
	}
}

func cut(text string) string {
	if len(text) <= longestSaid {
		return text
	}
	return strings.ToValidUTF8(text[:longestSaid], "") + "\n…"
}

// Runs lists what's worth reading of a plugin's last runs, with the newest first. It's text from outside, and can hold
// what the code was told.
func (s *Service) Runs(ctx context.Context, id string) ([]Run, error) {
	p, err := s.Store.Plugin(ctx, id)
	if err != nil {
		return nil, err
	}
	rows, err := s.Store.PluginRuns(ctx, id)
	if err != nil {
		return nil, err
	}
	out := []Run{}
	for _, row := range rows {
		var text runText
		if s.Box.OpenJSON(runContext(id), row.TextEnc, &text) == nil {
			out = append(out, Run{At: row.At, Version: row.Version, Other: row.SHA256 != p.SHA256, Kind: row.Kind, Function: row.Function, Crash: text.Crash, Said: text.Said})
		}
	}
	return out, nil
}

// Lock is whether plugins' code may run on computers that can't lock its process.
type Lock struct {
	Replicas int          `json:"replicas" doc:"How many servers there are"`
	Without  int          `json:"without" doc:"How many of them can't lock a plugin's process"`
	Allowed  bool         `json:"allowed" doc:"Code runs on those too"`
	By       domain.Actor `json:"by"`
	At       *time.Time   `json:"at,omitempty"`
}

const (
	lockSetting = "pluginsWithoutLock"
	lockContext = "plugins-without-lock"
)

// withoutLock is what an admin decided. It's sealed, because whoever can only write to the database mustn't decide it.
func (s *Service) withoutLock(ctx context.Context) (Lock, error) {
	raw, _, err := s.Store.Setting(ctx, lockSetting)
	if err != nil || raw == nil {
		return Lock{}, err
	}
	var v Lock
	if s.Box.OpenJSON(lockContext, strings.Trim(string(raw), `"`), &v) != nil {
		return Lock{}, nil //nolint:nilerr // what can't be opened wasn't decided by an admin, so the lock stays needed
	}
	return v, nil
}

func (s *Service) Lock(ctx context.Context) (Lock, error) {
	v, err := s.withoutLock(ctx)
	if err != nil {
		return v, err
	}
	v.Without, v.Replicas, err = s.Store.ReplicasWithoutLock(ctx)
	return v, err
}

// AllowUnlocked lets code run on computers that can't lock its process, or takes that back.
func (s *Service) AllowUnlocked(ctx context.Context, by domain.Actor, yes bool) error {
	err := s.change(ctx, func(ctx context.Context) error {
		at := s.Clock.Now()
		sealed, err := s.Box.SealJSON(lockContext, Lock{Allowed: yes, By: by, At: &at})
		if err != nil {
			return err
		}
		if err := s.Store.PutSetting(ctx, lockSetting, sealed, false); err != nil {
			return err
		}
		action := "plugins.lock"
		if yes {
			action = "plugins.unlock"
		}
		if err := s.Store.AppendAudit(ctx, by, action, "settings", lockSetting, "Plugins", nil); err != nil {
			return err
		}
		return s.tell(ctx, "")
	})
	return err
}

// lockAgain is when a computer that couldn't lock a process is asked again. One that's short of memory for a moment
// can't either.
const lockAgain = time.Minute

// lockState is what this replica found out about its own computer.
type lockState struct {
	can   bool
	tried time.Time // when it last couldn't
}

// canLock finds out whether this computer can lock a plugin's process, with one that has nothing to run, and notes it
// for the console, which any replica may answer.
func (s *Service) canLock(ctx context.Context, known *lockState) {
	c := s.Code
	if known.can || time.Since(known.tried) < lockAgain {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	host := run.NewHost()
	defer host.Close()
	_, err := host.Script(nil).Compile(ctx)
	if err != nil && !errors.Is(err, run.ErrUnlocked) {
		c.log.Warn("Could not find out whether this computer can lock a plugin's process", "error", err)
		return
	}
	first := known.tried.IsZero()
	known.can, known.tried = err == nil, time.Now()
	if !known.can && first {
		c.log.Warn("This computer can't lock a plugin's process. Its code doesn't run here unless an admin allows that under Settings, Plugins")
	}
	if err := s.Store.SetReplicaLocks(ctx, c.replica, known.can); err != nil {
		*known = lockState{}
		c.log.Warn("Could not note whether this computer can lock a plugin's process", "error", err)
	}
}

// tell has every server and console look again.
func (s *Service) tell(ctx context.Context, id string) error {
	return s.Publisher.Publish(ctx, core.EventSettingsChanged, "", id, map[string]string{"kind": "plugin"})
}
