package runnerhub

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/requests/exchange"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

type connection struct {
	fetching sync.Map
	socket   *websocket.Conn
	cancel   context.CancelFunc
	at       time.Time
	runner   domain.Runner
	work     chan struct{} // holds a value while there may be calls to send
	done     <-chan struct{}
	probes   probes
}

func (c *connection) wake() {
	select {
	case c.work <- struct{}{}:
	default:
	}
}

func capabilities(v *runnerproto.Capabilities) ([]domain.ToolSpec, error) {
	if v == nil || len(v.Tools) > 128 || len(v.Scripts) > runnerproto.MaxScripts || len(v.ScriptTimeoutsMS) > runnerproto.MaxScripts || !runnerproto.ValidID(v.OS) || !runnerproto.ValidID(v.Arch) || !runnerproto.ValidID(strings.ReplaceAll(v.Version, "+", "-")) {
		return nil, errors.New("invalid runner capabilities")
	}
	for name, d := range v.ScriptDetails {
		if _, ok := v.Scripts[name]; !ok || len(d.Revision) != 64 || !runnerproto.ValidID(d.Revision) {
			return nil, errors.New("invalid script revision")
		}
	}
	seen := map[string]bool{}
	specs := []domain.ToolSpec{}
	for _, name := range v.Tools {
		if !runnerproto.ValidID(name) {
			return nil, errors.New("invalid runner tool name")
		}
		if t, ok := runnerproto.Builtins[name]; ok && !seen[name] {
			if domain.IsCommand(name) {
				if len(v.CommandRevision) != 64 || !runnerproto.ValidID(v.CommandRevision) {
					return nil, errors.New("invalid command revision")
				}
				t.ScriptRevision = v.CommandRevision
				if name == "run_command" {
					if v.CommandUID != "" || len(v.CommandContainers) == 0 {
						if _, err := strconv.ParseUint(v.CommandUID, 10, 32); err != nil {
							return nil, errors.New("invalid runner user ID")
						}
					}
					t.ToolSpec = runnerproto.CommandSpec(v)
				} else {
					t.CommandNetworks = v.CommandNetworks
					t.CommandContainers = v.CommandContainers
				}
			}
			specs = append(specs, t.ToolSpec)
			seen[name] = true
		}
	}
	if v.Requests != nil {
		if len(v.Requests) > runnerproto.MaxRequests || slices.ContainsFunc(v.Requests, func(address string) bool {
			origin, err := exchange.Origin(address)
			return err != nil || origin != address
		}) {
			return nil, errors.New("invalid addresses for requests")
		}
		// The class keeps it out of everything that offers tools, here and in an older core.
		specs = append(specs, domain.ToolSpec{Name: runnerproto.RequestTool, Class: domain.ClassPlatform, Description: "Send named requests from this host.",
			Schema: json.RawMessage(`{"type":"object"}`), Requests: v.Requests, CommandSecrets: v.CommandSecrets})
	}
	if v.Asks != nil {
		if err := runnerproto.CheckHostList(*v.Asks); err != nil {
			return nil, err
		}
		if len(v.CommandRevision) != 64 || !runnerproto.ValidID(v.CommandRevision) {
			return nil, errors.New("invalid command revision")
		}
		specs = append(specs, domain.ToolSpec{Name: runnerproto.AskTool, Class: domain.ClassPlatform, Description: "Ask a person about anything this host doesn't list.",
			Schema: json.RawMessage(`{"type":"object"}`), Lists: v.Asks, ScriptRevision: v.CommandRevision})
	}
	for name, class := range v.Scripts {
		if t, ok := runnerproto.Script(name, class); ok {
			if d, ok := v.ScriptDetails[name]; ok {
				var err error
				t, err = d.Define(t)
				if err != nil {
					return nil, err
				}
			}
			t.ScriptTimeoutMS = t.Timeout.Milliseconds()
			if ms, set := v.ScriptTimeoutsMS[name]; set {
				if ms <= 0 || ms > runnerproto.MaxScriptTimeout.Milliseconds() {
					return nil, errors.New("invalid runner script timeout")
				}
				t.ScriptTimeoutMS = ms
			}
			specs = append(specs, t.ToolSpec)
		}
	}
	slices.SortFunc(specs, func(a, b domain.ToolSpec) int { return strings.Compare(a.Name, b.Name) })
	return specs, nil
}

func (h *Hub) authenticate(ctx context.Context, c *connection) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	nonce := id.Token("")
	if err := runnerproto.Write(ctx, c.socket, runnerproto.Message{Type: "challenge", Nonce: nonce}); err != nil {
		return err
	}
	m, err := runnerproto.Read(ctx, c.socket)
	if err != nil {
		return err
	}
	if m.Type != "auth" || !runnerproto.ValidID(m.RunnerID) {
		return domain.ErrForbidden
	}
	r, err := h.d.Store.Runner(ctx, m.RunnerID)
	if errors.Is(err, domain.ErrNotFound) || r.RevokedAt != nil {
		return domain.ErrForbidden
	}
	if err != nil {
		return err
	}
	key, err := base64.StdEncoding.DecodeString(r.PublicKey)
	if err != nil || len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, runnerproto.Auth(nonce, r.ID), m.Signature) {
		return domain.ErrForbidden
	}
	c.runner.ID = r.ID // it has proved who it is, so what goes wrong from here is worth logging
	r.Tools, err = capabilities(m.Host)
	if err != nil {
		return err
	}
	r.OS, r.Arch, r.Version = m.Host.OS, m.Host.Arch, m.Host.Version
	c.probes.allowed = slices.Contains(m.Host.Tools, runnerproto.Monitors)
	c.runner = r
	return h.d.Store.RetryTx(ctx, func(ctx context.Context) error {
		at, err := h.d.Store.ConnectRunner(ctx, h.d.ReplicaID, r)
		if err != nil {
			return err
		}
		c.at = at
		return h.changed(ctx, r.ID)
	})
}

func (h *Hub) connect(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Firstline-Commands", "1")
	w.Header().Set("Firstline-Containers", "1")
	w.Header().Set("Firstline-Secrets", "1")
	w.Header().Set("Firstline-Script-Revisions", "1")
	w.Header().Set("Firstline-Requests", "1")
	w.Header().Set("Firstline-Asks", "1")
	socket, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer func() { _ = socket.CloseNow() }()
	socket.SetReadLimit(runnerproto.MaxFrame)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	c := &connection{socket: socket, cancel: cancel, work: make(chan struct{}, 1), done: ctx.Done()}
	if err := h.authenticate(ctx, c); err != nil {
		if errors.Is(err, domain.ErrForbidden) {
			_ = runnerproto.Write(ctx, socket, runnerproto.Message{Type: "rejected"})
		} else if c.runner.ID != "" {
			h.d.Log.Warn("A runner could not connect", "runner", c.runner.ID, "error", err)
		}
		return
	}
	defer h.disconnect(c)
	if runnerproto.Write(ctx, socket, runnerproto.Message{Type: "ready"}) != nil {
		return
	}
	h.mu.Lock()
	old := h.connections[c.runner.ID]
	if old != nil && old.at.After(c.at) {
		h.mu.Unlock()
		return
	}
	h.connections[c.runner.ID] = c
	h.mu.Unlock()
	if old != nil {
		old.cancel()
	}

	go h.send(ctx, c)
	c.wake()
	go func() {
		defer cancel()
		runnerproto.KeepAlive(ctx, socket.Ping, func(ctx context.Context) error { return h.d.Store.TouchRunner(ctx, c.runner.ID, h.d.ReplicaID, c.at) })
	}()
	for {
		m, err := runnerproto.Read(ctx, socket)
		if err == nil && m.Type == runnerproto.TypeProbed && m.Result != nil {
			c.probes.take(*m.Result)
			continue
		}
		if err != nil || m.Type != "result" || m.Result == nil {
			return
		}
		if err := h.acceptResult(ctx, c, *m.Result); err != nil {
			if ctx.Err() == nil {
				h.d.Log.Warn("Could not take a runner's result", "runner", c.runner.ID, "error", err)
			}
			return
		}
		if runnerproto.Write(ctx, socket, runnerproto.Message{Type: "ack", Ack: m.Result.ID}) != nil {
			return
		}
	}
}

func (h *Hub) disconnect(c *connection) {
	h.mu.Lock()
	if h.connections[c.runner.ID] == c {
		delete(h.connections, c.runner.ID)
	}
	h.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := h.d.Store.Tx(ctx, func(ctx context.Context) error {
		changed, err := h.d.Store.DisconnectRunner(ctx, c.runner.ID, h.d.ReplicaID, c.at)
		if err != nil || !changed {
			return err
		}
		return h.changed(ctx, c.runner.ID)
	})
	if err != nil {
		h.d.Log.Warn("Could not record runner disconnect", "runner", c.runner.ID, "error", err)
	}
}

func (h *Hub) acceptResult(ctx context.Context, c *connection, result runnerproto.Result) error {
	if !runnerproto.ValidID(result.ID) || len(result.Output) > 128<<10 {
		return domain.ErrForbidden
	}
	if exact, ok := h.masks.Load(result.ID); ok {
		result.Output = exact.(redact.Exact).Mask(result.Output)
	}
	result.Sanitize()
	row := domain.RunnerCall{ID: result.ID, RunnerID: c.runner.ID, Output: result.Output, IsError: result.IsError, Truncated: result.Truncated}
	err := h.d.Store.Tx(ctx, func(ctx context.Context) error {
		done, err := h.d.Store.FinishRunnerCall(ctx, row, h.d.ReplicaID, c.at)
		if err != nil {
			return err
		}
		if !done {
			existing, err := h.d.Store.RunnerDispatch(ctx, result.ID)
			if errors.Is(err, domain.ErrNotFound) {
				return nil // The row was pruned. Unless it's confirmed, the runner offers the result on every connection.
			}
			if err != nil {
				return err
			}
			if existing.RunnerID != c.runner.ID || existing.Status != domain.RunnerCallDone {
				return domain.ErrForbidden
			}
			return nil // An earlier commit succeeded but its acknowledgement was lost.
		}
		return h.d.Publisher.Publish(ctx, core.EventRunnerResult, "", row.ID, nil)
	})
	if err == nil {
		h.masks.Delete(result.ID)
	}
	return err
}
