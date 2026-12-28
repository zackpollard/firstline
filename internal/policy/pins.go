package policy

import (
	"regexp"
	"regexp/syntax"
	"slices"
	"strings"
	"unicode"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

// alwaysAsk has the tools that wait for a person whatever a rule says, unless it has a pattern for
// each of these arguments.
var alwaysAsk = map[string][]string{
	"run_command":            {"command", "container"},
	"docker_network_connect": {"container", "network"},
	"propose_change":         {"repository", "files"},
}

// AlwaysAsks lists what a rule has to pin before it can allow a tool that otherwise always asks. It's
// empty for any other tool.
func AlwaysAsks(tool string) []string { return alwaysAsk[tool] }

// nonsense is no command and no file. A pattern that matches it doesn't say which ones it means.
const nonsense = "x ';\"\n$(y) && z | `w` > /~*?!#\\"

// Pins reports whether a rule says enough about a call to stand in for the person who would have to
// approve it: exactly these tools, on which hosts, and a pattern for what each acts on. Any broader
// rule only allows what needs nobody.
func Pins(r domain.PolicyRule, t domain.ToolSpec, onHost bool) bool {
	if !slices.Contains(r.Tools, t.Name) || slices.ContainsFunc(r.Tools, func(name string) bool { return strings.ContainsAny(name, `*?[\`) }) || len(r.Classes) > 0 {
		return false
	}
	if onHost && len(r.Runners) == 0 {
		return false
	}
	for _, name := range Pinned(t) {
		pattern, given := r.Args[name]
		if !given || (name == "command" || name == "files") && wholeMatch(pattern, nonsense) {
			return false
		}
	}
	return true
}

// Pinned lists the arguments that say what a call of this tool does.
func Pinned(t domain.ToolSpec) []string {
	if names := alwaysAsk[t.Name]; names != nil {
		return names
	}
	var names []string
	if t.TargetArg != "" {
		names = append(names, t.TargetArg)
	}
	if strings.HasPrefix(t.Name, "kube_") {
		names = append(names, "namespace")
	}
	return names
}

// StandsIn reports whether a rule can let through what otherwise waits for a person: a command, a change,
// or what a host doesn't list. Whether any host asks for the rest now makes no difference, because the
// rule would start to count when one does.
func StandsIn(r domain.PolicyRule) bool {
	if !r.Enabled || r.Effect != domain.EffectAllow && (r.AutonomousEffect == nil || *r.AutonomousEffect != domain.EffectAllow) {
		return false
	}
	return slices.ContainsFunc(r.Tools, func(name string) bool {
		own, builtin := runnerproto.Builtins[name]
		return (alwaysAsk[name] != nil || builtin) && Pins(r, domain.ToolSpec{Name: name, TargetArg: own.TargetArg}, builtin)
	})
}

// joins are the characters that end a command and start another one, or send its output somewhere.
const joins = ";|&`$(){}<>\n\r"

// stray returns a character of a command that can bring in another one, and that the rule's pattern only
// fits by the way: whoever wrote “zpool status .*” didn't mean “zpool status a; reboot”. It's empty if
// there is none.
func stray(pattern, command string) string {
	first := strings.IndexAny(command, joins)
	if first < 0 || spells(pattern, command, joins) {
		return ""
	}
	for _, c := range command {
		if strings.ContainsRune(joins, c) && !spells(pattern, command, string(c)) {
			return string(c)
		}
	}
	return command[first : first+1] // each of them is in the pattern, but not all in one of its alternatives
}

// spells reports whether a pattern still fits a command when its wildcards don't stand for these characters.
func spells(pattern, command, chars string) bool {
	re, err := syntax.Parse(`(?s)\A(?:`+pattern+`)\z`, syntax.Perl)
	if err != nil {
		return false
	}
	narrow(re, []rune(chars))
	narrowed, err := regexp.Compile(re.String())
	return err == nil && narrowed.MatchString(command)
}

// narrow takes characters out of every part of a pattern that stands for many. A class names a character
// if it lists it by itself, as [a-z;] does, or if it's a class of few. What \s stands for isn't named.
func narrow(re *syntax.Regexp, chars []rune) {
	const few = 10
	switch re.Op {
	case syntax.OpAnyChar, syntax.OpAnyCharNotNL:
		re.Rune = without([]rune{0, unicode.MaxRune}, chars)
		re.Op = syntax.OpCharClass
	case syntax.OpCharClass:
		n := 0
		for i := 0; i < len(re.Rune); i += 2 {
			n += int(re.Rune[i+1]-re.Rune[i]) + 1
		}
		space := false
		for i := 0; i < len(re.Rune); i += 2 {
			space = space || re.Rune[i] <= ' ' && ' ' <= re.Rune[i+1]
		}
		re.Rune = without(re.Rune, slices.DeleteFunc(slices.Clone(chars), func(c rune) bool {
			if c == '\n' || c == '\r' {
				return n <= few && !space
			}
			return n <= few || alone(re.Rune, c)
		}))
	}
	for _, sub := range re.Sub {
		narrow(sub, chars)
	}
}

func alone(ranges []rune, c rune) bool {
	for i := 0; i < len(ranges); i += 2 {
		if ranges[i] == c && ranges[i+1] == c {
			return true
		}
	}
	return false
}

// without takes characters out of ranges, which are pairs of a first and a last one.
func without(ranges, chars []rune) []rune {
	for _, c := range chars {
		var left []rune
		for i := 0; i < len(ranges); i += 2 {
			from, to := ranges[i], ranges[i+1]
			if c < from || c > to {
				left = append(left, from, to)
				continue
			}
			if from < c {
				left = append(left, from, c-1)
			}
			if c < to {
				left = append(left, c+1, to)
			}
		}
		ranges = left
	}
	return ranges
}
