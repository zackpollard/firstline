package store

import (
	"context"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

// InsertHistoryForTest adds a firing check and public incidents that it was in, resolved just now.
func (s *Store) InsertHistoryForTest(ctx context.Context, n int) error {
	at := ms(s.clock.Now())
	src := domain.Source{Kind: "webhook", Name: "Example"}
	if err := s.CreateSource(ctx, &src, "hash"); err != nil {
		return err
	}
	c := domain.Check{SourceID: src.ID, ExternalKey: "7", Name: "web", State: domain.CheckFiring}
	if err := s.CreateCheck(ctx, &c); err != nil {
		return err
	}
	if _, err := s.exec(ctx, `INSERT INTO incidents(id, number, title, status, severity, public, opened_at, active_since, resolved_at, updated_at)
		WITH RECURSIVE g(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM g WHERE n < ?)
		SELECT 'inc_' || n, n, 'x', 'resolved', 'minor', TRUE, ?, ?, ?, ? FROM g`, n, at, at, at, at); err != nil {
		return err
	}
	if _, err := s.exec(ctx, `INSERT INTO incident_checks(incident_id, check_id, joined_at, cleared_at)
		SELECT id, ?, opened_at, resolved_at FROM incidents`, c.ID); err != nil || !s.Replicated() {
		return err
	}
	_, err := s.exec(ctx, `ANALYZE incidents, incident_checks`) // Postgres does this by itself, but later
	return err
}

// The shared store has no tool-call writer. Keep the fixture in the test build.
func (s *Store) InsertCorrelationCallForTest(ctx context.Context, incidentID string, tool string, status domain.ToolCallStatus) error {
	_, err := s.exec(ctx, `INSERT INTO tool_calls
		(id, incident_id, actor_kind, tool, class, args, decision, status, requested_at)
		VALUES (?, ?, 'agent', ?, 'operate', '{}', 'ask', ?, ?)`,
		id.New("call"), incidentID, tool, string(status), ms(s.clock.Now()))
	return err
}
