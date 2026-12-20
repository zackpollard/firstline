package store

import (
	"context"

	"github.com/zackpollard/firstline/internal/domain"
)

// The tools package owns the production writer. Seed just the stored decision
// for the cross-package hand-off test.
func (s *Store) SeedPagingApproval(ctx context.Context, c domain.ToolCall) error {
	_, err := s.exec(ctx, `INSERT INTO tool_calls
 (id,incident_id,runner_id,actor_kind,actor_id,tool,class,args,reason,decision,status,requested_at)
 VALUES (?,?,?,'agent','run',?,?,?,?,'ask',?,?)`,
		c.ID, c.IncidentID, c.RunnerID, c.Tool, c.Class, string(c.Args), c.Reason, c.Status, ms(s.clock.Now()))
	return err
}
