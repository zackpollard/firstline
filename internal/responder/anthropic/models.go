package anthropic

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	sdk "github.com/anthropics/anthropic-sdk-go/v2"

	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/responder"
)

// The settings use Claude Code's short names for the current models.
var aliases = map[string]string{
	"fable":  "claude-fable-5-2",
	"opus":   "claude-opus-5-5",
	"sonnet": "claude-sonnet-5-5",
	"haiku":  "claude-haiku-5-5",
}

func modelID(name string) string {
	if full, ok := aliases[strings.ToLower(name)]; ok {
		return full
	}
	return name
}

// family is what we need to know about a group of models. Prices are in dollars per
// million tokens. Writing to the cache costs 1.25 times the input price for five
// minutes, and twice for an hour.
type family struct {
	prefix                string
	input, output, cached float64
	// Some models cost more once a prompt is longer than this.
	longAbove int64
	longTimes float64
	// These say what they're doing between tool calls only when asked to.
	askForUpdates bool
}

// families holds Anthropic's list prices in December 2026. The first that matches
// counts, so longer names come before their prefixes.
var families = []family{
	{prefix: "claude-fable-5-2", input: 8, output: 40, cached: 0.20, askForUpdates: true},
	{prefix: "claude-fable-5-1", input: 10, output: 50, cached: 0.25, askForUpdates: true},
	{prefix: "claude-fable-5", input: 10, output: 50, cached: 1, askForUpdates: true},
	{prefix: "claude-opus-5-5", input: 4, output: 20, cached: 0.20, askForUpdates: true},
	{prefix: "claude-opus-5", input: 5, output: 25, cached: 0.50},
	{prefix: "claude-opus-4-8", input: 5, output: 25, cached: 0.50},
	{prefix: "claude-opus-4-7", input: 5, output: 25, cached: 0.50},
	{prefix: "claude-opus-4-6", input: 5, output: 25, cached: 0.50},
	{prefix: "claude-opus-4-5", input: 5, output: 25, cached: 0.50},
	{prefix: "claude-sonnet-5-5", input: 2, output: 10, cached: 0.10, askForUpdates: true},
	{prefix: "claude-sonnet-5", input: 2, output: 10, cached: 0.20},
	{prefix: "claude-sonnet-4-6", input: 3, output: 15, cached: 0.30},
	{prefix: "claude-sonnet-4-5", input: 3, output: 15, cached: 0.30},
	{prefix: "claude-haiku-5-5", input: 0.10, output: 0.50, cached: 0.01, longAbove: 100_000, longTimes: 5},
	{prefix: "claude-haiku-4-5", input: 1, output: 5, cached: 0.10},
}

// unknown stands for a model this version hasn't heard of. It has the highest of the
// prices above, so that a cost limit holds whatever the model turns out to cost.
var unknown = family{input: 10, output: 50, cached: 1}

func familyOf(model string) family {
	for _, f := range families {
		if strings.HasPrefix(model, f.prefix) {
			return f
		}
	}
	return unknown
}

// cost is what one request cost in dollars.
func cost(model string, u sdk.BetaUsage) float64 {
	f := familyOf(model)
	written := float64(u.CacheCreation.Ephemeral5mInputTokens)*1.25 + float64(u.CacheCreation.Ephemeral1hInputTokens)*2
	total := (float64(u.InputTokens)+written)*f.input + float64(u.CacheReadInputTokens)*f.cached + float64(u.OutputTokens)*f.output
	if f.longAbove > 0 && u.InputTokens+u.CacheCreationInputTokens+u.CacheReadInputTokens > f.longAbove {
		total *= f.longTimes
	}
	return total / 1e6
}

// explain turns a failed request into an error people and the orchestrator can act
// on. The SDK has already retried what was worth retrying.
func explain(err error, model string, resumed bool) error {
	failed, ok := errors.AsType[*sdk.Error](err)
	if !ok {
		return responder.Failed(responder.FailureOverloaded, "Anthropic's API can't be reached: "+redact.Secrets(err.Error()))
	}
	said := redact.Secrets(failed.Message)
	if failed.Type() == "billing_error" || strings.HasSuffix(failed.Details.ErrorCode, "spend_limit_reached") {
		return responder.Failed(responder.FailurePlanLimit, "Anthropic refused the request over billing: "+said)
	}
	switch status := failed.StatusCode; {
	case status == http.StatusUnauthorized, status == http.StatusForbidden:
		return responder.Failed(responder.FailureSignedOut, "Anthropic refused the API key: "+said)
	case status == http.StatusNotFound:
		return responder.Failed(responder.FailureModel, fmt.Sprintf("Anthropic has no model called %q, or this API key can't use it.", model))
	case status == http.StatusTooManyRequests:
		return responder.Failed(responder.FailureOverloaded, "Anthropic is limiting requests: "+said)
	case status >= http.StatusInternalServerError:
		return responder.Failed(responder.FailureOverloaded, "Anthropic's API is having problems: "+said)
	case status == http.StatusRequestEntityTooLarge, resumed:
		// Whatever is wrong with the request, sending this conversation again won't fix it.
		return responder.Failed(responder.FailureContext, "The API no longer accepts this conversation: "+said)
	default:
		return responder.Failed(responder.FailureOther, "Anthropic refused the request: "+said)
	}
}
