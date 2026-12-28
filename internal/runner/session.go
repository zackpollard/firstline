package runner

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"maps"
	"os"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/runnerproto"
	"github.com/zackpollard/firstline/internal/version"
)

var errConfigChanged = errors.New("runner configuration changed")

// capabilities is what a core may use here. One that asks people gets all that they could approve too.
func (h host) capabilities(asks bool) (*runnerproto.Capabilities, error) {
	c, err := loadConfig(h.configFile)
	if err != nil {
		return nil, err
	}
	list := c.list()
	if asks = asks && c.AskForTheRest; asks {
		c = c.open()
	}
	v := &runnerproto.Capabilities{OS: runtime.GOOS, Arch: runtime.GOARCH, Version: version.Version, Scripts: map[string]domain.ToolClass{}}
	for name := range runnerproto.Builtins {
		if h.available(c, name) {
			v.Tools = append(v.Tools, name)
		}
	}
	if c.Monitors {
		v.Tools = append(v.Tools, runnerproto.Monitors)
	}
	slices.Sort(v.Tools)
	v.ScriptDetails = map[string]runnerproto.ScriptDetails{}
	v.ScriptTimeoutsMS = make(map[string]int64)
	for name, s := range c.Scripts {
		if h.available(c, "script_"+name) {
			v.Scripts[name] = s.Class
			v.ScriptDetails[name] = s.details()
			if s.limit != runnerproto.DefaultScriptTimeout {
				v.ScriptTimeoutsMS[name] = s.limit.Milliseconds()
			}
		}
	}
	if asks {
		v.Asks, v.CommandRevision = &list, c.revision
	}
	if slices.ContainsFunc(v.Tools, domain.IsCommand) {
		v.CommandRevision = c.revision
		if isSocket(h.socket) {
			v.CommandContainers = c.Commands.Containers
		}
		if slices.Contains(v.Tools, "docker_network_connect") {
			v.CommandNetworks = c.Commands.Networks
		}
		if slices.Contains(v.Tools, "run_command") && on(c.Commands.Host) && installed("/bin/sh") {
			v.CommandUID = strconv.Itoa(os.Geteuid())
		}
	}
	v.Requests = append([]string{}, c.requests()...) // an empty list says that it could
	return v, nil
}

func (c *client) authenticate(ctx context.Context, conn *websocket.Conn, host *runnerproto.Capabilities) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	m, err := runnerproto.Read(ctx, conn)
	if err != nil {
		return err
	}
	if m.Type != "challenge" || len(m.Nonce) < 32 || len(m.Nonce) > 128 {
		return errors.New("invalid runner challenge")
	}
	key := ed25519.NewKeyFromSeed(c.state.Seed)
	sig := ed25519.Sign(key, runnerproto.Auth(m.Nonce, c.state.ID))
	if err := runnerproto.Write(ctx, conn, runnerproto.Message{Type: "auth", RunnerID: c.state.ID, Signature: sig, Host: host}); err != nil {
		return err
	}
	m, err = runnerproto.Read(ctx, conn)
	if err != nil {
		return err
	}
	if m.Type == "rejected" {
		return errRejected
	}
	if m.Type != "ready" {
		return errors.New("runner authentication failed")
	}
	return nil
}

func (c *client) session(parent context.Context) (connected bool, err error) {
	host, err := c.host.capabilities(false)
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	address := "ws" + strings.TrimPrefix(c.url, "http") + "/runner/ws"
	conn, response, err := websocket.Dial(ctx, address, &websocket.DialOptions{HTTPClient: outbound.Client(outbound.Options{NoRedirects: true})}) //nolint:bodyclose // Dial closes failed handshakes and transfers successful ones to conn.
	if err != nil {
		return false, err
	}
	defer func() {
		cancel(err) // before the socket closes, so that this session's commands say why they had to end
		_ = conn.CloseNow()
	}()
	conn.SetReadLimit(runnerproto.MaxFrame)
	asks := response.Header.Get("Firstline-Asks") == "1"
	if asks {
		if host, err = c.host.capabilities(true); err != nil {
			return false, err
		}
	}
	ctx, advertised := commandOffer(ctx, host, response.Header.Get("Firstline-Commands") == "1")
	if response.Header.Get("Firstline-Requests") != "1" {
		advertised.Requests = nil // an older core turns away a runner that says more than it knows
	}
	_, exposed, urlErr := serverURL(c.url, true)
	if response.Header.Get("Firstline-Secrets") == "1" && !exposed && urlErr == nil && (slices.Contains(advertised.Tools, "run_command") || len(advertised.Requests) > 0) {
		advertised.CommandSecrets = true
		ctx = context.WithValue(ctx, secureSession{}, true)
		parent = context.WithValue(parent, secureSession{}, true)
	}
	if response.Header.Get("Firstline-Containers") != "1" {
		advertised.CommandNetworks = nil
		advertised.CommandContainers = nil
		if advertised.CommandUID == "" {
			advertised.Tools = slices.DeleteFunc(slices.Clone(advertised.Tools), domain.IsCommand)
		}
	}
	if advertised.Asks != nil {
		// The proof on an approved call is good for this session's file, also when it finishes later.
		ctx = context.WithValue(ctx, askSession{}, true)
		parent = context.WithValue(context.WithValue(parent, askSession{}, true), commandSession{}, ctx.Value(commandSession{}))
	}
	if response.Header.Get("Firstline-Script-Revisions") != "1" {
		advertised.ScriptDetails = maps.Clone(host.ScriptDetails)
		for name, d := range advertised.ScriptDetails {
			if d.Description == "" && len(d.Args) == 0 {
				delete(advertised.ScriptDetails, name)
			}
		}
	}
	if err := c.authenticate(ctx, conn, &advertised); err != nil {
		return false, err
	}
	c.log.Info("Connected to Firstline", "runner", c.state.ID)
	c.connected()

	messages := make(chan runnerproto.Message)
	go func() {
		for {
			m, err := runnerproto.Read(ctx, conn)
			if err != nil {
				cancel(err)
				return
			}
			select {
			case messages <- m:
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() {
		runnerproto.KeepAlive(ctx, conn.Ping, func(context.Context) error { c.connected(); return nil })
		cancel(errors.New("the core stopped answering pings"))
	}()
	reload := time.NewTicker(2 * time.Second)
	defer reload.Stop()
	sent := map[string]bool{}
	for {
		for _, r := range c.state.pending() {
			if sent[r.ID] {
				continue
			}
			if err := runnerproto.Write(ctx, conn, runnerproto.Message{Type: "result", Result: &r}); err != nil {
				return true, err
			}
			sent[r.ID] = true
		}
		select {
		case <-ctx.Done():
			return true, context.Cause(ctx)
		case <-reload.C:
			next, err := c.host.capabilities(asks)
			if err != nil || next.CommandRevision != host.CommandRevision || !slices.Equal(next.Tools, host.Tools) || !slices.Equal(next.Requests, host.Requests) || !reflect.DeepEqual(next.ScriptDetails, host.ScriptDetails) || !maps.Equal(next.Scripts, host.Scripts) || !maps.Equal(next.ScriptTimeoutsMS, host.ScriptTimeoutsMS) {
				if c.unfinished(asks) {
					continue // connecting again would kill it
				}
				return true, errConfigChanged
			}
		case <-c.ready:
		case m := <-messages:
			switch {
			case m.Type == "ack" && sent[m.Ack]:
				if err := c.state.ack(m.Ack); err != nil {
					c.log.Error("Cannot save that a result was delivered. It will be sent again after a restart", "error", err)
				}
				delete(sent, m.Ack)
			case m.Type == "stop":
				if v, ok := c.commands.Load(m.Ack); ok {
					v.(activeCommand).stop(errStopped)
				}
			case m.Type == "call" && m.Call != nil:
				if domain.IsCommand(m.Call.Tool) {
					c.start(ctx, *m.Call, nil)
				} else {
					c.start(parent, *m.Call, ctx.Done())
				}
			case m.Type == runnerproto.TypeProbe && m.Call != nil:
				c.probe(ctx, conn, *m.Call)
			default:
				return true, errors.New("unexpected core message")
			}
		}
	}
}

// activeCommand is one that's running or waits for its turn.
type activeCommand struct {
	stop            context.CancelCauseFunc
	tool, container string
}

// allows reports whether the host's owner still permits a command that has started.
func (c config) allows(v activeCommand) bool {
	switch {
	case !c.enabled(v.tool):
		return false
	case v.container == "":
		return on(c.Commands.Host)
	}
	return runnerproto.Matches(c.Commands.Containers, v.container) && !runnerproto.Matches(c.ReadOnly.Containers, v.container)
}

// unfinished reports whether a command is running that may go on under the changed settings. It
// stops those that may not.
func (c *client) unfinished(asks bool) bool {
	cfg, err := loadConfig(c.host.configFile)
	if asks && cfg.AskForTheRest {
		cfg = cfg.open()
	}
	left := false
	c.commands.Range(func(_, value any) bool {
		if v := value.(activeCommand); err == nil && cfg.allows(v) {
			left = true
		} else {
			v.stop(errConfigChanged)
		}
		return true
	})
	return left
}

// Commands belong to their socket. Other calls can finish after reconnecting. One that somebody approved
// has to start before its connection ended, because that's what the approval was for.
func (c *client) start(parent context.Context, call runnerproto.Call, ended <-chan struct{}) {
	if _, builtin := runnerproto.Builtins[call.Tool]; !builtin || call.Revision == "" {
		ended = nil
	}
	claimed, err := c.state.claim(call, c.clock.Now())
	if err != nil {
		c.log.Error("Refused a call", "call", call.ID, "error", err)
	}
	if !claimed {
		c.resultReady() // There may be a refusal to send.
		return
	}
	var stop context.CancelCauseFunc
	if domain.IsCommand(call.Tool) {
		parent, stop = context.WithCancelCause(parent)
		a, _ := runnerproto.Builtins[call.Tool].Arguments(call.Args) // checked again before it starts
		c.commands.Store(call.ID, activeCommand{stop, call.Tool, a.String("container")})
	}
	c.workers.Go(func() {
		if stop != nil {
			defer stop(nil)
			defer c.commands.Delete(call.ID)
		}
		wait := min(call.Deadline.Sub(c.clock.Now()), runnerproto.Timeout(call.Tool))
		ctx, cancel := context.WithTimeout(parent, wait)
		defer cancel()
		result := runnerproto.Result{ID: call.ID, IsError: true, Output: runnerproto.NotRun("the host was busy with other calls until the deadline")}
		executed := false
		over := func() bool {
			select {
			case <-ended:
				result.Output = runnerproto.NotRun("the runner connected again while it waited, so it needs a new approval")
				return true
			default:
				return false
			}
		}
		select {
		case c.slots <- struct{}{}:
			defer func() { <-c.slots }()
			if !over() && ctx.Err() == nil && call.Deadline.After(c.clock.Now()) {
				result, executed = c.execute(ctx, call), true
			}
		case <-ended:
			over()
		case <-ctx.Done():
		}
		if !executed && stop != nil && errors.Is(ctx.Err(), context.Canceled) {
			result.Output = runnerproto.NotRun(whyStopped(ctx))
		}
		if err := c.state.record(result); err != nil {
			c.log.Error("Cannot save a result. It will be lost if the runner restarts before delivering it", "call", call.ID, "error", err)
		}
		c.resultReady()
	})
}

// maxHung is how many tools may hang before the runner refuses more work. Each one ties
// up a thread until whatever it waits for answers.
const maxHung = 64

// execute runs a call, but waits only a moment past its deadline. A tool that reads from
// a disk or mount that no longer answers can't be stopped, and would keep its slot forever.
func (c *client) execute(ctx context.Context, call runnerproto.Call) runnerproto.Result {
	if c.hung.Load() >= maxHung {
		return runnerproto.Result{ID: call.ID, IsError: true, Output: runnerproto.NotRun(fmt.Sprintf("%d earlier calls on this host are still hanging. Look for a disk or mount that stopped answering, then restart the runner", maxHung))}
	}
	done := make(chan runnerproto.Result, 1)
	go func() { done <- c.host.execute(ctx, call, c.clock.Now()) }()
	select {
	case r := <-done:
		return r
	case <-ctx.Done():
	}
	delay := stopDelay
	if call.Tool == "run_command" {
		delay = stopLimit
	}
	select {
	case r := <-done:
		return r
	case <-time.After(delay + 500*time.Millisecond):
		c.hung.Add(1)
		go func() { <-done; c.hung.Add(-1) }()
		output := interrupted(ctx).Error()
		if domain.IsCommand(call.Tool) {
			output = runnerproto.MayStillRun + ". The runner tried to stop it, because " + whyStopped(ctx) + "."
		}
		return runnerproto.Result{ID: call.ID, IsError: true, Output: output}
	}
}

func (c *client) resultReady() {
	select {
	case c.ready <- struct{}{}:
	default:
	}
}

// A session without negotiated support neither advertises commands nor accepts them.
func commandOffer(ctx context.Context, host *runnerproto.Capabilities, supported bool) (context.Context, runnerproto.Capabilities) {
	advertised := *host
	if !supported {
		advertised.Tools = slices.DeleteFunc(slices.Clone(host.Tools), domain.IsCommand)
		advertised.CommandRevision, advertised.Asks = "", nil
		advertised.CommandUID = ""
		advertised.CommandContainers = nil
		advertised.CommandNetworks = nil
		advertised.CommandSecrets = false
	} else if host.CommandRevision != "" {
		nonce := id.Token("")
		advertised.CommandRevision = id.Hash(nonce + host.CommandRevision)
		ctx = context.WithValue(ctx, commandSession{}, nonce)
	}
	return ctx, advertised
}
