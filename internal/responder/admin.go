package responder

import (
	"context"
	"fmt"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/responder/engines"
)

const (
	statusFor    = 15 * time.Second
	statusWait   = 5 * time.Second
	statusLimit  = time.Minute
	testTimeout  = 2 * time.Minute
	installLimit = 15 * time.Minute
)

// seenStatus is an engine's last answer, so that asking is cheap.
type seenStatus struct {
	at      time.Time // zero before the first
	problem string
	asking  chan struct{} // closed when the next answer is in; nil while nobody is asking
	late    bool          // and it has been waited for long enough
}

// Ready reports whether a responder could take an incident now.
func (s *Service) Ready(ctx context.Context) bool {
	set, err := s.d.Settings.Settings(ctx)
	if err != nil {
		s.d.Log.Error("can't read the responder's settings", "error", err)
		return false
	}
	sw, err := s.d.Store.ResponderSwitch(ctx)
	if err != nil || sw.OffAt != nil {
		return false
	}
	return set.Responder.Enabled && s.problem(ctx, set.Responder.Engine) == ""
}

// problem says why an engine can't work, or "". An engine can take long to answer when
// its host is in trouble, which is when paging mustn't wait for it. After statusWait its
// last answer has to do.
func (s *Service) problem(ctx context.Context, name string) string {
	engine := s.engine(name)
	if engine == nil {
		return fmt.Sprintf("This version of Firstline has no engine called %q.", name)
	}
	s.mu.Lock()
	seen := s.seen[name]
	if seen == nil {
		seen = &seenStatus{}
		s.seen[name] = seen
	}
	if !seen.at.IsZero() && s.d.Clock.Now().Sub(seen.at) < statusFor {
		defer s.mu.Unlock()
		return seen.problem
	}
	if seen.asking == nil {
		seen.asking = make(chan struct{})
		go s.ask(context.WithoutCancel(ctx), name, engine, seen)
	}
	asking, late := seen.asking, seen.late
	s.mu.Unlock()
	if !late {
		select {
		case <-asking:
		case <-ctx.Done():
		case <-time.After(statusWait):
			late = true
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if seen.asking == asking {
		seen.late = late
	}
	if seen.at.IsZero() {
		return "The responder's engine hasn't answered yet."
	}
	return seen.problem
}

func (s *Service) ask(ctx context.Context, name string, engine engines.Engine, seen *seenStatus) {
	ctx, cancel := context.WithTimeout(ctx, statusLimit)
	defer cancel()
	problem := "The responder's engine is broken."
	defer func() {
		if r := recover(); r != nil {
			s.d.Log.Error("asking an engine how it is panicked", "engine", name, "panic", r, "stack", string(debug.Stack()))
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		close(seen.asking)
		*seen = seenStatus{at: s.d.Clock.Now(), problem: problem}
	}()
	problem = problemWith(engine.Status(ctx))
}

func problemWith(st core.EngineStatus) string {
	switch {
	case st.Installing:
		return st.Title + " is being installed."
	case !st.Installed:
		return st.Title + " isn't installed."
	case !st.SignedIn:
		return st.Title + " isn't signed in."
	default:
		return st.Problem
	}
}

// Status describes the engines for the console.
func (s *Service) Status(ctx context.Context) (core.ResponderStatus, error) {
	out := core.ResponderStatus{Engines: []core.EngineStatus{}}
	set, err := s.d.Settings.Settings(ctx)
	if err != nil {
		return out, err
	}
	runs, err := s.d.Store.LiveRuns(ctx)
	if err != nil {
		return out, err
	}
	for _, r := range runs {
		if r.Status == domain.RunWorking {
			out.Running++
		}
	}
	for _, e := range s.d.Engines.List() {
		st := e.Provider.Status(ctx)
		out.Engines = append(out.Engines, st)
		if e.Kind == set.Responder.Engine {
			out.Problem = problemWith(st)
			out.Ready = set.Responder.Enabled && out.Problem == ""
		}
	}
	sw, err := s.d.Store.ResponderSwitch(ctx)
	if err != nil {
		return out, err
	}
	switch {
	case sw.OffAt != nil:
		out.OffAt = sw.OffAt
		out.Ready = false
		out.Problem = fmt.Sprintf("The responder was switched off from the command line at %s. Run firstline responder on to turn it back on.", sw.OffAt.Format(time.RFC3339))
	case !set.Responder.Enabled:
		out.Problem = "The responder is turned off in the settings."
	case s.engine(set.Responder.Engine) == nil:
		out.Problem = fmt.Sprintf("This version of Firstline has no engine called %q.", set.Responder.Engine)
	}
	return out, nil
}

// Install starts an engine's installer and returns. Status shows how it's going.
func (s *Service) Install(ctx context.Context, by domain.Actor, kind string) error {
	e, ok := s.d.Engines.Lookup(kind)
	if !ok {
		return domain.Invalid("engine", "doesn't exist in this version of Firstline")
	}
	installer, ok := e.Provider.(engines.Installer)
	if !ok || !e.Has("install") {
		return domain.Invalid("", "%s needs no installing.", e.Name)
	}
	if e.Provider.Status(ctx).Installing {
		return domain.Conflict("The responder engine is already being installed.")
	}
	if err := s.d.Store.AppendAudit(ctx, by, "responder.install", "engine", kind, kind, nil); err != nil {
		return err
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), installLimit)
		defer cancel()
		if err := installer.Install(ctx); err != nil {
			s.d.Log.Error("installing an engine failed", "engine", kind, "error", err)
		}
	}()
	return nil
}

// TestEngine asks the configured engine for one short reply, in a session of its own
// without tools.
func (s *Service) TestEngine(ctx context.Context) (string, error) {
	set, err := s.d.Settings.Settings(ctx)
	if err != nil {
		return "", err
	}
	engine := s.engine(set.Responder.Engine)
	if engine == nil {
		return "", domain.Invalid("engine", "doesn't exist in this version of Firstline")
	}
	ctx, cancel := context.WithTimeout(ctx, testTimeout)
	defer cancel()
	inbox := make(chan domain.Message, 1)
	inbox <- domain.Message{ID: "test", Body: "This is a test of the connection. Reply with one short sentence saying you're ready."}
	var said replies
	session := engines.Session{SessionID: uuid.NewString(), Model: set.Responder.Model, SystemPrompt: "You are the AI responder of an incident response platform."}
	if _, err := takeTurn(ctx, engine, session, inbox, &said); err != nil {
		return "", domain.Invalid("", "%s", failure(err).Message)
	}
	return said.String(), nil
}

// replies collects what an engine says.
type replies struct {
	mu   sync.Mutex
	said []string
}

func (r *replies) Text(_ context.Context, text string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.said = append(r.said, text)
	return nil
}

func (r *replies) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.said, "\n")
}
