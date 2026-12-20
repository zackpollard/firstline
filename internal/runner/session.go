package runner

import (
	"context"
	"crypto/ed25519"
	"errors"
	"maps"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

var errConfigChanged = errors.New("runner configuration changed")

func (h host) capabilities() (*runnerproto.Capabilities, error) {
	c, err := loadConfig(h.configFile)
	if err != nil {
		return nil, err
	}
	v := &runnerproto.Capabilities{OS: runtime.GOOS, Arch: runtime.GOARCH, Version: "v1", Scripts: map[string]domain.ToolClass{}}
	for name := range runnerproto.Builtins {
		if h.available(c, name) {
			v.Tools = append(v.Tools, name)
		}
	}
	slices.Sort(v.Tools)
	for name, s := range c.Scripts {
		if h.available(c, "script_"+name) {
			v.Scripts[name] = s.Class
		}
	}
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

func (c *client) session(parent context.Context) (bool, error) {
	host, err := c.host.capabilities()
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	address := "ws" + strings.TrimPrefix(c.url, "http") + "/runner/ws"
	conn, _, err := websocket.Dial(ctx, address, &websocket.DialOptions{HTTPClient: outbound.Client(outbound.Options{NoRedirects: true})}) //nolint:bodyclose // Dial closes failed handshakes and transfers successful ones to conn.
	if err != nil {
		return false, err
	}
	defer func() { _ = conn.CloseNow() }()
	conn.SetReadLimit(runnerproto.MaxFrame)
	if err := c.authenticate(ctx, conn, host); err != nil {
		return false, err
	}

	messages := make(chan runnerproto.Message)
	go func() {
		defer cancel()
		for {
			m, err := runnerproto.Read(ctx, conn)
			if err != nil {
				return
			}
			select {
			case messages <- m:
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() { defer cancel(); runnerproto.KeepAlive(ctx, conn.Ping, nil) }()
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
			return true, ctx.Err()
		case <-reload.C:
			next, err := c.host.capabilities()
			if err != nil || !slices.Equal(next.Tools, host.Tools) || !maps.Equal(next.Scripts, host.Scripts) {
				return true, errConfigChanged
			}
		case <-c.ready:
		case m := <-messages:
			switch {
			case m.Type == "ack" && sent[m.Ack]:
				if err := c.state.ack(m.Ack); err != nil {
					return true, err
				}
				delete(sent, m.Ack)
			case m.Type == "call" && m.Call != nil:
				if err := c.start(parent, *m.Call); err != nil {
					return true, err
				}
			default:
				return true, errors.New("unexpected core message")
			}
		}
	}
}

// A call belongs to the runner process, not to the socket it arrived on.
func (c *client) start(parent context.Context, call runnerproto.Call) error {
	claimed, err := c.state.claim(call, c.clock.Now())
	if err != nil || !claimed {
		return err
	}
	c.workers.Go(func() {
		wait := min(call.Deadline.Sub(c.clock.Now()), runnerproto.Timeout(call.Tool))
		ctx, cancel := context.WithTimeout(parent, wait)
		defer cancel()
		result := runnerproto.Result{ID: call.ID, IsError: true, Output: "The call deadline passed before execution"}
		select {
		case c.slots <- struct{}{}:
			defer func() { <-c.slots }()
			if ctx.Err() == nil && call.Deadline.After(c.clock.Now()) {
				result = c.host.execute(ctx, call, c.clock.Now())
			}
		case <-ctx.Done():
		}
		if err := c.state.record(result); err != nil {
			c.log.Error("Cannot save the runner result")
		}
		select {
		case c.ready <- struct{}{}:
		default:
		}
	})
	return nil
}
