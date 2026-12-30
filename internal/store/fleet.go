package store

import (
	"context"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

// Runners ---------------------------------------------------------------------

const runnerCols = `id, name, public_key, labels, tools, version, os, arch, replica_id, connected_at, last_seen_at, revoked_at, created_at`

func scanRunner(r scanner) (v domain.Runner, err error) {
	err = r.Scan(&v.ID, &v.Name, &v.PublicKey, jsonCol{&v.Labels}, jsonCol{&v.Tools}, &v.Version, &v.OS, &v.Arch, &v.ReplicaID,
		timePtrCol{&v.ConnectedAt}, timePtrCol{&v.LastSeenAt}, timePtrCol{&v.RevokedAt}, timeCol{&v.CreatedAt})
	return v, err
}

func (s *Store) Runners(ctx context.Context) ([]domain.Runner, error) {
	return all(ctx, s, scanRunner, `SELECT `+runnerCols+` FROM runners ORDER BY name`)
}

func (s *Store) Runner(ctx context.Context, runnerID string) (domain.Runner, error) {
	return one(ctx, s, scanRunner, `SELECT `+runnerCols+` FROM runners WHERE id = ?`, runnerID)
}

func (s *Store) RunnerByName(ctx context.Context, name string) (domain.Runner, error) {
	return one(ctx, s, scanRunner, `SELECT `+runnerCols+` FROM runners WHERE name = ?`, name)
}

func (s *Store) CreateRunner(ctx context.Context, v *domain.Runner) error {
	v.ID, v.CreatedAt = id.New("rnr"), s.clock.Now()
	_, err := s.exec(ctx, `INSERT INTO runners (id, name, public_key, labels, tools, version, os, arch, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		v.ID, v.Name, v.PublicKey, asJSON(v.Labels), asJSON(v.Tools), v.Version, v.OS, v.Arch, ms(v.CreatedAt))
	return err
}

func (s *Store) DeleteRunner(ctx context.Context, runnerID string) error {
	return s.Tx(ctx, func(ctx context.Context) error {
		if err := s.execOne(ctx, `DELETE FROM runners WHERE id = ?`, runnerID); err != nil {
			return err
		}
		return s.followRunners(ctx, runnerID)
	})
}

// RunnerTokens returns enrolment tokens, newest first.
func (s *Store) RunnerTokens(ctx context.Context) ([]domain.RunnerToken, error) {
	return all(ctx, s, func(r scanner) (v domain.RunnerToken, err error) {
		err = r.Scan(&v.ID, &v.Name, &v.TokenHash, jsonCol{&v.Labels}, &v.RunnerID, &v.CreatedBy, timeCol{&v.CreatedAt}, timeCol{&v.ExpiresAt}, timePtrCol{&v.UsedAt})
		return v, err
	}, `SELECT id, name, token_hash, labels, runner_id, created_by, created_at, expires_at, used_at FROM runner_tokens ORDER BY created_at DESC, id DESC`)
}

// Policy rules ----------------------------------------------------------------

func (s *Store) PolicyRules(ctx context.Context) ([]domain.PolicyRule, error) {
	return all(ctx, s, func(r scanner) (v domain.PolicyRule, err error) {
		err = r.Scan(&v.ID, &v.Position, &v.Name, jsonCol{&v.Tools}, jsonCol{&v.Classes}, jsonCol{&v.Runners}, jsonCol{&v.Components}, jsonCol{&v.Args},
			&v.Effect, &v.AutonomousEffect, &v.MaxPerIncident, &v.Reason, &v.Enabled, &v.Managed, timeCol{&v.CreatedAt}, timeCol{&v.UpdatedAt})
		return v, err
	}, `SELECT id, position, name, tools, classes, runners, components, args, effect, autonomous_effect, max_per_incident, reason, enabled, managed, created_at, updated_at
		FROM policy_rules ORDER BY position, id`)
}

// ReplacePolicyRules swaps the whole ordered list, so an edit is never half applied.
func (s *Store) ReplacePolicyRules(ctx context.Context, rules []domain.PolicyRule) error {
	return s.Tx(ctx, func(ctx context.Context) error {
		if _, err := s.exec(ctx, `DELETE FROM policy_rules`); err != nil {
			return err
		}
		now := s.clock.Now()
		for i := range rules {
			v := &rules[i]
			if v.ID == "" {
				v.ID = id.New("rul")
			}
			if v.CreatedAt.IsZero() {
				v.CreatedAt = now
			}
			v.Position, v.UpdatedAt = i, now
			_, err := s.exec(ctx, `INSERT INTO policy_rules (id, position, name, tools, classes, runners, components, args, effect, autonomous_effect, max_per_incident, reason, enabled, managed, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				v.ID, v.Position, v.Name, asJSON(v.Tools), asJSON(v.Classes), asJSON(v.Runners), asJSON(v.Components), asJSON(v.Args),
				string(v.Effect), v.AutonomousEffect, v.MaxPerIncident, v.Reason, v.Enabled, v.Managed, ms(v.CreatedAt), ms(v.UpdatedAt))
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// MCP servers -----------------------------------------------------------------

const mcpCols = `id, slug, name, url, headers_enc, class, read_tools, enabled, managed, last_error, created_at, updated_at`

var mcpSelect = `SELECT ` + mcpCols + fromPlugin("toolServer", "mcp_servers") + ` FROM mcp_servers`

func scanMCP(r scanner) (v domain.MCPServer, err error) {
	err = r.Scan(&v.ID, &v.Slug, &v.Name, &v.URL, &v.HeadersEnc, &v.Class, jsonCol{&v.ReadTools}, &v.Enabled, &v.Managed, &v.LastError, timeCol{&v.CreatedAt}, timeCol{&v.UpdatedAt}, &v.Plugin, &v.Paused)
	return v, err
}

func (s *Store) MCPServers(ctx context.Context) ([]domain.MCPServer, error) {
	return all(ctx, s, scanMCP, mcpSelect+` ORDER BY name`)
}

func (s *Store) MCPServer(ctx context.Context, serverID string) (domain.MCPServer, error) {
	return one(ctx, s, scanMCP, mcpSelect+` WHERE id = ?`, serverID)
}

// MCPServerForChange reads a server and holds its row until the transaction ends.
func (s *Store) MCPServerForChange(ctx context.Context, serverID string) (domain.MCPServer, error) {
	query := mcpSelect + ` WHERE id = ?`
	if s.Replicated() {
		query += ` FOR UPDATE OF mcp_servers`
	}
	return one(ctx, s, scanMCP, query, serverID)
}

// PutMCPServer inserts or updates a server. Set the ID beforehand when the sealed
// headers are bound to it.
func (s *Store) PutMCPServer(ctx context.Context, v *domain.MCPServer) error {
	now := s.clock.Now()
	if v.ID == "" {
		v.ID = id.New("mcp")
	}
	if v.CreatedAt.IsZero() {
		v.CreatedAt = now
	}
	v.UpdatedAt = now
	_, err := s.exec(ctx, `INSERT INTO mcp_servers (`+mcpCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET slug = excluded.slug, name = excluded.name, url = excluded.url, headers_enc = excluded.headers_enc, class = excluded.class,
			read_tools = excluded.read_tools, enabled = excluded.enabled, managed = excluded.managed, last_error = excluded.last_error, updated_at = excluded.updated_at`,
		v.ID, v.Slug, v.Name, v.URL, v.HeadersEnc, string(v.Class), asJSON(v.ReadTools), v.Enabled, v.Managed, v.LastError, ms(v.CreatedAt), ms(v.UpdatedAt))
	return err
}

func (s *Store) DeleteMCPServer(ctx context.Context, serverID string) error {
	return s.execOne(ctx, `DELETE FROM mcp_servers WHERE id = ?`, serverID)
}
