package models

import (
	"math"
	"testing"

	sdk "github.com/anthropics/anthropic-sdk-go/v2"
)

func TestCost(t *testing.T) {
	usage := sdk.BetaUsage{InputTokens: 1_000_000, OutputTokens: 1_000_000}
	for model, want := range map[string]float64{
		"claude-opus-5-5": 24, "claude-opus-5": 30, "claude-opus-4-8": 30, "claude-sonnet-5-5": 12, "claude-sonnet-4-6": 18,
		"claude-haiku-5-5": 3, "claude-haiku-4-5-20251001": 6, "claude-fable-5-2": 48,
	} {
		if got := Cost(model, usage); math.Abs(got-want) > 1e-9 {
			t.Errorf("%s costs %v, want %v", model, got, want)
		}
	}
	// A cost limit has to hold for a model this version hasn't heard of.
	for model := range aliases {
		if got := Cost("claude-next-1", usage); got < Cost(ID(model), usage) {
			t.Errorf("an unknown model costs %v, less than %s", got, model)
		}
	}
	short := sdk.BetaUsage{InputTokens: 100_000}
	if got := Cost("claude-haiku-5-5", short); math.Abs(got-0.01) > 1e-9 {
		t.Errorf("a short prompt costs %v, want 0.01", got)
	}
	short.ServerToolUse.WebSearchRequests = 2
	if got := Cost("claude-haiku-5-5", short); math.Abs(got-0.03) > 1e-9 {
		t.Errorf("with two searches it costs %v, want 0.03", got)
	}
}
