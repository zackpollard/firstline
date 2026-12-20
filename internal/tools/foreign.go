package tools

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/redact"
)

// A schema from a connected server is text somebody else wrote, and a model reads it. Its
// structure is kept, and names and values only when they look like names and values. The
// rest goes into the description, which is marked as data.
var (
	plainName  = regexp.MustCompile(`^[A-Za-z0-9_.$-]{1,64}$`)
	plainValue = regexp.MustCompile(`^[A-Za-z0-9_.:/@+-]{0,64}$`)
	localRef   = regexp.MustCompile(`^#[A-Za-z0-9_./$-]{0,200}$`)

	schemaTypes   = []string{"string", "number", "integer", "boolean", "object", "array", "null"}
	schemaNumbers = []string{
		"minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum", "multipleOf",
		"minLength", "maxLength", "minItems", "maxItems", "minProperties", "maxProperties",
	}
	schemaParts = []string{"items", "prefixItems", "additionalProperties", "contains", "anyOf", "allOf", "oneOf", "not", "if", "then", "else"}
	schemaMaps  = []string{"properties", "$defs", "definitions"}
)

// markForeign rewrites a schema that came from outside so it can be shown to a model.
func markForeign(node any, source string) any {
	if list, ok := node.([]any); ok {
		out := make([]any, len(list))
		for i, v := range list {
			out[i] = markForeign(v, source)
		}
		return out
	}
	schema, ok := node.(map[string]any)
	if !ok {
		return node == true // a schema that isn't an object is true or false
	}
	out := make(map[string]any, len(schema))
	var said []string
	if text, ok := schema["description"].(string); ok {
		said = append(said, visibleLines(text))
	}
	for _, keyword := range []string{"enum", "const", "pattern", "format"} {
		v, given := schema[keyword]
		if !given {
			continue
		}
		if keyword != "pattern" && isPlainValue(v) {
			out[keyword] = v
			continue
		}
		if raw, err := canonical(v); err == nil {
			said = append(said, keyword+": "+visible(string(raw)))
		}
	}
	if len(said) > 0 {
		out["description"] = redact.Untrusted(source, strings.Join(said, "\n"))
	}
	for key, v := range schema {
		switch {
		case key == "type" && isType(v), slices.Contains(schemaNumbers, key) && isNumber(v):
			out[key] = v
		case key == "uniqueItems":
			out[key] = v == true
		case key == "$ref":
			if ref, ok := v.(string); ok && localRef.MatchString(ref) {
				out[key] = v
			}
		case key == "required":
			out[key] = plainNames(v)
		case slices.Contains(schemaParts, key):
			out[key] = markForeign(v, source)
		case slices.Contains(schemaMaps, key):
			out[key] = markForeignMap(v, source)
		}
	}
	return out
}

func markForeignMap(v any, source string) map[string]any {
	named, _ := v.(map[string]any)
	kept := make(map[string]any, len(named))
	for name, sub := range named {
		if plainName.MatchString(name) {
			kept[name] = markForeign(sub, source)
		}
	}
	return kept
}

func isPlainValue(v any) bool {
	switch v := v.(type) {
	case string:
		return plainValue.MatchString(v)
	case []any:
		return !slices.ContainsFunc(v, func(item any) bool { return !isPlainValue(item) })
	case map[string]any:
		return false
	default:
		return true // a number, true, false or null
	}
}

func isType(v any) bool {
	if list, ok := v.([]any); ok {
		return !slices.ContainsFunc(list, func(item any) bool { return !isType(item) })
	}
	name, ok := v.(string)
	return ok && slices.Contains(schemaTypes, name)
}

func isNumber(v any) bool {
	_, ok := v.(json.Number)
	return ok
}

func plainNames(v any) []any {
	list, _ := v.([]any)
	names := []any{}
	for _, item := range list {
		if name, ok := item.(string); ok && plainName.MatchString(name) {
			names = append(names, name)
		}
	}
	return names
}
