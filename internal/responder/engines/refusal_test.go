package engines

import (
	"testing"
	"time"
)

func TestRefusal(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	var r Refusal
	r.Learn(Failed(FailureOverloaded, "busy"), now, time.Time{})
	if got := r.Problem(now); got != "" {
		t.Errorf("a passing problem blocks the engine: %q", got)
	}
	r.Learn(Failed(FailurePlanLimit, "used up"), now, now.Add(3*time.Hour))
	if got := r.Problem(now.Add(3*time.Hour - time.Second)); got != "used up" {
		t.Errorf("got %q before it resets", got)
	}
	if got := r.Problem(now.Add(3 * time.Hour)); got != "" {
		t.Errorf("got %q after it resets", got)
	}
	r.Learn(Failed(FailureSignedOut, "refused"), now, time.Time{})
	if r.Problem(now) != "refused" || r.Problem(now.Add(refusedFor)) != "" {
		t.Error("a refusal without an end should last for refusedFor")
	}
	r.Learn(nil, now, time.Time{})
	if r.Problem(now) != "" {
		t.Error("a turn that worked should clear it")
	}
}
