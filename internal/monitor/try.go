package monitor

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

// tryWait is how long trying a monitor before it's saved waits at most, whatever
// timeoutSeconds says: a browser and the proxies in between don't wait for five minutes, and
// nginx gives up after 60 by default, before our own sentence is read.
const tryWait = 50 * time.Second

// Try asks an app report once with settings that aren't saved, and answers what came of it.
// A failed ask is an answer, not an error; an error is a refusal — settings that saving
// would refuse too, or a kind that isn't an app report — or the caller's own context ending,
// as when the browser goes away and the ask is given up. Nothing is stored: no monitor, no
// check, no problem, no run. The try itself is in the audit log, and so is each use of the
// request's secrets, as trying a request records them.
func (s *Service) Try(ctx context.Context, by domain.Actor, m domain.Monitor) (core.AppAnswer, error) {
	if m.Kind != domain.MonitorApp {
		return core.AppAnswer{}, domain.Invalid("kind", "only an app report can be tried before it's saved")
	}
	if err := validateNamed(&m, false); err != nil {
		return core.AppAnswer{}, err
	}
	if s.Apps == nil {
		return core.AppAnswer{}, errors.New("app reports can't be asked here")
	}
	if err := s.Apps.Usable(ctx, m); err != nil {
		return core.AppAnswer{}, err
	}
	// A second try of the same request is refused while the first runs, and so are more than
	// two in all: four tries through one runner used to hold all its slots for a minute. Each
	// replica counts its own, and a try whose browser went away stops counting although a runner
	// may go on with it for the app's time, which is under 20 seconds.
	s.tryMu.Lock()
	if s.trying == nil {
		s.trying = map[string]int{}
	}
	if s.trying[m.Config.Request] > 0 {
		s.tryMu.Unlock()
		return core.AppAnswer{}, domain.Conflict("This request is being tried already. Wait for its answer.")
	}
	if s.tryTotal >= 2 {
		s.tryMu.Unlock()
		return core.AppAnswer{}, domain.Conflict("Two tries are running already. Wait for one of them.")
	}
	s.trying[m.Config.Request]++
	s.tryTotal++
	s.tryMu.Unlock()
	defer func() {
		s.tryMu.Lock()
		defer s.tryMu.Unlock()
		s.trying[m.Config.Request]--
		if s.trying[m.Config.Request] == 0 {
			delete(s.trying, m.Config.Request)
		}
		s.tryTotal--
	}()
	call := id.New("try")
	if err := s.Store.AppendAudit(ctx, by, "monitor.try", "monitor", call, m.Name, map[string]string{"request": m.Config.Request}); err != nil {
		return core.AppAnswer{}, err
	}
	wait := s.TryWait
	if wait == 0 {
		wait = tryWait
	}
	seconds := int64(wait / time.Second)
	late := fmt.Sprintf("it didn't answer within %d seconds", seconds)
	setting := m.TimeoutSeconds
	note := ""
	if setting > seconds {
		note = fmt.Sprintf(". Once it's saved, it has %d", setting)
		// A runner goes on asking when nobody waits any more, and would keep one of its
		// few slots for as long as the setting says.
		m.TimeoutSeconds = seconds
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	answer, err := s.Apps.TryAsk(ctx, by, call, m)
	if err == nil {
		// Through a runner the app has less than the whole wait, so go by what the answer says.
		var given int64
		if n, _ := fmt.Sscanf(answer.Problem, "it didn't answer within %d seconds", &given); n == 1 && given < setting {
			answer.Problem += fmt.Sprintf(". Once it's saved, it has %d", setting)
		}
		return answer, nil
	}
	if errors.Is(err, context.Canceled) {
		// The browser went away: the ask is given up.
		return core.AppAnswer{}, err
	}
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() != nil {
		// The try's own wait ended. The app had less time than its setting when the
		// setting is longer than the wait, and the answer says what it will have once
		// the monitor is saved.
		return core.AppAnswer{Problem: late + note, LatencyMS: wait.Milliseconds()}, nil
	}
	return core.AppAnswer{}, err
}
