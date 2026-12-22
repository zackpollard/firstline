package runnerhub

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

var _ core.RunnerProbes = (*Hub)(nil)

// probes are what a connection asked about addresses and has no answer to yet.
type probes struct {
	allowed bool
	mu      sync.Mutex
	waiting map[string]chan domain.ProbeResult
}

func (h *Hub) Connected() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	ids := make([]string, 0, len(h.connections))
	for id := range h.connections {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func (h *Hub) Probe(ctx context.Context, m domain.Monitor) (domain.ProbeResult, error) {
	h.mu.Lock()
	c := h.connections[*m.RunnerID]
	h.mu.Unlock()
	if c == nil {
		return domain.ProbeResult{}, core.ErrRunnerGone
	}
	if !c.probes.allowed {
		return domain.ProbeResult{NotChecked: c.runner.Name + " doesn't allow monitors. Set monitors: true in its configuration. An older runner needs an upgrade first"}, nil
	}
	args, err := json.Marshal(runnerproto.Probe{Kind: m.Kind, Config: m.Config, TimeoutSeconds: int(m.TimeoutSeconds)})
	if err != nil {
		return domain.ProbeResult{}, err
	}
	key, err := h.key(ctx)
	if err != nil {
		return domain.ProbeResult{}, err
	}
	timeout := time.Duration(m.TimeoutSeconds) * time.Second
	// The minute is for clocks that disagree. An answer that's late isn't waited for anyway.
	call := runnerproto.Call{ID: id.New("prb"), Tool: runnerproto.Monitors, Class: domain.ClassRead, Args: args, Deadline: h.d.Clock.Now().Add(timeout + time.Minute)}
	call.Sign(key, c.runner.ID)
	answer := c.probes.expect(call.ID)
	defer c.probes.forget(call.ID)
	if err := runnerproto.Write(ctx, c.socket, runnerproto.Message{Type: runnerproto.TypeProbe, Call: &call}); err != nil {
		c.cancel()
		return domain.ProbeResult{}, core.ErrRunnerGone
	}
	late := time.NewTimer(timeout + core.RunnerAnswerTime)
	defer late.Stop()
	select {
	case r := <-answer:
		if r.NotChecked != "" {
			r.NotChecked = c.runner.Name + " didn't check this: " + r.NotChecked
		}
		return r, nil
	case <-late.C:
		return domain.ProbeResult{NotChecked: c.runner.Name + " didn't answer in time"}, nil
	case <-c.done:
		return domain.ProbeResult{}, core.ErrRunnerGone
	case <-ctx.Done():
		return domain.ProbeResult{}, ctx.Err()
	}
}

func (p *probes) expect(callID string) <-chan domain.ProbeResult {
	answer := make(chan domain.ProbeResult, 1)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.waiting == nil {
		p.waiting = map[string]chan domain.ProbeResult{}
	}
	p.waiting[callID] = answer
	return answer
}

func (p *probes) forget(callID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.waiting, callID)
}

// take hands an answer to whoever waits for it.
func (p *probes) take(r runnerproto.Result) {
	p.mu.Lock()
	answer := p.waiting[r.ID]
	delete(p.waiting, r.ID)
	p.mu.Unlock()
	if answer == nil {
		return // too late, or asked by nobody
	}
	var v domain.ProbeResult
	if err := json.Unmarshal([]byte(r.Output), &v); err != nil {
		v = domain.ProbeResult{NotChecked: "Firstline can't read its answer"}
	}
	v.Problem, v.NotChecked = told(v.Problem), told(v.NotChecked)
	v.LatencyMS = min(max(v.LatencyMS, 0), time.Minute.Milliseconds())
	answer <- v
}

// told limits what a host says to what fits beside a monitor.
func told(s string) string {
	const limit = 500
	if s = redact.StoredText(s); len([]rune(s)) > limit {
		s = string([]rune(s)[:limit]) + "…"
	}
	return s
}
