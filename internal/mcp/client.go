package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
)

const (
	listLimit = 15 * time.Second
	callLimit = 2 * time.Minute
	noteLimit = 2 * time.Second // an answer waits for this, and it's only a note

	// How long a server's tool list is reused. A server that failed is left alone for a
	// while too, so one that's down doesn't slow every call.
	listFresh  = time.Minute
	retryAfter = 30 * time.Second
)

type ClientDeps struct {
	Store     *store.Store
	Publisher core.Publisher
	Box       *secretbox.Box
	Clock     clock.Clock
	Log       *slog.Logger
}

// Client uses the tool servers an operator connected.
type Client struct {
	ClientDeps

	mu    sync.Mutex
	lists map[string]cachedList // by server ID
}

type cachedList struct {
	version time.Time // the settings it was read with
	until   time.Time
	specs   []domain.ToolSpec
	failed  error
}

var _ core.ToolSource = (*Client)(nil)

func NewClient(d ClientDeps) *Client { return &Client{ClientDeps: d, lists: map[string]cachedList{}} }

// Tools lists what every enabled server offers. A server that can't be reached is left
// out; its settings page says why.
func (c *Client) Tools(ctx context.Context) ([]domain.ToolSpec, error) {
	servers, err := c.Store.MCPServers(ctx)
	if err != nil {
		return nil, err
	}
	lists := make([][]domain.ToolSpec, len(servers))
	var wg sync.WaitGroup
	for i, srv := range servers {
		if srv.Counts() {
			wg.Go(func() { lists[i], _ = c.toolsOf(ctx, srv) })
		}
	}
	wg.Wait()
	specs := []domain.ToolSpec{}
	for _, list := range lists {
		specs = append(specs, list...)
	}
	return specs, nil
}

// toolsOf returns one server's tools, from memory if they were read a moment ago.
func (c *Client) toolsOf(ctx context.Context, srv domain.MCPServer) ([]domain.ToolSpec, error) {
	now := c.Clock.Now()
	c.mu.Lock()
	have, ok := c.lists[srv.ID]
	c.mu.Unlock()
	if ok && have.version.Equal(srv.UpdatedAt) && now.Before(have.until) {
		return have.specs, have.failed
	}
	specs, err := c.fetchTools(ctx, srv)
	if ctx.Err() != nil {
		return nil, ctx.Err() // the caller left; that says nothing about the server
	}
	fresh := cachedList{version: srv.UpdatedAt, until: now.Add(listFresh), specs: specs, failed: err}
	if err != nil {
		fresh.until = now.Add(retryAfter)
	}
	c.mu.Lock()
	c.lists[srv.ID] = fresh
	c.mu.Unlock()
	c.remember(ctx, srv, err)
	return specs, err
}

func (c *Client) forget(serverID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.lists, serverID)
}

// remember keeps the last problem with a server where an admin can see it.
func (c *Client) remember(ctx context.Context, srv domain.MCPServer, problem error) {
	text := ""
	if problem != nil {
		text = problem.Error()
	}
	if text == srv.LastError {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), noteLimit)
	defer cancel()
	if err := c.Store.NoteMCPServerError(ctx, srv.ID, text); err != nil {
		c.Log.Error("can't save a tool server's last error", "server", srv.Slug, "error", err)
	}
}

// Call runs a tool once. It's never retried, because the first try may have worked.
func (c *Client) Call(ctx context.Context, tool string, args json.RawMessage, version string, ready func(context.Context) error) (core.RunnerResult, error) {
	slug, name, ok := strings.Cut(tool, "__")
	if !ok || !toolName.MatchString(name) {
		return core.RunnerResult{NotSent: true}, fmt.Errorf("%s isn't the name of a connected server's tool", tool)
	}
	servers, err := c.Store.MCPServers(ctx)
	if err != nil {
		return core.RunnerResult{NotSent: true}, err
	}
	for _, srv := range servers {
		if srv.Slug == slug && srv.Counts() {
			if version != "" && version != store.ServerVersion(srv) {
				return core.RunnerResult{NotSent: true}, errors.New("the tool server settings changed since approval")
			}
			var stopped error
			res, err := c.callOn(ctx, srv, name, args, func(ctx context.Context) error {
				stopped = ready(ctx)
				return stopped
			})
			if stopped != nil {
				return res, stopped // which isn't the server's problem
			}
			if ctx.Err() == nil {
				c.remember(ctx, srv, err)
			}
			return res, err
		}
	}
	return core.RunnerResult{NotSent: true}, fmt.Errorf("the tool server %s isn't connected", slug)
}

// What fits in a tool list. A single name or argument outside these would make a model
// provider refuse the whole list.
var (
	toolName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}$`)
	argName  = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
)

const (
	maxFullName    = 110 // Claude Code puts mcp__firstline__ in front, and the limit is 128
	maxTools       = 200
	maxPages       = 20
	maxSchema      = 32 << 10
	maxDescription = 4000
)

// specOf turns a server's tool into one of ours, or reports false when it doesn't fit.
// The class comes only from the operator's settings, never from what the server claims.
func specOf(srv domain.MCPServer, name, description string, schema json.RawMessage) (domain.ToolSpec, bool) {
	full := srv.Slug + "__" + name
	if !toolName.MatchString(name) || len(full) > maxFullName || len(schema) > maxSchema || !argumentsFit(schema) {
		return domain.ToolSpec{}, false
	}
	spec := domain.ToolSpec{Name: full, Description: description, Class: srv.Class, Schema: schema}
	if r := []rune(description); len(r) > maxDescription {
		spec.Description = string(r[:maxDescription]) + "…"
	}
	for _, glob := range srv.ReadTools {
		if domain.Glob(glob, name) {
			spec.Class = domain.ClassRead
		}
	}
	return spec, true
}

// inputSchema is as much of a tool's schema as decides whether it fits.
type inputSchema struct {
	Type       any                        `json:"type"`
	Ref        string                     `json:"$ref"`
	Properties map[string]json.RawMessage `json:"properties"`
	AllOf      []inputSchema              `json:"allOf"`
	AnyOf      []inputSchema              `json:"anyOf"`
	OneOf      []inputSchema              `json:"oneOf"`
}

// argumentsFit checks that the schema is an object whose arguments have usable names. It
// has to list them all itself: a model isn't shown, and may not use, any that only appear
// behind a reference or in a combination.
func argumentsFit(schema json.RawMessage) bool {
	var object inputSchema
	if err := json.Unmarshal(schema, &object); err != nil || object.Type != nil && object.Type != "object" {
		return false
	}
	for name := range object.Properties {
		if !argName.MatchString(name) {
			return false
		}
	}
	return !object.namesOthers(object.Properties)
}

// namesOthers reports whether a schema may name arguments besides the listed ones.
func (s inputSchema) namesOthers(listed map[string]json.RawMessage) bool {
	for name := range s.Properties {
		if _, ok := listed[name]; !ok {
			return true
		}
	}
	return s.Ref != "" || slices.ContainsFunc(slices.Concat(s.AllOf, s.AnyOf, s.OneOf), func(part inputSchema) bool { return part.namesOthers(listed) })
}
