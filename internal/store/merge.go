package store

import (
	"context"
	"errors"

	"github.com/zackpollard/firstline/internal/domain"
)

const incidentFamily = `(WITH RECURSIVE family(id) AS (SELECT id FROM incidents WHERE id=?
 UNION ALL SELECT i.id FROM incidents i JOIN family f ON i.merged_into=f.id) SELECT id FROM family)`

func (s *Store) MergedInto(ctx context.Context, id string) (*domain.IncidentRef, error) {
	i, err := s.Incident(ctx, id)
	return i.MergedInto, err
}

func (s *Store) MergedFrom(ctx context.Context, id string) ([]domain.IncidentRef, error) {
	i, err := s.Incident(ctx, id)
	return i.MergedFrom, err
}

// Walk both directions in one query for a whole page of incidents. Only the final
// destination is shown, but each link stays intact for separation.
func (s *Store) fillMerges(ctx context.Context, list []domain.Incident, ids []string, at map[string]int) error {
	if len(ids) == 0 {
		return nil
	}
	marks, args := in(ids)
	type link struct {
		id   string
		into bool
		ref  domain.IncidentRef
	}
	rows, err := all(ctx, s, func(r scanner) (v link, err error) {
		err = r.Scan(&v.id, &v.into, &v.ref.ID, &v.ref.Number, &v.ref.Title)
		return
	}, `WITH RECURSIVE
 up(origin,parent) AS (SELECT id,merged_into FROM incidents WHERE id IN `+marks+` AND merged_into IS NOT NULL
 UNION ALL SELECT u.origin,i.merged_into FROM up u JOIN incidents i ON i.id=u.parent WHERE i.merged_into IS NOT NULL),
 family(origin,child) AS (SELECT merged_into,id FROM incidents WHERE merged_into IN `+marks+`
 UNION ALL SELECT f.origin,i.id FROM family f JOIN incidents i ON i.merged_into=f.child)
 SELECT u.origin,TRUE,i.id,i.number,'' FROM up u JOIN incidents i ON i.id=u.parent WHERE i.merged_into IS NULL
 UNION ALL SELECT f.origin,FALSE,i.id,i.number,i.title FROM family f JOIN incidents i ON i.id=f.child ORDER BY 4`, append(args, args...)...)
	for i := range list {
		list[i].MergedFrom = []domain.IncidentRef{}
	}
	for _, v := range rows {
		i := &list[at[v.id]]
		if v.into {
			i.MergedInto = &v.ref
		} else {
			i.MergedFrom = append(i.MergedFrom, v.ref)
		}
	}
	return err
}

// LockMerge holds both sets of checks before either incident. A check may have
// joined while we waited. In that case don't take a new check lock out of order.
func (s *Store) LockMerge(ctx context.Context, source, keeper string) error {
	if !s.Replicated() {
		return nil
	}
	for _, id := range []string{min(source, keeper), max(source, keeper)} {
		if err := s.LockToolCalls(ctx, id); err != nil {
			return err
		}
	}
	if _, err := s.exec(ctx, `SELECT id FROM tool_calls WHERE incident_id=? AND status='pending_approval' ORDER BY id FOR UPDATE`, source); err != nil {
		return err
	}
	const involved = ` FROM checks WHERE incident_id IN (?,?) OR last_incident_id=?`
	held, err := all(ctx, s, scanString, "SELECT id"+involved+" ORDER BY id FOR UPDATE", source, keeper, source)
	if err != nil {
		return err
	}
	if err = s.LockOpenings(ctx); err != nil {
		return err
	}
	for _, id := range []string{min(source, keeper), max(source, keeper)} {
		if err = s.LockIncident(ctx, id); err != nil {
			return err
		}
	}
	n, err := one(ctx, s, scanInt64, "SELECT COUNT(*)"+involved, source, keeper, source)
	if err != nil {
		return err
	}
	if n != int64(len(held)) {
		return domain.Conflict("A check just joined. Try again.")
	}
	_, err = s.exec(ctx, `SELECT id FROM responder_runs WHERE incident_id IN (?,?) AND ended_at IS NULL ORDER BY id FOR NO KEY UPDATE`, source, keeper)
	return err
}

// TransferChecks leaves the original links as history, including any earlier
// merge. On separation only links still held on the keeper move back.
func (s *Store) TransferChecks(ctx context.Context, source, keeper string, separate bool) error {
	from, to := source, keeper
	if separate {
		from, to = keeper, source
		if err := s.execOne(ctx, `UPDATE incidents SET merged_into=NULL WHERE id=? AND merged_into=?`, source, keeper); err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return domain.Conflict("The merge changed. Check the incident and try again.")
			}
			return err
		}
	} else if err := s.execOne(ctx, `UPDATE incidents SET merged_into=? WHERE id=? AND merged_into IS NULL`, keeper, source); err != nil {
		return err
	}
	filter := ` FROM incident_checks l JOIN checks c ON c.id=l.check_id AND c.incident_id=l.incident_id WHERE l.incident_id=? AND (NOT ? OR l.merged_from=?)`
	args := []any{from, separate, source}
	_, err := s.exec(ctx, `INSERT INTO incident_checks(incident_id,check_id,joined_at,cleared_at,counted_component,merged_from)
 SELECT ?,l.check_id,l.joined_at,l.cleared_at,l.counted_component,?`+filter+`
 ON CONFLICT(incident_id,check_id) DO UPDATE SET joined_at=excluded.joined_at,cleared_at=excluded.cleared_at,
 counted_component=CASE WHEN ? THEN incident_checks.counted_component ELSE excluded.counted_component END,
 merged_from=CASE WHEN ? THEN incident_checks.merged_from ELSE excluded.merged_from END`,
		to, source, from, separate, source, separate, separate)
	if err != nil {
		return err
	}
	// Keep the last observation, including doubt about a check after an action.
	_, err = s.exec(ctx, `INSERT INTO incident_check_states(incident_id,check_id,at,state,runner_id)
 SELECT ?,v.check_id,?,v.state,v.runner_id FROM incident_check_states v
 WHERE v.incident_id=? AND v.check_id IN (SELECT l.check_id`+filter+`) AND v.at=(SELECT MAX(at) FROM incident_check_states WHERE incident_id=? AND check_id=v.check_id)
 ON CONFLICT(incident_id,check_id,at) DO UPDATE SET state=excluded.state,runner_id=excluded.runner_id`, to, ms(s.clock.Now()), from, from, separate, source, from)
	if err != nil {
		return err
	}
	_, err = s.exec(ctx, `UPDATE checks SET incident_id=?,last_incident_id=? WHERE id IN (SELECT l.check_id`+filter+`)`, append([]any{to, to}, args...)...)
	if err != nil {
		return err
	}
	if !separate {
		_, err = s.exec(ctx, `UPDATE checks SET last_incident_id=? WHERE last_incident_id=?`, keeper, source)
		return err
	}
	if _, err = s.exec(ctx, `DELETE FROM incident_checks WHERE incident_id=? AND merged_from=? AND check_id IN (SELECT id FROM checks WHERE incident_id=?)`, keeper, source, source); err != nil {
		return err
	}
	// The source's links stayed as they were. A check that the keeper let go of has to be able to join again.
	gone, err := all(ctx, s, scanString, `SELECT check_id FROM incident_checks WHERE incident_id=? AND cleared_at IS NULL
 AND check_id NOT IN (SELECT id FROM checks WHERE incident_id=?) ORDER BY check_id`, source, source)
	if err != nil {
		return err
	}
	for _, id := range gone {
		if err := s.ClearIncidentCheck(ctx, source, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) MergeParent(ctx context.Context, id string) (string, error) {
	return one(ctx, s, scanString, `SELECT COALESCE(merged_into,'') FROM incidents WHERE id=?`, id)
}

// MergeEntries is what was set by hand on an incident, and what merges and separations did to that.
func (s *Store) MergeEntries(ctx context.Context, keeper string) ([]domain.TimelineEntry, error) {
	return all(ctx, s, scanTimelineEntry, `SELECT `+timelineCols+` FROM timeline WHERE incident_id=? AND (kind='component' AND data LIKE '%"manualChanged":true%'
 OR kind='note' AND (data LIKE '%"mergedFrom":{%' OR data LIKE '%"separated":{%')) ORDER BY seq`, keeper)
}

func (s *Store) PendingApprovals(ctx context.Context, id string) ([]domain.ToolCall, error) {
	return all(ctx, s, scanToolCall, `SELECT `+toolCallCols+` FROM tool_calls WHERE incident_id=? AND status='pending_approval' ORDER BY requested_at,id`, id)
}

// ResolveHeld checks for another source that needs a hold or a hold set here.
// Of the settings with a boolean transition, visibility also has a "locked" field.
func (s *Store) ResolveHeld(ctx context.Context, id string) (bool, error) {
	return one(ctx, s, scanBool, `SELECT EXISTS (SELECT 1 FROM incidents WHERE merged_into=? AND (hold_resolve OR NOT automatic))
 OR COALESCE((SELECT data LIKE '%"to":true%' FROM timeline WHERE incident_id=? AND kind='settings'
 AND data NOT LIKE '%"locked":%' AND (data LIKE '%"to":true%' OR data LIKE '%"to":false%')
 ORDER BY seq DESC LIMIT 1),FALSE)`, id, id)
}

// DropMergeNews takes back unread news and reminders to check the source's actions.
func (s *Store) DropMergeNews(ctx context.Context, keeper, source, look string) error {
	_, err := s.exec(ctx, `DELETE FROM responder_messages WHERE incident_id=? AND delivered_at IS NULL AND (kind='merge' AND ref_id=?
 OR kind='followup' AND ref_id IN (SELECT ? || id FROM tool_calls WHERE incident_id IN `+incidentFamily+`))`, keeper, source, look, source)
	return err
}
