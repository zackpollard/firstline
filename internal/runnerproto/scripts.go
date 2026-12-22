package runnerproto

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/domain"
)

// AddedPrefix starts the name of an argument that Firstline adds, when a tool has one of its
// own that's called the same. A script can't use it, because its arguments are listed together
// with those of other hosts' scripts of the same name.
const AddedPrefix = "firstline_"

type ScriptArg struct {
	Description string   `json:"description" yaml:"description"`
	Values      []string `json:"values,omitempty" yaml:"values"`
	Pattern     string   `json:"pattern,omitempty" yaml:"pattern"`
	Default     *string  `json:"default,omitempty" yaml:"default"`
}

type ScriptDetails struct {
	Description string               `json:"description,omitempty"`
	Args        map[string]ScriptArg `json:"args,omitempty"`
	Revision    string               `json:"revision"`
}

func (d ScriptDetails) Define(t Tool) (Tool, error) {
	if utf8.RuneCountInString(d.Description) > 300 {
		return Tool{}, fmt.Errorf("description exceeds 300 characters")
	}
	inputs := map[string]property{}
	var required []string
	for name, arg := range d.Args {
		if !scriptName.MatchString(name) || strings.TrimSpace(arg.Description) == "" || (len(arg.Values) > 0) == (arg.Pattern != "") || arg.Values != nil && len(arg.Values) == 0 {
			return Tool{}, fmt.Errorf("argument %q needs a name, description and either values or pattern", name)
		}
		if strings.HasPrefix(name, AddedPrefix) {
			return Tool{}, fmt.Errorf("argument %q can't start with %s, which is for the arguments that Firstline adds", name, AddedPrefix)
		}
		p := property{Type: "string", Description: arg.Description, Enum: arg.Values, Default: arg.Default}
		if arg.Pattern != "" {
			if _, err := domain.WholeMatch(arg.Pattern); err != nil {
				return Tool{}, err
			}
			p.Pattern = "^(?:" + arg.Pattern + ")$"
		}
		for _, v := range arg.Values {
			if strings.ContainsRune(v, 0) {
				return Tool{}, fmt.Errorf("invalid value for %s", name)
			}
		}
		if arg.Default == nil {
			required = append(required, name)
		} else if !p.accepts(*arg.Default) {
			return Tool{}, fmt.Errorf("invalid default for %s", name)
		}
		inputs[name] = p
	}
	slices.Sort(required)
	desc := "Run the host owner's script " + strings.TrimPrefix(t.Name, "script_") + " and return combined output."
	if d.Description != "" {
		desc += "\nHost owner's description: " + d.Description
	}
	t = tool(t.Name, t.Class, int(DefaultScriptTimeout.Seconds()), desc, "", inputs, required...)
	t.ScriptRevision = d.Revision
	return t, nil
}

func (p property) accepts(v string) bool {
	if strings.ContainsRune(v, 0) {
		return false
	}
	if len(p.Enum) > 0 {
		return slices.Contains(p.Enum, v)
	}
	matched, err := regexp.MatchString(p.Pattern, v)
	return err == nil && !strings.HasPrefix(v, "-") && matched
}

// Apply defaults before policy sees the arguments and before recording an approval.
func ScriptDefaults(spec domain.ToolSpec, args map[string]any) error {
	var schema struct{ Properties map[string]property }
	if len(spec.Schema) == 0 {
		return nil
	}
	if err := json.Unmarshal(spec.Schema, &schema); err != nil {
		return err
	}
	for name, p := range schema.Properties {
		if _, ok := args[name]; !ok && p.Default != nil {
			args[name] = *p.Default
		}
		if v, ok := args[name].(string); ok && !p.accepts(v) {
			return domain.Invalid(name, "invalid value")
		}
	}
	return nil
}
