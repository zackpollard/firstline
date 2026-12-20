package store

import (
	"context"
	"time"
)

// PublishWatermarks reads both positions in one statement, before rendering.
func (s *Store) PublishWatermarks(ctx context.Context) (latest, relevant int64, err error) {
	err = s.q(ctx).QueryRowContext(ctx, `SELECT
        COALESCE((SELECT seq FROM events ORDER BY seq DESC LIMIT 1),0),
        COALESCE((SELECT seq FROM events WHERE type LIKE 'incident.%' OR type IN
          ('update.posted','component.status','components.changed','maintenance.changed','settings.changed','publish.requested')
          ORDER BY seq DESC LIMIT 1),0)`).Scan(&latest, &relevant)
	return
}

// PublishClaim marks the retry window until the worker records its result.
const PublishClaim = "Publish interrupted"

// ClaimPublish compares the observed attempt as well as the sequence. Two leaders
// can both have read a previously empty cursor.
func (s *Store) ClaimPublish(ctx context.Context, name string, c Cursor, exists bool, at time.Time) (bool, error) {
	var n int64
	var err error
	if !exists {
		n, err = s.exec(ctx, `INSERT INTO cursors(name,seq,updated_at,attempted_at,last_error) VALUES(?,-1,?,?,?) ON CONFLICT DO NOTHING`, name, ms(at), ms(at), PublishClaim)
	} else {
		n, err = s.exec(ctx, `UPDATE cursors SET attempted_at=?,last_error=?
 WHERE name=? AND seq=? AND (attempted_at=? OR attempted_at IS NULL)`, ms(at), PublishClaim, name, c.Seq, msPtr(c.AttemptedAt))
	}
	return n == 1, err
}

func (s *Store) FinishPublish(ctx context.Context, name string, at time.Time, seq int64, problem string) error {
	now := ms(s.clock.Now())
	if problem != "" {
		_, err := s.exec(ctx, `UPDATE cursors SET attempted_at=?,last_error=? WHERE name=? AND attempted_at=?`, now, problem, name, ms(at))
		return err
	}
	_, err := s.exec(ctx, `UPDATE cursors SET seq=?,updated_at=?,last_error='' WHERE name=? AND attempted_at=? AND seq<=?`, seq, now, name, ms(at), seq)
	return err
}
