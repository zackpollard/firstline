package runnerhub

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"time"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

func (h *Hub) Call(ctx context.Context, runnerID, callID, tool string, args json.RawMessage, timeout time.Duration) (core.RunnerResult, error) {
	if !runnerproto.ValidID(callID) || !runnerproto.ValidID(tool) || len(args) > runnerproto.MaxArgs || !utf8.Valid(args) || !json.Valid(args) || timeout <= 0 {
		return core.RunnerResult{}, domain.Invalid("call", "invalid tool call or timeout")
	}
	deadline := h.d.Clock.Now().Add(timeout).Truncate(time.Millisecond)
	row := domain.RunnerCall{ID: callID, RunnerID: runnerID, Tool: tool, Args: args, DeadlineAt: deadline}
	events, cancel := h.d.Subscriber.Subscribe(core.EventRunnerResult)
	defer cancel()
	err := h.d.Store.Tx(ctx, func(ctx context.Context) error {
		if err := h.d.Store.QueueRunnerCall(ctx, row); err != nil {
			return err
		}
		return h.d.Publisher.Publish(ctx, core.EventRunnerCall, "", callID, nil)
	})
	if err != nil {
		return core.RunnerResult{}, err
	}
	poll := time.NewTicker(time.Second)
	defer poll.Stop()
	until := deadline.Add(2 * time.Second)
	timer := time.NewTimer(until.Sub(h.d.Clock.Now()))
	defer timer.Stop()
	for {
		expired := false
		select {
		case <-ctx.Done():
			return core.RunnerResult{}, ctx.Err()
		case e, ok := <-events:
			if !ok {
				events = nil
			} else if e.ObjectID != callID {
				continue
			}
		case <-poll.C:
		case <-timer.C:
			expired = true
		}
		r, err := h.d.Store.RunnerDispatch(ctx, callID)
		if err != nil {
			return core.RunnerResult{}, err
		}
		if r.Status == domain.RunnerCallDone {
			return core.RunnerResult{Output: r.Output, IsError: r.IsError, Truncated: r.Truncated}, nil
		}
		if expired || !h.d.Clock.Now().Before(until) {
			return core.RunnerResult{}, context.DeadlineExceeded
		}
	}
}

func (h *Hub) Run(ctx context.Context) error {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	defer func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		for _, c := range h.connections {
			c.cancel()
		}
	}()
	var events <-chan domain.Event
	var cancel func()
	defer func() {
		if cancel != nil {
			cancel()
		}
	}()
	for ctx.Err() == nil {
		if events == nil {
			events, cancel = h.d.Subscriber.Subscribe(core.EventRunnerCall, core.EventRunnerChanged)
		}
		if _, err := h.Tick(ctx); err != nil && ctx.Err() == nil {
			h.d.Log.Warn("Runner dispatch failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		case _, ok := <-events:
			if !ok {
				cancel()
				events = nil
			}
		}
	}
	return nil
}

// Tick runs on every replica. Only the current socket owner can claim a queued call.
func (h *Hub) Tick(ctx context.Context) (time.Time, error) {
	next := h.d.Clock.Now().Add(time.Second)
	h.mu.Lock()
	local := maps.Clone(h.connections)
	h.mu.Unlock()
	if len(local) == 0 {
		return next, nil
	}
	owners, err := h.d.Store.RunnerConnections(ctx, h.d.ReplicaID)
	if err != nil {
		return next, err
	}
	for id, c := range local {
		if !owners[id].Equal(c.at) {
			c.cancel()
			delete(local, id)
		}
	}
	rows, err := h.d.Store.QueuedRunnerCalls(ctx, h.d.ReplicaID)
	if err != nil || len(rows) == 0 {
		return next, err
	}
	key, err := h.key(ctx)
	if err != nil {
		return next, err
	}
	for _, row := range rows {
		c := local[row.RunnerID]
		if c == nil {
			continue
		}
		call := runnerproto.Call{ID: row.ID, Tool: row.Tool, Args: row.Args, Deadline: row.DeadlineAt}
		for _, spec := range c.runner.Tools {
			if spec.Name == row.Tool {
				call.Class = spec.Class
				break
			}
		}
		// Bind the policy decision to the class recorded before dispatch, even
		// if the host reconfigured a script while the call waited.
		audit, err := h.d.Store.ToolCall(ctx, row.ID)
		if err == nil {
			call.Class = audit.Class
		} else if !errors.Is(err, domain.ErrNotFound) {
			return next, err
		}
		call.Sign(key, row.RunnerID)
		claimed, err := h.d.Store.ClaimRunnerCall(ctx, row.ID, h.d.ReplicaID, c.at)
		if err != nil {
			return next, err
		}
		if !claimed {
			continue
		}
		if err := runnerproto.Write(ctx, c.socket, runnerproto.Message{Type: "call", Call: &call}); err != nil {
			c.cancel()
			delete(local, row.RunnerID)
		}
	}
	return next, nil
}
