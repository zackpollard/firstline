package requests

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/appreport"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/requests/exchange"
)

type RequestResult struct {
	Output  string   `json:"output"`
	Missing []string `json:"missing,omitempty"`
	Failed  bool     `json:"failed,omitempty"`
}

// Stopped is why a request wasn't sent although nothing is wrong with the request itself.
type Stopped string

func (e Stopped) Error() string { return string(e) }

const ErrChanged = Stopped("the request's settings changed")

var ErrLost = exchange.ErrLost

// Try runs a saved request once for an admin, who has to have seen the latest settings.
func (s Service) Try(ctx context.Context, by domain.Actor, call, name, revision string, args map[string]string) (RequestResult, error) {
	v, err := s.Load(ctx)
	if err != nil {
		return RequestResult{}, errors.New("could not load the request")
	}
	if revision != v.Revision {
		return RequestResult{}, errors.New("the settings changed. Reload before trying it")
	}
	res, err := s.run(ctx, Order{By: by, Name: name, Version: v.Version(name), Args: args}, call, nil)
	if dropErr := s.DB.DropToolCallRunnerOutput(context.WithoutCancel(ctx), call); dropErr != nil {
		s.Log.Warn("Could not clear a runner's answer", "call", call, "error", dropErr)
	}
	return res, err
}

// Order asks for a request as it was at a version. It's what waits in the database for a runner,
// so it holds no secret and nothing of where they go.
type Order struct {
	By      domain.Actor      `json:"by"`
	Name    string            `json:"name"`
	Version string            `json:"version"`
	Args    map[string]string `json:"args"`
	// Read, when set, makes this a monitor's ask for an app report: the rules to read the
	// answer with, the status codes that count, and how long the app has. The replica with
	// the runner adds them to the request it builds, and records no secret use.
	Read           *appreport.Rules `json:"read,omitempty"`
	ExpectStatus   []string         `json:"expectStatus,omitempty"`
	TimeoutSeconds int64            `json:"timeoutSeconds,omitempty"`
	// ReportVersion is the version of an order with Read while it waits for its runner, and
	// Version is empty then: a replica from before app reports would send the request as an
	// ordinary one, and it refuses an order without a version.
	ReportVersion string `json:"reportVersion,omitempty"`
	// NewerVersion is there instead of both when Read has newer rules, so that a replica from before those
	// refuses it too. It wouldn't tell the runner about them.
	NewerVersion string `json:"newerVersion,omitempty"`
	// AuditSecrets, when set, records the use of the request's secrets in the audit log as
	// By: a try before the monitor is saved, where no saved monitor allows the call.
	AuditSecrets bool `json:"auditSecrets,omitempty"`
}

// at is the request an order asks for, unless that has changed since.
func (v Settings) at(o Order) (Request, error) {
	i := slices.IndexFunc(v.Requests, func(r Request) bool { return r.Name == o.Name })
	if i < 0 || o.Version == "" || o.Version != v.Version(o.Name) {
		return Request{}, ErrChanged
	}
	if v.Plugins[o.Name].Paused {
		return Request{}, ErrPaused
	}
	return v.Requests[i], nil
}

// Unchanged fails once the request an order asks for isn't what it was.
func (s Service) Unchanged(ctx context.Context, o Order) error {
	v, err := s.Load(ctx)
	if err != nil {
		return errors.New("could not load the request")
	}
	_, err = v.at(o)
	return err
}

// run carries out an order. ready is asked once more right before it's sent.
func (s Service) run(ctx context.Context, o Order, call string, ready func(context.Context) error) (RequestResult, error) {
	var res RequestResult
	v, err := s.Load(ctx)
	if err != nil {
		return res, errors.New("could not load the request")
	}
	r, err := v.at(o)
	if err != nil {
		return res, err
	}
	if o.Args == nil {
		o.Args = map[string]string{}
	}
	out, _, err := v.plan(r, o.Args)
	if err != nil {
		return res, err
	}
	if r.Runner != "" {
		return s.through(ctx, v, r, o, call, ready)
	}
	ctx, cancel := context.WithTimeout(ctx, exchange.Limit)
	defer cancel()
	values, err := s.values(ctx, o.By, v, out.Secrets, map[string]string{"call": call, "request": r.Name})
	if err != nil {
		return res, err
	}
	// Reading a store can take seconds, and somebody may have stepped in meanwhile.
	if err := s.Unchanged(ctx, o); err != nil {
		return res, err
	}
	if ready != nil {
		if err := ready(ctx); err != nil {
			return res, err
		}
	}
	sent, err := out.Send(ctx, values, outbound.Options{})
	return RequestResult(sent), err
}

// values reads secrets, and records before each that it was used for something.
func (s Service) values(ctx context.Context, by domain.Actor, v Settings, names []string, what map[string]string) (map[string]string, error) {
	values := map[string]string{}
	opened := map[string]*openStore{}
	defer s.closeAll(opened)
	for _, n := range names {
		if err := s.DB.AppendAudit(ctx, by, "secret.use", "secret", n, n, what); err != nil {
			return nil, errors.New("could not record secret use")
		}
		sec, _ := v.secret(n)
		var value string
		var err error
		if sec.Store != "" {
			if value, err = s.fetch(ctx, v, opened, sec.Store, sec.Key); err != nil {
				return nil, err
			}
		} else if value, err = s.Secrets.Secret(ctx, n); err != nil || value == "" {
			return nil, fmt.Errorf("could not read secret %s", n)
		}
		if utf8.RuneCountInString(strings.TrimSpace(value)) < 8 {
			return nil, fmt.Errorf("secret %s needs at least 8 characters because masking a shorter value would hide ordinary text", n)
		}
		values[n] = value
	}
	return values, nil
}

// Call runs a recorded call, unless ready has an error right before it's sent.
func (s Service) Call(ctx context.Context, c domain.ToolCall, ready func(context.Context) error) (core.RunnerResult, error) {
	o, err := OrderOf(c)
	if err != nil {
		return core.RunnerResult{NotSent: true}, err
	}
	res, err := s.run(ctx, o, c.ID, ready)
	return core.RunnerResult{Output: res.Output, IsError: res.Failed, NotSent: err != nil && !errors.Is(err, ErrLost)}, err
}

// OrderOf is what a recorded call asks for.
func OrderOf(c domain.ToolCall) (Order, error) {
	var args map[string]string
	name, ok := strings.CutPrefix(c.Tool, "request_")
	if err := json.Unmarshal(c.Args, &args); err != nil || !ok {
		return Order{}, errors.New("could not read the arguments")
	}
	version := args["_version"]
	delete(args, "_version")
	delete(args, "_request")
	return Order{By: c.Actor, Name: name, Version: version, Args: args}, nil
}
