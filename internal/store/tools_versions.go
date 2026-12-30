package store

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

// ServerVersion identifies the destination, credentials and tool classes, even
// when two edits share a millisecond. No credentials go into the call or grant.
func ServerVersion(m domain.MCPServer) string {
	return id.Hash(asJSON([]any{m.ID, m.Slug, m.URL, m.HeadersEnc, m.Class, m.ReadTools}))
}

// ThroughRunner starts the key of a request's version when a runner sends it.
const ThroughRunner = "runner:"

func namedRequest(tool string) bool {
	return strings.HasPrefix(tool, "request_") && !strings.Contains(tool, "__")
}

func readsRepository(tool string) bool {
	return strings.HasPrefix(tool, "repo_") && !strings.Contains(tool, "__")
}

// RepositoryVersion identifies what can be read from repositories, or is empty without any.
// Their descriptions have no part in that.
func RepositoryVersion(rows ...domain.Repository) string {
	if len(rows) == 0 {
		return ""
	}
	var settings []any
	for _, v := range rows {
		row := []any{v.ID, v.Name, v.URL, v.Branch, v.CredentialEnc, v.Hidden}
		if v.Changes != nil {
			row = append(row, v.Changes, v.TokenEnc)
		}
		settings = append(settings, row)
	}
	return id.Hash(asJSON(settings))
}

// repositoriesVersion is RepositoryVersion for the ones a pattern names.
func repositoriesVersion(rows []domain.Repository, pattern string) (string, error) {
	names, err := domain.WholeMatch(pattern)
	if err != nil {
		return "", err
	}
	return RepositoryVersion(slices.DeleteFunc(slices.Clone(rows), func(v domain.Repository) bool { return !names.MatchString(v.Name) })...), nil
}

// CallRepository returns the name of the repository a call reads and its version now, which
// is empty when it isn't connected.
func (s *Store) CallRepository(ctx context.Context, call domain.ToolCall) (name, version string, err error) {
	rows, err := s.Repositories(ctx)
	if err != nil {
		return "", "", err
	}
	return callRepository(rows, call)
}

func callRepository(rows []domain.Repository, call domain.ToolCall) (name, version string, err error) {
	var args struct{ Repository string }
	if err := json.Unmarshal(call.Args, &args); err != nil {
		return "", "", err
	}
	version, err = repositoriesVersion(rows, regexp.QuoteMeta(args.Repository))
	return args.Repository, version, err
}

// BindRepository records which settings of a repository a call is for. With a standing approval
// they have to be among those it covers, whatever was saved since policy looked at it.
func (s *Store) BindRepository(ctx context.Context, call domain.ToolCall) error {
	rows, err := s.Repositories(ctx)
	if err != nil {
		return err
	}
	_, version, err := callRepository(rows, call)
	if err == nil && version == "" {
		err = domain.ErrNotFound
	}
	if err != nil {
		return err
	}
	if call.GrantID != "" {
		grant, err := one(ctx, s, func(r scanner) (v ToolGrant, err error) {
			err = r.Scan(&v.Version, jsonCol{&v.Args})
			return
		}, `SELECT tool_version, args FROM grants WHERE id=?`, call.GrantID)
		if err != nil {
			return err
		}
		covered, err := repositoriesVersion(rows, grant.Args["repository"])
		if err != nil {
			return err
		}
		if covered != grant.Version {
			return domain.Invalid("repository", "was changed just now, so ask again")
		}
	}
	return s.execOne(ctx, `UPDATE tool_calls SET server_version=? WHERE id=?`, version, call.ID)
}

// BindToolServer records which settings of a tool server a call was made with.
func (s *Store) BindToolServer(ctx context.Context, call domain.ToolCall) error {
	slug, _, _ := strings.Cut(call.Tool, "__")
	server, err := one(ctx, s, scanMCP, mcpSelect+` WHERE slug=? AND enabled`, slug)
	if err != nil {
		return err
	}
	if !server.Counts() {
		return domain.ErrNotFound
	}
	version := ServerVersion(server)
	if call.GrantID != "" {
		approved, err := one(ctx, s, scanString, "SELECT tool_version FROM grants WHERE id=?", call.GrantID)
		if err != nil {
			return err
		}
		if approved != version {
			return domain.Conflict("The tool server changed. Ask again.")
		}
	}
	return s.execOne(ctx, `UPDATE tool_calls SET server_version=? WHERE id=?`, version, call.ID)
}

func (s *Store) CallServerVersion(ctx context.Context, id string) (string, error) {
	return one(ctx, s, scanString, `SELECT server_version FROM tool_calls WHERE id=?`, id)
}

func (s *Store) BindGrant(ctx context.Context, g domain.Grant, c domain.ToolCall) error {
	if namedRequest(g.Tool) {
		var args map[string]string
		if err := json.Unmarshal(c.Args, &args); err != nil {
			return err
		}
		return s.execOne(ctx, `UPDATE grants SET tool_version=? WHERE id=?`, args["_version"], g.ID)
	}
	if strings.HasPrefix(g.Tool, "script_") {
		return s.execOne(ctx, `UPDATE grants SET tool_version=(SELECT COALESCE(NULLIF(server_version,''),?) FROM tool_calls WHERE id=?) WHERE id=?`, string(c.Class), c.ID, g.ID)
	}
	if readsRepository(g.Tool) {
		return s.bindRepositoryGrant(ctx, g, c)
	}
	return s.execOne(ctx, `UPDATE grants SET tool_version=(SELECT server_version FROM tool_calls WHERE id=?) WHERE id=?`, c.ID, g.ID)
}

// bindRepositoryGrant covers every repository the approver let through, as long as the one
// they looked at is still the same.
func (s *Store) bindRepositoryGrant(ctx context.Context, g domain.Grant, c domain.ToolCall) error {
	approved, err := s.CallServerVersion(ctx, c.ID)
	if err != nil {
		return err
	}
	rows, err := s.Repositories(ctx)
	if err != nil {
		return err
	}
	if _, now, err := callRepository(rows, c); err != nil || now != approved {
		return cmp.Or(err, domain.ErrConflict)
	}
	version, err := repositoriesVersion(rows, g.Args["repository"])
	if err != nil {
		return err
	}
	return s.execOne(ctx, `UPDATE grants SET tool_version=? WHERE id=?`, version, g.ID)
}

type ToolGrant struct {
	ID, IncidentID, Tool, RunnerID, Version string
	Args                                    map[string]string
}

// ToolGrants returns the standing approvals in force that depend on how a tool is set up. One ends when
// its incident is resolved, and isn't back if that reopens.
func (s *Store) ToolGrants(ctx context.Context) ([]ToolGrant, error) {
	return all(ctx, s, func(r scanner) (v ToolGrant, err error) {
		err = r.Scan(&v.ID, &v.IncidentID, &v.Tool, &v.RunnerID, &v.Version, jsonCol{&v.Args})
		return
	}, `SELECT id,incident_id,tool,COALESCE(runner_id,''),tool_version,args FROM grants
 WHERE (substr(tool,1,8)='request_' OR substr(tool,1,7)='script_' OR substr(tool,1,5)='repo_' OR tool LIKE '%!_!_%' ESCAPE '!')
 AND EXISTS (SELECT 1 FROM incidents i WHERE i.id=grants.incident_id AND i.status <> 'resolved' AND grants.created_at >= i.active_since) ORDER BY incident_id,id`)
}

// GrantChanged also protects a call made before the next tools tick.
func (s *Store) GrantChanged(ctx context.Context, g ToolGrant) (string, error) {
	if namedRequest(g.Tool) {
		raw, _, err := s.Setting(ctx, "namedRequests")
		if err != nil {
			return "", err
		}
		var v struct{ Versions map[string]string }
		if raw != nil {
			if err := json.Unmarshal(raw, &v); err != nil {
				return "", err
			}
		}
		name := strings.TrimPrefix(g.Tool, "request_")
		if now := cmp.Or(v.Versions[name], v.Versions[ThroughRunner+name]); now == "" || now != g.Version {
			return "the request's settings changed", nil
		}
		return "", nil
	}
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
				if spec.ScriptRevision != "" {
					if spec.ScriptRevision != g.Version {
						return "the script changed", nil
					}
					return "", nil
				}
				if string(spec.Class) != g.Version {
					return "the script's class changed", nil
				}
				return "", nil
			}
		}
		return "the runner no longer offers the script", nil
	}
	if readsRepository(g.Tool) {
		rows, err := s.Repositories(ctx)
		if err != nil {
			return "", err
		}
		version, err := repositoriesVersion(rows, g.Args["repository"])
		if err == nil && version != g.Version {
			return "the repositories it covers changed", nil
		}
		return "", err
	}
	slug, _, ok := strings.Cut(g.Tool, "__")
	if !ok {
		return "", nil
	}
	m, err := one(ctx, s, scanMCP, mcpSelect+` WHERE slug=?`, slug)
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
	if !namedRequest(g.Tool) && !strings.HasPrefix(g.Tool, "script_") && !strings.Contains(g.Tool, "__") && !readsRepository(g.Tool) {
		return true, nil
	}
	version, err := one(ctx, s, scanString, `SELECT tool_version FROM grants WHERE id=?`, g.ID)
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	v := ToolGrant{ID: g.ID, IncidentID: g.IncidentID, Tool: g.Tool, Version: version, Args: g.Args}
	if g.RunnerID != nil {
		v.RunnerID = *g.RunnerID
	}
	why, err := s.GrantChanged(ctx, v)
	return why == "", err
}

func (s *Store) BindScript(ctx context.Context, call domain.ToolCall, revision string) error {
	return s.execOne(ctx, `UPDATE tool_calls SET server_version=? WHERE id=?`, revision, call.ID)
}
