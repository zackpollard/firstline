package anthropic

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime/debug"
	"slices"

	sdk "github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/packages/param"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/responder/engines"
	"github.com/zackpollard/firstline/internal/responder/engines/internal/models"
)

const (
	maxTokens = 16000
	// maxReply is for a turn without tools. A review that rewrites a full runbook takes up to about
	// 5,000 with its thinking. More than this would cost over a review's $0.25 with the dearest model.
	maxReply = 6000

	// Once a request is this long, the API leaves out old tool output. It has to be the
	// API that does it: taking it out here would invalidate the model's own thinking.
	trimAbove     = 120_000
	trimKeep      = 10
	trimAtLeast   = 20_000
	trimToolUses  = sdk.AnthropicBetaContextManagement2025_06_27
	betaFallbacks = sdk.AnthropicBetaServerSideFallback2026_07_01
)

// conversation is one turn of a run in progress.
type conversation struct {
	e      *Engine
	client sdk.Client
	model  string
	system string
	sink   engines.Sink

	runID   string // empty for a test, which has no tools and isn't saved
	token   string // hashed; it stops being the run's once someone else takes over
	caller  core.ToolCaller
	tools   []sdk.BetaToolUnionParam
	t       transcript
	resumed bool // the transcript holds earlier work

	res engines.TurnResult
}

// load picks up the saved conversation and the tools this run may see.
func (c *conversation) load(ctx context.Context, s engines.Session) error {
	run, err := c.e.c.Store.Run(ctx, s.RunID)
	if err != nil {
		return err
	}
	c.runID, c.token = run.ID, id.Hash(s.Token)
	c.caller = core.ToolCaller{Actor: domain.AgentActor(run.ID), IncidentID: run.IncidentID, RunID: run.ID, TokenHash: c.token, Mode: run.Mode}
	specs, err := c.e.c.Tools.List(ctx, c.caller)
	if err != nil {
		return err
	}
	// The same tools in the same order keep the API's cache useful.
	slices.SortFunc(specs, func(a, b domain.ToolSpec) int { return cmp.Compare(a.Name, b.Name) })
	for _, spec := range specs {
		c.tools = append(c.tools, sdk.BetaToolUnionParam{OfTool: &sdk.BetaToolParam{
			Name: spec.Name, Description: sdk.String(spec.Description),
			InputSchema: param.Override[sdk.BetaToolInputSchemaParam](spec.Schema),
		}})
	}

	saved, err := c.e.c.Store.Transcript(ctx, run.ID)
	if err != nil {
		return err
	}
	if saved != "" {
		if err := json.Unmarshal([]byte(saved), &c.t); err != nil {
			return err
		}
	}
	if c.t.Session != s.SessionID {
		c.t = transcript{Session: s.SessionID}
		if s.Recap != "" {
			c.t.say(textBlock(s.Recap))
		}
	}
	c.resumed = len(c.t.Seen) > 0
	c.t.settle()
	tools, err := json.Marshal(c.tools)
	if err != nil {
		return err
	}
	c.t.rebase(id.Hash(c.model + "\x00" + c.system + "\x00" + string(tools)))
	return nil
}

func (c *conversation) save(ctx context.Context) error {
	if c.runID == "" {
		return nil
	}
	raw, err := json.Marshal(c.t)
	if err != nil {
		return err
	}
	if err := c.e.c.Store.PutTranscript(ctx, c.runID, c.token, string(raw)); err != nil {
		return superseded(err)
	}
	return nil
}

// listen adds every message that has arrived to the conversation, except one it already
// holds that was sent again after a failure. It returns the IDs of them all.
func (c *conversation) listen(inbox <-chan domain.Message) (heard []string) {
	for {
		select {
		case m := <-inbox:
			heard = append(heard, m.ID)
			if !slices.Contains(c.t.Seen, m.ID) {
				c.t.Seen = append(c.t.Seen, m.ID)
				c.t.say(textBlock(m.Body))
			}
		default:
			return heard
		}
	}
}

// run goes back and forth until the model has nothing more to do and nobody has
// said anything new. The conversation is saved before and after every step.
func (c *conversation) run(ctx context.Context, inbox <-chan domain.Message) error {
	for {
		heard := c.listen(inbox)
		if err := c.save(ctx); err != nil {
			return err
		}
		if !c.t.waiting() {
			c.res.Consumed = append(c.res.Consumed, heard...)
			return nil
		}
		reply, err := c.ask(ctx)
		if err != nil {
			return err
		}
		c.res.Consumed = append(c.res.Consumed, heard...)
		cutOff := reply.StopReason == sdk.BetaStopReasonMaxTokens
		if len(reply.Content) == 0 {
			if cutOff {
				return engines.Failed(engines.FailureOther, "The model's reply was cut off before it said anything.")
			}
			return nil
		}
		calls, err := c.hear(ctx, reply)
		if err != nil {
			return err
		}
		if err := c.save(ctx); err != nil {
			return err
		}
		for _, call := range calls {
			if cutOff {
				c.t.say(resultBlock(call.ID, "Not run: your reply was cut off because it was too long, so this call may be incomplete.", true))
				continue
			}
			result, err := c.call(ctx, call)
			if err != nil {
				return err
			}
			c.t.say(result)
		}
		if c.runID == "" && cutOff {
			return engines.Failed(engines.FailureOther, "The review was too long.")
		}
		if cutOff && len(calls) == 0 {
			c.t.say(textBlock("Your reply was cut off because it was too long. Carry on from where it stopped."))
		}
	}
}

// hear takes in a reply: what it says goes to the sink, and its tool calls are returned.
func (c *conversation) hear(ctx context.Context, reply *sdk.BetaMessage) ([]sdk.BetaToolUseBlock, error) {
	said := entry{Role: roleAssistant}
	var calls []sdk.BetaToolUseBlock
	for _, b := range reply.Content {
		raw, err := json.Marshal(b.ToParam())
		if err != nil {
			return nil, err
		}
		said.Content = append(said.Content, raw)
		switch b := b.AsAny().(type) {
		case sdk.BetaTextBlock:
			if err := c.sink.Text(ctx, b.Text); err != nil {
				return nil, err
			}
		case sdk.BetaThinkingBlock:
			// The reasoning itself is never returned. Any text is a note on what comes next.
			if b.Thinking == "" {
				continue
			}
			if err := c.sink.Text(ctx, b.Thinking); err != nil {
				return nil, err
			}
		case sdk.BetaToolUseBlock:
			calls = append(calls, b)
		}
	}
	c.t.Messages = append(c.t.Messages, said)
	return calls, nil
}

func (c *conversation) ask(ctx context.Context) (*sdk.BetaMessage, error) {
	messages, err := c.t.params()
	if err != nil {
		return nil, err
	}
	cached := sdk.NewBetaCacheControlEphemeralParam()
	params := sdk.BetaMessageNewParams{
		Model: c.model, MaxTokens: maxTokens, Messages: messages, Tools: c.tools,
		// One cache entry ends after the tools and system prompt, the other moves along
		// with the conversation.
		System:       []sdk.BetaTextBlockParam{{Text: c.system, CacheControl: cached}},
		CacheControl: cached,
		ContextManagement: sdk.BetaContextManagementConfigParam{Edits: []sdk.BetaContextManagementConfigEditUnionParam{
			{OfClearToolUses20250919: &sdk.BetaClearToolUses20250919EditParam{
				Trigger:      sdk.BetaClearToolUses20250919EditTriggerUnionParam{OfInputTokens: &sdk.BetaInputTokensTriggerParam{Value: trimAbove}},
				Keep:         sdk.BetaToolUsesKeepParam{Value: trimKeep},
				ClearAtLeast: sdk.BetaInputTokensClearAtLeastParam{Value: trimAtLeast},
			}},
		}},
		// Logs of an attack can look like one. Another model gets to answer before the
		// responder gives up.
		Fallbacks: sdk.BetaFallbacksParamOfDefault(),
		Betas:     []sdk.AnthropicBeta{trimToolUses, betaFallbacks},
	}
	if c.runID == "" {
		// A turn without tools is one short reply, and an update along the way would spoil it.
		params.MaxTokens = maxReply
	} else if models.AskForUpdates(c.model) {
		params.Thinking = sdk.BetaThinkingConfigParamUnion{OfAdaptive: &sdk.BetaThinkingConfigAdaptiveParam{Display: sdk.BetaThinkingConfigAdaptiveDisplayUpdates}}
		params.Betas = append(params.Betas, sdk.AnthropicBetaThinkingDisplayUpdates2026_08_18)
	}
	reply, err := c.client.Beta.Messages.New(ctx, params)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, explain(err, c.model, c.resumed)
	}
	c.count(reply)
	if meter, ok := c.sink.(engines.Meter); ok {
		if err := meter.Used(ctx, c.res); err != nil {
			return nil, err
		}
	}
	switch reply.StopReason {
	case sdk.BetaStopReasonRefusal:
		return nil, engines.Failed(engines.FailureOther, "The model declined to go on with this incident.")
	case sdk.BetaStopReasonModelContextWindowExceeded:
		return nil, engines.Failed(engines.FailureContext, "The conversation grew too long for the model.")
	}
	return reply, nil
}

func (c *conversation) count(reply *sdk.BetaMessage) {
	u := reply.Usage
	c.res.InputTokens += u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens
	c.res.OutputTokens += u.OutputTokens
	c.res.CostUSD += models.Cost(reply.Model, u)
}

// call runs one tool. An error means the turn can't go on; anything the model can
// deal with is part of the result.
func (c *conversation) call(ctx context.Context, call sdk.BetaToolUseBlock) (json.RawMessage, error) {
	// The MCP server checks the token on every call for Claude Code. Here that's up to us.
	if _, err := c.e.c.Store.RunByTokenHash(ctx, c.token); err != nil {
		return nil, superseded(err)
	}
	out, err := c.invoke(ctx, call.Name, json.RawMessage(call.JSON.Input.Raw()))
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return resultBlock(call.ID, c.problem(call.Name, err), true), nil
	}
	return resultBlock(call.ID, out.ForModel(call.Name), out.IsError), nil
}

// invoke waits for a tool no longer than the turn lasts. A call that has started runs to
// its end without us and is recorded, and the next attempt hears about it.
func (c *conversation) invoke(ctx context.Context, tool string, args json.RawMessage) (core.ToolOutcome, error) {
	type answer struct {
		out core.ToolOutcome
		err error
	}
	answers := make(chan answer, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				answers <- answer{err: fmt.Errorf("panic: %v\n%s", r, debug.Stack())}
			}
		}()
		out, err := c.e.c.Tools.Invoke(ctx, c.caller, tool, args)
		answers <- answer{out, err}
	}()
	select {
	case a := <-answers:
		return a.out, a.err
	case <-ctx.Done():
		return core.ToolOutcome{}, ctx.Err()
	}
}

// superseded explains the errors that mean this attempt no longer owns its run.
func superseded(err error) error {
	if errors.Is(err, domain.ErrConflict) || errors.Is(err, domain.ErrNotFound) {
		return fmt.Errorf("the run ended or was taken over: %w", err)
	}
	return err
}

func (c *conversation) problem(tool string, err error) string {
	if _, invalid := errors.AsType[*domain.InvalidError](err); invalid ||
		errors.Is(err, domain.ErrNotFound) || errors.Is(err, domain.ErrConflict) || errors.Is(err, domain.ErrForbidden) {
		// The reason can name checks and other things from outside.
		return "The call was refused.\n" + redact.Untrusted("reason", err.Error())
	}
	c.e.c.Log.Error("a tool couldn't be run", "tool", tool, "run", c.runID, "error", err)
	return "Firstline couldn't run this tool because of a problem of its own."
}
