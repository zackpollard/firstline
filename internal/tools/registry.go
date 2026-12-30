package tools

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

const scriptPrefix = "script_"

// externalName is <slug>__<tool>. Names that start like a script's belong to runners.
var externalName = regexp.MustCompile(`^[a-z0-9]+(_[a-z0-9]+)*__[A-Za-z0-9_-]+$`)

func isExternal(name string) bool {
	return !strings.HasPrefix(name, scriptPrefix) && externalName.MatchString(name)
}

// tool is one entry of the registry. Its source determines where it runs.
type tool struct {
	spec       domain.ToolSpec // its own definition, without what the registry adds
	platform   *platformTool
	runners    []domain.Runner // the connected ones that offer it
	external   bool
	repository bool
	plugin     string // where a request came from. Its words are the plugin's then
	request    *namedRequest
	keys       bool                   // the search for keys in the stores
	stores     []requests.SecretStore // whose keys a script can ask for
	offers     string                 // what each host allows a command, in words that aren't all Firstline's
	onRequest  string                 // the secrets that take an admin's yes for each script
}

// all merges the platform's tools, those of connected runners and those of connected
// servers. A name belongs to the first of these that has it.
func (s *Service) all(ctx context.Context, runID string) ([]tool, error) {
	found := make([]tool, 0, len(s.platform))
	for i := range s.platform {
		found = append(found, tool{spec: s.platform[i].spec, platform: &s.platform[i]})
	}
	onRunners, err := s.runnerTools(ctx)
	if err != nil {
		return nil, err
	}
	external, err := s.External.Tools(ctx)
	if err != nil {
		s.Log.Warn("can't list the tools of connected servers", "error", err)
	}
	var rest []tool
	rest = append(rest, onRunners...)
	rest = append(rest, keyTools(onRunners)...)
	repos, err := s.repositoryTools(ctx)
	if err != nil {
		return nil, err
	}
	rest = append(rest, repos...)
	pages, err := s.webTools(ctx, runID)
	if err != nil {
		return nil, err
	}
	rest = append(rest, pages...)
	named, err := s.requestTools(ctx)
	if err != nil {
		return nil, err
	}
	rest = append(rest, named...)
	for _, spec := range external {
		if isExternal(spec.Name) && spec.Class.Valid() && spec.Class != domain.ClassPlatform {
			rest = append(rest, tool{spec: spec, external: true})
		}
	}
	slices.SortStableFunc(rest, func(a, b tool) int { return cmp.Compare(a.spec.Name, b.spec.Name) })
	rest = slices.CompactFunc(rest, func(a, b tool) bool { return a.spec.Name == b.spec.Name })
	return append(found, rest...), nil
}

// find looks one tool up, asking only where a tool of that name can come from.
func (s *Service) find(ctx context.Context, name, runID string) (tool, error) {
	for i := range s.platform {
		if s.platform[i].spec.Name == name {
			return tool{spec: s.platform[i].spec, platform: &s.platform[i]}, nil
		}
	}
	var candidates []tool
	if domain.IsWebTool(name) {
		var err error
		candidates, err = s.webTools(ctx, runID)
		if err != nil {
			return tool{}, err
		}
	} else if isRequest(name) {
		var err error
		candidates, err = s.requestTools(ctx)
		if err != nil {
			return tool{}, err
		}
	} else if isRepository(name) {
		var err error
		candidates, err = s.repositoryTools(ctx)
		if err != nil {
			return tool{}, err
		}
	} else if isExternal(name) {
		specs, err := s.External.Tools(ctx)
		if err != nil {
			return tool{}, err
		}
		for _, spec := range specs {
			if spec.Class.Valid() && spec.Class != domain.ClassPlatform {
				candidates = append(candidates, tool{spec: spec, external: true})
			}
		}
	} else {
		var err error
		if candidates, err = s.runnerTools(ctx); err != nil {
			return tool{}, err
		}
		candidates = append(candidates, keyTools(candidates)...)
	}
	for _, t := range candidates {
		if t.spec.Name == name {
			return t, nil
		}
	}
	return tool{}, noSuchTool(name)
}

func noSuchTool(name string) error {
	return domain.Invalid("tool", "%s doesn't exist, or nothing that offers it is connected now", quoted(name))
}

// runnerTools lists each tool of the connected runners once, however many offer it. If
// they disagree about its class, which only scripts can, the strictest is listed.
func (s *Service) runnerTools(ctx context.Context) ([]tool, error) {
	runners, err := s.Store.OnlineRunners(ctx)
	if err != nil {
		return nil, err
	}
	var found []tool
	at := map[string]int{}
	for _, r := range runners {
		for _, spec := range r.Tools {
			if !spec.Class.Valid() || spec.Class == domain.ClassPlatform || s.isPlatform(spec.Name) || isRequest(spec.Name) || isRepository(spec.Name) || isExternal(spec.Name) || domain.IsWebTool(spec.Name) || spec.Name == findKey {
				continue
			}
			i, known := at[spec.Name]
			if !known {
				at[spec.Name] = len(found)
				found = append(found, tool{spec: spec, runners: []domain.Runner{r}})
				continue
			}
			found[i].runners = append(found[i].runners, r)
			if stricter(spec.Class, found[i].spec.Class) {
				found[i].spec.Class = spec.Class
			}
		}
	}
	for i := range found {
		switch t := &found[i]; {
		case strings.HasPrefix(t.spec.Name, scriptPrefix):
			t.tellApart()
		case domain.IsCommand(t.spec.Name):
			if err := s.describeCommand(ctx, t); err != nil {
				return nil, err
			}
		}
	}
	return found, nil
}

// describeCommand lists the arguments a command takes on any of its hosts, and says what each host
// allows. The container and network names come from the host's owner, and the secrets from an admin.
func (s *Service) describeCommand(ctx context.Context, t *tool) error {
	var all runnerproto.Capabilities
	var said, takesSecrets, onRequest []string
	var settings requests.Settings
	if t.spec.Name == "run_command" && s.Requests != nil {
		var err error
		if settings, err = s.Requests.Load(ctx); err != nil {
			return err
		}
	}
	for _, r := range t.runners {
		spec, _, _ := t.on(r.Name)
		all.CommandRevision = cmp.Or(all.CommandRevision, spec.ScriptRevision)
		all.CommandUID = cmp.Or(all.CommandUID, spec.CommandUID)
		all.CommandContainers = append(all.CommandContainers, spec.CommandContainers...)
		all.CommandSecrets = all.CommandSecrets || spec.CommandSecrets
		containers := "containers named " + visible(strings.Join(spec.CommandContainers, ", "))
		if t.spec.Name != "run_command" {
			said = append(said, r.Name+": "+containers+" to the networks "+visible(strings.Join(spec.CommandNetworks, ", ")))
			continue
		}
		var places []string
		if spec.CommandUID != "" {
			places = append(places, "as the runner")
		}
		if len(spec.CommandContainers) > 0 {
			places = append(places, "inside "+containers)
		}
		said = append(said, r.Name+": scripts "+strings.Join(places, ", or "))
		if spec.CommandSecrets {
			takesSecrets = append(takesSecrets, r.Name)
		}
		for _, sec := range settings.Secrets {
			if spec.CommandSecrets && slices.Contains(sec.Runners, r.Name) {
				said = append(said, "Secret on "+r.Name+": "+sec.Name+" "+visible(sec.Description))
			}
		}
	}
	for _, sec := range settings.Secrets {
		on := slices.DeleteFunc(slices.Clone(takesSecrets), func(runner string) bool { return slices.Contains(sec.Runners, runner) })
		if len(on) > 0 {
			onRequest = append(onRequest, "Secret not allowed on "+strings.Join(on, ", ")+", so only an admin can approve a script with it there: "+sec.Name+" "+visible(sec.Description))
		}
	}
	if t.spec.Name == "run_command" {
		if all.CommandSecrets {
			t.stores = settings.Asking()
		}
		t.spec = runnerproto.CommandSpec(&all, storeNames(t.stores)...)
	}
	t.offers, t.onRequest = strings.Join(said, "\n"), strings.Join(onRequest, "\n")
	return nil
}

// tellApart describes a script on every host that has it, when their owners gave different
// ones the same name. The listed arguments then fit them all, and a call is still checked
// against those of its own host.
func (t *tool) tellApart() {
	var said strings.Builder
	said.WriteString("What this does depends on the host.")
	args, needed, differs := map[string]any{}, map[string]int{}, false
	for _, r := range t.runners {
		spec, _, _ := t.on(r.Name)
		differs = differs || spec.Description != t.spec.Description || string(spec.Schema) != string(t.spec.Schema)
		object, err := schemaObject(spec.Schema)
		if err != nil {
			return // shown says why the tool is left out
		}
		own, _ := canonical(properties(object))
		required := plainNames(object["required"])
		fmt.Fprintf(&said, "\nOn %s (%s): %s\nIts arguments there: %s, required: %v", r.Name, spec.Class, spec.Description, own, required)
		for name, arg := range properties(object) {
			if other, known := args[name]; known && !reflect.DeepEqual(other, arg) {
				arg = map[string]any{"type": "string", "description": "It depends on the host. See what the tool does there."}
			}
			args[name] = arg
		}
		for _, name := range required {
			needed[name.(string)]++
		}
		t.spec.ScriptRevision = cmp.Or(t.spec.ScriptRevision, spec.ScriptRevision)
	}
	if !differs {
		return
	}
	required := []string{}
	for _, name := range slices.Sorted(maps.Keys(needed)) {
		if needed[name] == len(t.runners) {
			required = append(required, name)
		}
	}
	t.spec.Description = said.String()
	t.spec.Schema, _ = canonical(map[string]any{"type": "object", "properties": args, "required": required, "additionalProperties": false})
}

func (s *Service) isPlatform(name string) bool {
	return slices.ContainsFunc(s.platform, func(p platformTool) bool { return p.spec.Name == name })
}

var strictness = []domain.ToolClass{domain.ClassPlatform, domain.ClassRead, domain.ClassOperate, domain.ClassWrite, domain.ClassDangerous}

func stricter(a, b domain.ToolClass) bool {
	return slices.Index(strictness, a) > slices.Index(strictness, b)
}

// on returns the tool as one runner defines it.
func (t tool) on(runnerName string) (domain.ToolSpec, domain.Runner, bool) {
	for _, r := range t.runners {
		if r.Name != runnerName {
			continue
		}
		i := slices.IndexFunc(r.Tools, func(spec domain.ToolSpec) bool { return spec.Name == t.spec.Name })
		return r.Tools[i], r, true
	}
	return domain.ToolSpec{}, domain.Runner{}, false
}

// Added arguments -------------------------------------------------------------

const (
	argRunner   = "runner"
	argReason   = "reason"
	argIncident = "incident"
	extraPrefix = runnerproto.AddedPrefix
	maxReason   = 1000
)

// extraName is what an added argument is called on this tool. A tool's own argument of
// the same name keeps it.
func extraName(own map[string]any, name string) string {
	if _, taken := own[name]; taken {
		return extraPrefix + name
	}
	return name
}

// ownArgs returns the arguments a tool defines itself.
func (t tool) ownArgs() (map[string]any, error) {
	object, err := schemaObject(t.spec.Schema)
	if err != nil {
		return nil, err
	}
	own := properties(object)
	for _, name := range []string{argRunner, argReason, argIncident} {
		_, plain := own[name]
		_, prefixed := own[extraPrefix+name]
		if plain && prefixed {
			return nil, fmt.Errorf("it uses both %s and %s, which leaves no name for the argument Firstline adds", name, extraPrefix+name)
		}
	}
	return own, nil
}

// needsIncident reports whether a call that doesn't act has to say which incident it's for.
func (t tool) needsIncident() bool { return t.keys || t.platform != nil && t.platform.needsIncident }

func (t tool) extras(own map[string]any, caller core.ToolCaller) []extraArg {
	var extras []extraArg
	if len(t.runners) > 0 {
		names := make([]any, len(t.runners))
		for i, r := range t.runners {
			names[i] = r.Name
		}
		extras = append(extras, extraArg{name: extraName(own, argRunner), required: true, schema: map[string]any{
			"type": "string", "enum": names, "description": "The host to run this on.",
		}})
	}
	if t.spec.Class.Acts() {
		extras = append(extras, extraArg{name: extraName(own, argReason), required: true, schema: map[string]any{
			"type": "string", "minLength": 1, "maxLength": reasonLimit(t.spec.Name),
			"description": "Why this is the right thing to do now, in a sentence or two. It goes on the timeline, and a person reads it if approval is needed.",
		}})
	}
	if !t.spec.Class.Acts() && t.asks() {
		extras = append(extras, extraArg{name: extraName(own, argReason), schema: map[string]any{
			"type": "string", "minLength": 1, "maxLength": reasonLimit(t.spec.Name),
			"description": "Only for something that isn't on the host's list: why you need it. A person has to approve that first, so use what's listed if you can.",
		}})
	}
	if caller.RunID == "" {
		required := t.spec.Class.Acts() || t.needsIncident()
		extras = append(extras, extraArg{name: extraName(own, argIncident), required: required, schema: map[string]any{
			"type": "integer", "minimum": 1, "description": "The number of the incident this is for.",
		}})
	}
	return extras
}

// shown is the tool as a model sees it.
func (t tool) shown(caller core.ToolCaller) (domain.ToolSpec, error) {
	spec := t.spec
	own, err := t.ownArgs()
	if err != nil {
		return spec, err
	}
	object, err := schemaObject(spec.Schema)
	if err != nil {
		return spec, err
	}
	if _, err := compileSchema(spec.Schema); err != nil {
		return spec, err
	}
	const source = "host owner"
	switch person := caller.Actor.Kind == domain.ActorSystem; { // the console shows text as text
	case t.offers != "" && person:
		spec.Description += "\n" + t.offers
	case t.offers != "":
		spec.Description += "\nWhat each host allows:\n" + redact.Untrusted(source, strings.TrimSpace(t.offers+"\n"+t.onRequest))
	case spec.ScriptRevision != "" && !person:
		object, _ = markForeign(object, source).(map[string]any)
		spec.Description = redact.Untrusted(source, visibleLines(spec.Description))
	case t.plugin != "" && !person:
		source := "plugin " + t.plugin
		object, _ = markForeign(object, source).(map[string]any)
		spec.Description = "A request that came with the plugin " + t.plugin + ". This is how the plugin describes it:\n" +
			redact.Untrusted(source, visibleLines(spec.Description))
	}
	if t.external {
		server, _, _ := strings.Cut(spec.Name, "__")
		source := "tool server " + server
		object, _ = markForeign(object, source).(map[string]any)
		spec.Description = "A tool of the connected server " + server + ". This is how the server describes it:\n" +
			redact.Untrusted(source, visibleLines(spec.Description))
	}
	if caller.Mode == domain.ModeObserve && spec.Class.Acts() {
		spec.Description += "\nThe responder is only observing now, so a person has to approve this first."
	}
	spec.Schema, err = withExtras(object, t.extras(own, caller))
	return spec, err
}

func isRepository(name string) bool {
	return name == propose || strings.HasPrefix(name, "repo_") && !isExternal(name)
}

func (s *Service) repositoryTools(ctx context.Context) ([]tool, error) {
	if s.Repositories == nil {
		return nil, nil
	}
	specs, err := s.Repositories.Tools(ctx)
	if err != nil {
		return nil, err
	}
	var found []tool
	for _, spec := range specs {
		found = append(found, tool{spec: spec, repository: true})
	}
	return found, nil
}
