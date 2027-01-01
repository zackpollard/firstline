package relay

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/zackpollard/firstline/internal/version"
)

const (
	// A relay that nobody uses asks Apple now and then, so that a key that was revoked is noticed
	// before the page that needs it.
	whenQuiet = time.Hour
	// Whatever it refuses, it goes on refusing until somebody does something. A lost connection comes back.
	whenRefused = 5 * time.Minute
	whenLost    = time.Minute
	patience    = 3 * time.Minute
)

// health is how this relay gets on with Apple. It goes by the messages that pass, and by a question
// of its own when there are none.
type health struct {
	mu      sync.Mutex
	last    time.Time // when Apple was last asked for anything
	problem string
	since   time.Time // when the problem began
	refused bool      // it's about this relay, so waiting doesn't help
}

// saw takes what came of a message. A phone that's gone isn't the relay's problem.
func (h *health) saw(err error, now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.last = now
	said, answered := errors.AsType[refusal](err)
	mine := answered && (said.status == http.StatusForbidden || said.reason == "BadTopic" ||
		said.reason == "MissingProviderToken" || said.reason == "TopicDisallowed" ||
		said.reason == "TooManyProviderTokenUpdates")
	if err == nil || answered && !mine && said.status < 500 {
		h.problem, h.since, h.refused = "", time.Time{}, false
		return
	}
	if h.problem == "" {
		h.since = now
	}
	h.problem, h.refused = err.Error(), mine
}

func (h *health) state(now time.Time) (ok bool, problem string, since time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.problem == "" || !h.refused && now.Sub(h.since) < patience, h.problem, h.since
}

func (h *health) due(now time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	wait := whenQuiet
	if h.problem != "" {
		wait = whenLost
	}
	if h.refused {
		wait = whenRefused
	}
	return h.last.IsZero() || now.Sub(h.last) >= wait
}

func (r *Relay) healthz(w http.ResponseWriter, _ *http.Request) {
	ok, problem, since := r.health.state(r.clock.Now())
	status, v := http.StatusOK, map[string]any{"ok": ok, "version": version.Version}
	if problem != "" {
		v["problem"], v["since"] = problem, since.UTC().Format(time.RFC3339)
	}
	if !ok {
		status = http.StatusServiceUnavailable
	}
	answer(w, status, v)
}

// noPhone is a token that no phone has. Apple only says so to a relay whose key it accepts.
var noPhone = phone{Token: strings.Repeat("0", 64)}

// ask finds out whether Apple still accepts this relay, if nothing has said so lately.
func (r *Relay) ask(ctx context.Context) {
	if !r.health.due(r.clock.Now()) {
		return
	}
	before, _, _ := r.health.state(r.clock.Now())
	err := r.apple.send(ctx, noPhone, wrap(nil, false), time.Time{})
	if ctx.Err() != nil {
		return
	}
	r.health.saw(err, r.clock.Now())
	if ok, problem, _ := r.health.state(r.clock.Now()); !ok {
		r.log.Error("Apple doesn't take messages from this relay", "problem", problem)
	} else if !before {
		r.log.Info("Apple takes messages from this relay again")
	}
}
