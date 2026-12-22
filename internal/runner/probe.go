package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"time"

	"github.com/coder/websocket"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/probe"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

// probe answers on the connection that asked. When that's gone, nobody waits for the answer.
// Probes have slots of their own, so that monitors and tools don't hold each other up.
func (c *client) probe(ctx context.Context, conn *websocket.Conn, call runnerproto.Call) {
	if call.Tool != runnerproto.Monitors || !call.Authentic(c.state.CoreKey, c.state.ID) {
		c.log.Error("Refused a monitor's check", "call", call.ID, "error", errForged)
		return
	}
	c.workers.Go(func() {
		select {
		case c.probes <- struct{}{}:
			defer func() { <-c.probes }()
		case <-ctx.Done():
			return
		}
		result := c.look(ctx, call)
		result.Problem, result.NotChecked = redact.StoredText(result.Problem), redact.StoredText(result.NotChecked)
		output, err := json.Marshal(result)
		if err == nil {
			err = runnerproto.Write(ctx, conn, runnerproto.Message{Type: runnerproto.TypeProbed, Result: &runnerproto.Result{ID: call.ID, Output: string(output)}})
		}
		if err != nil && ctx.Err() == nil {
			c.log.Warn("Could not send what a monitor's check found", "error", err)
		}
	})
}

func (c *client) look(ctx context.Context, call runnerproto.Call) domain.ProbeResult {
	if !call.Deadline.After(c.clock.Now()) {
		return notChecked("the request came too late. Compare the clocks of this host and of Firstline")
	}
	var p runnerproto.Probe
	d := json.NewDecoder(bytes.NewReader(call.Args))
	d.DisallowUnknownFields()
	if d.Decode(&p) != nil {
		return notChecked("this runner is too old for one of the monitor's settings. Upgrade it")
	}
	config, err := loadConfig(c.host.configFile)
	if err != nil {
		return notChecked(err.Error())
	}
	return config.probe(ctx, p, c.clock.Now)
}

func notChecked(why string) domain.ProbeResult { return domain.ProbeResult{NotChecked: why} }

func (c config) probe(ctx context.Context, p runnerproto.Probe, now func() time.Time) domain.ProbeResult {
	switch {
	case !c.Monitors:
		return notChecked("its configuration doesn't have monitors: true")
	case len(p.Config.Headers) > 0:
		return notChecked("a check from a runner can't send headers yet")
	case p.Kind == domain.MonitorHTTP && p.Config.Method != "GET" && p.Config.Method != "HEAD":
		return notChecked("a check from a runner can only use GET or HEAD")
	}
	var refused error
	result := probe.Run(ctx, p.Kind, p.Config, probe.Options{
		Timeout: time.Duration(min(max(p.TimeoutSeconds, 1), 60)) * time.Second, Now: now,
		Allow: func(host, port string) error {
			refused = c.allowsProbe(host, port)
			return refused
		},
	})
	if refused != nil {
		return notChecked(refused.Error())
	}
	return result
}

func (c config) allowsProbe(host, port string) error {
	switch {
	case host == "":
		return errors.New("a DNS check from a runner has to name its resolver")
	case port == "":
		// A ping has no port, so one that's listed for the host will do.
		if slices.ContainsFunc(c.Network, func(target string) bool {
			_, port, _ := net.SplitHostPort(target)
			return c.allowsNetwork(net.JoinHostPort(host, port))
		}) {
			return nil
		}
	default:
		host = net.JoinHostPort(host, port)
		if c.allowsNetwork(host) {
			return nil
		}
	}
	return errors.New(host + " isn't on the network list in its configuration")
}
