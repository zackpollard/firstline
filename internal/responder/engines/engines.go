// Package engines is what drives a model through a run. Every kind of engine has a package of
// its own below this one, and internal/providers lists them.
package engines

import (
	"context"
	"log/slog"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/store"
)

type (
	// Status is how an engine is. Its Name is the kind.
	Status = core.EngineStatus
	// Message is ready for the model to read as it is.
	Message = domain.Message
)

// Engine drives a model through one turn of a run.
type Engine interface {
	Status(ctx context.Context) Status
	// Turn delivers the messages in inbox, and any that arrive while it runs, and
	// returns when the agent is idle and inbox is empty. The caller never closes inbox.
	// The messages are ready for the model to read as they are.
	Turn(ctx context.Context, s Session, inbox <-chan Message, sink Sink) (TurnResult, error)
}

// Installer is an engine that can install what it needs. Install returns when it's done.
type Installer interface {
	Install(ctx context.Context) error
}

// Searcher is an engine that can search the web.
type Searcher interface {
	// Search looks for query once, with a cheap model if the engine has one, and otherwise with
	// model, the responder's own. limitUSD is what it may cost, and 0 means no limit. The engine
	// has a small limit of its own either way. Found says what a failed search used too.
	Search(ctx context.Context, query, model string, limitUSD float64) (Found, error)
}

// Found is what a search brought back, the best first. No results and no error means that there's
// nothing to find. All of it comes from outside.
type Found struct {
	Results []Result
	Used    TurnResult // tokens and cost
}

// Result is a page that the search itself returned, never an address that only a model wrote.
// Says is a sentence about it, written by a model, and may be empty.
type Result struct{ Title, URL, Says string }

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

// Meter is a Sink that also takes what a turn has used so far, so a long turn can be
// stopped at the cost limit and a crash doesn't hide what it spent. Engines that
// know before the turn is over report running totals.
type Meter interface {
	Used(ctx context.Context, total TurnResult) error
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

// Setup is what an engine may use.
type Setup struct {
	// Secrets has the key that people enter for the engine, under Display.SignIn.Key.Secret.
	Secrets core.Secrets
	// Tools are for an engine that calls them itself. One that speaks MCP gets an address and
	// a token with each turn.
	Tools core.Tools
	// Store is for an engine that has to keep the conversation itself.
	Store *store.Store
	// DataDir is where an engine can install its program, in a folder of its own.
	DataDir string
	// Program and Version are what FIRSTLINE_CLAUDE_BIN and FIRSTLINE_CLAUDE_VERSION say.
	Program, Version string
	Log              *slog.Logger
}

// Definition is one kind of engine. Its capabilities are:
//
//	install  the engine is an Installer
//	search   the engine is a Searcher
type Definition struct {
	integration.Info
	// New calls nobody. A missing program or key is for Status to report.
	New func(Setup) Engine
}

// Providers holds every kind of engine. internal/providers fills it.
var Providers integration.Registry[Definition]

func Register(d Definition) {
	if d.New == nil {
		panic("invalid engine: " + d.Kind + ": it needs New")
	}
	if d.Has("install") != (d.Display.Install != nil) {
		panic("invalid engine: " + d.Kind + ": install needs the text for its form")
	}
	Providers.Register(d.Info, d)
}

// Open makes all of them.
func Open(s Setup) *integration.Registry[Engine] {
	out := &integration.Registry[Engine]{}
	for _, kind := range Providers.Enum() {
		e, _ := Providers.Lookup(kind.(string))
		out.Register(e.Info, e.Provider.New(s))
	}
	return out
}
