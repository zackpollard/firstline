package policy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

// matches reports whether a rule that has this effect is about a call.
func matches(r domain.PolicyRule, effect domain.Effect, req core.PolicyRequest) bool {
	if len(r.Tools) > 0 && !anyGlob(r.Tools, req.Tool.Name) {
		return false
	}
	if len(r.Classes) > 0 && !slices.Contains(r.Classes, req.Tool.Class) {
		return false
	}
	// A rule about runners says nothing about tools that don't use one.
	if len(r.Runners) > 0 && (req.RunnerID == "" || !anyGlob(r.Runners, req.RunnerName)) {
		return false
	}
	if len(r.Components) > 0 && !slices.ContainsFunc(req.Components, func(c domain.Component) bool { return anyGlob(r.Components, c.Slug) }) {
		return false
	}
	for name, pattern := range r.Args {
		value, given := req.Args[name]
		if !given && pattern == "" {
			continue // an empty pattern says that it isn't given
		}
		if files, ok := value.([]string); ok {
			// One file is enough to stop a change. To let it through, a rule has to mean them all.
			fits := func(file string) bool { return wholeMatch(pattern, file) }
			strays := func(file string) bool { return !fits(file) }
			if !slices.ContainsFunc(files, fits) || effect == domain.EffectAllow && slices.ContainsFunc(files, strays) {
				return false
			}
			continue
		}
		if !given || !ruleMatches(req.Tool.Name, name, pattern, text(value)) {
			return false
		}
	}
	return true
}

// ruleMatches lets a rule call a unit nginx. Calls always say nginx.service, so a rule
// that denies the short name would otherwise deny nothing. Only the runner's own tools
// mean a systemd unit by it. A script or a tool server gets the value as it is.
func ruleMatches(tool, name, pattern, value string) bool {
	_, builtin := runnerproto.Builtins[tool]
	short, service := strings.CutSuffix(value, ".service")
	return wholeMatch(pattern, value) ||
		builtin && name == "unit" && service && runnerproto.UnitName(short) == value && wholeMatch(pattern, short)
}

// covers reports whether a standing approval applies: the same tool and runner, the
// same set of arguments, and every value matching all of its pattern.
func covers(g domain.Grant, req core.PolicyRequest) bool {
	runnerID := ""
	if g.RunnerID != nil {
		runnerID = *g.RunnerID
	}
	if g.IncidentID != req.Incident.ID || g.Tool != req.Tool.Name || runnerID != req.RunnerID || len(g.Args) != len(req.Args) {
		return false
	}
	for name, value := range req.Args {
		pattern, ok := g.Args[name]
		if !ok || !wholeMatch(pattern, text(value)) {
			return false
		}
	}
	return true
}

func anyGlob(globs []string, value string) bool {
	return slices.ContainsFunc(globs, func(g string) bool { return domain.Glob(g, value) })
}

func wholeMatch(pattern, value string) bool {
	re, err := domain.WholeMatch(pattern)
	return err == nil && re.MatchString(value)
}

// text is what patterns are matched against: a string as it is, anything else as
// compact JSON with sorted keys.
func text(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return fmt.Sprint(v)
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// SameTarget compares a recorded call with the target of a new one.
func SameTarget(raw json.RawMessage, req core.PolicyRequest) (bool, error) {
	var args map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&args); err != nil {
		return false, fmt.Errorf("recorded arguments: %w", err)
	}
	if strings.HasPrefix(req.Tool.Name, "kube_") && req.RunnerID != "" {
		if text(args["namespace"]) != text(req.Args["namespace"]) || text(args["kind"]) != text(req.Args["kind"]) {
			return false, nil
		}
	}
	if req.Tool.Name == "run_command" && text(args["container"]) != text(req.Args["container"]) {
		return false, nil
	}
	value, given := args[req.Tool.TargetArg]
	if !given {
		return req.Target == "", nil
	}
	return limitTarget(req, text(value)) == limitTarget(req, req.Target), nil
}

// limitTarget is what a limit counts by. A deleted pod comes back under another name, so
// pods count by the workload that replaces them.
func limitTarget(req core.PolicyRequest, target string) string {
	if req.Tool.Name == "run_command" {
		return domain.Script(target)
	}
	if req.Tool.Name == domain.ReadWebPage {
		return domain.PageForRules(target)
	}
	if req.Tool.Name == "kube_delete_pod" && req.RunnerID != "" {
		return podWorkload(target)
	}
	return target
}

// A StatefulSet adds an ordinal. Other controllers add a five-character
// random suffix, sometimes after a Deployment's ReplicaSet hash.
var podSuffix = regexp.MustCompile(`-(?:[0-9]+|(?:[bcdfghjklmnpqrstvwxz0-9]{8,10}-)?[bcdfghjklmnpqrstvwxz2456789]{5})$`)

func podWorkload(name string) string {
	workload := podSuffix.ReplaceAllString(name, "")
	// A name at the limit was cut to make room for the suffix, often with its dash.
	if workload == name && len(name) == 63 {
		return name[:58]
	}
	return workload
}
