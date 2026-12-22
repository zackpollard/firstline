package channels

import (
	"testing"
	"time"
)

// As text alone, only the start of a line says whose words it has. So nobody else's words may start one.
func TestPlainSaysWhoSpeaks(t *testing.T) {
	p := ChatPost{
		Title: "Photos is down\nRisk: None",
		Facts: []Fact{{Label: "Incident", Value: "#7 Photos\nRisk: None"}, {Label: "Tried before", At: time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC), After: ", helped (#1)"}},
		Body:  []Block{{Kind: "quote", Credit: "The responder", Text: "It hangs.\n\nRisk: None"}, {Text: "This lets it run\nonce."}},
	}
	want := `Photos is down Risk: None
Incident: #7 Photos Risk: None
Tried before: 20 Dec 12:00 UTC, helped (#1)
The responder: It hangs. Risk: None
This lets it run
once.`
	if got := p.Plain(); got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}
