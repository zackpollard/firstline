package mcp

import (
	"context"
	"errors"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

// Admin manages the connected servers.
type Admin struct{ c *Client }

// Admin returns the part of the client the console uses.
func (c *Client) Admin() *Admin { return &Admin{c: c} }

var (
	slugForm    = regexp.MustCompile(`^[a-z0-9]+(_[a-z0-9]+)*$`)
	headerName  = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]+$")
	headerValue = regexp.MustCompile(`^[\t\x20-\x7e\x80-\x{10ffff}]*$`)
)

const (
	maxSlug    = 32
	maxHeaders = 20
)

// Put adds or changes a server. Headers that aren't given stay as they are.
func (a *Admin) Put(ctx context.Context, by domain.Actor, s domain.MCPServer, headers *map[string]string) (*domain.MCPServer, error) {
	address, err := validServer(s)
	if err != nil {
		return nil, err
	}
	if headers != nil {
		if err := validHeaders(*headers); err != nil {
			return nil, err
		}
	}
	err = a.c.Store.Tx(ctx, func(ctx context.Context) error {
		if s.ID == "" {
			s.ID, s.HeadersEnc = id.New("mcp"), ""
		} else if err := a.keep(ctx, &s, address, headers != nil); err != nil {
			return err
		}
		if headers != nil {
			if s.HeadersEnc, err = a.seal(s.ID, *headers); err != nil {
				return err
			}
		}
		s.LastError = ""
		if err := a.c.Store.PutMCPServer(ctx, &s); err != nil {
			return err
		}
		return a.changed(ctx, by, "mcp.put", s.ID, s.Name)
	})
	if err != nil {
		return nil, err
	}
	a.c.forget(s.ID)
	return &s, nil
}

// keep carries over what an edit can't change, from the stored row and not the caller.
func (a *Admin) keep(ctx context.Context, s *domain.MCPServer, address *url.URL, newHeaders bool) error {
	have, err := a.c.Store.MCPServerForChange(ctx, s.ID)
	if err != nil {
		return err
	}
	if have.Managed {
		return domain.ErrManaged
	}
	s.HeadersEnc, s.Managed, s.CreatedAt = have.HeadersEnc, have.Managed, have.CreatedAt
	old, err := url.Parse(have.URL)
	moved := err != nil || old.Scheme != address.Scheme || !strings.EqualFold(old.Host, address.Host)
	if moved && have.HeadersEnc != "" && !newHeaders {
		return domain.Invalid("headers", "were given for another address, so enter them again")
	}
	return nil
}

func (a *Admin) seal(serverID string, headers map[string]string) (string, error) {
	if len(headers) == 0 {
		return "", nil
	}
	return a.c.Box.SealJSON(sealContext(serverID), headers)
}

func (a *Admin) changed(ctx context.Context, by domain.Actor, action, serverID, name string) error {
	if err := a.c.Store.AppendAudit(ctx, by, action, "mcp_server", serverID, name, nil); err != nil {
		return err
	}
	return a.c.Publisher.Publish(ctx, core.EventSettingsChanged, "", serverID, map[string]string{"kind": "mcp_server"})
}

func (a *Admin) Delete(ctx context.Context, by domain.Actor, serverID string) error {
	err := a.c.Store.Tx(ctx, func(ctx context.Context) error {
		have, err := a.c.Store.MCPServerForChange(ctx, serverID)
		if err != nil {
			return err
		}
		if have.Managed {
			return domain.ErrManaged
		}
		if err := a.c.Store.DeleteMCPServer(ctx, serverID); err != nil {
			return err
		}
		return a.changed(ctx, by, "mcp.delete", serverID, have.Name)
	})
	if err == nil {
		a.c.forget(serverID)
	}
	return err
}

// Tools asks a server for its tools now, so an admin sees whether the settings work.
func (a *Admin) Tools(ctx context.Context, serverID string) ([]domain.ToolSpec, error) {
	srv, err := a.c.Store.MCPServer(ctx, serverID)
	if err != nil {
		return nil, err
	}
	a.c.forget(serverID)
	specs, err := a.c.toolsOf(ctx, srv)
	if err != nil && !errors.Is(err, context.Canceled) {
		return nil, domain.Invalid("", "%s can't be used: %v", srv.Name, err)
	}
	return specs, err
}

// Valid checks what a server says about itself, without asking it.
func Valid(s domain.MCPServer) error {
	_, err := validServer(s)
	return err
}

func validServer(s domain.MCPServer) (*url.URL, error) {
	address, err := url.Parse(s.URL)
	switch {
	case !slugForm.MatchString(s.Slug) || len(s.Slug) > maxSlug:
		return nil, domain.Invalid("slug", "must be up to %d lowercase letters and digits, with single underscores between them", maxSlug)
	case s.Slug == "script" || strings.HasPrefix(s.Slug, "script_"):
		return nil, domain.Invalid("slug", "can't start with script, which is how runners' scripts are named")
	case strings.TrimSpace(s.Name) == "":
		return nil, domain.Invalid("name", "is required")
	case err != nil || address.Scheme != "http" && address.Scheme != "https" || address.Hostname() == "":
		return nil, domain.Invalid("url", "must be an http or https address")
	case address.User != nil:
		return nil, domain.Invalid("url", "can't hold a password; put it in a header instead")
	case !s.Class.Valid() || s.Class == domain.ClassPlatform:
		return nil, domain.Invalid("class", "must be read, operate, write or dangerous")
	case slices.ContainsFunc(s.ReadTools, badGlob):
		return nil, domain.Invalid("readTools", "has a pattern that isn't valid")
	}
	return address, nil
}

func badGlob(glob string) bool {
	_, err := path.Match(glob, "")
	return err != nil || glob == ""
}

func validHeaders(headers map[string]string) error {
	if len(headers) > maxHeaders {
		return domain.Invalid("headers", "are limited to %d", maxHeaders)
	}
	for name, value := range headers {
		if !headerName.MatchString(name) || !headerValue.MatchString(value) {
			return domain.Invalid("headers", "has a name or value that can't be sent in a header")
		}
	}
	return nil
}
