package store

import (
	"context"
	"errors"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

// ServerVersion identifies the destination, credentials and tool classes, even
// when two edits share a millisecond. No credentials go into the call or grant.
func ServerVersion(m domain.MCPServer) string {
	return id.Hash(asJSON([]any{m.ID, m.Slug, m.URL, m.HeadersEnc, m.Class, m.ReadTools}))
}

func (s *Store) BindToolServer(ctx context.Context, call domain.ToolCall) error {
	slug, _, _ := strings.Cut(call.Tool, "__")
	server, err := one(ctx, s, scanMCP, `SELECT `+mcpCols+` FROM mcp_servers WHERE slug=? AND enabled`, slug)
	if err != nil {
		return err
	}
	return s.execOne(ctx, `UPDATE tool_calls SET server_version=? WHERE id=?`, ServerVersion(server), call.ID)
}

func (s *Store) CallServerVersion(ctx context.Context, id string) (string, error) {
	return one(ctx, s, scanString, `SELECT server_version FROM tool_calls WHERE id=?`, id)
}

func (s *Store) BindGrant(ctx context.Context, g domain.Grant, c domain.ToolCall) error {
	if strings.HasPrefix(g.Tool, "script_") {
		return s.execOne(ctx, `UPDATE grants SET tool_version=? WHERE id=?`, string(c.Class), g.ID)
	}
	return s.execOne(ctx, `UPDATE grants SET tool_version=(SELECT server_version FROM tool_calls WHERE id=?) WHERE id=?`, c.ID, g.ID)
}

type ToolGrant struct {
	ID, IncidentID, Tool, RunnerID, Version string
}

// ToolGrants returns the standing approvals on open incidents that depend on how a tool is
// set up. One on a resolved incident can't be used, and is looked at again if it reopens.
func (s *Store) ToolGrants(ctx context.Context) ([]ToolGrant, error) {
	return all(ctx, s, func(r scanner) (v ToolGrant, err error) {
		err = r.Scan(&v.ID, &v.IncidentID, &v.Tool, &v.RunnerID, &v.Version)
		return
	}, `SELECT id,incident_id,tool,COALESCE(runner_id,''),tool_version FROM grants
 WHERE (substr(tool,1,7)='script_' OR tool LIKE '%!_!_%' ESCAPE '!')
 AND incident_id IN (SELECT id FROM incidents WHERE status <> 'resolved') ORDER BY incident_id,id`)
}

// GrantChanged also protects a call made before the next tools tick.
func (s *Store) GrantChanged(ctx context.Context, g ToolGrant) (string, error) {
	if g.Version == "" {
		return "the approved tool version wasn't recorded", nil
	}
	if strings.HasPrefix(g.Tool, "script_") {
		r, err := s.Runner(ctx, g.RunnerID)
		if errors.Is(err, domain.ErrNotFound) || r.RevokedAt != nil {
			return "the runner was removed or revoked", nil
		}
		if err != nil {
			return "", err
		}
		for _, spec := range r.Tools {
			if spec.Name == g.Tool {
				if string(spec.Class) != g.Version {
					return "the script's class changed", nil
				}
				return "", nil
			}
		}
		return "the runner no longer offers the script", nil
	}
	slug, _, ok := strings.Cut(g.Tool, "__")
	if !ok {
		return "", nil
	}
	m, err := one(ctx, s, scanMCP, `SELECT `+mcpCols+` FROM mcp_servers WHERE slug=?`, slug)
	if errors.Is(err, domain.ErrNotFound) {
		return "the tool server was deleted", nil
	}
	if err != nil {
		return "", err
	}
	if ServerVersion(m) != g.Version {
		return "the tool server's settings changed", nil
	}
	return "", nil
}

func (s *Store) GrantCurrent(ctx context.Context, g domain.Grant) (bool, error) {
	if !strings.HasPrefix(g.Tool, "script_") && !strings.Contains(g.Tool, "__") {
		return true, nil
	}
	version, err := one(ctx, s, scanString, `SELECT tool_version FROM grants WHERE id=?`, g.ID)
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	v := ToolGrant{ID: g.ID, IncidentID: g.IncidentID, Tool: g.Tool, Version: version}
	if g.RunnerID != nil {
		v.RunnerID = *g.RunnerID
	}
	why, err := s.GrantChanged(ctx, v)
	return why == "", err
}
