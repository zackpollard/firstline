// Package responder runs the AI responder: it starts a run for each incident,
// keeps the conversation between the run, people and the incident's state, holds
// the run to its limits, and hands over to people when it can't go on.
package responder

import (
	"context"
	"errors"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

// Engine drives a model through one turn of a run.
type Engine interface {
	Name() string
	Status(ctx context.Context) core.EngineStatus
	// Turn delivers the messages in inbox, and any that arrive while it runs, and
	// returns when the agent is idle and inbox is empty. The caller never closes inbox.
	// The messages are ready for the model to read as they are.
	Turn(ctx context.Context, s Session, inbox <-chan domain.Message, sink Sink) (TurnResult, error)
}

// Installer is an engine that can install what it needs. Install returns when it's done.
type Installer interface {
	Install(ctx context.Context) error
}

// Session is what an engine needs for one turn. Without a MCPURL the agent gets no
// tools and the conversation isn't kept.
type Session struct {
	RunID, SessionID string
	Attempt          int
	MCPURL, Token    string
	Model            string
	SystemPrompt     string
	Recap            string  // sent first when the engine has to start a fresh session
	CostLeftUSD      float64 // what the turn may cost before it has to stop; 0 means no limit
}

type Sink interface {
	Text(ctx context.Context, text string) error // what the agent says, as it says it
}

// TurnResult is what a turn did. Engines fill in what it used for failed turns too.
type TurnResult struct {
	SessionID                 string
	Consumed                  []string // IDs of the messages the agent took in
	InputTokens, OutputTokens int64    // this turn only, cached input included
	CostUSD                   float64  // this turn only
}

// FailureKind says what went wrong with an engine, as far as it matters for what to do next.
type FailureKind string

const (
	FailureNotInstalled FailureKind = "not_installed"
	FailureSignedOut    FailureKind = "signed_out"
	FailurePlanLimit    FailureKind = "plan_limit"
	FailureModel        FailureKind = "model"      // the model doesn't exist or isn't allowed
	FailureOverloaded   FailureKind = "overloaded" // try again later
	FailureContext      FailureKind = "context"    // this conversation can't go on; a fresh one can
	FailureHung         FailureKind = "hung"
	FailureOther        FailureKind = "other"
)

// EngineError is a failed turn. Message is a sentence for people.
type EngineError struct {
	Kind    FailureKind
	Message string
}

func (e *EngineError) Error() string { return e.Message }

// Fatal reports whether trying again soon is pointless.
func (e *EngineError) Fatal() bool {
	switch e.Kind {
	case FailureNotInstalled, FailureSignedOut, FailurePlanLimit, FailureModel:
		return true
	}
	return false
}

// Failed makes an EngineError.
func Failed(kind FailureKind, message string) error {
	return &EngineError{Kind: kind, Message: message}
}

func failure(err error) *EngineError {
	if known, ok := errors.AsType[*EngineError](err); ok {
		return known
	}
	return &EngineError{Kind: FailureOther, Message: "The engine stopped working: " + err.Error()}
}

const (
	maxFailures = 2 // retries before handing over
	firstRetry  = 30 * time.Second
	secondRetry = 2 * time.Minute
)

func retryAfter(failures int) time.Duration {
	if failures == 0 {
		return firstRetry
	}
	return secondRetry
}
