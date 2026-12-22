package tools

import (
	"context"
	"encoding/json"
	"errors"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

// prepared is a call whose arguments have been checked, before anyone decided on it.
type prepared struct {
	callID  string // empty until it's recorded
	history string
	draft   *draft
	tool    tool
	own     map[string]any  // the arguments the tool defines itself
	spec    domain.ToolSpec // as the chosen runner defines it
	runner  *domain.Runner
	// args are the tool's own arguments in their one canonical form. These bytes are
	// stored, approved, matched, signed and run; nothing is encoded twice.
	args   json.RawMessage
	texts  map[string]any
	target string
	reason string
	// incidentID is empty when the caller named none.
	incidentID string
}

func (p prepared) runnerID() string {
	if p.runner == nil {
		return ""
	}
	return p.runner.ID
}

func (p prepared) runnerName() string {
	if p.runner == nil {
		return ""
	}
	return p.runner.Name
}

// prepare finds the tool, takes out the arguments the registry added, and validates the rest.
func (s *Service) prepare(ctx context.Context, caller core.ToolCaller, name string, raw json.RawMessage) (prepared, error) {
	if name == "record_change" && !canRecordChange(caller) {
		return prepared{}, noSuchTool(name) // “Forbidden” would tell a run that it's over
	}
	args, err := parseArgs(raw)
	if err != nil {
		return prepared{}, err
	}
	t, err := s.find(ctx, name)
	if err != nil {
		return prepared{}, err
	}
	own, err := t.ownArgs()
	if err != nil {
		return prepared{}, err
	}
	p := prepared{tool: t, own: own, spec: t.spec}
	if len(t.runners) > 0 {
		if err := p.chooseRunner(args, extraName(own, argRunner)); err != nil {
			return prepared{}, err
		}
	}
	// The listing asks for a reason when any runner's version of the tool acts, so one
	// is accepted here even if the chosen runner's version only reads.
	if t.spec.Class.Acts() {
		if p.reason, err = takeReason(args, extraName(own, argReason), name); err != nil {
			return prepared{}, err
		}
	}
	if p.incidentID, err = s.takeIncident(ctx, caller, args, extraName(own, argIncident)); err != nil {
		return prepared{}, err
	}
	if p.runner != nil {
		normalizeTarget(p.spec.Name, args)
	}
	if t.repository {
		nameRepository(own, args)
	}
	if strings.HasPrefix(name, scriptPrefix) {
		if err := runnerproto.ScriptDefaults(p.spec, args); err != nil {
			return prepared{}, err
		}
	}
	override := false
	if (name == "docker_restart" || name == "docker_stop") && caller.Actor.Kind == domain.ActorUser && args["duringDeployment"] == true {
		override = true
		delete(args, "duringDeployment")
	}
	if name == "run_command" && args["secrets"] != nil && !p.spec.CommandSecrets {
		return prepared{}, domain.Invalid("secrets", runnerproto.SecretTransport)
	}
	if err := checkArgs(p.spec, args); err != nil {
		return prepared{}, err
	}
	if override {
		args["duringDeployment"] = true
	}
	switch name {
	case "recall", "remember", "update_my_runbook", "update_memory", "record_change":
		maskTexts(args)
	}
	if n := t.request; n != nil {
		fields := map[string]string{}
		for k, v := range args {
			fields[k], _ = v.(string)
		}
		summary, err := n.settings.Preview(n.request, fields)
		if err != nil {
			return prepared{}, err
		}
		if p.runner, err = n.reach(ctx, s.Requests); err != nil {
			var no refused
			if errors.As(err, &no) {
				err = domain.Invalid("", "This can't be sent, because %s.", no)
			}
			return prepared{}, err
		}
		args["_request"], args["_version"] = summary, n.settings.Version(n.request.Name)
	}
	if name == "run_command" {
		if text, _ := args["secrets"].(string); text != "" {
			if !p.spec.CommandSecrets || s.Requests == nil {
				return prepared{}, domain.Invalid("secrets", runnerproto.SecretTransport)
			}
			settings, err := s.Requests.Load(ctx)
			if err != nil {
				return prepared{}, err
			}
			version, err := settings.CommandVersion(p.runnerName(), text)
			if err != nil {
				return prepared{}, err
			}
			args["_secretVersion"] = version
		}
		if args["container"] == nil {
			if p.spec.CommandUID == "" {
				return prepared{}, domain.Invalid("container", "choose a listed container")
			}
			args["uid"] = p.spec.CommandUID
		} else if len(p.spec.CommandContainers) == 0 {
			return prepared{}, domain.Invalid("container", "this runner does not offer scripts inside containers")
		}
	}
	if p.args, err = canonical(args); err != nil {
		return prepared{}, err
	}
	if domain.IsCommand(name) {
		if _, err := runnerproto.Builtins[name].Arguments(p.args); err != nil {
			return prepared{}, err
		}
		preview := domain.ToolCall{Tool: name, Class: p.spec.Class, Args: p.args, Reason: p.reason, Actor: caller.Actor}
		if len(preview.ApprovalText(p.runnerName())) > 3500 {
			return prepared{}, domain.Invalid("command", "too long to show in full")
		}
	}
	if len(p.args) > maxArgsBytes { // numbers can grow when they're written out
		return prepared{}, errTooLong
	}
	if t.request != nil {
		delete(args, "_request")
		delete(args, "_version")
	}
	if p.texts, err = argTexts(args); err != nil {
		return prepared{}, err
	}
	p.target = p.targetText()
	return p, nil
}

// normalizeTarget gives a target the one spelling that policy, limits and grants compare.
// The host would read any of them as the same thing.
func normalizeTarget(tool string, args map[string]any) {
	switch {
	case strings.HasPrefix(tool, "docker_"):
		if name, ok := args["container"].(string); ok {
			args["container"] = strings.TrimPrefix(strings.TrimSpace(name), "/")
		}
	case strings.HasPrefix(tool, "systemd_"), tool == "journal":
		if unit, ok := args["unit"].(string); ok {
			if unit = strings.TrimSpace(unit); unit != "" {
				if tool != "journal" || unit != "kernel" && unit != "boots" {
					unit = runnerproto.UnitName(unit)
				}
			}
			args["unit"] = unit
		}
	case tool == "read_file", tool == "list_dir":
		if name, ok := args["path"].(string); ok && name != "" {
			args["path"] = path.Clean(name)
		}
	}
}

// nameRepository fills in the only connected repository for a caller that left it out, so that
// policy, approvals and grants know which one is read.
func nameRepository(own, args map[string]any) {
	field, _ := own["repository"].(map[string]any)
	names, _ := field["enum"].([]any)
	if _, given := args["repository"]; !given && len(names) == 1 {
		args["repository"] = names[0]
	}
}

// targetText is what the call acts on, or "" when the tool doesn't say or it isn't given.
func (p prepared) targetText() string {
	text, _ := p.texts[p.spec.TargetArg].(string)
	return text
}

func (p *prepared) chooseRunner(args map[string]any, name string) error {
	names := make([]string, len(p.tool.runners))
	for i, r := range p.tool.runners {
		names[i] = r.Name
	}
	wanted, _ := args[name].(string)
	delete(args, name)
	if wanted == "" {
		return domain.Invalid(name, "is required; %s is available on %s", p.spec.Name, strings.Join(names, ", "))
	}
	spec, runner, ok := p.tool.on(wanted)
	if !ok {
		return domain.Invalid(name, "%s isn't connected or doesn't offer %s; it's available on %s", quoted(wanted), p.spec.Name, strings.Join(names, ", "))
	}
	p.spec, p.runner = spec, &runner
	return nil
}

// takeReason returns why the caller wants an action. Saying so is checked by Invoke,
// since Preview is only about policy.
func takeReason(args map[string]any, name, tool string) (string, error) {
	value, given := args[name]
	delete(args, name)
	if !given {
		return "", nil
	}
	reason, ok := value.(string)
	if !ok {
		return "", domain.Invalid(name, "must be text")
	}
	limit := reasonLimit(tool)
	if utf8.RuneCountInString(reason) > limit {
		return "", domain.Invalid(name, "is longer than %d characters", limit)
	}
	if tool == propose {
		return plainText(reason), nil
	}
	return strings.Join(strings.Fields(plainText(reason)), " "), nil
}

// takeIncident works out which incident a call is for. A run only ever has its own.
func (s *Service) takeIncident(ctx context.Context, caller core.ToolCaller, args map[string]any, name string) (string, error) {
	value, given := args[name]
	if caller.RunID != "" || !given {
		return caller.IncidentID, nil // a run that names one is told it isn't an argument
	}
	delete(args, name)
	number, ok := value.(json.Number)
	if !ok {
		return "", domain.Invalid(name, "must be the incident's number")
	}
	n, err := number.Int64()
	if err != nil {
		return "", domain.Invalid(name, "must be the incident's number")
	}
	incident, err := s.Store.IncidentByNumber(ctx, n)
	if errors.Is(err, domain.ErrNotFound) || err == nil && caller.IncidentID != "" && incident.ID != caller.IncidentID {
		return "", domain.Invalid(name, "%d isn't the number of an incident you can use here", n)
	}
	return incident.ID, err
}
