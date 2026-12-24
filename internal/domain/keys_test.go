package domain

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// An older version of Firstline knows neither who may approve such a script nor how to show it. It
// has to find that the call isn't the one that was bound, and refuse it.
func TestOneTimeKeysAreBoundAnotherWay(t *testing.T) {
	call := ToolCall{ID: "tc_1", Tool: "run_command", Class: ClassDangerous, Reason: "It's full", Args: json.RawMessage(`{"command":"true","secrets":"TOKEN=mail-key"}`)}
	older := func(c ToolCall) string {
		b, _ := json.Marshal([]any{"rev", c.ID, c.RunnerID, c.IncidentID, c.RunID, c.Actor, c.Tool, c.Class, string(c.Args), c.Reason})
		return fmt.Sprintf("%x", sha256.Sum256(b))
	}
	if call.NeedsAdmin() || call.RunnerVersion("rev") != older(call) {
		t.Error("an upgrade ends the approvals that are waiting")
	}
	call.Args = json.RawMessage(`{"command":"true","secrets":"TOKEN=mail-key","_oneTimeKeys":[{"variable":"TOKEN","secret":"mail-key"}]}`)
	if !call.NeedsAdmin() || call.RunnerVersion("rev") == older(call) {
		t.Error("an older version would let any responder approve it")
	}
	shown := call
	shown.ShowRequest()
	if !shown.AdminOnly || !shown.Once {
		t.Error("it doesn't say who can approve it, or that it's only for once")
	}
	if lines := call.ArgumentLines(); strings.Contains(lines, "oneTimeKeys") || !strings.Contains(lines, "mail-key") {
		t.Error(lines)
	}
	call.Tool = "docker_restart"
	if call.NeedsAdmin() {
		t.Error("another tool's argument of that name counts")
	}
}

func TestOneTimeKeysInAnApproval(t *testing.T) {
	call := ToolCall{Tool: "run_command", Args: json.RawMessage(`{"command":"true","container":"app","user":"root","seconds":5,"expected":"ok","secrets":"API_KEY=metrics-key,SECRET=mail-key,PASSWORD=queue-key","_oneTimeKeys":[
		{"variable":"SECRET","secret":"mail-key"},{"variable":"PASSWORD","secret":"queue-key","store":"vault","key":"Apps/Queue, main"},
		{"variable":"TOKEN","store":"vault","key":"a\u202eb\"","called":"x\ny"},{"variable":"FIRSTLINE_SECRET_X","store":"vault","key":"plain"}]}`)}
	want := `Secret metrics-key as API_KEY on app on db-1
For this one run only, the script gets what isn't allowed on db-1 otherwise:
SECRET on app on db-1 is the secret mail-key
PASSWORD on app on db-1 is the secret queue-key, which is the key "Apps/Queue, main" in the store vault
TOKEN on app on db-1 is the key "a\u202eb\"" from the store vault, which calls it "x\ny"
FIRSTLINE_SECRET_X on app on db-1 is the key "plain" from the store vault
Only an admin can approve that, and the next run has to ask again.
The command can print or send the secret in a form Firstline doesn't recognise.
`
	if got := call.ApprovalAction("db-1"); !strings.Contains(got, want) {
		t.Error(got)
	}
}
