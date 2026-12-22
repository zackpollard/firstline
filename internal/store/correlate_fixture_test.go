package store

import (
	"context"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

// The shared store has no tool-call writer. Keep the fixture in the test build.
func (s *Store) InsertCorrelationCallForTest(ctx context.Context, incidentID string, tool string, status domain.ToolCallStatus) error {
	_, err := s.exec(ctx, `INSERT INTO tool_calls
		(id, incident_id, actor_kind, tool, class, args, decision, status, requested_at)
		VALUES (?, ?, 'agent', ?, 'operate', '{}', 'ask', ?, ?)`,
		id.New("call"), incidentID, tool, string(status), ms(s.clock.Now()))
	return err
}
