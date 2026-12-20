package tools

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/domain"
)

func TestVisible(t *testing.T) {
	for in, want := range map[string]string{
		"photos café 写真": "photos café 写真",
		"a\u202Eb":       `a\u202eb`,
		"a\u200Bb":       `a\u200bb`,
		"a\u2066b\u2069": `a\u2066b\u2069`,
		"a\nb\tc":        `a\u000ab\u0009c`,
		"a\x1b[2Kb":      `a\u001b[2Kb`,
		"a\x7fb":         `a\u007fb`,
		"a\u0085b":       `a\u0085b`,
		"a\u00A0b":       `a\u00a0b`,
		"a\u3164b":       `a\u3164b`,
		"a\uFE0Fb":       `a\ufe0fb`,
		"a\U000E0041b":   `a\U000e0041b`,
	} {
		if got := visible(in); got != want {
			t.Errorf("%q: got %s, want %s", in, got, want)
		}
	}
}

func TestApprovalTextComesFromTheStoredCall(t *testing.T) {
	call := domain.ToolCall{
		Tool: "shell", Class: domain.ClassDangerous, Actor: domain.AgentActor("run_1"),
		Args:   json.RawMessage(`{"command":"rm -rf /data\ntarget: \"harmless\"","note":"\u202esselmrah","tail":5}`),
		Reason: "trust me \u202e and so on",
	}
	want := `shell on web-1 (dangerous)
command: "rm -rf /data\ntarget: \"harmless\""
note: "\u202esselmrah"
tail: 5
The responder's claim, not checked: trust me \u202e and so on`
	if got := approvalText(call, "web-1"); got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	call.Actor, call.Args = domain.Actor{Kind: domain.ActorToken}, json.RawMessage(`{}`)
	if got := approvalText(call, ""); !strings.HasPrefix(got, "shell (dangerous)\nNo arguments.\nThe API client's claim, not checked: ") {
		t.Fatal(got)
	}
	call.Args = json.RawMessage(`{"command":`) // never hide what can't be read
	if got := approvalText(call, ""); !strings.Contains(got, `Arguments: {"command":`) {
		t.Fatal(got)
	}
}

func TestOutputIsCappedAfterRedacting(t *testing.T) {
	secret := "password=" + strings.Repeat("hunter2", 2000)
	out := cleanOutput(strings.Repeat("é", 8000) + "\n" + secret + "\n" + strings.Repeat("x", 60<<10) + "the end")
	if len(out) > maxOutputBytes {
		t.Fatalf("%d bytes", len(out))
	}
	if strings.Contains(out, "hunter2") {
		t.Fatal("part of a secret survived the cut")
	}
	if !utf8.ValidString(out) || !strings.HasPrefix(out, "é") || !strings.HasSuffix(out, "the end") || !strings.Contains(out, "KiB left out here") {
		t.Fatalf("%.50q ... %q", out, out[len(out)-50:])
	}
	if got := cleanOutput("a\x00b\xffc"); got != "ab\uFFFDc" {
		t.Fatalf("%q can't be stored", got)
	}
	if got := cleanOutput("short"); got != "short" {
		t.Fatal(got)
	}
}
