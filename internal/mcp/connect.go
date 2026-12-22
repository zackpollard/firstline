package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/redact"
)

const (
	maxResponse = 4 << 20
	maxOutput   = 48 << 10
)

var errTooBig = errors.New("the answer was too big")

// sealContext ties a server's sealed headers to its row.
func sealContext(serverID string) string { return "mcp/" + serverID }

// with connects to a server for one exchange.
func (c *Client) with(ctx context.Context, srv domain.MCPServer, limit time.Duration, use func(context.Context, *mcp.ClientSession) error) error {
	headers := map[string]string{}
	if srv.HeadersEnc != "" {
		if err := c.Box.OpenJSON(sealContext(srv.ID), srv.HeadersEnc, &headers); err != nil {
			return errors.New("its stored headers can't be read, so enter them again")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	client := outbound.Client(outbound.Options{Timeout: limit, Headers: headers})
	defer client.CloseIdleConnections()
	watch := &watched{next: client.Transport}
	client.Transport = watch

	// No capabilities: a connected server can't ask the responder or a person for anything.
	agent := mcp.NewClient(&mcp.Implementation{Name: "firstline", Version: "1"}, &mcp.ClientOptions{
		Capabilities: &mcp.ClientCapabilities{}, MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true},
	})
	session, err := agent.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: srv.URL, HTTPClient: client, MaxRetries: -1, DisableStandaloneSSE: true, MaxEventSize: maxResponse,
	}, nil)
	if err == nil {
		err = use(ctx, session)
		_ = session.Close() // it already answered; a stateless server has nothing to close
	}
	if err != nil {
		return describe(ctx, err, watch, limit)
	}
	return nil
}

func (c *Client) fetchTools(ctx context.Context, srv domain.MCPServer) ([]domain.ToolSpec, error) {
	specs, left := []domain.ToolSpec{}, 0
	err := c.with(ctx, srv, listLimit, func(ctx context.Context, session *mcp.ClientSession) error {
		seen := map[string]bool{}
		cursor := ""
		for range maxPages {
			page, err := session.ListTools(ctx, &mcp.ListToolsParams{Cursor: cursor})
			if err != nil {
				return err
			}
			for _, t := range page.Tools {
				schema, err := json.Marshal(t.InputSchema)
				spec, fits := specOf(srv, t.Name, t.Description, schema)
				if err != nil || !fits || seen[spec.Name] || len(specs) >= maxTools {
					left++
					continue
				}
				seen[spec.Name] = true
				specs = append(specs, spec)
			}
			if cursor = page.NextCursor; cursor == "" {
				return nil
			}
		}
		return nil
	})
	if left > 0 {
		c.Log.Warn("some tools of a connected server can't be used, because of their names, arguments or number", "server", srv.Slug, "left_out", left)
	}
	if err != nil {
		return nil, err
	}
	return specs, nil
}

func (c *Client) callOn(ctx context.Context, srv domain.MCPServer, name string, args json.RawMessage, ready func(context.Context) error) (core.RunnerResult, error) {
	res := core.RunnerResult{NotSent: true}
	err := c.with(ctx, srv, callLimit, func(ctx context.Context, session *mcp.ClientSession) error {
		if err := ready(ctx); err != nil {
			return err
		}
		res.NotSent = false
		out, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			return err
		}
		res.IsError = out.IsError
		res.Output, res.Truncated = shorten(redact.Secrets(contentText(out)))
		return nil
	})
	return res, err
}

// contentText reduces a result to text. Pictures and other files are only named.
func contentText(out *mcp.CallToolResult) string {
	var parts []string
	for _, content := range out.Content {
		switch v := content.(type) {
		case *mcp.TextContent:
			parts = append(parts, v.Text)
		case *mcp.ImageContent:
			parts = append(parts, "[a picture, left out]")
		case *mcp.AudioContent:
			parts = append(parts, "[a recording, left out]")
		case *mcp.ResourceLink:
			parts = append(parts, "[a link to "+v.URI+"]")
		case *mcp.EmbeddedResource:
			if v.Resource != nil && v.Resource.Text != "" {
				parts = append(parts, v.Resource.Text)
			}
		}
	}
	if len(parts) == 0 && out.StructuredContent != nil {
		raw, err := json.Marshal(out.StructuredContent)
		if err == nil {
			parts = append(parts, string(raw))
		}
	}
	return strings.Join(parts, "\n")
}

func shorten(s string) (string, bool) {
	if len(s) <= maxOutput {
		return s, false
	}
	const note = "\n[... the rest was too long and is left out ...]"
	return strings.ToValidUTF8(s[:maxOutput-len(note)], "") + note, true
}

// watched remembers the last HTTP status, and stops a server from sending without end.
type watched struct {
	next   http.RoundTripper
	status atomic.Int64
	tooBig atomic.Bool
}

func (w *watched) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := w.next.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	w.status.Store(int64(resp.StatusCode))
	resp.Body = &limitedBody{ReadCloser: resp.Body, left: maxResponse, owner: w}
	return resp, nil
}

// CloseIdleConnections lets the HTTP client reach the transport underneath.
func (w *watched) CloseIdleConnections() {
	if c, ok := w.next.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}

type limitedBody struct {
	io.ReadCloser
	left  int64
	owner *watched
}

func (b *limitedBody) Read(p []byte) (int, error) {
	if b.left <= 0 {
		b.owner.tooBig.Store(true)
		return 0, errTooBig
	}
	n, err := b.ReadCloser.Read(p[:min(int64(len(p)), b.left)])
	b.left -= int64(n)
	return n, err
}

// describe says what went wrong without repeating anything the server sent, or an
// address or header that may hold a credential.
func describe(ctx context.Context, err error, w *watched, limit time.Duration) error {
	var dns *net.DNSError
	var op *net.OpError
	var link *url.Error
	status := w.status.Load()
	switch {
	case w.tooBig.Load():
		return errTooBig
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return fmt.Errorf("it didn't answer within %s", limit)
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.As(err, &dns):
		return errors.New("its host name can't be found")
	case errors.As(err, &op):
		return fmt.Errorf("can't connect to it: %w", op.Err)
	case status == http.StatusUnauthorized, status == http.StatusForbidden:
		return fmt.Errorf("it answered %d, so its headers need a valid credential", status)
	case status >= 400:
		return fmt.Errorf("it answered %d", status)
	case errors.As(err, &link):
		return fmt.Errorf("the connection failed: %s", redact.Secrets(link.Err.Error()))
	default:
		return errors.New("it didn't answer the way an MCP server should")
	}
}
