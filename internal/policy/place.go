package policy

import (
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

// overlap is how many of the calls that one rule means another one means too.
type overlap int

const (
	none overlap = iota // provably no call in common
	some                // or it can't be told
	all                 // provably every call
)

// Subject is a tool that a suggested rule names.
type Subject struct {
	Spec   domain.ToolSpec
	OnHost bool
	// Asks is set when a person has to approve some calls of it that no rule asks about.
	Asks bool
}

type Problem string

const (
	Denied  Problem = "denied"  // a rule denies all that it would allow
	Covered Problem = "covered" // a rule allows all of it already
	Apart   Problem = "apart"   // no single place is right for all of its tools
)

// Spot is where a rule goes in the list.
type Spot struct {
	Position int                 // its index in the whole list
	Changes  []domain.PolicyRule // whose answer it changes, for exactly its calls: one for each tool at most, and it goes directly above the first
	Stays    []domain.PolicyRule // the rules that mean a part of its calls, and go on deciding first
	Problem  Problem
	By       *domain.PolicyRule // the rule that is the problem
}

// Place finds where a rule that allows something has to go to change nothing else.
//
// Every rule that means only a part of its calls stays above it. The first one that takes all that's
// left of them is the one whose answer it changes: no rule further down ever saw such a call. That's
// why it can go directly above that one, and why a rule that denies ends the search. With several
// tools that can be another rule for each. Whether one
// pattern contains another isn't guessed, so a rule that might mean only a part counts as one that does.
func Place(s domain.PolicyRule, subjects []Subject, rules []domain.PolicyRule) Spot {
	var found *Spot
	var stays, changes []int
	same := true
	for _, t := range subjects {
		spot, above := placeTool(s, t, rules)
		stays = append(stays, above...)
		if spot.Problem == "" && spot.Position < len(rules) {
			changes = append(changes, spot.Position)
		}
		switch {
		case spot.Problem == Denied:
			return spot
		case found == nil:
			found = &spot
		default:
			same = same && spot.Problem == found.Problem
			if spot.Position < found.Position {
				found = &spot
			}
		}
	}
	if found == nil {
		return Spot{Problem: Apart}
	}
	if !same || found.Problem == "" && slices.ContainsFunc(stays, func(i int) bool { return i >= found.Position }) {
		return Spot{Problem: Apart}
	}
	found.Stays, found.Changes = pickRules(rules, stays), pickRules(rules, changes)
	return *found
}

func pickRules(rules []domain.PolicyRule, at []int) (picked []domain.PolicyRule) {
	slices.Sort(at)
	for _, i := range slices.Compact(at) {
		picked = append(picked, rules[i])
	}
	return picked
}

func placeTool(s domain.PolicyRule, t Subject, rules []domain.PolicyRule) (spot Spot, stays []int) {
	for i := range rules {
		r := &rules[i]
		if !r.Enabled {
			continue
		}
		if r.Validate() != nil {
			return Spot{Position: i, Problem: Denied, By: r}, stays // it denies all that reaches it
		}
		shared := compare(*r, s, t)
		if shared == none {
			continue
		}
		if shared == some {
			stays = append(stays, i)
			continue
		}
		switch may := func(e domain.Effect) bool {
			return r.Effect == e || r.AutonomousEffect != nil && *r.AutonomousEffect == e
		}; {
		case may(domain.EffectDeny):
			return Spot{Position: i, Problem: Denied, By: r}, stays
		case may(domain.EffectAsk), r.MaxPerIncident != nil && !twin(*r, s, t), (t.Asks || alwaysAsk[t.Spec.Name] != nil) && !Pins(*r, t.Spec, t.OnHost), strays(*r, s, t):
			return Spot{Position: i}, stays
		}
		return Spot{Position: i, Problem: Covered, By: r}, stays
	}
	return Spot{Position: len(rules)}, stays
}

// twin reports whether r allows exactly the calls that s does, and as often. Then s adds nothing.
func twin(r, s domain.PolicyRule, t Subject) bool {
	return s.MaxPerIncident != nil && *s.MaxPerIncident <= *r.MaxPerIncident && len(r.Tools) > 0 && compare(s, r, t) == all
}

// strays reports whether r still asks for a command that s spells out.
func strays(r, s domain.PolicyRule, t Subject) bool {
	values, _ := Templates(s.Args["command"])
	return t.Spec.Name == "run_command" && slices.ContainsFunc(values, func(v string) bool { return stray(r.Args["command"], anyBlank.ReplaceAllString(v, "x")) != "" })
}

// compare says how many of the calls of a tool that s means r means too.
func compare(r, s domain.PolicyRule, t Subject) overlap {
	if len(r.Tools) > 0 && !anyGlob(r.Tools, t.Spec.Name) {
		return none
	}
	classes := s.Classes
	if len(classes) == 0 {
		classes = []domain.ToolClass{t.Spec.Class}
		if _, builtin := runnerproto.Builtins[t.Spec.Name]; !builtin && alwaysAsk[t.Spec.Name] == nil {
			classes = allClasses // whoever defines the tool can change it, and a script can differ by host
		}
	}
	shared := all
	if len(r.Classes) > 0 {
		shared = share(classes, func(c domain.ToolClass) bool { return slices.Contains(r.Classes, c) })
	}
	if len(r.Runners) > 0 {
		if !t.OnHost {
			return none
		}
		shared = min(shared, compareHosts(r.Runners, s.Runners))
	}
	if len(r.Components) > 0 && !slices.Equal(r.Components, s.Components) {
		shared = min(shared, some)
	}
	for name, pattern := range r.Args {
		if shared == none {
			break
		}
		shared = min(shared, compareArg(t.Spec.Name, name, pattern, s))
	}
	return shared
}

var allClasses = []domain.ToolClass{domain.ClassRead, domain.ClassOperate, domain.ClassWrite, domain.ClassDangerous}

// share is all when every value fits, and none when none does.
func share[T any](values []T, fits func(T) bool) overlap {
	n := 0
	for _, v := range values {
		if fits(v) {
			n++
		}
	}
	switch n {
	case 0:
		return none
	case len(values):
		return all
	}
	return some
}

func compareHosts(r, s []string) overlap {
	if slices.Contains(r, "*") {
		return all
	}
	if len(s) == 0 || slices.ContainsFunc(s, func(name string) bool { return strings.ContainsAny(name, `*?[\`) }) {
		return some
	}
	return share(s, func(name string) bool { return anyGlob(r, name) })
}

func compareArg(tool, name, r string, s domain.PolicyRule) overlap {
	pattern, given := s.Args[name]
	switch {
	case !given:
		return some
	case pattern == r:
		return all
	case pattern == "":
		if ruleMatches(tool, name, r, "") {
			return some // it can be given and empty
		}
		return none // every other pattern needs a value
	}
	fits := func(p, value string) bool { return ruleMatches(tool, name, p, value) }
	if values, ok := Fixed(pattern); ok {
		return share(spellings(tool, name, values), func(v string) bool { return fits(r, v) })
	}
	if values, ok := Fixed(r); ok && share(spellings(tool, name, values), func(v string) bool { return fits(pattern, v) }) == none {
		return none
	}
	if _, ok := Templates(pattern); ok && r == ".*" {
		return all
	}
	return some
}

// spellings are the values that calls have for these. A unit always has its full name there.
func spellings(tool, name string, values []string) []string {
	if _, builtin := runnerproto.Builtins[tool]; !builtin || name != "unit" {
		return values
	}
	var out []string
	for _, v := range values {
		if tool == "journal" && (v == "kernel" || v == "boots") {
			out = append(out, v)
		}
		out = append(out, runnerproto.UnitName(v))
	}
	return out
}
