package responder

import (
	"context"
	"fmt"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/redact"
)

// inboxSize bounds how many messages wait for an engine. More stay in the database.
const inboxSize = 64

// turn is an engine at work in this process.
type turn struct {
	run   domain.Run
	ctx   context.Context
	stop  context.CancelFunc
	used  usage
	inbox chan domain.Message
	sent  map[string]bool // only the tick touches it
	first []string        // the queued messages it started with
}

// current returns the turn behind a working run, or nil when nothing here is
// working on it.
func (s *Service) current(run domain.Run) *turn {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.turns[run.ID]
	if t == nil || t.run.Attempt != run.Attempt || t.run.Turns != run.Turns || t.ctx.Err() != nil {
		return nil
	}
	return t
}

func (s *Service) cancel(runID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t := s.turns[runID]; t != nil {
		t.stop()
	}
}

// cancelStale stops turns whose run ended or moved on, for example because someone
// stopped it through another replica.
func (s *Service) cancelStale(live []domain.Run) {
	working := map[string]int{}
	for _, r := range live {
		if r.Status == domain.RunWorking {
			working[r.ID] = r.Attempt
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for runID, t := range s.turns {
		if attempt, ok := working[runID]; !ok || attempt != t.run.Attempt {
			t.stop()
		}
	}
}

// startTurns gives runs with something to hear a turn, oldest first, up to the
// limit on how many work at once.
func (s *Service) startTurns(ctx context.Context, set domain.Settings, w *wake) error {
	if !set.Responder.Enabled {
		return nil
	}
	runs, err := s.d.Store.LiveRuns(ctx)
	if err != nil {
		return err
	}
	working := 0
	for _, run := range runs {
		if run.Status == domain.RunWorking {
			working++
		}
	}
	for _, run := range runs {
		if run.Status == domain.RunWorking {
			continue
		}
		started, err := s.startTurn(ctx, set, run, working < set.Responder.MaxConcurrent, w)
		if moved(err) != nil {
			return fmt.Errorf("run %s: %w", run.ID, err)
		}
		if started {
			working++
		}
	}
	return nil
}

func (s *Service) startTurn(ctx context.Context, set domain.Settings, run domain.Run, room bool, w *wake) (bool, error) {
	if run.NextAt != nil && s.d.Clock.Now().Before(*run.NextAt) {
		w.at(*run.NextAt)
		return false, nil
	}
	inc, err := s.d.Store.Incident(ctx, run.IncidentID)
	if err != nil || !inc.Status.Open() {
		return false, err
	}
	_, briefed, err := s.d.Store.LastRunMessage(ctx, run.ID, domain.MessageBrief)
	if err != nil {
		return false, err
	}
	if briefed {
		pending, err := s.d.Store.PendingMessages(ctx, run)
		if err != nil {
			return false, err
		}
		if len(pending) == 0 {
			return false, s.park(ctx, run, w)
		}
	}
	if !room {
		if run.Status == domain.RunQueued {
			return false, nil
		}
		return false, s.d.Store.Tx(ctx, func(ctx context.Context) error {
			if err := s.d.Store.QueueRun(ctx, run.ID); err != nil {
				return err
			}
			return s.runChanged(ctx, run)
		})
	}
	// It may have reached a limit since this tick looked, or handing it over failed.
	if why, err := s.overLimit(ctx, set.Responder, &run, nil, w); err != nil || why != "" {
		if err != nil {
			return false, err
		}
		return false, s.handOver(ctx, run, why)
	}
	engine := s.engine(run.Engine)
	if engine == nil {
		return false, s.handOver(ctx, run, fmt.Sprintf("This version of Firstline has no engine called %q.", run.Engine))
	}
	return true, s.launch(ctx, set, run, inc, engine, briefed)
}

// park leaves a run waiting until a message arrives or one scheduled for later is due.
func (s *Service) park(ctx context.Context, run domain.Run, w *wake) error {
	at, err := s.d.Store.NextMessageAt(ctx, run.IncidentID)
	if err != nil {
		return err
	}
	if at != nil {
		w.at(*at)
	}
	if run.Status == domain.RunWaiting {
		return nil
	}
	return s.d.Store.Tx(ctx, func(ctx context.Context) error {
		if err := s.d.Store.ParkRun(ctx, run.ID); err != nil {
			return err
		}
		return s.runChanged(ctx, run)
	})
}

// launch claims the run and starts the engine once that has committed. The turn is
// registered first, so a person who stops the run the moment it's claimed finds it.
func (s *Service) launch(ctx context.Context, set domain.Settings, run domain.Run, inc domain.Incident, engine Engine, briefed bool) error {
	t := &turn{run: run, inbox: make(chan domain.Message, inboxSize), sent: map[string]bool{}}
	t.run.Status = domain.RunWorking
	t.used.since = s.d.Clock.Now()
	t.ctx, t.stop = context.WithCancel(ctx)
	s.register(t)
	o, err := s.claim(ctx, set, run, inc, briefed)
	if err != nil {
		t.stop()
		s.forget(t)
		return err
	}
	t.first = o.queued
	for _, m := range o.messages {
		t.inbox <- m
		t.sent[m.ID] = true
	}
	session := Session{
		RunID: run.ID, SessionID: run.SessionID, Attempt: run.Attempt, MCPURL: s.d.MCPURL, Token: o.token,
		Model: run.Model, SystemPrompt: systemPrompt(set.Responder), Recap: o.recap,
	}
	s.inTurn.Go(func() { s.play(t, engine, session) })
	return nil
}

func (s *Service) register(t *turn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.turns[t.run.ID] = t
}

func (s *Service) forget(t *turn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.turns[t.run.ID] == t {
		delete(s.turns, t.run.ID)
	}
}

// opening is what a turn starts with.
type opening struct {
	token    string
	recap    string
	messages []domain.Message // ready for the model
	queued   []string         // the IDs of those that came from the queue
}

// claim moves the run to working and gathers what the agent should hear, in one
// transaction. ErrConflict means there's nothing left to do here.
func (s *Service) claim(ctx context.Context, set domain.Settings, run domain.Run, inc domain.Incident, briefed bool) (opening, error) {
	o := opening{token: id.Token("flr_")}
	err := s.d.Store.Tx(ctx, func(ctx context.Context) (err error) {
		if err := s.d.Store.ClaimRun(ctx, run, id.Hash(o.token)); err != nil {
			return err
		}
		if !briefed {
			if err := s.sendBrief(ctx, set, run, inc); err != nil {
				return err
			}
		}
		if run.Failures > 0 {
			note, err := s.restartNote(ctx, run)
			if err != nil {
				return err
			}
			o.messages = append(o.messages, note)
		}
		if run.Turns > 0 || run.Attempt > 0 {
			if o.recap, err = s.recap(ctx, inc); err != nil {
				return err
			}
		}
		queued, err := s.d.Store.PendingMessages(ctx, run)
		if err != nil {
			return err
		}
		if len(queued) == 0 {
			return fmt.Errorf("%w: another replica already delivered the messages", domain.ErrConflict)
		}
		for _, m := range queued[:min(len(queued), inboxSize-len(o.messages))] {
			ready, err := s.forModel(ctx, m)
			if err != nil {
				return err
			}
			o.messages, o.queued = append(o.messages, ready), append(o.queued, m.ID)
		}
		return s.runChanged(ctx, run)
	})
	return o, err
}

// feed passes on messages that arrived since the turn started.
func (s *Service) feed(ctx context.Context, t *turn) error {
	pending, err := s.d.Store.PendingMessages(ctx, t.run)
	if err != nil {
		return err
	}
	for _, m := range pending {
		if t.sent[m.ID] {
			continue
		}
		ready, err := s.forModel(ctx, m)
		if err != nil {
			return err
		}
		select {
		case t.inbox <- ready:
			t.sent[m.ID] = true
		default:
			return nil
		}
	}
	return nil
}

func (s *Service) play(t *turn, engine Engine, session Session) {
	defer t.stop()
	defer s.forget(t)
	log := s.d.Log.With("run", t.run.ID, "attempt", t.run.Attempt)
	res, err := takeTurn(t.ctx, engine, session, t.inbox, recorder{s: s, t: t})
	if err == nil && !slices.ContainsFunc(res.Consumed, func(id string) bool { return slices.Contains(t.first, id) }) {
		err = Failed(FailureOther, "The engine finished without reading its messages.")
	}
	if err != nil && t.ctx.Err() == nil {
		log.Warn("responder turn failed", "kind", failure(err).Kind, "error", err)
	}
	// What the turn did is recorded even if this replica stopped leading meanwhile. A
	// run that moved on since is left alone.
	if err := s.settle(context.WithoutCancel(t.ctx), t, res, err); err != nil {
		log.Error("can't record the responder's turn", "error", err)
	}
}

// takeTurn turns a panic into an error, so a broken engine can't take everything down.
func takeTurn(ctx context.Context, engine Engine, session Session, inbox <-chan domain.Message, sink Sink) (res TurnResult, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v\n%s", r, debug.Stack())
		}
	}()
	return engine.Turn(ctx, session, inbox, sink)
}

// settle records how a turn ended. What it used counts however it ended.
func (s *Service) settle(ctx context.Context, t *turn, res TurnResult, turnErr error) error {
	if err := s.record(ctx, t, res); err != nil {
		return err
	}
	switch {
	case turnErr == nil:
		return moved(s.finish(ctx, t.run, res))
	case t.ctx.Err() != nil:
		// Someone stopped it, a limit ended it, or this replica no longer leads. In the
		// last case the next leader finds the run working with nobody on it.
		return nil //nolint:nilerr // the error is ours
	}
	failed := failure(turnErr)
	session := t.run.SessionID
	if failed.Kind == FailureContext {
		session = uuid.NewString()
	}
	return moved(s.retry(ctx, t.run, session, failed.Message, failed.Fatal()))
}

// finish records a successful turn and what the agent heard in it.
func (s *Service) finish(ctx context.Context, run domain.Run, res TurnResult) error {
	return s.d.Store.Tx(ctx, func(ctx context.Context) error {
		if err := s.d.Store.FinishTurn(ctx, run, res.SessionID, s.d.Host); err != nil {
			return err
		}
		if err := s.d.Store.MarkDelivered(ctx, res.Consumed); err != nil {
			return err
		}
		return s.runChanged(ctx, run)
	})
}

// recorder writes what the agent says into the conversation, and what it uses onto
// its run.
type recorder struct {
	s *Service
	t *turn
}

// Used stops the turn at the cost limit, before it can ask for more. The next tick
// hands the run over.
func (r recorder) Used(ctx context.Context, total TurnResult) error {
	if err := r.s.record(ctx, r.t, total); err != nil {
		return err
	}
	set, err := r.s.d.Settings.Settings(ctx)
	if err != nil {
		return err
	}
	run, err := r.s.d.Store.Run(ctx, r.t.run.ID)
	if err != nil {
		return err
	}
	if !overCost(set.Responder, run) {
		return nil
	}
	if err := r.s.runChanged(ctx, run); err != nil {
		return err
	}
	r.t.stop()
	return context.Canceled
}

func (r recorder) Text(ctx context.Context, text string) error {
	text = redact.Secrets(clean(strings.TrimSpace(text)))
	if text == "" {
		return nil
	}
	return r.s.d.Store.Tx(ctx, func(ctx context.Context) error {
		run := r.t.run
		if err := r.s.d.Store.HoldRun(ctx, run); err != nil {
			return fmt.Errorf("the run ended or was taken over: %w", err)
		}
		m := domain.Message{IncidentID: run.IncidentID, RunID: &run.ID, Direction: domain.FromAgent, Kind: domain.MessageText, AuthorID: run.ID, Body: text}
		if err := r.s.d.Store.InsertMessage(ctx, &m); err != nil {
			return err
		}
		return r.s.d.Publisher.Publish(ctx, core.EventMessage, run.IncidentID, m.ID, nil)
	})
}
