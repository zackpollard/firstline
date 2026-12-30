package tools

import (
	"context"
	"slices"
	"sort"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/store"
)

const (
	recallMost     = 12                  // memories in an answer
	recallLinks    = 200                 // links followed from one memory
	recallDisputes = 5                   // contradictions a memory has before the long lists go on
	recallParts    = maxOutputBytes / 32 // more can't fit, since each takes more bytes than that
)

type recallArgs struct {
	ID, Words, Component, Kind, Before string
	IncludeRetired                     bool
}

type recalled struct {
	Attempts string              `json:"attempts,omitempty"`
	Memories []domain.Memory     `json:"memories"`
	Links    []domain.MemoryLink `json:"links,omitempty"`
	Targets  map[string]string   `json:"targets,omitempty"`
	More     bool                `json:"more"`
}

func (s *Service) recallMemories(ctx context.Context, c platformCall, a recallArgs) (answer, error) {
	find := s.searchMemories
	if a.ID != "" {
		find = s.followLinks
	}
	found, err := find(ctx, a)
	if err != nil {
		return answer{}, err
	}
	if c.incident != nil {
		history, err := s.Store.PreviousAttempts(ctx, *c.incident)
		if err != nil {
			return answer{}, err
		}
		if history != "" {
			found.first = append(found.first, func(r *recalled) { r.Attempts = history })
		}
	}
	out, r, err := found.fit()
	if err != nil {
		return answer{}, err
	}
	var ids []string
	for _, m := range r.Memories {
		ids = append(ids, m.ID)
	}
	return out, s.Store.UseMemories(ctx, ids)
}

// A recallPart adds something to an answer: a whole memory, so that it never loses its label, a
// contradiction, or a link with the title of its target.
type recallPart func(*recalled)

// recall holds the parts of an answer by how much they matter. What runs wrote comes after what
// people confirmed, so however much there is, it can't cost that its place.
type recall struct {
	first     []recallPart // what people confirmed, and what was asked for
	confirmed []recallPart // the confirmed contradictions that a long list goes on with
	disputes  []recallPart // the first unconfirmed contradictions of each memory
	rest      []recallPart
	more      bool // there's more than these parts
}

// fit answers with as many parts as there's room for, and leaves out the last ones.
func (c recall) fit() (out answer, shown recalled, err error) {
	for _, parts := range []*[]recallPart{&c.disputes, &c.rest} {
		if len(*parts) > recallParts {
			*parts, c.more = (*parts)[:recallParts], true
		}
	}
	all := slices.Concat(c.first, c.confirmed, c.disputes, c.rest)
	masker := redact.NewJSONMasker() // most lines are in every try
	fits := func(parts []recallPart) bool {
		r := recalled{Memories: []domain.Memory{}, Targets: map[string]string{}, More: c.more || len(parts) < len(all)}
		for _, add := range parts {
			add(&r)
		}
		text, failed := maskedData(r, masker.Mask)
		if failed != nil {
			err = failed
		}
		if failed != nil || len(text.text) > maxOutputBytes {
			return false
		}
		out, shown = text, r
		return true
	}
	if fits(all) || err != nil {
		return out, shown, err
	}
	// The last try that fits is the longest one.
	var kept []recallPart
	add := func(parts []recallPart) (whole bool) {
		n := sort.Search(len(parts), func(i int) bool { return !fits(slices.Concat(kept, parts[:i+1])) })
		kept = slices.Concat(kept, parts[:n])
		return n == len(parts)
	}
	whole := add(c.first)
	if len(kept) == 0 {
		var r recalled
		c.first[0](&r)
		return answer{}, r, domain.Conflict("Memory %s is too large to show. Use before with its ID to see the ones after it.", r.Memories[0].ID)
	}
	// If a confirmed memory has to go, the ones that stay still say who disagrees with them.
	if add(c.confirmed) && add(c.disputes) && whole {
		add(c.rest)
	}
	return out, shown, err
}

func (s *Service) searchMemories(ctx context.Context, a recallArgs) (c recall, err error) {
	f := store.MemoryFilter{Words: a.Words, Component: a.Component, Kind: a.Kind, Before: a.Before, Limit: recallMost + 1}
	if a.IncludeRetired {
		f.Status = "all"
	}
	list, err := s.Store.Memories(ctx, f)
	if err != nil {
		return c, err
	}
	if len(list) > recallMost {
		list, c.more = list[:recallMost], true
	}
	confirmed := slices.IndexFunc(list, func(m domain.Memory) bool { return m.Status != "confirmed" })
	if confirmed <= 0 {
		confirmed = len(list) // all of them are, or none
	}
	page, notes := pageParts(list[:confirmed], 0), pageParts(list[confirmed:], confirmed)
	page.more = c.more
	page.rest = slices.Concat(page.rest, notes.first, notes.confirmed, notes.disputes, notes.rest)
	return page, nil
}

// pageParts splits memories that take the places after from. The contradictions of each start
// with the confirmed ones, and the lists take turns.
func pageParts(list []domain.Memory, from int) (c recall) {
	longest := 0
	for _, m := range list {
		few := m.Contradictions[:min(len(m.Contradictions), recallDisputes)]
		if i := slices.IndexFunc(few, func(d domain.Contradiction) bool { return !d.Confirmed }); i >= 0 {
			few = few[:i]
		}
		longest = max(longest, len(m.Contradictions))
		m.Contradictions = slices.Clip(few)
		c.first = append(c.first, func(r *recalled) { r.Memories = append(r.Memories, m) })
	}
	for i := range longest {
		for at, m := range list {
			place := from + at
			if i >= len(m.Contradictions) || i < recallDisputes && m.Contradictions[i].Confirmed {
				continue
			}
			add := func(r *recalled) {
				if place < len(r.Memories) {
					r.Memories[place].Contradictions = append(r.Memories[place].Contradictions, m.Contradictions[i])
				}
			}
			switch {
			case m.Contradictions[i].Confirmed:
				c.confirmed = append(c.confirmed, add)
			case i < recallDisputes:
				c.disputes = append(c.disputes, add)
			default:
				c.rest = append(c.rest, add)
			}
		}
	}
	return c
}

// neighbour is what a memory's links lead to.
type neighbour struct {
	id, title string
	memory    *domain.Memory // unless it's an incident or a runbook
	links     []domain.MemoryLink
}

// followLinks starts with the memory asked for. A confirmed neighbour that there's no room for
// still has its title and links. An unconfirmed one is there with its label, or not at all.
func (s *Service) followLinks(ctx context.Context, a recallArgs) (c recall, err error) {
	m, err := s.Store.Memory(ctx, a.ID)
	if err != nil {
		return c, err
	}
	if m.Status == "retired" && !a.IncludeRetired {
		return c, domain.ErrNotFound
	}
	list, more, err := s.neighbours(ctx, a)
	if err != nil {
		return c, err
	}
	c.more = more
	c.first = append(c.first, func(r *recalled) { r.Memories = append(r.Memories, m) })
	var confirmed, others []recallPart
	for _, n := range list {
		link := func(r *recalled) { r.Links = append(r.Links, n.links...) }
		if n.memory != nil && n.memory.Status != "confirmed" {
			others = append(others, func(r *recalled) {
				link(r)
				r.Memories = append(r.Memories, *n.memory)
			})
			continue
		}
		c.first = append(c.first, func(r *recalled) {
			link(r)
			r.Targets[n.id] = n.title
		})
		if n.memory != nil {
			confirmed = append(confirmed, func(r *recalled) {
				delete(r.Targets, n.id)
				r.Memories = append(r.Memories, *n.memory)
			})
		}
	}
	room := recallMost - 1
	if len(confirmed)+len(others) > room {
		c.more = true
		confirmed = confirmed[:min(len(confirmed), room)]
		others = others[:min(len(others), room-len(confirmed))]
	}
	c.first, c.rest = slices.Concat(c.first, confirmed), others
	return c, nil
}

// neighbours lists what the memory links to and what links to it, in the order of the links.
func (s *Service) neighbours(ctx context.Context, a recallArgs) (list []*neighbour, more bool, err error) {
	links, err := s.Store.MemoryLinks(ctx, a.ID)
	if err != nil {
		return nil, false, err
	}
	seen := map[string]*neighbour{}
	followed := 0
	for _, l := range links {
		if followed == recallLinks {
			return list, true, nil
		}
		key := l.TargetID
		if key == a.ID {
			key = l.FromID
		}
		n, ok := seen[key]
		if !ok {
			if n, err = s.neighbour(ctx, key); err != nil {
				return nil, false, err
			}
			if n == nil || n.memory != nil && n.memory.Status == "retired" && !a.IncludeRetired {
				n = nil
			} else {
				list = append(list, n)
			}
			seen[key] = n
		}
		if n != nil {
			n.links = append(n.links, l)
			followed++
		}
	}
	return list, false, nil
}

// neighbour is nil for a runbook that isn't for the responder.
func (s *Service) neighbour(ctx context.Context, key string) (*neighbour, error) {
	switch {
	case strings.HasPrefix(key, "mem_"):
		m, err := s.Store.Memory(ctx, key)
		return &neighbour{id: key, title: m.Title, memory: &m}, err
	case strings.HasPrefix(key, "inc_"):
		inc, err := s.Store.Incident(ctx, key)
		return &neighbour{id: key, title: inc.Title}, err
	default:
		book, err := s.Store.Runbook(ctx, key)
		if err != nil || !book.Counts() {
			return nil, err
		}
		return &neighbour{id: key, title: book.Title}, nil
	}
}
