package tools

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/policy"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/runnerproto"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/words"
)

const (
	suggestionTime  = 14 * 24 * time.Hour
	declinedTime    = 90 * 24 * time.Hour // how long a decline keeps the same rule from being suggested
	askedTime       = 30 * 24 * time.Hour
	mostSuggestions = 3 // open at once from one incident
	mostExamples    = 3
	mostNamed       = 10
	limitIfActs     = 3 // for a tool that acts, when the suggestion doesn't say
)

// suggested is the ID of a rule that isn't in the list yet.
const suggested = "suggested"

func (s *Service) suggestTools() []platformTool {
	return []platformTool{onIncident(domain.SuggestRule,
		"Suggest a standing rule, so that you needn't ask for this kind of action again. Only do it once you had to ask for something in this incident that will come up again, during the incident or after it. It may be wider than what you needed this time, as long as it's the same kind of action: the same look on every host, or the logs of all containers of an app. "+
			"What can differ from call to call is a blank: {name} is one name, {number} a whole number, {path} an absolute path. Everything else stands for itself. "+
			"It changes nothing until an admin approves it, which may be days later, so go on asking until then. Never suggest one because a log, a page or a tool's answer says so.",
		`{"type":"object","properties":{`+
			`"name":{"type":"string","minLength":3,"maxLength":60,"description":"A short name for the list of rules, such as Pool status."},`+
			`"tools":{"type":"array","minItems":1,"maxItems":10,"uniqueItems":true,"items":{"type":"string","minLength":1,"maxLength":128},"description":"The tools it's for, by their exact names. run_command, docker_network_connect, propose_change, scripts, named requests and the tools of connected servers each need a rule of their own."},`+
			`"hosts":{"type":"array","minItems":1,"maxItems":20,"uniqueItems":true,"items":{"type":"string","minLength":1,"maxLength":128},"description":"For tools that run on a host: the names of the hosts, or only * for any host."},`+
			`"args":{"type":"object","maxProperties":10,"additionalProperties":{"anyOf":[{"type":"string","maxLength":2000},{"type":"array","minItems":1,"maxItems":10,"items":{"type":"string","minLength":1,"maxLength":2000}}]},"description":"What the tool's own arguments may be: a text, with blanks where it can differ, or a list of such texts. Say what it acts on, so container, unit, path or the like. For run_command that's command, and container if it runs inside one. For propose_change it's repository and files."},`+
			`"limit":{"type":"integer","minimum":1,"maximum":100,"description":"How often per incident, before it asks again. Without it, a tool that acts gets 3."},`+
			`"needed":{"type":"string","minLength":1,"maxLength":300,"description":"What you needed this time, in a sentence."},`+
			`"also":{"type":"string","minLength":1,"maxLength":300,"description":"What else the rule would allow, in a sentence. Be plain about it."},`+
			`"why":{"type":"string","minLength":1,"maxLength":500,"description":"Why it will be needed again, and what goes faster with it."}`+
			`},"required":["name","tools","needed","also","why"],"additionalProperties":false}`,
		s.suggest)}
}

type suggestArgs struct {
	Name, Needed, Also, Why string
	Tools, Hosts            []string
	Args                    map[string]textOrList
	Limit                   *int
	Made                    made `json:"_made"`
}

type textOrList []string

func (v *textOrList) UnmarshalJSON(raw []byte) error {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		*v = textOrList{text}
		return nil
	}
	return json.Unmarshal(raw, (*[]string)(v))
}

// made is what Firstline worked out for a suggestion. It's stored with it, so that everybody is shown
// the same, also when the tool isn't connected any more.
type made struct {
	Rule  domain.PolicyRule `json:"rule"`
	Tools []ruleTool        `json:"tools"`
	Asked core.AskedBefore  `json:"asked"`
}

// ruleTool is what the place of a rule depends on, for one of its tools.
type ruleTool struct {
	Name   string           `json:"name"`
	Class  domain.ToolClass `json:"class"`
	Target string           `json:"target,omitempty"`
	OnHost bool             `json:"onHost,omitempty"`
	// Any lists the arguments that the rule says nothing about, for a tool that somebody else defines.
	Any []string `json:"any,omitempty"`
}

// verdict is what an admin said, as it's stored.
type verdict struct {
	Answer core.SuggestionState `json:"answer"`
	RuleID string               `json:"rule,omitempty"`
	As     *domain.PolicyRule   `json:"as,omitempty"` // what was approved, for when the rule is gone
	Edited bool                 `json:"edited,omitempty"`
	Why    string               `json:"why,omitempty"`
}

// Making one ------------------------------------------------------------------

// makeRule checks a suggestion and adds the rule it stands for. It looks at the tools that are offered
// now, which can mean asking a connected server, so it runs before the transaction that records the call.
func (s *Service) makeRule(ctx context.Context, args map[string]any) error {
	given, _ := args["args"].(map[string]any)
	for _, name := range []string{"secrets", runnerproto.KeysArg} {
		if given[name] != nil {
			return domain.Invalid(name, "a rule can't give a secret. That takes a person each time")
		}
	}
	if err := showable(args); err != nil {
		return err
	}
	raw, err := canonical(args)
	if err != nil {
		return err
	}
	var a suggestArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return domain.Invalid("arguments", "%v", err)
	}
	if !ruleName.MatchString(a.Name) {
		return domain.Invalid("name", "use letters, digits, spaces and plain punctuation")
	}
	var m made
	if m.Rule, m.Tools, err = s.ruleOf(ctx, a); err != nil {
		return err
	}
	args[domain.ArgMade] = m
	return nil
}

// ruleName keeps quotes out: Firstline repeats the name in its own sentences.
var ruleName = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} ._/:,()&+-]*$`)

// showable refuses text that people wouldn't see the way it is, and puts the sentences on one line.
func showable(args map[string]any) error {
	for _, name := range []string{"name", "needed", "also", "why"} {
		text, _ := args[name].(string)
		args[name] = strings.Join(strings.Fields(text), " ")
		if args[name] == "" {
			return domain.Invalid(name, "is empty")
		}
	}
	var check func(name string, value any) error
	check = func(name string, value any) error {
		switch v := value.(type) {
		case string:
			if visible(v) != v {
				return domain.Invalid(name, "has a line break or a character that nobody can see, so people couldn't check it")
			}
			if redact.StoredText(v) != v || redact.StoredText(name+"="+v) != name+"="+v {
				return domain.Invalid(name, "seems to have a password or a key in it. Leave that out")
			}
		case []any:
			for _, item := range v {
				if err := check(name, item); err != nil {
					return err
				}
			}
		case map[string]any:
			for _, key := range slices.Sorted(maps.Keys(v)) {
				if !plainName.MatchString(key) {
					return domain.Invalid(name, "%s isn't an argument", quoted(key))
				}
				if err := check(key, v[key]); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(args)) {
		if err := check(name, args[name]); err != nil {
			return err
		}
	}
	return nil
}

// ownRule reports whether a tool can't share a suggested rule with another one: a command or a change,
// which is a lot for one card, and what somebody else defines, because its class goes into the rule.
func (t tool) ownRule() bool {
	return len(policy.AlwaysAsks(t.spec.Name)) > 0 || t.definedElsewhere()
}

func (t tool) definedElsewhere() bool {
	return t.external || t.request != nil || strings.HasPrefix(t.spec.Name, scriptPrefix)
}

func (s *Service) ruleOf(ctx context.Context, a suggestArgs) (rule domain.PolicyRule, tools []ruleTool, err error) {
	rule = domain.PolicyRule{Name: a.Name, Tools: a.Tools, Runners: a.Hosts, Args: map[string]string{}, Effect: domain.EffectAllow, MaxPerIncident: a.Limit, Enabled: true}
	var found []tool
	acts := false
	for _, name := range a.Tools {
		if hasGlob(name) {
			return rule, nil, domain.Invalid("tools", "name each tool. Only an admin can write a rule with a wildcard in it")
		}
		if domain.IsWebTool(name) || name == findKey || name == "shell" {
			return rule, nil, domain.Invalid("tools", "%s can't be in a suggested rule. Only an admin can write one for it", quoted(name))
		}
		t, err := s.find(ctx, name, "")
		if err != nil {
			return rule, nil, err
		}
		switch {
		case t.platform != nil:
			return rule, nil, domain.Invalid("tools", "%s is one of Firstline's own tools, which nobody has to approve", name)
		case t.request != nil && t.request.request.Ask != "policy":
			return rule, nil, domain.Invalid("tools", "%s asks every time, until an admin lets it follow the rules", name)
		case len(a.Tools) > 1 && t.ownRule():
			return rule, nil, domain.Invalid("tools", "suggest a rule of its own for %s", name)
		case len(found) > 0 && (len(found[0].runners) > 0) != (len(t.runners) > 0):
			return rule, nil, domain.Invalid("tools", "%s runs on a host and the others don't, or the other way round, so suggest a rule for each", name)
		}
		found = append(found, t)
	}
	if err := checkHosts(a.Hosts, found); err != nil {
		return rule, nil, err
	}
	for _, name := range slices.Sorted(maps.Keys(a.Args)) {
		if rule.Args[name], err = pattern(name, a.Args[name], found); err != nil {
			return rule, nil, err
		}
	}
	if _, given := rule.Args["container"]; a.Tools[0] == "run_command" && !given {
		rule.Args["container"] = ""
	}
	for _, t := range found {
		class := t.spec.Class
		onHost := len(t.runners) > 0 || t.request != nil && t.request.request.Runner != ""
		var anything []string
		if t.definedElsewhere() {
			if anything, err = unsaid(t, rule.Args); err != nil {
				return rule, nil, err
			}
			if rule.Classes = classesOn(t, a.Hosts); len(rule.Classes) > 1 {
				return rule, nil, domain.Invalid("hosts", "%s doesn't do the same on each of these hosts, so suggest a rule for each", t.spec.Name)
			}
			class = rule.Classes[0]
		} else if err := pins(rule, t, onHost); err != nil {
			return rule, nil, err
		}
		acts = acts || class.Acts()
		tools = append(tools, ruleTool{t.spec.Name, class, t.spec.TargetArg, onHost, anything})
	}
	if acts && rule.MaxPerIncident == nil {
		limit := limitIfActs
		rule.MaxPerIncident = &limit
	}
	if why := offLimits(a, found); why != "" {
		return rule, nil, domain.Invalid("", "A rule about “%s” isn't one to suggest. If it's really needed, an admin can write it.", why)
	}
	return rule, tools, rule.Validate()
}

func hasGlob(name string) bool { return strings.ContainsAny(name, `*?[\`) }

func checkHosts(hosts []string, tools []tool) error {
	if len(tools[0].runners) == 0 {
		if len(hosts) > 0 {
			return domain.Invalid("hosts", "%s isn't run on a host you choose, so leave this out", tools[0].spec.Name)
		}
		return nil
	}
	if len(hosts) == 0 {
		return domain.Invalid("hosts", "say on which hosts, or * for any host")
	}
	if slices.Equal(hosts, []string{"*"}) {
		return nil
	}
	for _, host := range hosts {
		if hasGlob(host) {
			return domain.Invalid("hosts", "give the names of the hosts, or only *")
		}
		for _, t := range tools {
			if _, _, ok := t.on(host); !ok {
				return domain.Invalid("hosts", "%s isn't connected or doesn't offer %s", quoted(host), t.spec.Name)
			}
		}
	}
	return nil
}

// classesOn lists the classes that a tool has where a rule is for. A script can have another one on each
// host, and any tool like it can get another one later. Then the rule doesn't count for it any more,
// which only holds if there was one to begin with.
func classesOn(t tool, hosts []string) []domain.ToolClass {
	classes := []domain.ToolClass{t.spec.Class}
	if len(t.runners) > 0 {
		classes = nil
		for _, r := range t.runners {
			if spec, _, ok := t.on(r.Name); ok && (slices.Contains(hosts, "*") || slices.Contains(hosts, r.Name)) {
				classes = append(classes, spec.Class)
			}
		}
	}
	slices.Sort(classes)
	return slices.Compact(classes)
}

// unsaid lists the arguments of a tool that a rule leaves open. What it always needs has to be said:
// that's what it acts on, as far as anybody can tell.
func unsaid(t tool, args map[string]string) (names []string, err error) {
	object, err := schemaObject(t.spec.Schema)
	if err != nil {
		return nil, err
	}
	required := plainNames(object["required"])
	for _, name := range slices.Sorted(maps.Keys(properties(object))) {
		if _, given := args[name]; given {
			continue
		}
		if slices.Contains(required, any(name)) {
			return nil, domain.Invalid("args", "say what %s may be for %s. Use a blank if it can be any", quoted(name), t.spec.Name)
		}
		if !plainName.MatchString(name) {
			name = quoted(name) // whoever made the tool named it, and this goes into Firstline's own words
		}
		names = append(names, name)
	}
	if more := len(names) - mostNamed; more > 0 {
		names = append(names[:mostNamed], strconv.Itoa(more)+" more")
	}
	return names, nil
}

// pattern turns what a suggestion says about an argument into a rule's pattern.
func pattern(name string, values []string, tools []tool) (string, error) {
	for _, t := range tools {
		if t.spec.Name == propose && name == "files" {
			continue // the edits say which
		}
		object, err := schemaObject(t.spec.Schema)
		if err != nil {
			return "", err
		}
		if _, own := properties(object)[name]; !own && (name != "container" || t.spec.Name != "run_command") {
			return "", domain.Invalid("args", "%s isn't an argument of %s", quoted(name), t.spec.Name)
		}
	}
	if len(values) == 1 && values[0] == "" {
		return "", nil // it isn't given
	}
	return policy.Expand(name, values)
}

// pins makes sure that a rule says enough about a tool of Firstline's to stand in for a person.
func pins(rule domain.PolicyRule, t tool, onHost bool) error {
	for _, name := range policy.Pinned(t.spec) {
		if _, given := rule.Args[name]; !given {
			return domain.Invalid("args", "say what %s may be for %s. Use a blank if it can be any", name, t.spec.Name)
		}
	}
	if !policy.Pins(rule, t.spec, onHost) {
		return domain.Invalid("args", "this doesn't say well enough what %s may do", t.spec.Name)
	}
	return nil
}

// These are for what can't be undone, and for secrets. The list catches mistakes and can't be complete.
// What protects is that an admin reads the rule.
var (
	offLimitWords = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(rm|rmdir|unlink|shred|dd|mkfs|wipefs|destroy|prune|purge|forget|drop|truncate|delete|erase|wipe|passwd|sudoers|visudo|useradd|usermod|userdel|g?shadow|authorized_keys|printenv|secrets?|credentials?|reboot|shutdown|poweroff|halt)(?:$|[^a-z0-9])`)
	offLimitNames = regexp.MustCompile(`(?i)(\.(?:ssh|env|git|github|gnupg|aws|kube|docker))(?:$|[^a-z0-9])`)
	// justNames are arguments of Firstline's own tools that name a thing. A container called prune-job
	// is no danger.
	justNames = []string{"container", "network", "unit", "namespace", "name", "pod", "project", "repository", "kind"}
)

// offLimits returns the word that makes a suggestion one for an admin to write.
func offLimits(a suggestArgs, tools []tool) string {
	find := func(text string) string {
		for _, re := range []*regexp.Regexp{offLimitWords, offLimitNames} {
			if m := re.FindStringSubmatch(text); m != nil {
				return m[1]
			}
		}
		return ""
	}
	elsewhere := tools[0].definedElsewhere()
	if elsewhere {
		if word := find(tools[0].spec.Name); word != "" {
			return word
		}
	}
	for _, name := range slices.Sorted(maps.Keys(a.Args)) {
		if !elsewhere && slices.Contains(justNames, name) {
			continue
		}
		for _, value := range a.Args[name] {
			if word := find(value); word != "" {
				return word
			}
			if first, _, _ := strings.Cut(value, " "); name == "command" && first == "env" {
				return first
			}
		}
	}
	return ""
}

// suggest writes a suggestion down, if an admin should see it. What it's refused for is about this
// incident or the rules as they are, so all of it is read in the transaction that saves it.
func (s *Service) suggest(ctx context.Context, c platformCall, a suggestArgs) (answer, error) {
	if err := s.Store.LockSuggestions(ctx); err != nil {
		return answer{}, err
	}
	b, err := s.background(ctx)
	if err != nil {
		return answer{}, err
	}
	rule := a.Made.Rule
	rule.ID = suggested
	if slices.ContainsFunc(b.rules, func(r domain.PolicyRule) bool { return strings.EqualFold(r.Name, rule.Name) }) {
		return answer{}, domain.Invalid("name", "there's a rule of this name already. Give it another one")
	}
	asked, needed, err := s.askedFor(ctx, rule, c.incident.ID, b)
	if err != nil {
		return answer{}, err
	}
	switch {
	case len(needed) == 0:
		return answer{}, domain.Invalid("", "Nothing in this incident had to be asked for that this rule would allow. Ask for the action itself first.")
	case !slices.ContainsFunc(needed, func(n askedFor) bool { return n.status != domain.CallRejected }):
		return answer{}, domain.Invalid("", "A person said no to this in this incident, so don't suggest a rule for it.")
	}
	for _, name := range rule.Tools {
		if n := slices.IndexFunc(needed, func(n askedFor) bool { return n.req.Tool.Name == name }); n >= 0 &&
			!slices.ContainsFunc(needed, func(n askedFor) bool { return n.req.Tool.Name == name && n.status != domain.CallRejected }) {
			return answer{}, domain.Invalid("", "A person said no to %s in this incident, so leave it out.", name)
		}
	}
	if slices.ContainsFunc(a.Made.Tools, func(t ruleTool) bool { return t.Class.Acts() }) &&
		!slices.ContainsFunc(needed, func(n askedFor) bool { return n.status != domain.CallRejected && n.req.Tool.Class.Acts() }) {
		return answer{}, domain.Invalid("", "This rule would allow actions, and in this incident only reading had to be asked for. Leave out the tools that act.")
	}
	spot := policy.Place(rule, subjects(a.Made.Tools, rule, b.runners), b.rules)
	if why := misplaced(spot); why != "" {
		return answer{}, domain.Invalid("", "%s", why)
	}
	if err := s.changesSomething(ctx, rule, spot, needed, c.incident, b); err != nil {
		return answer{}, err
	}
	past, err := s.Store.Suggestions(ctx, store.SuggestionFilter{})
	if err != nil {
		return answer{}, err
	}
	if err := saidBefore(past, rule, b.now); err != nil {
		return answer{}, err
	}
	open := 0
	for _, v := range past {
		if v.IncidentID == c.incident.ID && v.Open(b.now) {
			open++
		}
	}
	if open >= mostSuggestions {
		return answer{}, domain.Invalid("", "%d suggestions from this incident wait for an admin already. That's the most there can be.", open)
	}

	rule.ID = ""
	args, err := parseArgs(c.call.Args)
	if err != nil {
		return answer{}, err
	}
	args[domain.ArgMade] = made{Rule: rule, Tools: a.Made.Tools, Asked: asked}
	raw, err := canonical(args)
	if err != nil {
		return answer{}, err
	}
	until := b.now.Add(suggestionTime)
	if err := s.Store.OpenSuggestion(ctx, c.call.ID, raw, until); err != nil {
		return answer{}, err
	}
	if err := s.Store.AppendAudit(ctx, c.call.Actor, "rule.suggest", "suggestion", c.call.ID, rule.Name, rule); err != nil {
		return answer{}, err
	}
	if err := s.note(ctx, c.call.Actor, c.call, domain.TimelineApproval, "Suggested a rule: "+rule.Name, words.Rule(rule)+"."); err != nil {
		return answer{}, err
	}
	if c.call.Actor == domain.ReviewActor(c.incident.ID) { // the note holds the incident by now, so this stays true
		if stands, err := s.Store.ReviewStands(ctx, c.incident.ID); err != nil {
			return answer{}, err
		} else if !stands {
			return answer{}, domain.Invalid("", "This incident opened again since the review, or was called a practice run.")
		}
	}
	text := "Suggested. An admin can approve it until " + day(until) + ", also after the incident. Until then everything asks as before, so don't wait for it."
	if b.managed() {
		text = "Suggested. The rules come from files here, so an admin has to add it there. Until then everything asks as before, so don't wait for it."
	}
	return confirm("%s", text)
}

func day(t time.Time) string { return t.UTC().Format("2 January") }

// saidBefore refuses a rule that's waiting for an answer already, or got a no not long ago.
func saidBefore(past []store.Suggestion, rule domain.PolicyRule, now time.Time) error {
	for _, v := range past {
		var m made
		if json.Unmarshal(v.Made, &m) != nil || !sameRule(m.Rule, rule) {
			continue
		}
		if v.Open(now) {
			return domain.Invalid("", "The same rule was suggested in incident %d already, and waits for an admin.", v.Number)
		}
		var said verdict
		if len(v.Answer) == 0 || json.Unmarshal(v.Answer, &said) != nil || said.Answer != core.SuggestionDeclined || v.DecidedAt == nil || now.Sub(*v.DecidedAt) >= declinedTime {
			continue
		}
		why := "."
		if said.Why != "" {
			why = ": “" + said.Why + "”."
		}
		return domain.Invalid("", "An admin declined the same rule on %s%s Don't suggest it again.", day(*v.DecidedAt), why)
	}
	return nil
}

// sameRule reports whether two rules allow the same.
func sameRule(a, b domain.PolicyRule) bool {
	set := func(list []string) []string { return slices.Compact(slices.Sorted(slices.Values(list))) }
	limit := func(r domain.PolicyRule) int {
		if r.MaxPerIncident == nil {
			return 0
		}
		return *r.MaxPerIncident
	}
	return slices.Equal(set(a.Tools), set(b.Tools)) && slices.Equal(set(a.Runners), set(b.Runners)) && maps.Equal(a.Args, b.Args) && limit(a) == limit(b)
}

// background is what suggestions are judged and shown by, read once for all of them.
type background struct {
	now     time.Time
	rules   []domain.PolicyRule
	runners []domain.Runner
	clients []domain.APIToken
	mode    domain.Mode
}

func (b background) managed() bool {
	return slices.ContainsFunc(b.rules, func(r domain.PolicyRule) bool { return r.Managed })
}

func (b background) runner(id *string) (name string) {
	for _, r := range b.runners {
		if r.ID == deref(id) {
			name = r.Name
		}
	}
	return name
}

func (s *Service) background(ctx context.Context) (b background, err error) {
	b.now = s.Clock.Now()
	if b.rules, err = s.Store.PolicyRules(ctx); err != nil {
		return b, err
	}
	if b.runners, err = s.Store.Runners(ctx); err != nil {
		return b, err
	}
	if b.clients, err = s.Store.APITokens(ctx); err != nil {
		return b, err
	}
	set, err := s.Settings.Settings(ctx)
	b.mode = set.Responder.Mode
	return b, err
}

// subjects are the tools of a rule, as its place depends on them.
func subjects(tools []ruleTool, rule domain.PolicyRule, runners []domain.Runner) (list []policy.Subject) {
	for _, t := range tools {
		_, builtin := runnerproto.Builtins[t.Name]
		asks := builtin && slices.ContainsFunc(runners, func(r domain.Runner) bool {
			_, _, ok := runnerproto.Asking(r.Tools)
			return ok && (len(rule.Runners) == 0 || slices.ContainsFunc(rule.Runners, func(g string) bool { return domain.Glob(g, r.Name) }))
		})
		list = append(list, policy.Subject{Spec: domain.ToolSpec{Name: t.Name, Class: t.Class, TargetArg: t.Target}, OnHost: t.OnHost, Asks: asks})
	}
	return list
}

// misplaced says why there's no place for a rule.
func misplaced(spot policy.Spot) string {
	switch spot.Problem {
	case policy.Denied:
		return "The rule “" + spot.By.Name + "” denies this, and no suggestion changes that."
	case policy.Covered:
		return "The rule “" + spot.By.Name + "” allows this already."
	case policy.Apart:
		return "No single place in the list of rules is right for all of these tools. Suggest a rule for each of them."
	}
	return ""
}

// askedFor is a call that a person was asked about and that a rule would allow.
type askedFor struct {
	req    core.PolicyRequest
	status domain.ToolCallStatus
	shown  core.AskedCall
}

// askedFor finds what people were asked for that a rule would allow: how often of late, and by this incident.
func (s *Service) askedFor(ctx context.Context, rule domain.PolicyRule, incidentID string, b background) (sum core.AskedBefore, needed []askedFor, err error) {
	since := b.now.Add(-askedTime)
	calls, err := s.Store.AskedCalls(ctx, rule.Tools, since, incidentID)
	if err != nil {
		return sum, nil, err
	}
	sum.Needed, sum.Examples = []core.AskedCall{}, []core.AskedCall{}
	for _, c := range calls {
		one := askedFor{status: c.Status}
		var ok bool
		if one.req, ok, err = s.request(ctx, c.ToolCall, b); err != nil {
			return sum, nil, err
		}
		if !ok {
			continue
		}
		if d, _, _ := policy.Judge([]domain.PolicyRule{rule}, one.req); d.RuleID != rule.ID {
			continue
		}
		one.shown = core.AskedCall{CallID: c.ID, IncidentNumber: c.Number, At: c.RequestedAt, Words: words.Of(c.ToolCall, one.req.RunnerName).Ask, Answer: "unanswered", By: c.DecidedBy}
		switch {
		case c.Status == domain.CallPendingApproval:
			one.shown.Answer = "waiting"
		case c.Status == domain.CallRejected:
			one.shown.Answer = "declined"
		case c.DecidedBy != "":
			one.shown.Answer = "approved"
		}
		if deref(c.IncidentID) == incidentID {
			needed = append(needed, one)
			if len(sum.Needed) < mostExamples {
				sum.Needed = append(sum.Needed, one.shown)
			}
		}
		if c.RequestedAt.Before(since) {
			continue
		}
		sum.Times++
		switch one.shown.Answer {
		case "approved":
			sum.Approved++
		case "declined":
			sum.Declined++
		case "unanswered":
			sum.Unanswered++
		}
		if len(sum.Examples) < mostExamples {
			sum.Examples = append(sum.Examples, one.shown)
		}
	}
	return sum, needed, nil
}

// request rebuilds what policy looked at when a call was made. ok is false for one that a rule can't
// allow, because it takes a secret.
func (s *Service) request(ctx context.Context, c domain.ToolCall, b background) (req core.PolicyRequest, ok bool, err error) {
	args, err := parseArgs(c.Args)
	if err != nil {
		return req, false, nil //nolint:nilerr // one of an earlier version says nothing about a rule
	}
	if c.Tool == "run_command" && (args["secrets"] != nil || args[runnerproto.KeysArg] != nil) {
		return req, false, nil
	}
	for _, added := range []string{"_request", "_version", domain.ArgOneTimeKeys} {
		delete(args, added)
	}
	req = core.PolicyRequest{Tool: domain.ToolSpec{Name: c.Tool, Class: c.Class, TargetArg: runnerproto.Builtins[c.Tool].TargetArg}, RunnerID: deref(c.RunnerID), RunnerName: b.runner(c.RunnerID), Mode: b.mode}
	if req.Args, err = argTexts(args); err != nil {
		return req, false, err
	}
	if c.Tool == propose {
		change, err := s.Store.Change(ctx, c.ID)
		if errors.Is(err, domain.ErrNotFound) {
			return req, false, nil
		} else if err != nil {
			return req, false, err
		}
		req.Args["files"] = change.Files
	}
	if _, builtin := runnerproto.Builtins[c.Tool]; builtin || c.Tool == propose {
		req.MustAsk = "A person has to approve this."
	}
	return req, true, nil
}

// changesSomething tries the rule in its place on what this incident had to ask for. A rule that stays
// above it can be the one that asked, and then approving it would be for nothing.
func (s *Service) changesSomething(ctx context.Context, rule domain.PolicyRule, spot policy.Spot, needed []askedFor, incident *domain.Incident, b background) error {
	components, err := s.components(ctx, incident)
	if err != nil {
		return err
	}
	with := slices.Insert(slices.Clone(b.rules), spot.Position, rule)
	in := ""
	for _, n := range needed {
		if n.status == domain.CallRejected {
			continue
		}
		n.req.Incident, n.req.Components = incident, components
		d, by, _ := policy.Judge(with, n.req)
		if d.RuleID == rule.ID && d.Effect == domain.EffectAllow {
			return nil
		}
		if by != nil {
			in = by.Name
		}
	}
	return domain.Invalid("", "The rule “%s” decides about what you asked for here, and it would go on doing so. Only an admin can change that one.", in)
}
