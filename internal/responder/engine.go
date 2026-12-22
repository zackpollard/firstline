// Package responder runs the AI responder: it starts a run for each incident,
// keeps the conversation between the run, people and the incident's state, holds
// the run to its limits, and hands over to people when it can't go on.
package responder

import (
	"errors"
	"time"

	"github.com/zackpollard/firstline/internal/responder/engines"
)

func failure(err error) *engines.EngineError {
	if known, ok := errors.AsType[*engines.EngineError](err); ok {
		return known
	}
	return &engines.EngineError{Kind: engines.FailureOther, Message: "The engine stopped working: " + err.Error()}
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
