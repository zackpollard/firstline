package responder

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

const (
	statusFor    = 15 * time.Second
	testTimeout  = 2 * time.Minute
	installLimit = 15 * time.Minute
)

// seenStatus is the last answer from an engine, so that asking is cheap.
type seenStatus struct {
	engine  string
	at      time.Time
	problem string
}

// Ready reports whether a responder could take an incident now.
func (s *Service) Ready(ctx context.Context) bool {
	set, err := s.d.Settings.Settings(ctx)
	if err != nil {
		s.d.Log.Error("can't read the responder's settings", "error", err)
		return false
	}
	return set.Responder.Enabled && s.problem(ctx, set.Responder.Engine) == ""
}

// problem says why an engine can't work, or "".
func (s *Service) problem(ctx context.Context, name string) string {
	now := s.d.Clock.Now()
	s.mu.Lock()
	seen := s.seen
	s.mu.Unlock()
	if seen.engine == name && now.Sub(seen.at) < statusFor {
		return seen.problem
	}
	engine := s.engine(name)
	if engine == nil {
		return fmt.Sprintf("This version of Firstline has no engine called %q.", name)
	}
	problem := problemWith(engine.Status(ctx))
	s.mu.Lock()
	s.seen = seenStatus{engine: name, at: now, problem: problem}
	s.mu.Unlock()
	return problem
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
	for _, e := range s.d.Engines {
		st := e.Status(ctx)
		out.Engines = append(out.Engines, st)
		if e.Name() == set.Responder.Engine {
			out.Problem = problemWith(st)
			out.Ready = set.Responder.Enabled && out.Problem == ""
		}
	}
	switch {
	case !set.Responder.Enabled:
		out.Problem = "The responder is turned off in the settings."
	case s.engine(set.Responder.Engine) == nil:
		out.Problem = fmt.Sprintf("This version of Firstline has no engine called %q.", set.Responder.Engine)
	}
	return out, nil
}

// InstallClaudeCode starts the installer and returns. Status shows how it's going.
func (s *Service) InstallClaudeCode(ctx context.Context, by domain.Actor) error {
	for _, e := range s.d.Engines {
		installer, ok := e.(Installer)
		if !ok {
			continue
		}
		if e.Status(ctx).Installing {
			return fmt.Errorf("%w: it's already being installed", domain.ErrConflict)
		}
		if err := s.d.Store.AppendAudit(ctx, by, "responder.install", "engine", e.Name(), nil); err != nil {
			return err
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), installLimit)
			defer cancel()
			if err := installer.Install(ctx); err != nil {
				s.d.Log.Error("installing an engine failed", "engine", e.Name(), "error", err)
			}
		}()
		return nil
	}
	return domain.Invalid("", "No engine here needs installing.")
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
	session := Session{SessionID: uuid.NewString(), Model: set.Responder.Model, SystemPrompt: "You are the AI responder of an incident response platform."}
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
