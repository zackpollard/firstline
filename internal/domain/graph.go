package domain

// Upstream returns everything id depends on, directly or not, nearest first.
// deps maps a component to what it directly needs.
func Upstream(deps map[string][]string, id string) []string {
	var out []string
	seen := map[string]bool{id: true}
	queue := []string{id}
	for len(queue) > 0 {
		next := queue[0]
		queue = queue[1:]
		for _, up := range deps[next] {
			if !seen[up] {
				seen[up] = true
				out = append(out, up)
				queue = append(queue, up)
			}
		}
	}
	return out
}

// DependsOnItself reports whether following id's dependencies leads back to it.
func DependsOnItself(deps map[string][]string, id string) bool {
	seen := map[string]bool{}
	queue := append([]string{}, deps[id]...)
	for len(queue) > 0 {
		next := queue[0]
		queue = queue[1:]
		if next == id {
			return true
		}
		if !seen[next] {
			seen[next] = true
			queue = append(queue, deps[next]...)
		}
	}
	return false
}
