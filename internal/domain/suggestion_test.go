package domain

import "testing"

// A call that was denied has its arguments on the timeline, where everybody reads them.
func TestASuggestionsLinesAreItsOwnArguments(t *testing.T) {
	c := ToolCall{Tool: SuggestRule, Args: []byte(`{"name":"Pool status","_made":{"rule":{}}}`)}
	if got := c.ArgumentLines(); got != `name: "Pool status"` {
		t.Error(got)
	}
	if string(c.Args) != `{"name":"Pool status","_made":{"rule":{}}}` {
		t.Error("the call itself changed", string(c.Args))
	}
}
