package runnerhub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

const neverSent = "It didn't run. The call never reached the runner. Check that the runner is online."

func (h *Hub) Call(ctx context.Context, runnerID, callID, tool string, args json.RawMessage, timeout time.Duration) (core.RunnerResult, error) {
	if !runnerproto.ValidID(callID) || !runnerproto.ValidID(tool) || len(args) > runnerproto.MaxArgs || !utf8.Valid(args) || !json.Valid(args) || timeout <= 0 {
		return core.RunnerResult{NotSent: true}, domain.Invalid("call", "invalid tool call or timeout")
	}
	deadline := h.d.Clock.Now().Add(timeout).Truncate(time.Millisecond)
	row := domain.RunnerCall{ID: callID, RunnerID: runnerID, Tool: tool, Args: args, DeadlineAt: deadline}
	events, cancel := h.d.Subscriber.Subscribe(core.EventRunnerResult)
	defer cancel()
	if possible, err := h.queue(ctx, row); err != nil {
		return core.RunnerResult{NotSent: !possible}, err
	}
	poll := time.NewTicker(time.Second)
	defer poll.Stop()
	for {
		select {
		case <-ctx.Done():
			return h.giveUp(ctx, callID, ctx.Err())
		case e, ok := <-events:
			if !ok {
				events = nil
			} else if e.ObjectID != callID {
				continue
			}
		case <-poll.C:
		}
		r, err := h.d.Store.RunnerDispatch(ctx, callID)
		if err != nil {
			return h.giveUp(ctx, callID, err)
		}
		if r.Status == domain.RunnerCallDone {
			return result(r), nil
		}
		if r.Status == domain.RunnerCallQueued && !h.d.Clock.Now().Before(deadline) {
			return h.giveUp(ctx, callID, context.DeadlineExceeded) // it's too late to send it
		}
	}
}

// queue doesn't stop when the caller does. A commit cut off halfway may still go through,
// and would leave a call that can run but that nobody knows to withdraw.
func (h *Hub) queue(ctx context.Context, row domain.RunnerCall) (mayHaveSent bool, err error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	err = h.d.Store.Tx(ctx, func(ctx context.Context) error {
		if err := h.d.Store.QueueRunnerCall(ctx, row); err != nil {
			// A duplicate ID may refer to a call that was already sent.
			if errors.Is(err, domain.ErrConflict) {
				_, lookup := h.d.Store.RunnerDispatch(ctx, row.ID)
				mayHaveSent = !errors.Is(lookup, domain.ErrNotFound)
			}
			return err
		}
		if err := h.d.Publisher.Publish(ctx, core.EventRunnerCall, "", row.ID, nil); err != nil {
			return err
		}
		mayHaveSent = true // A failed commit can leave the outcome unknown.
		return nil
	})
	return mayHaveSent, err
}

func result(r domain.RunnerCall) core.RunnerResult {
	return core.RunnerResult{NotSent: r.Withdrawn(), Output: r.Output, IsError: r.IsError, Truncated: r.Truncated}
}

// giveUp stops waiting for a call. One that's still queued is withdrawn first, or it
// could run on the host after its caller has gone.
func (h *Hub) giveUp(ctx context.Context, callID string, cause error) (core.RunnerResult, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := h.d.Store.WithdrawRunnerCall(ctx, callID, neverSent); err != nil {
		return core.RunnerResult{}, fmt.Errorf("%w; withdrawing the call: %w", cause, err)
	}
	r, err := h.d.Store.RunnerDispatch(ctx, callID)
	if err != nil {
		return core.RunnerResult{}, fmt.Errorf("%w; reading the call: %w", cause, err)
	}
	if r.Status != domain.RunnerCallDone {
		return core.RunnerResult{}, cause
	}
	return result(r), nil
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

// Tick runs on every replica. It drops connections that have been replaced or revoked,
// and wakes the ones that have calls to send.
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
	waiting, err := h.d.Store.RunnersWithCalls(ctx, h.d.ReplicaID)
	if err != nil {
		return next, err
	}
	for _, id := range waiting {
		if c := local[id]; c != nil {
			c.wake()
		}
	}
	return next, nil
}

// send delivers a connection's queued calls whenever it's woken. Each connection sends
// for itself, so a host that stops reading holds up nobody else's calls.
func (h *Hub) send(ctx context.Context, c *connection) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.work:
		}
		if err := h.sendQueued(ctx, c); err != nil && ctx.Err() == nil {
			h.d.Log.Warn("Could not send calls to a runner", "runner", c.runner.ID, "error", err)
		}
	}
}

func (h *Hub) sendQueued(ctx context.Context, c *connection) error {
	rows, err := h.d.Store.QueuedRunnerCalls(ctx, c.runner.ID)
	if err != nil || len(rows) == 0 {
		return err
	}
	key, err := h.key(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		call := runnerproto.Call{ID: row.ID, Tool: row.Tool, Args: row.Args, Deadline: row.DeadlineAt}
		for _, spec := range c.runner.Tools {
			if spec.Name == row.Tool {
				call.Class, call.Revision = spec.Class, spec.ScriptRevision
				break
			}
		}
		offered := call.Class // empty when the runner doesn't have the tool any more
		// Bind the policy decision to the class recorded before dispatch, even
		// if the host reconfigured a script while the call waited.
		audit, err := h.d.Store.ToolCall(ctx, row.ID)
		if err == nil {
			call.Class = audit.Class
			if domain.IsCommand(call.Tool) {
				call.Reason = audit.Reason
			}
			if domain.IsCommand(call.Tool) || strings.HasPrefix(call.Tool, "script_") {
				revision, err := h.d.Store.CallServerVersion(ctx, row.ID)
				if err != nil {
					return err
				}
				// The runner takes a call without a revision, because an older core sends none.
				invalid := revision != audit.RunnerVersion(call.Revision) || audit.Class != offered
				if domain.IsCommand(call.Tool) {
					invalid = invalid || revision == "" || audit.DecidedBy == "" || audit.Decision != domain.EffectAsk || audit.Status != domain.CallRunning ||
						audit.Tool != row.Tool || audit.RunnerID == nil || *audit.RunnerID != row.RunnerID || string(audit.Args) != string(row.Args)
				}
				if invalid {
					if err := h.d.Store.RefuseRunnerCall(ctx, row.ID, h.d.ReplicaID, c.at, "It didn't run. The action or runner changed while the call waited."); err != nil {
						return err
					}
					continue
				}
			}
		} else if domain.IsCommand(call.Tool) || !errors.Is(err, domain.ErrNotFound) {
			return err
		}
		call.Sign(key, row.RunnerID)
		claimed, err := h.d.Store.ClaimRunnerCall(ctx, row.ID, h.d.ReplicaID, c.at)
		if err != nil {
			return err
		}
		if !claimed {
			continue
		}
		if err := runnerproto.Write(ctx, c.socket, runnerproto.Message{Type: "call", Call: &call}); err != nil {
			c.cancel()
			return err
		}
	}
	return nil
}
