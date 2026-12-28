package policy

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

var (
	restartTool = Subject{Spec: domain.ToolSpec{Name: "docker_restart", Class: domain.ClassOperate, TargetArg: "container"}, OnHost: true}
	commandTool = Subject{Spec: domain.ToolSpec{Name: "run_command", Class: domain.ClassDangerous, TargetArg: "command"}, OnHost: true}
	fileTool    = Subject{Spec: domain.ToolSpec{Name: "read_file", Class: domain.ClassRead, TargetArg: "path"}, OnHost: true, Asks: true}
	unitTool    = Subject{Spec: domain.ToolSpec{Name: "journal", Class: domain.ClassRead, TargetArg: "unit"}, OnHost: true, Asks: true}
	changeTool  = Subject{Spec: domain.ToolSpec{Name: "propose_change", Class: domain.ClassWrite, TargetArg: "repository"}}
	everyTool   = []Subject{restartTool, commandTool, fileTool, unitTool, changeTool}
)

func named(rules ...domain.PolicyRule) []domain.PolicyRule {
	for i := range rules {
		rules[i].ID, rules[i].Enabled = fmt.Sprintf("rul_%d", i), true
		if rules[i].Name == "" {
			rules[i].Name = rules[i].ID
		}
	}
	return rules
}

func TestWhereASuggestedRuleGoes(t *testing.T) {
	type args = map[string]string
	const allow, ask, deny = domain.EffectAllow, domain.EffectAsk, domain.EffectDeny
	pools := domain.PolicyRule{Name: "Pools", Enabled: true, Tools: []string{"run_command"}, Runners: []string{"*"}, Args: args{"command": compile("zpool status {name}"), "container": ""}, Effect: allow}
	webs := domain.PolicyRule{Name: "Webs", Enabled: true, Tools: []string{"docker_restart"}, Runners: []string{"nas"}, Args: args{"container": "(?:web|app)"}, Effect: allow}
	for name, tc := range map[string]struct {
		s        domain.PolicyRule
		subjects []Subject
		rules    []domain.PolicyRule
		at       int
		stays    []int
		problem  Problem
	}{
		"nothing there": {pools, []Subject{commandTool}, nil, 0, nil, ""},
		"above what asks": {pools, []Subject{commandTool}, named(
			domain.PolicyRule{Classes: []domain.ToolClass{domain.ClassRead}, Effect: allow},
			domain.PolicyRule{Tools: []string{"run_command"}, Effect: ask},
			domain.PolicyRule{Classes: []domain.ToolClass{domain.ClassDangerous}, Effect: deny}), 1, nil, ""},
		"denied before anything asks": {pools, []Subject{commandTool}, named(DefaultRules()...), 3, nil, Denied},
		"above one that allows but can't stand in for a person": {pools, []Subject{commandTool}, named(
			domain.PolicyRule{Effect: allow}), 0, nil, ""},
		"an exception stays above": {webs, []Subject{restartTool}, named(
			domain.PolicyRule{Args: args{"container": "app"}, Effect: ask},
			domain.PolicyRule{Tools: []string{"docker_*"}, Effect: ask}), 1, []int{0}, ""},
		"a part is denied": {webs, []Subject{restartTool}, named(
			domain.PolicyRule{Args: args{"container": "app|db"}, Effect: deny},
			domain.PolicyRule{Effect: ask}), 1, []int{0}, ""},
		"another container isn't its business": {webs, []Subject{restartTool}, named(
			domain.PolicyRule{Args: args{"container": "db"}, Effect: deny},
			domain.PolicyRule{Effect: ask}), 1, nil, ""},
		"another host isn't either": {webs, []Subject{restartTool}, named(
			domain.PolicyRule{Runners: []string{"web-*"}, Effect: deny},
			domain.PolicyRule{Effect: ask}), 1, nil, ""},
		"a component might be in it": {webs, []Subject{restartTool}, named(
			domain.PolicyRule{Components: []string{"photos"}, Effect: deny},
			domain.PolicyRule{Effect: ask}), 1, []int{0}, ""},
		"above a limit": {webs, []Subject{restartTool}, named(
			domain.PolicyRule{Classes: []domain.ToolClass{domain.ClassOperate}, Effect: allow, MaxPerIncident: ptr(3)}), 0, nil, ""},
		"allowed already": {webs, []Subject{restartTool}, named(
			domain.PolicyRule{Classes: []domain.ToolClass{domain.ClassOperate}, Effect: allow}), 0, nil, Covered},
		"the same rule with the same limit": {limited(pools, 5), []Subject{commandTool}, named(limited(pools, 5)), 0, nil, Covered},
		"the same rule with a lower limit":  {limited(pools, 5), []Subject{commandTool}, named(limited(pools, 3)), 0, nil, ""},
		"a wider rule with its own limit":   {limited(pools, 3), []Subject{commandTool}, named(domain.PolicyRule{Tools: []string{"run_command"}, Runners: []string{"*"}, Args: args{"command": "zpool [a-z]+ .*", "container": ""}, Effect: allow, MaxPerIncident: ptr(3)}), 1, []int{0}, ""},
		"a rule that doesn't spell it out": {domain.PolicyRule{Enabled: true, Name: "a", Tools: []string{"run_command"}, Runners: []string{"*"}, Args: args{"command": compile("zpool status a; date"), "container": ""}, Effect: allow}, []Subject{commandTool}, named(
			domain.PolicyRule{Tools: []string{"run_command"}, Runners: []string{"*"}, Args: args{"command": "zpool status .*", "container": ""}, Effect: allow}), 0, nil, ""},
		"the same rule again": {pools, []Subject{commandTool}, named(pools), 0, nil, Covered},
		"asks unless it's autonomous": {webs, []Subject{restartTool}, named(
			domain.PolicyRule{Effect: ask, AutonomousEffect: ptr(allow)}), 0, nil, ""},
		"denies when it's autonomous": {webs, []Subject{restartTool}, named(
			domain.PolicyRule{Effect: ask, AutonomousEffect: ptr(deny)}), 0, nil, Denied},
		"a rule nobody can read denies": {webs, []Subject{restartTool}, named(
			domain.PolicyRule{Args: args{"container": "("}, Effect: ask}), 0, nil, Denied},
		"one that's off counts for nothing": {webs, []Subject{restartTool}, append([]domain.PolicyRule{{ID: "off", Name: "off", Effect: deny}}, named(domain.PolicyRule{Effect: ask})...), 1, nil, ""},
		"at the end, after an exception":    {webs, []Subject{restartTool}, named(domain.PolicyRule{Args: args{"container": "app"}, Effect: ask}), 1, []int{0}, ""},
		"a pattern that isn't guessed":      {pools, []Subject{commandTool}, named(domain.PolicyRule{Args: args{"command": "zpool [a-z]+ .*"}, Effect: ask}), 1, []int{0}, ""},
		"a unit by its short name": {domain.PolicyRule{Enabled: true, Name: "a", Tools: []string{"journal"}, Runners: []string{"*"}, Args: args{"unit": "nginx"}, Effect: allow}, []Subject{unitTool}, named(
			domain.PolicyRule{Args: args{"unit": `nginx\.service`}, Effect: deny}), 0, nil, Denied},
		"two tools, one place": {domain.PolicyRule{Enabled: true, Name: "a", Tools: []string{"docker_restart", "read_file"}, Runners: []string{"*"}, Effect: allow}, []Subject{restartTool, fileTool}, named(
			domain.PolicyRule{Classes: []domain.ToolClass{domain.ClassOperate}, Effect: ask},
			domain.PolicyRule{Classes: []domain.ToolClass{domain.ClassRead}, Effect: ask}), 0, nil, ""},
		"two tools, no place": {domain.PolicyRule{Enabled: true, Name: "a", Tools: []string{"docker_restart", "read_file"}, Runners: []string{"*"}, Effect: allow}, []Subject{restartTool, fileTool}, named(
			domain.PolicyRule{Classes: []domain.ToolClass{domain.ClassOperate}, Effect: ask},
			domain.PolicyRule{Tools: []string{"read_file"}, Args: args{"path": "/etc/shadow"}, Effect: deny},
			domain.PolicyRule{Classes: []domain.ToolClass{domain.ClassRead}, Effect: ask}), 0, nil, Apart},
		"an empty value fits both": {domain.PolicyRule{Enabled: true, Name: "a", Tools: []string{"run_command"}, Runners: []string{"*"}, Args: args{"command": "date", "container": ""}, Effect: allow}, []Subject{commandTool}, named(
			domain.PolicyRule{Args: args{"container": ".*"}, Effect: deny},
			domain.PolicyRule{Effect: ask}), 1, []int{0}, ""},
		"a script can have another class elsewhere": {domain.PolicyRule{Enabled: true, Name: "a", Tools: []string{"script_tidy"}, Runners: []string{"*"}, Effect: allow}, []Subject{{Spec: domain.ToolSpec{Name: "script_tidy", Class: domain.ClassOperate}, OnHost: true}}, named(
			domain.PolicyRule{Classes: []domain.ToolClass{domain.ClassOperate}, Effect: ask},
			domain.PolicyRule{Classes: []domain.ToolClass{domain.ClassRead}, Effect: deny},
			domain.PolicyRule{Effect: ask}), 2, []int{0, 1}, ""},
		"a connected tool can get another class": {domain.PolicyRule{Enabled: true, Name: "a", Tools: []string{"storage__status"}, Effect: allow}, []Subject{{Spec: domain.ToolSpec{Name: "storage__status", Class: domain.ClassRead}}}, named(
			domain.PolicyRule{Classes: []domain.ToolClass{domain.ClassRead}, Effect: ask},
			domain.PolicyRule{Classes: []domain.ToolClass{domain.ClassWrite}, Effect: deny},
			domain.PolicyRule{Effect: ask}), 2, []int{0, 1}, ""},
		"one with its class doesn't": {domain.PolicyRule{Enabled: true, Name: "a", Tools: []string{"storage__status"}, Classes: []domain.ToolClass{domain.ClassRead}, Effect: allow}, []Subject{{Spec: domain.ToolSpec{Name: "storage__status", Class: domain.ClassRead}}}, named(
			domain.PolicyRule{Classes: []domain.ToolClass{domain.ClassRead}, Effect: ask},
			domain.PolicyRule{Classes: []domain.ToolClass{domain.ClassWrite}, Effect: deny}), 0, nil, ""},
		"files, one of them denied": {domain.PolicyRule{Enabled: true, Name: "a", Tools: []string{"propose_change"}, Args: args{"repository": "infra", "files": "(?:a|b)"}, Effect: allow}, []Subject{changeTool}, named(
			domain.PolicyRule{Args: args{"files": "b"}, Effect: deny}, domain.PolicyRule{Tools: []string{"propose_change"}, Effect: ask}), 1, []int{0}, ""},
	} {
		got := Place(tc.s, tc.subjects, tc.rules)
		var stays []int
		for _, r := range got.Stays {
			stays = append(stays, slices.IndexFunc(tc.rules, func(x domain.PolicyRule) bool { return x.ID == r.ID }))
		}
		if got.Problem != tc.problem || tc.problem != Apart && got.Position != tc.at || tc.problem == "" && !slices.Equal(stays, tc.stays) || (tc.problem == Denied || tc.problem == Covered) && got.By == nil {
			t.Errorf("%s: at %d, below %v, %q. Want %d, %v, %q", name, got.Position, stays, got.Problem, tc.at, tc.stays, tc.problem)
		}
	}
}

func limited(r domain.PolicyRule, n int) domain.PolicyRule {
	r.MaxPerIncident = &n
	return r
}

// With a suggested rule in its place, no call that it doesn't mean changes, nothing that was denied
// is allowed, and every exception goes on asking. Lists and calls are random.
func TestASuggestedRuleChangesNothingElse(t *testing.T) {
	values := map[string][]string{
		"docker_restart container": {"web", "app-1", "app-2", "db"},
		"run_command command":      {"zpool status tank", "zpool status a", "zpool scrub tank", "reboot", "zpool status a; reboot"},
		"run_command container":    {"", "web", "db"},
		"read_file path":           {"/etc/exports", "/etc/shadow", "/srv/a", "/srv/b/c"},
		"journal unit":             {"nginx.service", "app-1.service", "kernel", "kernel.service", "boots"},
		"propose_change files":     {"a.yaml", "docs/b.md", "docs/c.md"},
	}
	patterns := map[string][]string{
		"container": {"web", "app-1", "(?:app-1|db)", "app-.*", ".*", "", compile("app-{number}"), compile("{name}"), "db|web"},
		"command":   {"reboot", compile("zpool status {name}"), "zpool .*", ".*", "zpool status tank", "(?:reboot|zpool status a)", compile("zpool status a; reboot")},
		"path":      {compile("/etc/{name}"), "/etc/shadow", "/srv/.*", ".*", "/etc/exports", compile("/srv{path}")},
		"unit":      {"nginx", `nginx\.service`, "kernel", "app-.*", compile("app-{number}"), ".*", compile("{name}"), "boots"},
		"files":     {`a\.yaml`, "docs/.*", compile("docs/{name}"), `(?:a\.yaml|docs/b\.md)`, ".*"},
	}
	argsOf := map[string][]string{"docker_restart": {"container"}, "run_command": {"command", "container"}, "read_file": {"path"}, "journal": {"unit"}, "propose_change": {"files"}}
	hosts := []string{"nas", "web-1"}
	rng := rand.New(rand.NewPCG(1, 2))
	pick := func(list []string) string { return list[rng.IntN(len(list))] }
	chance := func(n int) bool { return rng.IntN(n) == 0 }

	type call struct {
		subject Subject
		req     core.PolicyRequest
	}
	var calls []call
	add := func(s Subject, host string, args map[string]any) {
		for _, mode := range []domain.Mode{domain.ModeAssist, domain.ModeAutonomous} {
			for _, must := range []string{"", "It isn't listed."} {
				if must == "" && alwaysAsk[s.Spec.Name] != nil || must != "" && !s.Asks && alwaysAsk[s.Spec.Name] == nil {
					continue
				}
				req := core.PolicyRequest{Tool: s.Spec, Args: args, Mode: mode, MustAsk: must}
				if host != "" {
					req.RunnerID, req.RunnerName = host, host
				}
				calls = append(calls, call{s, req}, call{s, func() core.PolicyRequest { req.Components = []domain.Component{{Slug: "photos"}}; return req }()})
			}
		}
	}
	for _, host := range hosts {
		for _, s := range everyTool[:4] {
			combinations := []map[string]any{{}}
			for _, name := range argsOf[s.Spec.Name] {
				var next []map[string]any
				for _, base := range combinations {
					for _, v := range values[s.Spec.Name+" "+name] {
						args := map[string]any{}
						for k, old := range base {
							args[k] = old
						}
						if v != "" {
							args[name] = v
						} else {
							empty := maps.Clone(args)
							empty[name] = ""
							next = append(next, empty)
						}
						next = append(next, args)
					}
				}
				combinations = next
			}
			for _, args := range combinations {
				add(s, host, args)
			}
		}
	}
	for _, files := range [][]string{{"a.yaml"}, {"docs/b.md"}, {"a.yaml", "docs/b.md"}, {"docs/b.md", "docs/c.md"}, {"a.yaml", "docs/b.md", "docs/c.md"}} {
		add(changeTool, "", map[string]any{"files": files, "repository": "infra"})
	}

	random := func(i int) domain.PolicyRule {
		effects := []domain.Effect{domain.EffectAllow, domain.EffectAsk, domain.EffectDeny}
		r := domain.PolicyRule{ID: fmt.Sprintf("rul_%d", i), Name: "x", Enabled: !chance(12), Effect: effects[rng.IntN(3)], Args: map[string]string{}}
		s := everyTool[rng.IntN(len(everyTool))]
		switch rng.IntN(5) {
		case 0:
			r.Classes = []domain.ToolClass{s.Spec.Class}
		case 1:
			r.Tools = []string{s.Spec.Name[:4] + "*"}
		case 2, 3:
			r.Tools = []string{s.Spec.Name}
		}
		if chance(3) {
			r.Runners = []string{pick([]string{"nas", "web-*", "*", "web-1"})}
		}
		for _, name := range argsOf[s.Spec.Name] {
			if chance(2) {
				r.Args[name] = pick(patterns[name])
			}
		}
		if chance(8) {
			r.Components = []string{"photos"}
		}
		if chance(6) {
			r.MaxPerIncident = ptr(3)
		}
		if chance(5) {
			r.AutonomousEffect = ptr(effects[rng.IntN(3)])
		}
		return r
	}
	suggestion := func() (domain.PolicyRule, []Subject) {
		s := everyTool[rng.IntN(len(everyTool))]
		r := domain.PolicyRule{ID: "new", Name: "new", Enabled: true, Effect: domain.EffectAllow, Tools: []string{s.Spec.Name}, Args: map[string]string{}}
		if s.OnHost {
			r.Runners = []string{pick([]string{"*", "nas", "web-1"})}
		}
		for _, name := range argsOf[s.Spec.Name] {
			r.Args[name] = pick(patterns[name])
			if _, ok := Templates(r.Args[name]); !ok && (name != "container" || r.Args[name] != "") {
				r.Args[name] = compile("{name}")
			}
		}
		if s.Spec.Name == "propose_change" {
			r.Args["repository"] = "infra"
		}
		subjects := []Subject{s}
		if chance(4) {
			if other := everyTool[rng.IntN(4)]; other.Spec.Name != s.Spec.Name && s.OnHost && alwaysAsk[s.Spec.Name] == nil && alwaysAsk[other.Spec.Name] == nil {
				r.Tools, r.Args, subjects = append(r.Tools, other.Spec.Name), nil, append(subjects, other)
			}
		}
		return r, subjects
	}

	placed, opened, exceptions := 0, 0, 0
	for n := range 1500 {
		list := make([]domain.PolicyRule, rng.IntN(7))
		for i := range list {
			list[i] = random(i)
		}
		s, subjects := suggestion()
		spot := Place(s, subjects, list)
		if spot.Problem != "" {
			continue
		}
		placed++
		with := slices.Insert(slices.Clone(list), spot.Position, s)
		for _, c := range calls {
			before, was, _ := Judge(list, c.req)
			after, is, _ := Judge(with, c.req)
			same := before.Effect == after.Effect && before.RuleID == after.RuleID
			if same {
				if was != nil && slices.ContainsFunc(spot.Stays, func(r domain.PolicyRule) bool { return r.ID == was.ID }) && matches(s, domain.EffectAllow, c.req) {
					exceptions++
				}
				continue
			}
			wrong := ""
			switch {
			case !matches(s, domain.EffectAllow, c.req):
				wrong = "a call that it doesn't mean"
			case is == nil || is.ID != "new":
				wrong = "another rule decides now"
			case before.Effect == domain.EffectDeny:
				wrong = "it was denied"
			case was != nil && !slices.ContainsFunc(spot.Changes, func(r domain.PolicyRule) bool { return r.ID == was.ID }):
				wrong = "it changes a rule that nobody was shown"
			}
			if wrong != "" {
				t.Fatalf("list %d: %s\ncall %s %v on %q, %s\nbefore %s by %q, after %s by %q\nnew %+v at %d\nlist %+v", n, wrong, c.req.Tool.Name, c.req.Args, c.req.RunnerName, c.req.Mode, before.Effect, before.RuleID, after.Effect, after.RuleID, s, spot.Position, list)
			}
			if before.Effect == domain.EffectAsk && after.Effect == domain.EffectAllow {
				opened++
			}
		}
	}
	t.Logf("%d placed, %d calls opened, %d exceptions kept", placed, opened, exceptions)
	if placed < 1000 || opened < 5000 || exceptions < 1000 {
		t.Error("that shows too little")
	}
}
