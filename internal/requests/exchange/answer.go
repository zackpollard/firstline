package exchange

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/zackpollard/firstline/internal/redact"
)

// Most is how many items may come back for each field.
func (a Answer) Most() int {
	if a.Limit > 0 {
		return a.Limit
	}
	return 20
}

// Clean decoded strings as well as the resulting JSON. Quoting a string again
// can otherwise disguise an already escaped credential.
func (a Answer) clean(value any, exact redact.Exact) any {
	switch v := value.(type) {
	case string:
		return exact.Mask(v)
	case []any:
		items := make([]any, min(a.Most(), len(v)))
		for i := range items {
			items[i] = a.clean(v[i], exact)
		}
		return items
	case map[string]any:
		fields := make(map[string]any, len(v))
		for k, x := range v {
			fields[exact.Mask(k)] = a.clean(x, exact)
		}
		return fields
	}
	return value
}

// Read gives what may be seen of the body of an answer, and the names of the fields it doesn't have.
func (a Answer) Read(body string, exact redact.Exact) (string, []string) {
	switch {
	case a.Text:
		text := redact.StoredText(exact.Mask(body))
		if exact.Contains(text) {
			return dropped, nil
		}
		if len(text) > 4096 {
			text = strings.ToValidUTF8(text[:4096], "")
		}
		return text, nil
	case len(a.Fields) > 0:
		return a.pick(body, exact)
	}
	return "", nil
}

func (a Answer) pick(body string, exact redact.Exact) (string, []string) {
	var root any
	d := json.NewDecoder(strings.NewReader(body))
	d.UseNumber()
	if !json.Valid([]byte(body)) || d.Decode(&root) != nil {
		return "The answer wasn't valid JSON.", nil
	}
	missing := []string{}
	result := map[string]any{}
	for _, field := range a.Fields {
		items := matches(nil, root, strings.Split(field.Path, "."), a.Most())
		if len(items) == 0 {
			missing = append(missing, field.Name)
		} else if strings.Contains("."+field.Path+".", ".*.") {
			result[field.Name] = a.clean(items, exact)
		} else {
			result[field.Name] = a.clean(items[0], exact)
		}
	}
	b, _ := json.Marshal(result)
	return string(b) + "\nOther fields left out.", missing
}

// matches adds what a path leads to, up to a limit. Only whole matches count towards it, because
// an item may lack the rest of the path.
func matches(found []any, value any, path []string, limit int) []any {
	if len(path) == 0 {
		return append(found, value)
	}
	switch v := value.(type) {
	case map[string]any:
		if x, ok := v[path[0]]; ok && path[0] != "*" {
			return matches(found, x, path[1:], limit)
		}
	case []any:
		if path[0] != "*" {
			if i, err := strconv.Atoi(path[0]); err == nil && i >= 0 && i < len(v) {
				return matches(found, v[i], path[1:], limit)
			}
			return found
		}
		for _, x := range v {
			if len(found) >= limit {
				break
			}
			found = matches(found, x, path[1:], limit)
		}
	}
	return found
}
