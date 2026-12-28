package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

const suggesting = `{"rules": [
	{"when": "What it had to ask for", "do": [
		{"say": "{\"summary\":\"It recovered by itself, so there is nothing reliable to save.\",\"suggest\":{\"name\":\"Files in etc\",\"tools\":[\"read_file\"],\"hosts\":[\"*\"],\"args\":{\"path\":\"/etc/{name}\"},\"needed\":\"The exports of atlas.\",\"also\":\"Any file directly in /etc.\",\"why\":\"Mounts are the first thing to check.\"}}"}
	]},
	{"when": "Photos", "do": [
		{"tool": "read_file", "args": {"runner": "atlas", "path": "/etc/exports"}},
		{"tool": "read_file", "args": {"runner": "atlas", "path": "/etc/exports", "reason": "To see who may mount it."}}
	]},
	{"when": "read_file on atlas .* was approved and finished", "do": [
		{"tool": "run_command", "args": {"runner": "atlas", "command": "echo pool tank", "expected": "Its name.", "seconds": 5, "reason": "The disks may be full."}}
	]},
	{"when": "run_command on atlas .* was approved and finished", "do": [
		{"tool": "suggest_rule", "args": {"name": "Pools", "tools": ["run_command"], "hosts": ["*"], "args": {"command": "echo pool {name}"}, "limit": 5, "needed": "The state of tank.", "also": "The same look at any pool on any host.", "why": "Every full disk starts with it."}}
	]},
	{"when": "The rule you suggested was approved, with changes", "do": [
		{"tool": "run_command", "args": {"runner": "borg", "command": "echo pool backup", "expected": "Its name.", "seconds": 5, "reason": "The backup may be on it."}},
		{"tool": "run_command", "args": {"runner": "borg", "command": "echo pool x; echo second", "expected": "Its name.", "seconds": 5, "reason": "One more look."}}
	]}
]}`

// The responder asks for what a host doesn't list and for a command, and suggests to do that by itself. An
// admin changes the rule and approves it, and from then on it needs nobody, on another host too. The review
// after the incident suggests one more, which still can be approved then, and counts in the next incident.
func TestASuggestedRuleNeedsNobodyNextTime(t *testing.T) {
	t.Parallel()
	w := newWorld(t, options{play: suggesting, settings: map[string]any{"correlation": map[string]any{"reopenSeconds": 0}}})
	w.givePhone()
	w.call("PUT", "/policy/rules", []any{
		map[string]any{"name": "Look around", "classes": []string{"platform", "read"}, "effect": "allow"},
		map[string]any{"name": "Everything else", "effect": "ask"},
	}, nil)
	for _, name := range []string{"atlas", "borg"} {
		w.startRunner(name, w.url, "containers: [app]\nask_for_the_rest: true\n")
		etc := filepath.Join(w.runnerDirs[len(w.runnerDirs)-1], "etc")
		if err := os.Mkdir(etc, 0o755); err != nil {
			t.Fatal(err)
		}
		for file, text := range map[string]string{"exports": "/srv 10.0.0.0/8(ro)", "fstab": "/dev/sda1 /srv ext4"} {
			if err := os.WriteFile(filepath.Join(etc, file), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	photos := w.component("photos", "Photos", true)
	send := w.webhook(map[string]any{"matchName": "photos*", "componentId": photos.ID})
	send("photos-web", "down")

	pending := func(tool, runner string) (found domain.ToolCall) {
		t.Helper()
		w.eventually(tool+" waits for approval", func() bool {
			var waiting struct{ Approvals []domain.ToolCall }
			w.call("GET", "/waiting", nil, &waiting)
			for _, c := range waiting.Approvals {
				if c.Tool == tool && strings.Contains(c.Action, runner) {
					found = c
					return true
				}
			}
			return false
		})
		return found
	}
	// A page goes out in the background, and never for what's already decided.
	asked := 0
	decide := func(c domain.ToolCall, yes bool) {
		t.Helper()
		asked++
		w.eventually("it pages for "+c.Tool, func() bool { return len(w.phone.messages()) >= asked })
		w.call("POST", "/toolcalls/"+c.ID+"/decide", map[string]any{"approve": yes}, nil)
	}
	open := func(name string) (found core.SuggestedRule) {
		t.Helper()
		w.eventually("the rule "+name+" is suggested", func() bool {
			var waiting struct{ Suggestions []core.SuggestedRule }
			w.call("GET", "/waiting", nil, &waiting)
			for _, v := range waiting.Suggestions {
				if v.Rule.Name == name {
					found = v
					return true
				}
			}
			return false
		})
		return found
	}

	read := pending("read_file", "atlas")
	if read.DecisionWhy != "/etc/exports isn't on this host's list, so a person has to approve reading it." {
		t.Error(read.DecisionWhy)
	}
	decide(read, true)
	decide(pending("run_command", "atlas"), true)
	pools := open("Pools")
	if pools.Words != "Run “echo pool …” on any host, up to 5 times per incident, without asking" || pools.Asked.Times != 1 || pools.Place.Above[0].Name != "Everything else" {
		t.Errorf("%+v %+v", pools, pools.Place)
	}
	rule := pools.Rule
	rule.Name = "Any pool"
	limit := 2
	rule.MaxPerIncident = &limit
	w.call("POST", "/suggested-rules/"+pools.ID+"/approve", map[string]any{"version": pools.Version, "rule": map[string]any{
		"name": rule.Name, "effect": rule.Effect, "tools": rule.Tools, "runners": rule.Runners, "args": rule.Args, "maxPerIncident": limit}}, &pools)

	// On the other host the first command needs nobody. The second one tries to bring in another.
	second := pending("run_command", "borg")
	if !strings.Contains(second.Action, "echo pool x; echo second") {
		t.Error(second.Action)
	}
	decide(second, false)
	incident := w.incidents("open")[0]
	ran := false
	for _, c := range w.room(incident.ID).ToolCalls {
		if c.Tool == "run_command" && strings.Contains(string(c.Args), "echo pool backup") {
			ran = c.Status == domain.CallSucceeded && c.RuleID == pools.RuleID && c.DecidedBy == "" && c.DecisionWhy == "The rule “Any pool” allows run_command on borg without asking." && strings.Contains(c.Output, "pool backup")
		}
	}
	if !ran {
		t.Errorf("the rule didn't let it run: %+v", w.room(incident.ID).ToolCalls)
	}

	send("photos-web", "up")
	w.eventually("the incident is resolved", func() bool { return len(w.incidents("resolved")) == 1 })
	files := open("Files in etc")
	if got := w.phone.messages(); len(got) != asked {
		t.Errorf("a suggestion paged somebody: %q", got)
	}
	w.call("POST", "/suggested-rules/"+files.ID+"/approve", map[string]any{"version": files.Version}, nil)

	w.setPlay(`{"rules": [{"when": "Photos", "do": [
		{"tool": "read_file", "args": {"runner": "borg", "path": "/etc/fstab", "reason": "To see what's mounted."}},
		{"tool": "read_file", "args": {"runner": "borg", "path": "/etc/ssh/key", "reason": "To see more."}}
	]}]}`)
	send("photos-web", "down")
	pending("read_file", "/etc/ssh/key")
	if trace := w.trace(); !strings.Contains(trace, "/dev/sda1 /srv ext4") {
		t.Errorf("the rule from the review didn't count:\n%s", trace)
	}
}
