package tools

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"golang.org/x/text/language"
	"golang.org/x/text/message"

	"github.com/zackpollard/firstline/internal/domain"
)

// schemaURL is the made-up address a schema is compiled under. Relative references
// resolve against it, and then fail to load like any other.
const schemaURL = "https://firstline.invalid/tool"

var errNoLoading = errors.New("a tool's schema can't refer to other documents")

// noLoader stops a schema from reading files or URLs through $ref.
type noLoader struct{}

func (noLoader) Load(string) (any, error) { return nil, errNoLoading }

func compileSchema(raw json.RawMessage) (*jsonschema.Schema, error) {
	doc, err := schemaObject(raw)
	if err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	c.UseLoader(noLoader{})
	if err := c.AddResource(schemaURL, doc); err != nil {
		return nil, fmt.Errorf("tool schema: %w", err)
	}
	schema, err := c.Compile(schemaURL)
	if err != nil {
		return nil, fmt.Errorf("tool schema: %w", err)
	}
	return schema, nil
}

// checkArgs validates a tool's own arguments against its schema.
func checkArgs(spec domain.ToolSpec, args map[string]any) error {
	object, err := schemaObject(spec.Schema)
	if err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(args)) {
		if !declares(object, name) {
			return domain.Invalid("arguments", "%s isn't an argument of %s", quoted(name), spec.Name)
		}
	}
	// With references, a few lines can ask for more checks than would ever finish. The
	// server they came from has to check its own arguments anyway.
	if isExternal(spec.Name) && refers(object) {
		return nil
	}
	schema, err := compileSchema(spec.Schema)
	if err != nil {
		return err
	}
	var invalid *jsonschema.ValidationError
	if err := schema.Validate(args); errors.As(err, &invalid) {
		return domain.Invalid("arguments", "%s", strings.Join(problems(invalid, isExternal(spec.Name), nil), "; "))
	} else if err != nil {
		return err
	}
	return nil
}

// refers reports whether a schema has references in it.
func refers(node any) bool {
	switch node := node.(type) {
	case []any:
		return slices.ContainsFunc(node, refers)
	case map[string]any:
		for key, v := range node {
			if key == "$ref" || key == "$dynamicRef" || key == "$recursiveRef" || refers(v) {
				return true
			}
		}
	}
	return false
}

// declares reports whether a schema knows an argument. Extra ones pass only when the
// schema says so, where JSON Schema itself would let anything through by default.
func declares(schema map[string]any, name string) bool {
	if _, ok := properties(schema)[name]; ok {
		return true
	}
	extra, said := schema["additionalProperties"]
	return said && extra != false
}

// problems lists what's wrong, deepest first, as "container: got number, want string".
// The model reads this as Firstline's own words, so for a schema from outside it names
// only the keyword that failed, and never repeats the schema.
func problems(e *jsonschema.ValidationError, foreign bool, found []string) []string {
	const most = 5
	if len(found) >= most {
		return found
	}
	for _, cause := range e.Causes {
		found = problems(cause, foreign, found)
	}
	if len(e.Causes) > 0 {
		return found
	}
	where := ""
	if len(e.InstanceLocation) > 0 {
		where = visible(strings.Join(e.InstanceLocation, ".")) + ": "
	}
	what := "breaks the rule “" + strings.Join(e.ErrorKind.KeywordPath(), "/") + "” of the tool's schema"
	if !foreign {
		what = short(visible(e.ErrorKind.LocalizedString(message.NewPrinter(language.English))), 200)
	}
	return append(found, where+what)
}

// schemaObject reads a tool's schema. A tool without one takes no arguments.
func schemaObject(raw json.RawMessage) (map[string]any, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return map[string]any{"type": "object"}, nil
	}
	var object map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&object); err != nil {
		return nil, fmt.Errorf("tool schema: %w", err)
	}
	return object, nil
}

func properties(schema map[string]any) map[string]any {
	props, _ := schema["properties"].(map[string]any)
	return props
}

// extraArg is an argument the registry adds to a tool.
type extraArg struct {
	name     string
	required bool
	schema   map[string]any
}

// withExtras returns the schema a model is shown: the tool's own, plus added arguments.
func withExtras(object map[string]any, extras []extraArg) (json.RawMessage, error) {
	props := maps.Clone(properties(object))
	if props == nil {
		props = map[string]any{}
	}
	required, _ := object["required"].([]any)
	required = slices.Clone(required)
	for _, x := range extras {
		props[x.name] = x.schema
		if x.required {
			required = append(required, x.name)
		}
	}
	object["type"], object["properties"] = "object", props
	if len(required) > 0 {
		object["required"] = required
	}
	// Model providers refuse a tool list with the first three at the top of any schema, and
	// the rest may not allow for the added arguments. Calls are still checked against the
	// whole schema.
	for _, keyword := range []string{"allOf", "anyOf", "oneOf", "$schema", "maxProperties", "propertyNames"} {
		delete(object, keyword)
	}
	return canonical(object)
}
