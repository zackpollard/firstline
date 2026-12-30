package run

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zackpollard/firstline/internal/plugin/api"
	"github.com/zackpollard/firstline/internal/plugin/cage"
)

const (
	// longest is how long any call may take, whatever its family or its caller allows.
	longest = 2 * time.Minute
	// grace is how long code has to stop once it's told to. Then its process is killed.
	grace = time.Second

	mostCrash = 4 << 10
	mostText  = 2 << 10
	mostField = 64
)

// Session is one provider with its settings. Its code has a memory of its own there, which lasts
// until the session is closed, or the process ends. It does one call at a time.
type Session struct {
	plugin  *Plugin
	opening api.Opening
	family  *api.Family

	busy chan struct{} // full while a call runs. Whoever filled it has what follows
	pr   *process      // that has this session open
	id   uint32

	mu    sync.Mutex
	state json.RawMessage
	said  string
}

// Open begins a session. The code starts with the first call.
func (p *Plugin) Open(o api.Opening) *Session {
	return &Session{plugin: p, opening: o, family: api.FamilyOf(o.Family), busy: make(chan struct{}, 1), state: o.State}
}

// State is what the code wants to find at its next call. It's from the last call that ended with an
// answer or a problem.
func (s *Session) State() json.RawMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// Said returns what the last call wrote with console.log. It's for the plugin's page and no log.
func (s *Session) Said() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.said
}

// Close frees what the session holds in the process. If a call of it runs, that one ends first.
func (s *Session) Close() {
	s.busy <- struct{}{}
	defer func() { <-s.busy }()
	s.leave()
}

func (s *Session) leave() {
	pr, id := s.pr, s.id
	if s.pr = nil; pr == nil {
		return
	}
	pr.mu.Lock()
	delete(pr.turns, id)
	pr.mu.Unlock()
	// The process may be busy with a large message for somebody else. That's no reason to end it, and
	// nobody has to wait for this.
	go func() {
		if pr.send(writeTime, kClose, id, 0, nil, nil) != nil {
			pr.end()
		}
	}()
}

// Call is one function to run.
type Call struct {
	Fn string
	// In becomes JSON, and Text is a text called body in it, for a message that isn't small. Both
	// can be nil.
	In   any
	Text []byte
	// Scope is what the call may ask for. Without one that's nothing.
	Scope *Scope
	// Until is when the code's part of the time ends. Left out, it's as large a part of what ctx has as
	// the family's. Whoever runs a page's code a second time in one attempt gives both the same, because
	// a part of what's left would take the time for the page's plain form.
	Until time.Time
}

// Do runs one function, and returns what it returned as JSON for one of the readers in api. An error
// is an *api.Problem if the code had something to say, an *api.Crash if there's a mistake in it, or
// what happened to its process or its time.
//
// The call has the time of its family, or less if ctx ends earlier. If the process ends under it,
// somebody else's call may have done that, so it runs once more, alone, unless its first try had
// changed something by then.
func (s *Session) Do(ctx context.Context, c Call) (api.Raw, error) {
	if s.family == nil {
		return nil, errors.New("there's no such family of plugins")
	}
	if len(c.Text) > api.MessageSize {
		return nil, errors.New("the message has more than 1 MB")
	}
	if !s.family.Requests {
		c.Scope = nil // whatever the caller gave it
	}
	whole, cancel := context.WithTimeout(ctx, min(s.family.Time, longest))
	defer cancel()
	if c.Until.IsZero() {
		now := time.Now()
		end, _ := whole.Deadline()
		c.Until = now.Add(time.Duration(float64(end.Sub(now)) * float64(s.family.Code) / float64(s.family.Time)))
	}
	code, cancel := context.WithDeadline(whole, c.Until)
	defer cancel()
	select {
	case s.busy <- struct{}{}:
		defer func() { <-s.busy }()
	case <-code.Done():
		return nil, context.Cause(code)
	}
	in, err := json.Marshal(c.In)
	if err != nil {
		return nil, err
	}
	if c.In == nil {
		in = nil
	}
	call := calling{Fn: c.Fn, In: in, Text: c.Text != nil}
	out, err := s.try(whole, code, call, c, false)
	if _, others := errors.AsType[*besides](err); (others || errors.Is(err, ErrGone)) && code.Err() == nil && c.Scope.untouched() {
		c.Scope.reset()
		out, err = s.try(whole, code, call, c, true)
	}
	if crash, ok := errors.AsType[*besides](err); ok {
		return nil, &api.Crash{Text: crash.text}
	}
	if errors.Is(err, ErrGone) && code.Err() != nil {
		return nil, context.Cause(code) // that's why it's gone
	}
	return out, err
}

// besides is a crash that the calls beside this one may have caused, so it runs once more without them.
type besides struct{ text string }

func (*besides) Error() string { return "the plugin has a mistake in it, or another call of it does" }

func (s *Session) try(whole, code context.Context, call calling, c Call, alone bool) (api.Raw, error) {
	s.keep("", nil)
	h := s.plugin.host
	// Pages and what somebody writes in a chat come from channels.
	w := &waiter{plugin: s.plugin, page: s.family.Name == "channel", alone: alone}
	pr, err := h.acquire(code, w)
	if err != nil {
		return nil, err
	}
	defer h.release(w)
	if s.pr != pr {
		s.leave()
		s.pr, s.id = pr, pr.sessions.Add(1)
		o := s.opening
		o.State = s.State()
		if pr.send(patience(code), kOpen, s.id, 0, o, nil) != nil {
			pr.end()
			return nil, ErrGone
		}
	}
	t := s.begin()
	defer s.over(t)
	if err := s.tell(code, t, kCall, call, c.Text); err != nil {
		return nil, err
	}
	return s.talk(whole, code, t, c.Scope)
}

// begin makes the next call the one that the child can speak about, and over says that it's the last
// one no longer.
func (s *Session) begin() *turn {
	s.pr.mu.Lock()
	defer s.pr.mu.Unlock()
	call := uint32(1)
	if last := s.pr.turns[s.id]; last != nil {
		call = last.call + 1
	}
	t := newTurn(call)
	s.pr.turns[s.id] = t
	return t
}

func (s *Session) over(t *turn) {
	s.pr.mu.Lock()
	defer s.pr.mu.Unlock()
	t.due = 0
}

// tell sends a frame about the running call. From then on one more of the child's is due.
func (s *Session) tell(code context.Context, t *turn, is kind, head any, body []byte) error {
	s.pr.mu.Lock()
	t.due++
	s.pr.mu.Unlock()
	if s.pr.send(patience(code), is, s.id, t.call, head, body) != nil {
		s.pr.end()
		return ErrGone
	}
	return nil
}

// patience is how long a child may take to read a frame. A call whose time is over doesn't wait longer
// than that for one that has stopped reading.
func patience(code context.Context) time.Duration {
	end, ok := code.Deadline()
	if !ok {
		return writeTime
	}
	return min(writeTime, max(0, time.Until(end))+grace)
}

// talk answers what the running call asks for, until it's done.
func (s *Session) talk(whole, code context.Context, t *turn, scope *Scope) (api.Raw, error) {
	calculating := time.NewTimer(api.Calculating)
	defer calculating.Stop()
	had, known := worked(s.pr.pid)
	company := s.company()
	over := code.Done()
	var why error // it was stopped, and this is what that means
	var late <-chan time.Time
	stop := func(because error) error {
		calculating.Stop()
		why, over, late = because, nil, time.After(grace)
		if s.tell(code, t, kStop, nil, nil) != nil {
			return why
		}
		return nil
	}
	for {
		var err error
		select {
		case f := <-t.in:
			if f.kind == kDone {
				out, err := s.finish(f)
				if why != nil {
					return nil, why
				}
				return out, err
			}
			if why != nil { // it asked before it heard that it should stop
				continue
			}
			var ask api.Ask
			if json.Unmarshal(f.head, &ask) != nil {
				s.pr.end()
				return nil, ErrGone
			}
			answer, body, mistake := scope.serve(whole, code, ask, f.body)
			switch {
			case mistake != nil:
				err = stop(mistake)
			case code.Err() != nil:
				err = stop(context.Cause(code))
			default:
				err = s.tell(code, t, kAnswer, answer, body)
				calculating.Reset(api.Calculating)
				had, known = worked(s.pr.pid)
				company = s.company()
			}
		case <-calculating.C:
			// That was the clock. On a busy computer the process may have had much less of a processor,
			// and then the code isn't at fault. It still has no more than the call's time. If nobody can
			// say it any more, the process has just ended, and that comes next.
			if has, still := worked(s.pr.pid); known && (!still || has-had < api.Calculating) {
				calculating.Reset(max(api.Calculating-(has-had), 50*time.Millisecond))
				continue
			}
			// A script stops when it's told to. A module doesn't, so this ends its process, and then it has
			// to be the right one.
			var because error = &api.Crash{Text: "it calculated for more than 2 seconds"}
			if s.plugin.role == cage.Module && (company.now > 1 || company != s.company()) {
				because = &besides{"it calculated for more than 2 seconds, or another call beside it did"}
			}
			err = stop(because)
		case <-over:
			err = stop(context.Cause(code))
		case <-late:
			s.pr.end()
			<-s.pr.gone
			return nil, why
		case <-s.pr.gone:
			if why != nil {
				return nil, why
			}
			select {
			case f := <-t.in: // the last thing it said
				if f.kind == kDone {
					return s.finish(f)
				}
			default:
			}
			return nil, ErrGone
		}
		if err != nil {
			return nil, err
		}
	}
}

// company is how many calls a process has now, and how many it ever had.
type company struct{ now, ever int }

func (s *Session) company() company {
	h := s.plugin.host
	h.mu.Lock()
	defer h.mu.Unlock()
	return company{s.pr.calls, s.pr.ever}
}

// finish reads the end of a call. The child may be anybody's by now, so what it says is cut to what
// honest code could have said.
func (s *Session) finish(f frame) (api.Raw, error) {
	var d done
	if json.Unmarshal(f.head, &d) != nil {
		s.pr.end()
		return nil, ErrGone
	}
	if !s.family.State || len(d.State) > api.StateSize {
		d.State = nil
	}
	s.keep(tidy(d.Said, api.LogSize), d.State)
	if d.Crash != nil {
		crash := crashed(*d.Crash)
		if d.Short {
			return nil, &besides{"it got less memory than it may have, because other calls had the rest\n" + crash.Text}
		}
		return nil, crash
	}
	if p := d.Problem; p != nil {
		if !slices.Contains(api.ProblemKinds(), p.Kind) {
			p.Kind = "other"
		}
		p.Text, p.Field = tidy(p.Text, mostText), tidy(p.Field, mostField)
		p.Code, p.After = min(max(p.Code, 0), 999), min(max(p.After, 0), longestAfter)
		return nil, p
	}
	return f.body, nil
}

// keep notes what the last call wrote, and what the next one wants to find if that's something new.
func (s *Session) keep(said string, state json.RawMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.said = said; len(state) > 0 {
		s.state = state
	}
}

func tidy(text string, most int) string {
	return strings.ToValidUTF8(text[:min(len(text), most)], "")
}
