package anthropic

import (
	"encoding/json"

	sdk "github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/packages/param"
)

const (
	roleUser      = "user"
	roleAssistant = "assistant"
)

// transcript is the conversation as saved. Blocks are kept as the API sent them,
// because it checks that thinking blocks come back in an unchanged conversation.
type transcript struct {
	Session string `json:"session"`
	// Prefix identifies the model, system prompt and tools the thinking blocks belong to.
	Prefix string `json:"prefix"`
	// Seen are the IDs of the messages it already holds.
	Seen     []string `json:"seen"`
	Messages []entry  `json:"messages"`
}

type entry struct {
	Role    string            `json:"role"`
	Content []json.RawMessage `json:"content"`
}

// head is the part of a block we look at.
type head struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

func headOf(raw json.RawMessage) head {
	var h head
	_ = json.Unmarshal(raw, &h) // a block without these fields isn't one we care about
	return h
}

func textBlock(text string) json.RawMessage {
	return encode(map[string]any{"type": "text", "text": text})
}

func resultBlock(callID, output string, isError bool) json.RawMessage {
	return encode(map[string]any{"type": "tool_result", "tool_use_id": callID, "content": output, "is_error": isError})
}

func encode(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err) // only strings and booleans get here
	}
	return raw
}

// say adds blocks to what the model reads next.
func (t *transcript) say(blocks ...json.RawMessage) {
	if last := len(t.Messages) - 1; last >= 0 && t.Messages[last].Role == roleUser {
		t.Messages[last].Content = append(t.Messages[last].Content, blocks...)
		return
	}
	t.Messages = append(t.Messages, entry{Role: roleUser, Content: blocks})
}

// waiting reports whether there's something the model hasn't replied to.
func (t *transcript) waiting() bool {
	return len(t.Messages) > 0 && t.Messages[len(t.Messages)-1].Role == roleUser
}

// settle answers tool calls that were cut off by a restart. The API refuses a
// conversation with unanswered calls, and the calls may have run.
func (t *transcript) settle() {
	if len(t.Messages) == 0 || t.waiting() {
		return
	}
	for _, raw := range t.Messages[len(t.Messages)-1].Content {
		if b := headOf(raw); b.Type == "tool_use" {
			t.say(resultBlock(b.ID, "Firstline was interrupted during this call, so its result is unknown. It may have run. Check before you repeat it.", true))
		}
	}
}

// rebase ties the transcript to a prefix. Thinking from under another one is refused
// by the API, so it goes; what the model said and did stays.
func (t *transcript) rebase(prefix string) {
	if t.Prefix == prefix {
		return
	}
	t.Prefix = prefix
	kept := t.Messages[:0]
	for _, m := range t.Messages {
		var blocks []json.RawMessage
		for _, raw := range m.Content {
			if kind := headOf(raw).Type; kind != "thinking" && kind != "redacted_thinking" {
				blocks = append(blocks, raw)
			}
		}
		if len(blocks) > 0 {
			kept = append(kept, entry{Role: m.Role, Content: blocks})
		}
	}
	t.Messages = kept
}

func (t *transcript) params() ([]sdk.BetaMessageParam, error) {
	out := make([]sdk.BetaMessageParam, len(t.Messages))
	for i, m := range t.Messages {
		raw, err := json.Marshal(m)
		if err != nil {
			return nil, err
		}
		out[i] = param.Override[sdk.BetaMessageParam](json.RawMessage(raw))
	}
	return out, nil
}
