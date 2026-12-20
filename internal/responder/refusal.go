package responder

import (
	"errors"
	"sync"
	"time"
)

// refusedFor is how long a refusal counts when nobody said when it ends.
const refusedFor = 15 * time.Minute

// Refusal remembers that an engine's sign-in or plan was turned away, so its status
// says so and new incidents go to people meanwhile.
type Refusal struct {
	mu     sync.Mutex
	reason string
	until  time.Time
}

// Learn takes the outcome of a turn. Success clears an earlier refusal, and failures
// of other kinds say nothing about the next incident.
func (r *Refusal) Learn(err error, now, until time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err == nil {
		r.reason = ""
		return
	}
	failed, ok := errors.AsType[*EngineError](err)
	if !ok || failed.Kind != FailureSignedOut && failed.Kind != FailurePlanLimit {
		return
	}
	if !until.After(now) {
		until = now.Add(refusedFor)
	}
	r.reason, r.until = failed.Message, until
}

// Forget drops the refusal, because the credentials changed.
func (r *Refusal) Forget() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reason = ""
}

// Problem is the refusal if it still stands, or "".
func (r *Refusal) Problem(now time.Time) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !now.Before(r.until) {
		return ""
	}
	return r.reason
}
