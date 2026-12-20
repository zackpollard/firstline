package correlate

import (
	"cmp"
	"slices"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

type graph struct {
	components map[string]domain.Component
	deps       map[string][]string
	ancestors  map[string]map[string]bool
}

func newGraph(components []domain.Component) graph {
	g := graph{make(map[string]domain.Component), make(map[string][]string), make(map[string]map[string]bool)}
	for _, c := range components {
		g.components[c.ID] = c
		g.deps[c.ID] = c.DependsOn
	}
	return g
}

func (g graph) upstream(id string) map[string]bool {
	if seen, ok := g.ancestors[id]; ok {
		return seen
	}
	seen := make(map[string]bool)
	for _, up := range domain.Upstream(g.deps, id) {
		seen[up] = true
	}
	g.ancestors[id] = seen
	return seen
}

func (g graph) related(a, b string) bool {
	for up := range g.upstream(a) {
		if g.upstream(b)[up] {
			return true
		}
	}
	return false
}

func componentID(c domain.Check) string {
	if c.ComponentID == nil {
		return ""
	}
	return *c.ComponentID
}

type dueCheck struct {
	check domain.Check
	at    time.Time
}

// Pick the earliest ready check. Members of a cycle have equal precedence,
// but all of them still precede their downstream services.
func (g graph) order(due []dueCheck) []domain.Check {
	slices.SortFunc(due, func(a, b dueCheck) int {
		return cmp.Or(a.at.Compare(b.at), cmp.Compare(a.check.Name, b.check.Name), cmp.Compare(a.check.ID, b.check.ID))
	})
	remaining := make(map[string]int)
	for _, d := range due {
		remaining[componentID(d.check)]++
	}
	ordered := make([]domain.Check, 0, len(due))
	for len(due) > 0 {
		for i, d := range due {
			id := componentID(d.check)
			if g.blocked(id, remaining) {
				continue
			}
			ordered = append(ordered, d.check)
			remaining[id]--
			if i == 0 {
				due = due[1:]
			} else {
				due = slices.Delete(due, i, i+1)
			}
			break
		}
	}
	return ordered
}

func (g graph) blocked(id string, remaining map[string]int) bool {
	for up := range g.upstream(id) {
		if remaining[up] > 0 && !g.upstream(up)[id] {
			return true
		}
	}
	return false
}
