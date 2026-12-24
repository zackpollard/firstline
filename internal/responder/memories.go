package responder

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/store"
)

const (
	briefMemoryCount = 12
	memoryBudget     = 8 << 10
	memoryWait       = 5 * time.Second
	memoryHead       = "## What Firstline remembers\n"
	memoryNotice     = "Memories left out: %d. Bodies left out: %d. Search with `recall`, or give it an ID for the whole of one.\n"
)

// briefMemories writes the brief's section about memories and says which ones it shows. A
// run can start without them, so this happens before the transaction that claims it, where
// a failed query would undo the claim.
func (s *Service) briefMemories(ctx context.Context, inc domain.Incident) (string, []string) {
	ctx, cancel := context.WithTimeout(ctx, memoryWait)
	defer cancel()
	text, ids, err := s.memoriesFor(ctx, inc)
	if err != nil {
		s.d.Log.Error("the responder starts without its memories", "incident", inc.Number, "error", err)
		return memoryHead + "They couldn't be read just now. Try `recall`.", nil
	}
	return text, ids
}

// countMemories records which memories a brief showed, once the brief is saved.
func (s *Service) countMemories(ctx context.Context, ids []string) {
	ctx, cancel := context.WithTimeout(ctx, memoryWait)
	defer cancel()
	if err := s.d.Store.UseMemories(ctx, ids); err != nil {
		s.d.Log.Warn("can't record which memories a brief showed", "error", err)
	}
}

// memoriesFor finds memories about the affected components, what those depend on, and
// similar incidents.
func (s *Service) memoriesFor(ctx context.Context, inc domain.Incident) (string, []string, error) {
	b := briefing{inc: inc}
	if err := s.gather(ctx, &b); err != nil {
		return "", nil, err
	}
	var slugs []string
	seen := map[string]bool{}
	var visit func(string)
	visit = func(id string) {
		c, ok := b.components[id]
		if !ok || seen[id] {
			return
		}
		seen[id] = true
		slugs = append(slugs, c.Slug)
		for _, dep := range c.DependsOn {
			visit(dep)
		}
	}
	for _, ic := range b.inc.Components {
		visit(ic.ComponentID)
	}
	list, total, err := s.d.Store.MemoriesFor(ctx, slugs, b.past, briefMemoryCount)
	if err != nil || len(list) == 0 {
		return "", nil, err
	}
	from := make([]string, 0, len(list))
	for _, m := range list {
		if m.IncidentID != nil {
			from = append(from, *m.IncidentID)
		}
	}
	practice, err := s.d.Store.PracticeRuns(ctx, from...)
	if err != nil {
		return "", nil, err
	}
	text, ids := memorySection(list, int(total), practice)
	return text, ids, nil
}

// memorySection labels what came from one of the practice runs, because its cause was staged.
func memorySection(list []domain.Memory, total int, practice store.Practice) (string, []string) {
	var ids, titles, bodies []string
	render := func() string {
		return redact.Untrusted("memories", strings.Join(titles, "\n")+"\n"+strings.Join(bodies, "\n"))
	}
	// The notice always has its room. Otherwise one more note that has to wait could cost a
	// confirmed body its place, because that's what makes the notice appear.
	room := memoryBudget - len(memoryHead) - len(fmt.Sprintf(memoryNotice, math.MaxInt32, math.MaxInt32))
	confirmed := slices.IndexFunc(list, func(m domain.Memory) bool { return m.Status != "confirmed" })
	if confirmed < 0 {
		confirmed = len(list)
	}
	// What people confirmed gets its room first, bodies too, so long notes from runs can't take it.
	for _, group := range [][]domain.Memory{list[:confirmed], list[confirmed:]} {
		shown := 0
		for _, m := range group {
			// Joining the lines of a title can complete the start of a private key, and masking
			// that later would hide everything below it.
			title := redact.Secrets(oneLine(m.Title))
			status := m.Status
			if m.IncidentID != nil && practice.At(*m.IncidentID, m.WrittenAt) {
				status += ", from a practice run"
			}
			titles = append(titles, fmt.Sprintf("- %s (%s, %s, by %s %s, %s): %s", m.ID, m.Kind, status, m.Author.Kind, short(m.AuthorName, nameLimit), m.WrittenAt.UTC().Format("2 Jan 2006"), title))
			if len(render()) > room {
				titles = titles[:len(titles)-1]
				break
			}
			ids = append(ids, m.ID)
			shown++
		}
		for _, m := range group[:shown] {
			// Indented, so no line of it can pass for another memory's label.
			body := strings.FieldsFunc(m.Body, func(r rune) bool { return strings.ContainsRune("\n\r\v\f\u0085\u2028\u2029", r) })
			bodies = append(bodies, m.ID+":\n  "+strings.Join(body, "\n  "))
			if len(render()) > room {
				bodies = bodies[:len(bodies)-1]
			}
		}
	}
	head := memoryHead
	if left, missing := max(0, total-len(titles)), len(titles)-len(bodies); left+missing > 0 {
		head += fmt.Sprintf(memoryNotice, left, missing)
	}
	return head + render(), ids
}
