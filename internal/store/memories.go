package store

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
)

const memoryCols = `id,title,body,kind,components,status,author,author_name,incident_id,confirmed_by,confirmed_at,created_at,updated_at,last_used_at,use_count,version,written_at`

func scanMemory(r scanner) (v domain.Memory, err error) {
	err = r.Scan(&v.ID, &v.Title, &v.Body, &v.Kind, jsonCol{&v.Components}, &v.Status, jsonCol{&v.Author}, &v.AuthorName, &v.IncidentID, jsonCol{&v.ConfirmedBy}, timePtrCol{&v.ConfirmedAt}, timeCol{&v.CreatedAt}, timeCol{&v.UpdatedAt}, timePtrCol{&v.LastUsedAt}, &v.UseCount, &v.Version, timeCol{&v.WrittenAt})
	return v, err
}

func (s *Store) Memory(ctx context.Context, key string) (domain.Memory, error) {
	return one(ctx, s, scanMemory, "SELECT "+memoryCols+" FROM memories WHERE id=?", key)
}

// MemoryLinks lists the links of a memory in both directions. Those with unconfirmed memories
// come last, so that however many there are, a reader who stops early has seen the others.
func (s *Store) MemoryLinks(ctx context.Context, key string) ([]domain.MemoryLink, error) {
	return all(ctx, s, func(r scanner) (l domain.MemoryLink, err error) {
		err = r.Scan(&l.FromID, &l.Relation, &l.TargetID)
		return l, err
	}, `SELECT from_id,relation,COALESCE(memory_id,incident_id,runbook_id) FROM memory_links
 WHERE from_id=? OR memory_id=? ORDER BY CASE WHEN EXISTS (
 SELECT 1 FROM memories m WHERE m.id IN (from_id,memory_id) AND m.id<>? AND m.confirmed_at IS NULL) THEN 1 ELSE 0 END,1,2,3`, key, key, key)
}

type MemoryFilter struct {
	Status, Component, Kind, Words, Before string
	Limit                                  int
}

// memoryScore counts matching words, twice in the title. Go folds them, so both databases
// rank the same way.
func memoryScore(m domain.Memory, words []string) (score int) {
	title, body := strings.ToLower(m.Title), strings.ToLower(m.Body)
	for _, w := range words {
		if strings.Contains(title, w) {
			score += 2
		}
		if strings.Contains(body, w) {
			score++
		}
	}
	return score
}

// Memories lists confirmed ones first, then the best match, then the newest.
func (s *Store) Memories(ctx context.Context, f MemoryFilter) ([]domain.Memory, error) {
	query := "SELECT " + memoryCols + " FROM memories WHERE 1=1"
	var args []any
	switch f.Status {
	case "":
		query += " AND status <> 'retired'"
	case "all":
	default:
		query += " AND status=?"
		args = append(args, f.Status)
	}
	if f.Kind != "" {
		query += " AND kind=?"
		args = append(args, f.Kind)
	}
	list, err := all(ctx, s, scanMemory, query, args...)
	if err != nil {
		return nil, err
	}
	words := strings.Fields(strings.ToLower(f.Words))
	scores := map[string]int{}
	list = slices.DeleteFunc(list, func(m domain.Memory) bool {
		scores[m.ID] = memoryScore(m, words)
		return f.Component != "" && !slices.Contains(m.Components, f.Component) || len(words) > 0 && scores[m.ID] == 0
	})
	order := func(a, b domain.Memory) int {
		if (a.Status == "confirmed") != (b.Status == "confirmed") {
			if a.Status == "confirmed" {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(scores[b.ID], scores[a.ID]), b.CreatedAt.Compare(a.CreatedAt), cmp.Compare(b.ID, a.ID))
	}
	slices.SortFunc(list, order)
	if f.Before != "" {
		last, err := s.lastMemory(ctx, f)
		if err != nil {
			return nil, err
		}
		if scores[last.ID] = memoryScore(last, words); len(words) > 0 && scores[last.ID] == 0 {
			return nil, errMemoryMoved
		}
		list = slices.DeleteFunc(list, func(m domain.Memory) bool { return order(m, last) <= 0 })
	}
	if f.Limit > 0 && len(list) > f.Limit {
		list = list[:f.Limit]
	}
	if len(list) > 0 {
		if err := s.contradictions(ctx, list); err != nil {
			return nil, err
		}
	}
	return list, nil
}

// Look up both directions together. The other memory may be outside the page or filters. As with
// links, confirmed ones come first.
func (s *Store) contradictions(ctx context.Context, page []domain.Memory) error {
	ids := make([]string, len(page))
	byID := make(map[string]*domain.Memory, len(page))
	for i, m := range page {
		ids[i] = m.ID
		byID[m.ID] = &page[i]
	}
	keys, args := in(ids)
	type link struct {
		owner string
		other domain.Contradiction
	}
	links, err := all(ctx, s, func(r scanner) (l link, err error) {
		err = r.Scan(&l.owner, &l.other.ID, &l.other.Title, &l.other.Incoming, &l.other.Confirmed)
		return l, err
	}, `SELECT l.from_id,m.id,m.title,false,m.confirmed_at IS NOT NULL FROM memory_links l JOIN memories m ON m.id=l.memory_id
 WHERE l.relation='contradicts' AND m.status <> 'retired' AND l.from_id IN `+keys+`
 UNION ALL
 SELECT l.memory_id,m.id,m.title,true,m.confirmed_at IS NOT NULL FROM memory_links l JOIN memories m ON m.id=l.from_id
 WHERE l.relation='contradicts' AND m.status <> 'retired' AND l.memory_id IN `+keys+`
 ORDER BY 1,5 DESC,4,2`, slices.Concat(args, args)...)
	if err != nil {
		return err
	}
	for _, l := range links {
		m := byID[l.owner]
		m.Contradictions = append(m.Contradictions, l.other)
	}
	return nil
}

var errMemoryMoved = domain.Conflict("The last memory of the previous page changed or was deleted. Start again from the first page.")

// lastMemory finds where the previous page ended, even if its last memory was confirmed or
// retired since and this list no longer has it.
func (s *Store) lastMemory(ctx context.Context, f MemoryFilter) (domain.Memory, error) {
	last, err := s.Memory(ctx, f.Before)
	if errors.Is(err, domain.ErrNotFound) {
		return last, errMemoryMoved
	}
	switch {
	case f.Status != "" && f.Status != "all":
		last.Status = f.Status
	case f.Status == "" && last.Status == "retired" && last.ConfirmedAt != nil:
		last.Status = "confirmed"
	}
	return last, err
}

// MemoriesFor returns up to limit active memories about the components, or from or linked
// to the past incidents, in the order of Memories. It also says how many there are.
func (s *Store) MemoriesFor(ctx context.Context, slugs []string, past []domain.Incident, limit int) (list []domain.Memory, total int64, err error) {
	if len(slugs)+len(past) == 0 {
		return nil, 0, nil
	}
	pastIDs := make([]string, len(past))
	for i, inc := range past {
		pastIDs[i] = inc.ID
	}
	names, args := in(slugs)
	incidents, ids := in(pastIDs)
	args = slices.Concat(args, ids, ids)
	where := ` FROM memories WHERE status <> 'retired' AND (
 EXISTS (SELECT 1 FROM components c WHERE c.slug IN ` + names + ` AND memories.components LIKE '%"' || c.slug || '"%')
 OR incident_id IN ` + incidents + ` OR id IN (SELECT from_id FROM memory_links WHERE incident_id IN ` + incidents + `))`
	if total, err = one(ctx, s, scanInt64, "SELECT count(*)"+where, args...); err != nil || total == 0 {
		return nil, 0, err
	}
	list, err = all(ctx, s, scanMemory, "SELECT "+memoryCols+where+` ORDER BY CASE status WHEN 'confirmed' THEN 0 ELSE 1 END, created_at DESC, id DESC LIMIT ?`, append(args, limit)...)
	return list, total, err
}

// UseMemories counts a showing. That's independent of the version a person is editing.
func (s *Store) UseMemories(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	now := ms(s.clock.Now())
	return s.RetryTx(ctx, func(ctx context.Context) error {
		for _, key := range slices.Sorted(slices.Values(ids)) {
			if _, err := s.exec(ctx, "UPDATE memories SET use_count=use_count+1,last_used_at=CASE WHEN last_used_at>? THEN last_used_at ELSE ? END WHERE id=?", now, now, key); err != nil {
				return err
			}
		}
		return nil
	})
}
