package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
)

func (s *Store) QuietQuestion(ctx context.Context, id string) error {
	return s.execOne(ctx, "UPDATE questions SET quiet=TRUE, page_at=NULL WHERE id=?", id)
}

// reviewable is an incident that's over, or one that a person has kept open well after it
// recovered, once the responder has said all it had to say. A check that fails again takes a while
// to count, and an action to come to something.
const reviewable = `i.merged_into IS NULL AND ((i.status='resolved' OR (i.owner_kind='user' AND i.stable_since<=?
 AND NOT EXISTS (SELECT 1 FROM responder_runs r WHERE r.incident_id=i.id AND r.status='working')
 AND NOT EXISTS (SELECT 1 FROM checks k WHERE k.incident_id=i.id AND k.state='firing' AND NOT k.muted AND COALESCE(k.impact,k.reported_impact)<>'none')))
 AND NOT EXISTS (SELECT 1 FROM tool_calls c WHERE c.incident_id=i.id AND c.status IN ('approved','running') AND c.class IN ('operate','write','dangerous')))`

const (
	reviewAfter = 10 * time.Minute
	// askedLately is how long after its end an incident gets a review only because the responder had to
	// ask for something. Without it, the upgrade that brought this would have reviewed all the old ones.
	askedLately = 24 * time.Hour
)

// Unreviewed finds an incident to learn from. One that was claimed and never finished comes up
// again when the claim runs out.
func (s *Store) Unreviewed(ctx context.Context) ([]string, error) {
	now := s.clock.Now()
	return all(ctx, s, scanString, `SELECT id FROM incidents i WHERE `+reviewable+`
 AND NOT EXISTS (SELECT 1 FROM lessons l WHERE l.incident_id=i.id AND l.opening=i.active_since AND (l.claimed_until IS NULL OR l.claimed_until>?))
 AND (postmortem='' OR owner_kind='user' OR EXISTS (
 WITH RECURSIVE family(id) AS (SELECT i.id UNION ALL SELECT m.id FROM incidents m JOIN family f ON m.merged_into=f.id)
 SELECT 1 FROM family f WHERE
 EXISTS (SELECT 1 FROM tool_calls c WHERE c.incident_id=f.id AND (c.ran<>'no' AND c.class IN ('operate','dangerous','write') OR c.tool='propose_fix'))
 OR i.resolved_at>=? AND EXISTS (SELECT 1 FROM tool_calls c WHERE c.incident_id=f.id AND c.decision='ask' AND c.actor_kind<>'user' AND c.requested_at>=i.active_since)
 OR EXISTS (SELECT 1 FROM questions q WHERE q.incident_id=f.id AND q.status='answered')
 OR EXISTS (SELECT 1 FROM timeline t WHERE t.incident_id=f.id AND t.actor_kind='user' AND t.created_at>=i.active_since)))
 ORDER BY updated_at LIMIT 1`, ms(now.Add(-reviewAfter)), ms(now), ms(now.Add(-askedLately)))
}

// ClaimLesson gives one review of an incident's opening to whoever claims it first, until a time.
// Then somebody else may take over with a claim of their own, and the old one can't save anything
// any more. It returns how often it has been claimed, or 0 when it isn't free.
func (s *Store) ClaimLesson(ctx context.Context, i domain.Incident, claim string, until time.Time) (tries int64, err error) {
	err = s.withResponder(ctx, claim, func(ctx context.Context) (err error) {
		now := s.clock.Now()
		tries, err = one(ctx, s, scanInt64, `INSERT INTO lessons(incident_id,opening,result,claim,claimed_until,tries)
 SELECT i.id,i.active_since,?,?,CAST(? AS BIGINT),1 FROM incidents i WHERE i.id=? AND i.active_since=? AND `+reviewable+`
 ON CONFLICT (incident_id,opening) DO UPDATE SET claim=excluded.claim, claimed_until=excluded.claimed_until, tries=lessons.tries+1
 WHERE lessons.claimed_until<=? RETURNING tries`,
			"Review started. No lesson recorded yet.", claim, ms(until), i.ID, ms(i.ActiveSince), ms(now.Add(-reviewAfter)), ms(now))
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}
		return err
	})
	return tries, err
}

// FinishLesson fails when nothing the review did may be kept: with ErrNotFound when its claim is
// over, or the incident has reopened or failed again, even if it recovered since, and with
// ErrConflict when the responder was switched off.
func (s *Store) FinishLesson(ctx context.Context, i domain.Incident, claim, result string) error {
	return s.withResponder(ctx, claim, func(ctx context.Context) error {
		return s.execOne(ctx, `UPDATE lessons SET result=?, claimed_until=NULL WHERE incident_id=? AND opening=? AND claim=? AND claimed_until IS NOT NULL
 AND EXISTS (SELECT 1 FROM incidents i WHERE i.id=lessons.incident_id AND i.active_since=lessons.opening AND i.stable_since IS NOT DISTINCT FROM ? AND `+reviewable+`)`,
			result, i.ID, ms(i.ActiveSince), claim, msPtr(i.StableSince), ms(s.clock.Now().Add(-reviewAfter)))
	})
}

func (s *Store) Lesson(ctx context.Context, i domain.Incident) (string, error) {
	return one(ctx, s, scanString, "SELECT COALESCE(MAX(result),'') FROM lessons WHERE incident_id=? AND opening=?", i.ID, ms(i.ActiveSince))
}

// ReviewStands reports whether the last review of an incident still says something about it. It doesn't once
// the incident has opened again, or somebody has called it a practice run.
func (s *Store) ReviewStands(ctx context.Context, incidentID string) (bool, error) {
	i, err := s.Incident(ctx, incidentID)
	if err != nil {
		return false, err
	}
	if i.MergedInto != nil {
		return false, nil
	}
	if lesson, err := s.Lesson(ctx, i); err != nil || lesson == "" {
		return false, err
	}
	runs, err := s.PracticeRuns(ctx, incidentID)
	return err == nil && !runs.Last(incidentID), err
}

// CorrectOutcome keeps what a person says came of an action, also when its result was lost.
func (s *Store) CorrectOutcome(ctx context.Context, id, outcome string) error {
	return s.execOne(ctx, "UPDATE tool_calls SET outcome=? WHERE id=? AND ran<>'no' AND status<>'running' AND class IN ('operate','write','dangerous')", outcome, id)
}

// QuietAnswers returns what people answered to questions that waited after recovery, for incidents
// with the same components. Nobody was working by then, so this is where the answers get used.
func (s *Store) QuietAnswers(ctx context.Context, inc domain.Incident) ([]string, error) {
	ids := make([]string, len(inc.Components))
	for i, c := range inc.Components {
		ids[i] = c.ComponentID
	}
	marks, args := in(ids)
	list, err := all(ctx, s, func(r scanner) (string, error) {
		var number int64
		var question, answer string
		err := r.Scan(&number, &question, &answer)
		// Masked first: a cut can take away what tells a credential.
		return fmt.Sprintf("#%d question: %.500s\nA person answered: %.1000s", number, redact.StoredText(question), redact.StoredText(answer)), err
	}, `SELECT i.number,q.body,q.answer FROM questions q JOIN incidents i ON i.id=q.incident_id
 WHERE q.quiet AND q.status='answered' AND q.answer<>'Noted' AND i.id<>?
 AND EXISTS (SELECT 1 FROM incident_components c WHERE c.incident_id=i.id AND c.component_id IN `+marks+`)
 ORDER BY q.answered_at DESC,q.id DESC LIMIT 5`, append([]any{inc.ID}, args...)...)
	slices.Reverse(list)
	return list, err
}

// QuietItem is a question or note that waits without a page.
type QuietItem struct{ ID, Text, mentionedIn string }

// QuietItems lists what a delivery that is already due could mention: what it took before, and
// then what no other delivery has, or had when it failed. What its reader has in a chat already, in
// a message of its own or on the card of an incident that's over, isn't said again. In a group that
// can be where somebody else's channel posted it. It only counts if a page led there, because it's
// easy to miss where everything came without a sound. Neither is what the chat is about to
// ask, because the same page goes to one of these channels.
func (s *Store) QuietItems(ctx context.Context, deliveryID string, chats ...string) ([]QuietItem, error) {
	marks, ids := in(chats)
	args := slices.Concat([]any{deliveryID, deliveryID}, ids, []any{deliveryID, ms(s.clock.Now()), deliveryID})
	return all(ctx, s, func(r scanner) (v QuietItem, err error) {
		var number int64
		var text string
		err = r.Scan(&v.ID, &v.mentionedIn, &number, &text)
		v.Text = fmt.Sprintf("#%d: %s", number, excerpt(domain.Visible(redact.StoredText(text))))
		return v, err
	}, `SELECT q.id,q.mentioned_in,i.number,q.body FROM questions q JOIN incidents i ON i.id=q.incident_id
 WHERE q.quiet AND q.status='open'
 AND NOT EXISTS (SELECT 1 FROM page_deliveries d JOIN channels c ON c.user_id=d.user_id JOIN chat_posts p ON p.channel_id=c.id OR p.revision IN (SELECT r.revision FROM chat_routes r WHERE r.channel_id=c.id)
  WHERE d.id=? AND c.enabled AND p.incident_id=q.incident_id AND p.message<>''
  AND (p.item='question:'||q.id OR p.item='card' AND i.resolved_at IS NOT NULL)
  AND EXISTS (SELECT 1 FROM pages g CROSS JOIN page_deliveries l CROSS JOIN chat_routes r WHERE g.incident_id=q.incident_id AND l.page_id=g.id AND r.delivery_id=l.id AND r.revision=p.revision))
 AND NOT EXISTS (SELECT 1 FROM page_deliveries d JOIN pages p ON p.id=d.page_id JOIN page_deliveries o ON o.page_id=d.page_id AND o.user_id=d.user_id
  WHERE d.id=? AND p.incident_id=q.incident_id AND o.status NOT IN ('failed','dropped') AND o.channel_id IN `+marks+`)
 AND (q.mentioned_in IN ('',?)
 OR NOT EXISTS (SELECT 1 FROM page_deliveries d WHERE d.id=q.mentioned_in
  AND (d.status NOT IN ('failed','dropped') OR d.status='dropped' AND d.next_attempt_at>?)))
 ORDER BY CASE WHEN q.mentioned_in=? THEN 0 ELSE 1 END,q.created_at,q.id LIMIT 3`, args...)
}

// excerpt keeps the start of a text, and never so much that a message has no room for it: 240
// bytes, counting what some channels have to escape.
func excerpt(text string) string {
	kept := []rune(text)
	for kept = kept[:min(len(kept), 240)]; ; kept = kept[:len(kept)-1] {
		if raw, err := json.Marshal(string(kept)); err != nil || len(raw) <= 242 {
			return string(kept)
		}
	}
}

// MentionIn takes an item for a delivery, or lets go of it with "". It's false when another
// delivery was first.
func (s *Store) MentionIn(ctx context.Context, item QuietItem, deliveryID string) (bool, error) {
	n, err := s.exec(ctx, "UPDATE questions SET mentioned_in=? WHERE id=? AND mentioned_in=? AND status='open'", deliveryID, item.ID, item.mentionedIn)
	return n == 1, err
}
