package e2e

import (
	"slices"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/api"
	"github.com/zackpollard/firstline/internal/domain"
)

// decide approves the script that waits in an incident, and returns what was asked.
func (w *world) decideScript(incidentID string) (asked domain.ToolCall) {
	w.t.Helper()
	w.eventually("a script waits for approval", func() bool {
		for _, c := range w.room(incidentID).ToolCalls {
			if c.Tool == "run_command" && c.Status == domain.CallPendingApproval {
				asked = c
				return true
			}
		}
		return false
	})
	w.call("POST", "/toolcalls/"+asked.ID+"/decide", map[string]any{"approve": true}, nil)
	w.eventually("the script ends", func() bool {
		return slices.ContainsFunc(w.room(incidentID).ToolCalls, func(c domain.ToolCall) bool { return c.ID == asked.ID && c.FinishedAt != nil })
	})
	return asked
}

// triedTwice has the responder run a script that doesn't help and then one that does, and breaks
// the app again. It then asks for the first script once more.
func (w *world) triedTwice() (first, second string) {
	w.t.Helper()
	w.givePhone()
	w.allowQueueSecret()
	w.call("PUT", "/policy/rules", []any{map[string]any{"name": "Approve scripts", "tools": []string{"run_command"}, "effect": "ask"}}, nil)
	first, send := w.repeatableOutage("ERROR the index is locked\n", nil)
	w.decideScript(first)
	w.decideScript(first)
	send("photos-web", "up")
	w.eventually("the incident is resolved", func() bool { return len(w.incidents("resolved")) == 1 })
	send("photos-web", "down")
	w.eventually("another incident opens", func() bool { return len(w.incidents("open")) == 1 })
	return first, w.incidents("open")[0].ID
}

const triedTwice = `{"rules": [
	{"when": "didn't help on", "do": [
		{"tool": "run_command", "args": {"runner": "atlas", "command": "echo removing the lock\necho \"${#TOKEN} characters\"\nexit 1\n", "secrets": "TOKEN=queue", "expected": "The lock is gone.", "seconds": 5, "reason": "It may be locked again."}}
	]},
	{"when": "Photos", "do": [
		{"tool": "run_command", "args": {"runner": "atlas", "command": "echo removing the lock\necho \"${#TOKEN} characters\"\nexit 1", "secrets": "TOKEN=queue", "expected": "removing the lock", "seconds": 5, "reason": "The index is locked."}}
	]},
	{"when": "was approved but failed", "do": [
		{"tool": "add_note", "args": {"title": "Still down after removing the lock", "action_failed": true}},
		{"tool": "run_command", "args": {"runner": "atlas", "command": "echo rebuilding the index", "expected": "rebuilding", "seconds": 5, "reason": "The index is broken."}}
	]}
]}`

func TestACommandIsRememberedNextTime(t *testing.T) {
	t.Parallel()
	w := newWorld(t, options{play: triedTwice, settings: map[string]any{"correlation": map[string]any{"reopenSeconds": 0}}})
	first, second := w.triedTwice()

	const lock, index = `run_command on atlas (with the secret queue): "echo removing the lock\necho \"${#TOKEN} characters\"\nexit 1"`, `run_command on atlas: "echo rebuilding the index"`
	var before api.Room
	w.call("GET", "/incidents/"+first+"/room", nil, &before)
	var got []string
	for _, a := range before.Attempts {
		got = append(got, a.Text()+" "+a.Outcome)
	}
	if want := []string{lock + " didn't help", index + " helped"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}

	asked := w.decideScript(second)
	script, history, _ := strings.Cut(asked.Action, "\nTried before: ")
	if !strings.Contains(script, "│ echo removing the lock\n│ echo ") || !strings.HasSuffix(history, " UTC, didn't help (#1)") || strings.Contains(history, "\n") {
		t.Errorf("the approval says %s", asked.Action)
	}
	if trace := w.trace(); !strings.Contains(trace, lock+": didn't help on ") || !strings.Contains(trace, index+": helped on ") {
		t.Errorf("the brief doesn't say what was tried:\n%s", trace)
	}
	w.checkCommandPrivacy()
}
