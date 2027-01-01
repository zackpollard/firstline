package runnerhub

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/requests"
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
	refused := domain.IsCommand(r.Tool) && r.IsError && runnerproto.CommandRan(r.Output) == domain.RanNo
	return core.RunnerResult{NotSent: r.Withdrawn() || refused, Output: r.Output, IsError: r.IsError, Truncated: r.Truncated}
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
		if row.Tool == runnerproto.RequestTool {
			if _, busy := c.fetching.LoadOrStore(row.ID, true); !busy {
				go func() {
					defer c.fetching.Delete(row.ID)
					h.sendRequest(ctx, c, key, row)
				}()
			}
			continue
		}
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
					invalid = invalid || revision == "" || !audit.Cleared() || audit.Status != domain.CallRunning ||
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
		if row.Tool == "run_command" {
			a, err := runnerproto.Builtins[row.Tool].Arguments(row.Args)
			if err != nil {
				return h.d.Store.RefuseRunnerCall(ctx, row.ID, h.d.ReplicaID, c.at, "It didn't run. Invalid command arguments.")
			}
			if a.HasSecrets() {
				if _, busy := c.fetching.LoadOrStore(row.ID, true); !busy {
					go func() {
						defer c.fetching.Delete(row.ID)
						h.sendSecrets(ctx, c, key, audit, call, a)
					}()
				}
				continue
			}
		}
		if domain.IsCommand(call.Tool) {
			if err := h.sendApproved(ctx, ctx, c, key, audit, call, nil); err != nil {
				return err
			}
			continue
		}
		if handled, err := h.outsideTheList(ctx, c, key, audit, call); err != nil {
			return err
		} else if handled {
			continue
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

// outsideTheList takes care of a call that the host's file doesn't list. It goes out with the proof
// that tools bound to it when somebody approved it, or a rule or a person of their own accord did.
// A core of an earlier version binds nothing, because it doesn't know that anybody has to be asked.
func (h *Hub) outsideTheList(ctx context.Context, c *connection, key ed25519.PrivateKey, audit domain.ToolCall, call runnerproto.Call) (handled bool, err error) {
	t, builtin := runnerproto.Builtins[call.Tool]
	if !builtin {
		return false, nil
	}
	var bound string
	if audit.ID != "" {
		if bound, err = h.d.Store.CallServerVersion(ctx, call.ID); err != nil {
			return true, err
		}
	}
	list, revision, asks := runnerproto.Asking(c.runner.Tools)
	a, err := t.Arguments(call.Args)
	if err != nil && bound == "" {
		return false, nil //nolint:nilerr // the runner says what's wrong with the arguments
	}
	var j runnerproto.Judgement
	if asks && err == nil {
		j = runnerproto.Judge(list, call.Tool, a.String)
	}
	if bound == "" && !j.Asks() && !j.Never() {
		return false, nil
	}
	if !j.Asks() || bound == "" || audit.Tool != call.Tool || bound != audit.Bound(revision) || audit.Status != domain.CallRunning || audit.Reason == "" ||
		audit.RunnerID == nil || *audit.RunnerID != c.runner.ID || string(audit.Args) != string(call.Args) {
		return true, h.d.Store.RefuseRunnerCall(ctx, call.ID, h.d.ReplicaID, c.at, "It didn't run. It needs a person's approval on this host, or the runner changed while the call waited.")
	}
	call.Reason, call.Revision = audit.Reason, revision
	return true, h.sendApproved(ctx, ctx, c, key, audit, call, nil)
}

// sendApproved sends a call with its proof, unless it may not go ahead any more. More can check what
// else it rests on. A command is watched for as long as parent lasts.
func (h *Hub) sendApproved(ctx, parent context.Context, c *connection, key ed25519.PrivateKey, audit domain.ToolCall, call runnerproto.Call, more func(context.Context) error) error {
	sent, err := h.deliver(ctx, c, key, call, func(ctx context.Context) error {
		if more != nil {
			if err := more(ctx); err != nil {
				return err
			}
		}
		latest, err := h.d.Store.ToolCall(ctx, call.ID)
		if err != nil {
			return err
		}
		if latest.Bound(call.Revision) != audit.Bound(call.Revision) {
			return requests.Stopped("the call changed")
		}
		return h.d.Ready(ctx, latest)
	})
	if errors.As(err, new(requests.Stopped)) {
		return h.d.Store.RefuseRunnerCall(parent, call.ID, h.d.ReplicaID, c.at, requests.Refusal(err))
	}
	if sent && call.Tool == "run_command" {
		go h.watchCommand(parent, c, audit, call.Deadline)
	}
	return err
}

// Fetch outside the sender loop and outside a transaction. Only the connection
// that wins the claim may keep a mask and send the values.
func (h *Hub) sendSecrets(parent context.Context, c *connection, key ed25519.PrivateKey, audit domain.ToolCall, call runnerproto.Call, a runnerproto.Arguments) {
	ctx, cancel := context.WithTimeout(parent, call.Deadline.Sub(h.d.Clock.Now()))
	defer cancel()
	refuse := func(reason string) {
		_ = h.d.Store.RefuseRunnerCall(parent, call.ID, h.d.ReplicaID, c.at, "It didn't run. "+reason)
	}
	defer func() {
		if recover() != nil {
			refuse("The secret could not be delivered.")
		}
	}()
	if audit.Decision != domain.EffectAsk {
		refuse("A person has to approve each script that gets a secret.")
		return
	}
	if h.d.Requests == nil || !slices.ContainsFunc(c.runner.Tools, func(t domain.ToolSpec) bool { return t.Name == "run_command" && t.CommandSecrets }) {
		refuse(runnerproto.SecretTransport)
		return
	}
	ok, err := h.d.Store.BeforeSecretRead(ctx, call.ID, h.d.ReplicaID, c.at)
	if err != nil || !ok {
		return
	}
	values, err := h.d.Requests.CommandValues(ctx, audit, c.runner.Name, a)
	if err != nil {
		refuse("Secret access failed because " + err.Error() + ".")
		return
	}
	call.Values = values
	if call.Args, err = runnerproto.ForRunner(call.Args); err != nil {
		refuse("Its arguments could not be prepared.")
		return
	}
	if h.sendApproved(ctx, parent, c, key, audit, call, func(ctx context.Context) error {
		return h.d.Requests.CommandUnchanged(ctx, c.runner.Name, a)
	}) != nil {
		refuse("The approval could not be confirmed.")
	}
}

// sendRequest sends a request as it's saved now. What waited in the queue only names it.
func (h *Hub) sendRequest(parent context.Context, c *connection, key ed25519.PrivateKey, row domain.RunnerCall) {
	ctx, cancel := context.WithTimeout(parent, row.DeadlineAt.Sub(h.d.Clock.Now()))
	defer cancel()
	refuse := func(err error) {
		_ = h.d.Store.RefuseRunnerCall(parent, row.ID, h.d.ReplicaID, c.at, requests.Refusal(err))
	}
	defer func() {
		if recover() != nil {
			refuse(errors.New("the request could not be prepared"))
		}
	}()
	ok, err := h.d.Store.BeforeSecretRead(ctx, row.ID, h.d.ReplicaID, c.at)
	if err != nil || !ok {
		return
	}
	var order requests.Order
	err = json.Unmarshal(row.Args, &order)
	audit, lookup := h.d.Store.ToolCall(ctx, row.ID)
	trial := errors.Is(lookup, domain.ErrNotFound) // an admin's, from the settings
	if lookup == nil {
		order, err = requests.OrderOf(audit)
	} else if !trial {
		return
	}
	if err != nil {
		refuse(err)
		return
	}
	call := runnerproto.Call{ID: row.ID, Tool: row.Tool, Class: domain.ClassPlatform, Deadline: row.DeadlineAt}
	if order.Read != nil {
		// A monitor's ask for an app report: the rules and the limits go into the
		// request, and no secret use is recorded for a scheduled call.
		order.Version = cmp.Or(order.NewerVersion, order.ReportVersion)
		if call.Args, call.Values, err = h.d.Requests.ForRunnerReport(ctx, order, row.ID, c.runner.Name); err != nil {
			refuse(err)
			return
		}
	} else if call.Args, call.Values, err = h.d.Requests.ForRunner(ctx, order, row.ID, c.runner.Name); err != nil {
		refuse(err)
		return
	}
	if _, err := h.deliver(ctx, c, key, call, func(ctx context.Context) error {
		if err := h.d.Requests.Unchanged(ctx, order); err != nil || trial {
			return err
		}
		latest, err := h.d.Store.ToolCall(ctx, row.ID)
		if err != nil {
			return err
		}
		return h.d.Ready(ctx, latest)
	}); err != nil {
		refuse(err)
	}
}

// deliver claims a call and sends it, unless confirm has an error. Settings can't change between
// the two. Only the connection that wins the claim keeps what it takes to mask the answer.
func (h *Hub) deliver(ctx context.Context, c *connection, key ed25519.PrivateKey, call runnerproto.Call, confirm func(context.Context) error) (sent bool, err error) {
	call.Sign(key, c.runner.ID)
	message := runnerproto.Message{Version: runnerproto.Version, Type: "call", Call: &call}
	if raw, err := json.Marshal(message); err != nil || len(raw) > runnerproto.MaxFrame {
		return false, errors.New("the call and its secrets are too long to send together")
	}
	err = h.d.Store.Tx(ctx, func(ctx context.Context) error {
		if err := h.d.Store.HoldSecretAccess(ctx); err != nil {
			return err
		}
		if err := confirm(ctx); err != nil {
			return err
		}
		sent, err = h.d.Store.ClaimRunnerCall(ctx, call.ID, h.d.ReplicaID, c.at)
		return err
	})
	if err != nil || !sent {
		return false, err
	}
	if len(call.Values) > 0 {
		h.masks.Store(call.ID, redact.Spellings(slices.Collect(maps.Values(call.Values))...))
		time.AfterFunc(call.Deadline.Sub(h.d.Clock.Now()), func() { h.masks.Delete(call.ID) })
	}
	if runnerproto.Write(ctx, c.socket, message) != nil {
		c.cancel()
		return false, nil
	}
	return true, nil
}

// A command already delivered cannot be withdrawn. Ask this session to stop
// its process group, without interrupting unrelated work on the runner.
func (h *Hub) watchCommand(ctx context.Context, c *connection, audit domain.ToolCall, deadline time.Time) {
	ctx, cancel := context.WithTimeout(ctx, deadline.Sub(h.d.Clock.Now()))
	defer cancel()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	runID := ""
	if audit.RunID != nil {
		runID = *audit.RunID
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		row, err := h.d.Store.RunnerDispatch(ctx, audit.ID)
		if err != nil {
			continue
		}
		if row.Status != domain.RunnerCallSent {
			return
		}
		if stop, err := h.d.Store.CommandStopped(ctx, audit.ID, runID); err == nil && stop {
			if runnerproto.Write(ctx, c.socket, runnerproto.Message{Type: "stop", Ack: audit.ID}) != nil {
				c.cancel()
			}
			return
		}
	}
}
