package policy

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

func TestWhatPinsACall(t *testing.T) {
	command := domain.ToolSpec{Name: "run_command", Class: domain.ClassDangerous, TargetArg: "command"}
	connect := domain.ToolSpec{Name: "docker_network_connect", Class: domain.ClassWrite, TargetArg: "container"}
	change := domain.ToolSpec{Name: "propose_change", Class: domain.ClassWrite, TargetArg: "repository"}
	file := domain.ToolSpec{Name: "read_file", Class: domain.ClassRead, TargetArg: "path"}
	pod := domain.ToolSpec{Name: "kube_logs", Class: domain.ClassRead, TargetArg: "pod"}
	type args = map[string]string
	for name, tc := range map[string]struct {
		spec   domain.ToolSpec
		rule   domain.PolicyRule
		onHost bool
		want   bool
	}{
		"a command, not in a container":  {command, domain.PolicyRule{Tools: []string{"run_command"}, Runners: []string{"*"}, Args: args{"command": "zpool status", "container": ""}}, true, true},
		"a command in some containers":   {command, domain.PolicyRule{Tools: []string{"run_command"}, Runners: []string{"nas"}, Args: args{"command": "true", "container": "app-.*"}}, true, true},
		"nothing about containers":       {command, domain.PolicyRule{Tools: []string{"run_command"}, Runners: []string{"*"}, Args: args{"command": "zpool status"}}, true, false},
		"nothing about the command":      {command, domain.PolicyRule{Tools: []string{"run_command"}, Runners: []string{"*"}, Args: args{"container": ""}}, true, false},
		"any command at all":             {command, domain.PolicyRule{Tools: []string{"run_command"}, Runners: []string{"*"}, Args: args{"command": ".*", "container": ""}}, true, false},
		"any command, in other words":    {command, domain.PolicyRule{Tools: []string{"run_command"}, Runners: []string{"*"}, Args: args{"command": `[\s\S]+`, "container": ""}}, true, false},
		"nothing about the host":         {command, domain.PolicyRule{Tools: []string{"run_command"}, Args: args{"command": "true", "container": ""}}, true, false},
		"a pattern for the tool":         {command, domain.PolicyRule{Tools: []string{"run_*"}, Runners: []string{"*"}, Args: args{"command": "true", "container": ""}}, true, false},
		"the tool and a pattern":         {command, domain.PolicyRule{Tools: []string{"run_command", "docker_*"}, Runners: []string{"*"}, Args: args{"command": "true", "container": ""}}, true, false},
		"a class as well":                {command, domain.PolicyRule{Tools: []string{"run_command"}, Classes: []domain.ToolClass{domain.ClassDangerous}, Runners: []string{"*"}, Args: args{"command": "true", "container": ""}}, true, false},
		"no tool":                        {command, domain.PolicyRule{Runners: []string{"*"}, Args: args{"command": "true", "container": ""}}, true, false},
		"a container and a network":      {connect, domain.PolicyRule{Tools: []string{"docker_network_connect"}, Runners: []string{"*"}, Args: args{"container": "app", "network": "edge"}}, true, true},
		"any network":                    {connect, domain.PolicyRule{Tools: []string{"docker_network_connect"}, Runners: []string{"*"}, Args: args{"container": "app"}}, true, false},
		"files of a repository":          {change, domain.PolicyRule{Tools: []string{"propose_change"}, Args: args{"repository": "infra", "files": `docs/.*`}}, false, true},
		"any file of a repository":       {change, domain.PolicyRule{Tools: []string{"propose_change"}, Args: args{"repository": "infra", "files": `.*`}}, false, false},
		"any repository":                 {change, domain.PolicyRule{Tools: []string{"propose_change"}, Args: args{"files": `docs/.*`}}, false, false},
		"a file outside a host's list":   {file, domain.PolicyRule{Tools: []string{"read_file", "list_dir"}, Runners: []string{"*"}, Args: args{"path": "/etc/exports"}}, true, true},
		"any file outside a host's list": {file, domain.PolicyRule{Tools: []string{"read_file"}, Runners: []string{"*"}}, true, false},
		"a pod in a namespace":           {pod, domain.PolicyRule{Tools: []string{"kube_logs"}, Runners: []string{"*"}, Args: args{"pod": "web-.*", "namespace": "apps"}}, true, true},
		"a pod in any namespace":         {pod, domain.PolicyRule{Tools: []string{"kube_logs"}, Runners: []string{"*"}, Args: args{"pod": "web-.*"}}, true, false},
	} {
		if got := Pins(tc.rule, tc.spec, tc.onHost); got != tc.want {
			t.Errorf("%s: %t, want %t", name, got, tc.want)
		}
	}
}

func TestAnEmptyPatternMeansNotGiven(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.rules(domain.PolicyRule{Args: map[string]string{"signal": "", "container": "photos"}, Effect: domain.EffectDeny})
		e.want(e.restart("photos"), domain.EffectDeny, "")
		with := e.restart("photos")
		with.Args["signal"] = "TERM"
		e.want(with, domain.EffectAsk, "No rule covers")
	})
}

// What has to be asked for is allowed by a rule that pins it, and by nothing broader.
func TestARuleStandsInForAPerson(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		must := func(container string) core.PolicyRequest {
			req := e.restart(container)
			req.MustAsk = "photos isn't on this host's list."
			return req
		}
		broad := domain.PolicyRule{Name: "All restarts", Effect: domain.EffectAllow}
		e.rules(broad)
		if d := e.want(must("photos"), domain.EffectAsk, "isn't on this host's list"); d.Pinned || d.RuleID == "" {
			t.Fatalf("%+v", d)
		}
		e.want(e.restart("photos"), domain.EffectAllow, "All restarts")

		narrow := domain.PolicyRule{Name: "Photos", Reason: "They often hang", Tools: []string{"docker_restart"}, Runners: []string{"*"}, Args: map[string]string{"container": "photos|mail|web"}, Effect: domain.EffectAllow, MaxPerIncident: ptr(2)}
		e.rules(narrow, broad)
		d := e.want(must("photos"), domain.EffectAllow, "The rule “Photos” allows docker_restart of photos on web-1 without asking.")
		if !d.Pinned {
			t.Fatal("not marked")
		}
		e.want(must("db"), domain.EffectAsk, "isn't on this host's list") // the broad one

		// Its limit counts everything it allowed, whatever the target, and nothing that a person did.
		record := func(ruleID string, decision domain.Effect, status domain.ToolCallStatus) {
			t.Helper()
			call := &domain.ToolCall{IncidentID: &e.incident.ID, Actor: domain.AgentActor("run"), Tool: "docker_restart", Class: domain.ClassOperate, RunnerID: &e.runner.ID,
				Args: []byte(`{"container":"mail"}`), Decision: decision, RuleID: ruleID, Status: status}
			if err := e.s.InsertToolCall(t.Context(), call); err != nil {
				t.Fatal(err)
			}
		}
		record(d.RuleID, domain.EffectAsk, domain.CallSucceeded)
		record("rul_other", domain.EffectAllow, domain.CallSucceeded)
		record(d.RuleID, domain.EffectAllow, domain.CallCancelled)
		record(d.RuleID, domain.EffectAllow, domain.CallSucceeded)
		e.want(must("photos"), domain.EffectAllow, "")
		record(d.RuleID, domain.EffectAllow, domain.CallApproved)
		if d = e.want(must("photos"), domain.EffectAsk, "The rule “Photos” has already been used 2 times in this incident"); !d.Pinned {
			t.Fatal("not marked at its limit")
		}

		// Everything else that makes an action ask still does.
		narrow.MaxPerIncident = nil
		e.rules(narrow)
		observed := must("photos")
		observed.Mode = domain.ModeObserve
		e.want(observed, domain.EffectAsk, "observe mode")
		again := must("photos")
		again.JustFailed = true
		e.want(again, domain.EffectAsk, "didn't help")
	})
}

func TestFilesOfAChange(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		change := func(files ...string) core.PolicyRequest {
			return core.PolicyRequest{
				Tool: domain.ToolSpec{Name: "propose_change", Class: domain.ClassWrite, TargetArg: "repository"}, Target: "infra",
				Args: map[string]any{"repository": "infra", "files": files}, Incident: e.incident, Mode: domain.ModeAssist, MustAsk: "An admin must approve this.",
			}
		}
		docs := domain.PolicyRule{Name: "Docs", Tools: []string{"propose_change"}, Args: map[string]string{"repository": "infra", "files": `docs/.*`}, Effect: domain.EffectAllow}
		e.rules(docs)
		e.want(change("docs/a.md", "docs/b.md"), domain.EffectAllow, "The rule “Docs” allows propose_change of infra without asking.")
		e.want(change("docs/a.md", "app.yaml"), domain.EffectAsk, "No rule covers")
		e.want(change("app.yaml", "docs/a.md"), domain.EffectAsk, "No rule covers")
		e.want(change("old/docs/a.md"), domain.EffectAsk, "No rule covers")
		e.want(change([]string{}...), domain.EffectAsk, "No rule covers")
		docs.Args["files"] = "" // not given, which is never so for a change
		e.rules(docs)
		e.want(change([]string{}...), domain.EffectAsk, "No rule covers")

		docs.Args["files"], docs.Effect = `docs/.*`, domain.EffectDeny
		e.rules(docs)
		e.want(change("app.yaml", "docs/a.md"), domain.EffectDeny, "Docs")
		e.want(change("app.yaml"), domain.EffectAsk, "No rule covers")

		// What the rule does in this mode counts, not what it does in another.
		docs.Effect, docs.AutonomousEffect = domain.EffectAsk, ptr(domain.EffectAllow)
		e.rules(docs)
		mixed := change("app.yaml", "docs/a.md")
		e.want(mixed, domain.EffectAsk, "The rule “Docs” needs a person")
		mixed.Mode = domain.ModeAutonomous
		e.want(mixed, domain.EffectAsk, "No rule covers")
		all := change("docs/a.md")
		all.Mode = domain.ModeAutonomous
		e.want(all, domain.EffectAllow, "without asking")
	})
}

func TestACommandThatBringsInAnother(t *testing.T) {
	for _, tc := range []struct{ pattern, command, want string }{
		{"zpool status .*", "zpool status tank", ""},
		{"zpool status .*", "zpool status -v 'my pool'", ""},
		{"zpool status .*", "zpool status tank; reboot", ";"},
		{"zpool status .*", "zpool status tank\nreboot", "\n"},
		{"zpool status .*", "zpool status $(reboot)", "$"},
		{"zpool status .*", "zpool status `reboot`", "`"},
		{"zpool status .*", "zpool status > /etc/passwd", ">"},
		{"zpool status [^a]*", "zpool status x && reboot", "&"},
		{`zpool status \S+`, "zpool status x|sh", "|"},
		{`df -h \| grep .*`, "df -h | grep srv", ""},
		{`df -h \| grep .*`, "df -h | grep srv; reboot", ";"},
		{`a[;&] b`, "a; b", ""},
		{`rm app\.(lock|pid)`, "rm app.lock", ""},
		{`echo \$\(date\)`, "echo $(date)", ""},
		{`(?i)a ; b`, "A ; B", ""},
		// It has to be the character that the pattern means, and not one like it further on.
		{`echo .*; date`, "echo a; date", ""},
		{`echo .*; date`, "echo a; reboot; date", ";"},
		{`df \| grep .*`, "df | grep a | sh", "|"},
		{`(?:a; b|zpool status .*)`, "zpool status x; reboot", ";"},
		{`(?:a; b|zpool status .*)`, "a; b", ""},
		{`(?:a;|b\|).*`, "a;|", "|"},
		// A class names what it lists by itself, and not what a shorthand or a range stands for.
		{`echo\s+a\s+b`, "echo a b", ""},
		{`echo\s+a\s+b`, "echo a\nb", "\n"},
		{`echo[ \n]a`, "echo\na", "\n"},
		{`echo a[\n]b`, "echo a\nb", ""},
		{`echo a\nb`, "echo a\nb", ""},
		{`echo [a-z;]+`, "echo a;b", ""},
		{`echo [a-z ;|]+`, "echo a|b;c", ""},
		{`echo [ -~]+`, "echo a;b", ";"},
		{`echo \W+`, "echo ;", ";"},
	} {
		if got := stray(tc.pattern, tc.command); got != tc.want {
			t.Errorf("%s with %q: %q, want %q", tc.pattern, tc.command, got, tc.want)
		}
	}
	rule := domain.PolicyRule{ID: "r", Name: "Pools", Tools: []string{"run_command"}, Runners: []string{"*"}, Args: map[string]string{"command": "zpool status .*", "container": ""}, Effect: domain.EffectAllow, Enabled: true}
	judge := func(command string) core.PolicyDecision {
		d, _, _ := Judge([]domain.PolicyRule{rule}, core.PolicyRequest{Tool: domain.ToolSpec{Name: "run_command", Class: domain.ClassDangerous}, RunnerID: "a", RunnerName: "a", Args: map[string]any{"command": command}, MustAsk: "x"})
		return d
	}
	if d := judge("zpool status tank"); d.Effect != domain.EffectAllow || !d.Pinned {
		t.Errorf("%+v", d)
	}
	if d := judge("zpool status tank; reboot"); d.Effect != domain.EffectAsk || !d.Pinned || d.Why != "The command has “;” in it, which the rule “Pools” doesn't spell out, so a person has to approve it." {
		t.Errorf("%+v", d)
	}
	if d := judge("zpool status tank\nreboot"); !strings.Contains(d.Why, "has a line break in it") {
		t.Errorf("%+v", d)
	}
}

func TestStandsIn(t *testing.T) {
	allow, ask := domain.EffectAllow, domain.EffectAsk
	command := domain.PolicyRule{Enabled: true, Tools: []string{"run_command"}, Runners: []string{"*"}, Args: map[string]string{"command": "true", "container": ""}, Effect: allow}
	restart := domain.PolicyRule{Enabled: true, Tools: []string{"docker_restart"}, Runners: []string{"*"}, Args: map[string]string{"container": "web"}, Effect: allow}
	with := func(r domain.PolicyRule, change func(*domain.PolicyRule)) domain.PolicyRule { change(&r); return r }
	for name, tc := range map[string]struct {
		rule domain.PolicyRule
		want bool
	}{
		"a command":                {command, true},
		"one that's off":           {with(command, func(r *domain.PolicyRule) { r.Enabled = false }), false},
		"one that asks":            {with(command, func(r *domain.PolicyRule) { r.Effect = ask }), false},
		"allowed when autonomous":  {with(command, func(r *domain.PolicyRule) { r.Effect, r.AutonomousEffect = ask, &allow }), true},
		"one that says too little": {with(command, func(r *domain.PolicyRule) { r.Runners = nil }), false},
		"a restart":                {restart, true},
		"any restart":              {with(restart, func(r *domain.PolicyRule) { r.Args = nil }), false},
		"a change":                 {domain.PolicyRule{Enabled: true, Tools: []string{"propose_change"}, Args: map[string]string{"repository": "a", "files": "b"}, Effect: allow}, true},
		"everything":               {domain.PolicyRule{Enabled: true, Effect: allow}, false},
	} {
		if got := StandsIn(tc.rule); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// The console's form says what's missing by the same examples.
func TestRulesThatStandInForAPerson(t *testing.T) {
	raw, err := os.ReadFile("testdata/pins.json")
	if err != nil {
		t.Fatal(err)
	}
	var examples []struct {
		Tool   string
		Stands bool
		Rule   domain.PolicyRule
	}
	if err := json.Unmarshal(raw, &examples); err != nil || len(examples) < 10 {
		t.Fatal(len(examples), err)
	}
	for i, tc := range examples {
		if got := Pins(tc.Rule, domain.ToolSpec{Name: tc.Tool}, tc.Tool != "propose_change"); got != tc.Stands {
			t.Errorf("%d: %v for %+v", i, got, tc.Rule)
		}
	}
}
