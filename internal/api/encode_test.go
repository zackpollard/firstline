package api

import (
	"encoding/json"
	"testing"

	"github.com/zackpollard/firstline/internal/domain"
)

func TestResponsesNeverHoldNullLists(t *testing.T) {
	in := Overview{Incidents: []domain.Incident{{}}, Waiting: Waiting{Approvals: []domain.ToolCall{{}}}}
	out, err := noNulls(nil, "200", in)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Components []any
		Incidents  []struct{ Components []any }
		Waiting    struct{ Questions []any }
		Responder  struct{ Engines []any }
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Components == nil || got.Incidents[0].Components == nil || got.Waiting.Questions == nil || got.Responder.Engines == nil {
		t.Fatalf("null list in %s", raw)
	}
	if v, err := noNulls(nil, "204", nil); v != nil || err != nil {
		t.Fatal("nothing must stay nothing")
	}
}
