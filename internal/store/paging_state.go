package store

import (
	"context"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

// LockPagingIncident serializes reason merges, including concurrent requests
// when no live page exists yet. SQLite already takes a write lock at begin.
func (s *Store) LockPagingIncident(ctx context.Context, id string) (domain.Incident, error) {
	if s.Replicated() {
		if _, err := one(ctx, s, scanString, `SELECT id FROM incidents WHERE id = ? FOR NO KEY UPDATE`, id); err != nil {
			return domain.Incident{}, err
		}
	}
	return s.Incident(ctx, id)
}

func (s *Store) PagingIncidents(ctx context.Context) ([]string, error) {
	return all(ctx, s, scanString, `SELECT id FROM incidents WHERE status <> 'resolved'
 OR id IN (SELECT p.incident_id FROM pages p WHERE `+pageWaiting+`) ORDER BY number`)
}

func (s *Store) PagingAlways(ctx context.Context, id string) (bool, error) {
	n, err := one(ctx, s, scanInt64, `SELECT COUNT(*) FROM incident_components ic JOIN components c ON c.id=ic.component_id
 WHERE ic.incident_id=? AND c.always_page AND ic.recovered_at IS NULL AND (ic.impact <> 'none' OR ic.manual_impact IS NOT NULL)`, id)
	return n > 0, err
}

// PagingFailing reports whether somebody should have been paged by now and wasn't. A first page that
// waits while whoever is there is asked in their chat isn't late before it's due.
func (s *Store) PagingFailing(ctx context.Context) (bool, error) {
	now := ms(s.clock.Now())
	return one(ctx, s, scanBool, `SELECT EXISTS (SELECT 1 FROM pages p WHERE status='active' AND NOT EXISTS
 (SELECT 1 FROM page_deliveries d WHERE d.page_id=p.id AND d.sent_at IS NOT NULL)
 AND NOT (p.round=0 AND p.lead_user_id IS NOT NULL AND p.next_at IS NOT NULL AND p.next_at > ?
  AND NOT EXISTS (SELECT 1 FROM page_deliveries d WHERE d.page_id=p.id)))
 OR EXISTS (SELECT 1 FROM questions WHERE `+questionWaits+` AND page_at <= ?)`, now, now)
}

// PageNoted reports whether the timeline already has a note with this title about the page.
func (s *Store) PageNoted(ctx context.Context, p domain.Page, title string) (bool, error) {
	n, err := one(ctx, s, scanInt64, `SELECT COUNT(*) FROM timeline WHERE incident_id=? AND kind=? AND title=? AND created_at>=?`,
		p.IncidentID, domain.TimelinePage, title, ms(p.CreatedAt))
	return n > 0, err
}

func (s *Store) LastPagingActivity(ctx context.Context, id string) (time.Time, error) {
	return one(ctx, s, func(r scanner) (v time.Time, err error) { err = r.Scan(timeCol{&v}); return },
		`SELECT COALESCE(MAX(created_at),0) FROM timeline WHERE incident_id=? AND actor_kind='user'`, id)
}

// ActiveOn lists who did something about an incident since then, the latest first.
func (s *Store) ActiveOn(ctx context.Context, id string, since time.Time) ([]string, error) {
	return all(ctx, s, scanString, `SELECT actor_id FROM timeline WHERE incident_id=? AND actor_kind='user' AND created_at>=? GROUP BY actor_id ORDER BY MAX(seq) DESC`, id, ms(since))
}

func (s *Store) PagingHistory(ctx context.Context, id string, since time.Time) ([]domain.Page, error) {
	return all(ctx, s, scanPage, `SELECT `+pageCols+` FROM pages p WHERE incident_id=? AND
 (created_at>=? OR `+pageWaiting+`) ORDER BY created_at DESC,id DESC`, id, ms(since))
}

func (s *Store) LatestPage(ctx context.Context, id string) (domain.Page, error) {
	return one(ctx, s, scanPage, `SELECT `+pageCols+` FROM pages WHERE incident_id=? ORDER BY created_at DESC,id DESC LIMIT 1`, id)
}

// SavePage checks the exact state from which the decision was made.
func (s *Store) SavePage(ctx context.Context, old, p domain.Page) error {
	var n int64
	var err error
	if old.ID == "" {
		n, err = s.exec(ctx, `INSERT INTO pages (`+pageCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT DO NOTHING`,
			p.ID, p.IncidentID, p.PolicyID, p.Urgency, p.Status, p.Title, p.Body, asJSON(p.Reasons), p.Step, p.Round, p.RoundsLeft, p.LeadUserID, msPtr(p.NextAt), ms(p.CreatedAt), msPtr(p.AckedAt), p.AckedBy, msPtr(p.RemindedAt), msPtr(p.EndedAt), ms(p.UpdatedAt))
	} else {
		n, err = s.exec(ctx, `UPDATE pages SET urgency=?,status=?,title=?,body=?,reasons=?,step=?,round=?,rounds_left=?,next_at=?,
  acked_at=?,acked_by=?,reminded_at=?,ended_at=?,updated_at=? WHERE id=? AND status=? AND step=? AND round=?`,
			p.Urgency, p.Status, p.Title, p.Body, asJSON(p.Reasons), p.Step, p.Round, p.RoundsLeft, msPtr(p.NextAt), msPtr(p.AckedAt), p.AckedBy, msPtr(p.RemindedAt), msPtr(p.EndedAt), ms(p.UpdatedAt), old.ID, old.Status, old.Step, old.Round)
	}
	if err != nil {
		return err
	}
	if n == 0 {
		return domain.ErrConflict
	}
	return nil
}

// SetCursor moves a reader to seq, even backwards, for a provider that can start
// numbering again from a lower place.
func (s *Store) SetCursor(ctx context.Context, name string, seq int64) error {
	_, err := s.exec(ctx, `INSERT INTO cursors (name,seq,updated_at) VALUES (?,?,?)
 ON CONFLICT (name) DO UPDATE SET seq=excluded.seq,updated_at=excluded.updated_at`, name, seq, ms(s.clock.Now()))
	return err
}

func (s *Store) PagingOverride(ctx context.Context, id string) (string, error) {
	return one(ctx, s, scanString, `SELECT rota_id FROM rota_overrides WHERE id=?`, id)
}

// PageState reads the page without loading its delivery history.
func (s *Store) PageState(ctx context.Context, id string) (domain.Page, error) {
	return one(ctx, s, scanPage, `SELECT `+pageCols+` FROM pages WHERE id=?`, id)
}

func (s *Store) MergedAcknowledgements(ctx context.Context, i domain.Incident) ([]domain.Page, error) {
	ids := make([]string, len(i.MergedFrom))
	for j, v := range i.MergedFrom {
		ids[j] = v.ID
	}
	marks, args := in(ids)
	return all(ctx, s, scanPage, `SELECT `+pageCols+` FROM pages p WHERE status='acked' AND incident_id IN `+marks+`
 AND EXISTS(SELECT 1 FROM incidents a WHERE a.id=p.incident_id AND p.created_at>=a.active_since AND a.resolved_at>=?)`, append(args, ms(i.ActiveSince))...)
}
