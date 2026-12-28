package claudecode

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	sdk "github.com/anthropics/anthropic-sdk-go/v2"

	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/responder/engines"
)

// event is one line the tool prints. Only the fields we act on are here.
type event struct {
	Type    string `json:"type"`
	Subtype string `json:"subtype"`
	UUID    string `json:"uuid"`

	// type system
	State string   `json:"state"`
	Tools []string `json:"tools"`

	// types user and assistant
	Message struct {
		Content content        `json:"content"`
		ID      string         `json:"id"`
		Model   string         `json:"model"`
		Usage   *sdk.BetaUsage `json:"usage"`
	} `json:"message"`
	IsReplay        bool            `json:"isReplay"`
	ParentToolUseID *string         `json:"parent_tool_use_id"`
	Error           string          `json:"error"`
	ToolUseResult   json.RawMessage `json:"tool_use_result"` // what one of its own tools returned, as data

	// type rate_limit_event
	RateLimit struct {
		Status   string `json:"status"`
		ResetsAt int64  `json:"resetsAt"`
	} `json:"rate_limit_info"`

	// type result
	IsError              bool             `json:"is_error"`
	Result               string           `json:"result"`
	Errors               []string         `json:"errors"`
	APIErrorStatus       int              `json:"api_error_status"`
	TerminalReason       string           `json:"terminal_reason"`
	StartupFailureReason string           `json:"startup_failure_reason"`
	TotalCostUSD         float64          `json:"total_cost_usd"`
	ModelUsage           map[string]usage `json:"modelUsage"`
	UsageSinceLast       map[string]usage `json:"model_usage_since_last_result"`
}

type usage struct {
	InputTokens              int64   `json:"inputTokens"`
	OutputTokens             int64   `json:"outputTokens"`
	CacheReadInputTokens     int64   `json:"cacheReadInputTokens"`
	CacheCreationInputTokens int64   `json:"cacheCreationInputTokens"`
	CostUSD                  float64 `json:"costUSD"`
}

type block struct {
	Content json.RawMessage `json:"content,omitempty"`
	Type    string          `json:"type"`
	Text    string          `json:"text"`
}

// content is a message's blocks. The tool sometimes prints plain text instead.
type content []block

func (c *content) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && data[0] == '"' {
		var text string
		if err := json.Unmarshal(data, &text); err != nil {
			return err
		}
		*c = content{{Type: "text", Text: text}}
		return nil
	}
	return json.Unmarshal(data, (*[]block)(c))
}

func (c content) count(kind string) int {
	n := 0
	for _, b := range c {
		if b.Type == kind {
			n++
		}
	}
	return n
}

// userMessage is one line of the tool's input.
func userMessage(uuid string, texts []string) ([]byte, error) {
	blocks := make([]block, len(texts))
	for i, t := range texts {
		blocks[i] = block{Type: "text", Text: t}
	}
	line, err := json.Marshal(map[string]any{
		"type": "user", "uuid": uuid, "parent_tool_use_id": nil,
		"message": map[string]any{"role": "user", "content": blocks},
	})
	return append(line, '\n'), err
}

// troubles is what the stream said before a turn failed.
type troubles struct {
	apiError  string // why the last request to the API failed
	resetsAt  time.Time
	limited   bool
	plan      bool
	continued bool // the session was resumed
}

// explain turns a failed result into an error people and the orchestrator can act on.
func explain(ev event, t troubles) error {
	said := strings.TrimSpace(ev.Result)
	if said == "" {
		said = strings.Join(ev.Errors, "; ")
	}
	said = redact.Secrets(said)
	if ev.Subtype == "error_max_budget_usd" {
		// The run hasn't reached its limit, or it would have been stopped for that already.
		return engines.Failed(engines.FailureOther, "Claude Code reached the cost limit it was started with, which has been raised since.")
	}
	switch t.apiError {
	case "authentication_failed", "oauth_org_not_allowed", "account_on_hold", "verification_required":
		return engines.Failed(engines.FailureSignedOut, "Claude Code isn't signed in, or its sign-in was refused: "+said)
	case "billing_error":
		return engines.Failed(engines.FailurePlanLimit, "Anthropic refused the request over billing: "+said)
	case "model_not_found":
		return engines.Failed(engines.FailureModel, "Claude Code can't use the chosen model: "+said)
	case "rate_limit":
		if t.limited || t.plan {
			return planLimit(t.resetsAt)
		}
		return engines.Failed(engines.FailureOverloaded, "Anthropic is limiting requests: "+said)
	case "overloaded", "server_error":
		return engines.Failed(engines.FailureOverloaded, "Anthropic's API is having problems: "+said)
	}
	switch ev.TerminalReason {
	case "five_hour_line_reached", "budget_exhausted":
		return planLimit(t.resetsAt)
	case "prompt_too_long", "blocking_limit", "rapid_refill_breaker":
		return engines.Failed(engines.FailureContext, "The conversation grew too long for the model.")
	}
	switch {
	case ev.APIErrorStatus == 413, t.continued && t.apiError == "invalid_request":
		return engines.Failed(engines.FailureContext, "The API no longer accepts this conversation: "+said)
	case ev.APIErrorStatus >= 500:
		return engines.Failed(engines.FailureOverloaded, "Anthropic's API is having problems: "+said)
	}
	if said == "" {
		said = ev.Subtype
	}
	return engines.Failed(engines.FailureOther, "Claude Code stopped with an error: "+said)
}

func planLimit(resetsAt time.Time) error {
	if resetsAt.IsZero() {
		return engines.Failed(engines.FailurePlanLimit, "The Claude plan has reached its usage limit.")
	}
	return engines.Failed(engines.FailurePlanLimit, fmt.Sprintf("The Claude plan has reached its usage limit, which resets on %s.", resetsAt.UTC().Format("2 January at 15:04 UTC")))
}
