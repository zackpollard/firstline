package words

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/policy"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

// Rule says what a rule lets the responder do by itself. It's made from the rule alone, because
// that's what somebody approves. Whoever suggested it may have described it in another way.
func Rule(r domain.PolicyRule) string {
	var does []string
	onHost := false
	for _, tool := range r.Tools {
		_, builtin := runnerproto.Builtins[tool]
		onHost = onHost || builtin || strings.HasPrefix(tool, "script_")
		what := ruleFor(tool, r.Args)
		if len(does) > 0 {
			what = Lower(what)
		}
		does = append(does, what)
	}
	text := strings.Join(does, ", or ")
	if onHost {
		if len(does) > 1 {
			text += ","
		}
		if len(r.Runners) == 0 || slices.Contains(r.Runners, "*") {
			text += " on any host"
		} else {
			text += " on " + either(r.Runners)
		}
	}
	if len(r.Components) > 0 {
		text += ", when it's about " + either(r.Components)
	}
	if n := r.MaxPerIncident; n != nil {
		if *n == 1 {
			text += ", once per incident"
		} else {
			text += ", up to " + strconv.Itoa(*n) + " times per incident"
		}
		if !slices.ContainsFunc(r.Tools, func(tool string) bool { return policy.AlwaysAsks(tool) != nil }) && !oneTarget(r, onHost) {
			text += " for each of them"
		}
	}
	return domain.Visible(redact.Secrets(text + ", without asking"))
}

// oneTarget reports whether a rule is about a single thing. A limit counts for each thing by itself.
func oneTarget(r domain.PolicyRule, onHost bool) bool {
	if len(r.Tools) != 1 || onHost && (len(r.Runners) != 1 || strings.ContainsAny(r.Runners[0], `*?[\`)) {
		return false
	}
	tool := runnerproto.Builtins[r.Tools[0]]
	var by []string
	if tool.TargetArg != "" {
		by = append(by, tool.TargetArg)
	}
	if strings.HasPrefix(tool.Name, "kube_") {
		by = append(by, "namespace") // policy.SameTarget tells these apart too
		if tool.Takes("kind") {
			by = append(by, "kind")
		}
	}
	return !slices.ContainsFunc(by, func(name string) bool {
		values, fixed := policy.Fixed(r.Args[name])
		return !fixed || len(values) != 1
	})
}

func ruleFor(tool string, args map[string]string) string {
	left := maps.Clone(args)
	take := func(name string) string {
		pattern, given := left[name]
		delete(left, name)
		if !given {
			return "anything"
		}
		return Pattern(pattern)
	}
	label := labels["toolAsk"][tool]
	var text string
	switch {
	case tool == "run_command":
		text = "Run " + take("command")
		if inside, given := left["container"]; given {
			delete(left, "container")
			if inside != "" {
				text += " inside " + Pattern(inside)
			}
		} else {
			text += ", also inside containers"
		}
	case tool == "propose_change":
		text = "Change " + take("files") + " in " + take("repository") + " and merge that"
	case label != "":
		on := runnerproto.Builtins[tool].TargetArg
		if on == "" && strings.HasPrefix(tool, "repo_") {
			on = "repository"
		}
		if strings.Contains(label, "{}") {
			label = strings.ReplaceAll(label, "{}", take(on))
		}
		if strings.Contains(label, "{network}") {
			label = strings.ReplaceAll(label, "{network}", take("network"))
		}
		text = label
	case strings.HasPrefix(tool, "script_"):
		text = "Run the script " + strings.TrimPrefix(tool, "script_")
	default:
		name, through := spelled(domain.ToolCall{Tool: tool})
		text = Upper(name) + through
	}
	for i, name := range slices.Sorted(maps.Keys(left)) {
		joint := " with "
		if i > 0 {
			joint = " and "
		}
		if left[name] == "" {
			text += joint + "no " + name
		} else {
			text += joint + name + " " + Pattern(left[name])
		}
	}
	return text
}

// Pattern is what an argument may be. A blank in it shows as three dots, and what a person wrote as an
// expression of their own stays one.
func Pattern(pattern string) string {
	values, ok := policy.Templates(pattern)
	if !ok {
		if pattern == ".*" {
			return "anything"
		}
		return "anything that fits “" + pattern + "”"
	}
	for i, v := range values {
		for _, b := range policy.Blanks {
			v = strings.ReplaceAll(v, b.Name, "…")
		}
		if strings.ContainsAny(v, " /…,") {
			v = "“" + v + "”"
		}
		values[i] = v
	}
	return either(values)
}

func either(list []string) string {
	if len(list) < 2 {
		return strings.Join(list, "")
	}
	return strings.Join(list[:len(list)-1], ", ") + " or " + list[len(list)-1]
}
