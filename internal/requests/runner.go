package requests

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/requests/exchange"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

// runnerTime is how long a request may take from being queued for its runner. Reading its
// secrets comes out of that.
const runnerTime = exchange.Limit + 20*time.Second

// Reach finds the runner a request goes through, or says what's in the way of using it.
func (s Service) Reach(ctx context.Context, v Settings, r Request) (domain.Runner, error) {
	var none domain.Runner
	_, p, err := v.plan(r, nil)
	if err != nil {
		return none, err
	}
	known, err := s.DB.RunnerByName(ctx, r.Runner)
	if errors.Is(err, domain.ErrNotFound) || err == nil && known.RevokedAt != nil {
		return none, Stopped("there's no runner named " + r.Runner)
	}
	if err != nil {
		return none, err
	}
	online, err := s.DB.OnlineRunners(ctx)
	if err != nil {
		return none, err
	}
	i := slices.IndexFunc(online, func(o domain.Runner) bool { return o.ID == known.ID })
	if i < 0 {
		return none, Stopped("the runner " + r.Runner + " is offline")
	}
	j := slices.IndexFunc(online[i].Tools, func(t domain.ToolSpec) bool { return t.Name == runnerproto.RequestTool })
	if j < 0 {
		return none, Stopped("the runner " + r.Runner + " is too old to send requests")
	}
	origin, err := exchange.Origin(r.URL)
	if err != nil {
		return none, err
	}
	spec := online[i].Tools[j]
	if !slices.Contains(spec.Requests, origin) {
		return none, Stopped(fmt.Sprintf("the runner %s doesn't list %s under requests in its runner.yaml", r.Runner, origin))
	}
	if len(p.Secrets) > 0 && !spec.CommandSecrets {
		return none, Stopped("the runner " + r.Runner + " isn't connected over HTTPS or loopback, which secrets need")
	}
	return online[i], nil
}

// through has a runner send a request. The replica with the runner's connection reads the secrets
// and asks once more whether the call may go ahead.
func (s Service) through(ctx context.Context, v Settings, r Request, o Order, call string, ready func(context.Context) error) (RequestResult, error) {
	runner, err := s.Reach(ctx, v, r)
	if err != nil {
		return RequestResult{}, err
	}
	if ready != nil {
		if err := ready(ctx); err != nil {
			return RequestResult{}, err
		}
	}
	raw, err := json.Marshal(o)
	if err != nil {
		return RequestResult{}, err
	}
	// A runner that stops the request at the last moment still has to say so.
	ctx, cancel := context.WithTimeout(ctx, runnerTime+5*time.Second)
	defer cancel()
	out, err := s.Runners.Call(ctx, runner.ID, call, runnerproto.RequestTool, raw, runnerTime)
	if err != nil && !out.NotSent {
		return RequestResult{}, ErrLost
	}
	if err != nil {
		return RequestResult{}, err
	}
	return FromRunner(out)
}

// FromRunner reads what came back for a request. Only an answer from the app starts with its
// status, and only a request that was never sent is said not to have run. Anything else leaves
// open whether it reached the app.
func FromRunner(out core.RunnerResult) (RequestResult, error) {
	if why, ok := strings.CutPrefix(out.Output, runnerproto.DidNotRun); ok {
		if because, ok := strings.CutPrefix(why, ", because "); ok {
			return RequestResult{}, Stopped(strings.TrimSuffix(because, "."))
		}
		return RequestResult{}, errors.New(strings.TrimPrefix(why, ". "))
	}
	if strings.HasPrefix(out.Output, exchange.Answered) {
		return RequestResult{Output: out.Output, Failed: out.IsError}, nil
	}
	return RequestResult{}, ErrLost
}

// Refusal is what a request that wasn't sent ends with, the way FromRunner reads it.
func Refusal(err error) string {
	var stopped Stopped
	if errors.As(err, &stopped) {
		return runnerproto.NotRun(err.Error())
	}
	return runnerproto.DidNotRun + ". " + err.Error()
}

// ForRunner is what the runner with this name gets for an order: the request, and the values of
// its secrets.
func (s Service) ForRunner(ctx context.Context, o Order, call, runner string) ([]byte, map[string]string, error) {
	v, err := s.Load(ctx)
	if err != nil {
		return nil, nil, errors.New("could not load the request")
	}
	r, err := v.at(o)
	if err != nil {
		return nil, nil, err
	}
	if r.Runner != runner {
		return nil, nil, ErrChanged
	}
	out, _, err := v.plan(r, o.Args)
	if err != nil {
		return nil, nil, err
	}
	if _, err := s.Reach(ctx, v, r); err != nil {
		return nil, nil, err
	}
	raw, err := json.Marshal(out)
	if err != nil || len(raw) > runnerproto.MaxArgs {
		return nil, nil, errors.New("the request is too long to send to a runner")
	}
	values, err := s.values(ctx, o.By, v, out.Secrets, map[string]string{"call": call, "request": r.Name, "runner": runner})
	if err != nil {
		return nil, nil, err
	}
	for name, value := range values {
		if !runnerproto.ValidValue(value) {
			return nil, nil, fmt.Errorf("secret %s must be text of at most 8192 bytes to go to a runner", name)
		}
	}
	return raw, values, nil
}
