package responder

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/responder/engines"
)

const (
	// inboxSize bounds how many messages wait for an engine. More stay in the database.
	inboxSize = 64

	// settleLimit bounds one try at writing down how a turn ended. Until that's over, this
	// replica can neither shut down nor lead again.
	settleLimit = 5 * time.Second
	// lastSettleWait is the longest pause between tries. The first is a second.
	lastSettleWait = 8 * time.Second
)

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

// leaving reports whether an earlier run's turn on the same incident isn't over yet. Until
// it is, what that run heard still looks like something nobody has been told.
func (s *Service) leaving(run domain.Run) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.turns {
		if t.run.IncidentID == run.IncidentID && t.run.ID != run.ID {
			return true
		}
	}
	return false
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
	var errs []error
	for _, run := range runs {
		if run.Status == domain.RunWorking {
			continue
		}
		started, err := s.startTurn(ctx, set, run, working < set.Responder.MaxConcurrent, w)
		if moved(err) != nil {
			errs = append(errs, fmt.Errorf("run %s: %w", run.ID, err))
		} else if started {
			working++
		}
	}
	return errors.Join(errs...)
}

func (s *Service) startTurn(ctx context.Context, set domain.Settings, run domain.Run, room bool, w *wake) (bool, error) {
	if run.NextAt != nil && s.d.Clock.Now().Before(*run.NextAt) {
		w.at(*run.NextAt)
		return false, nil
	}
	inc, err := s.d.Store.Incident(ctx, run.IncidentID)
	if err != nil || over(run, inc) {
		return false, err // the next tick ends it
	}
	if s.leaving(run) {
		w.at(s.d.Clock.Now().Add(time.Second))
		return false, nil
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
func (s *Service) launch(ctx context.Context, set domain.Settings, run domain.Run, inc domain.Incident, engine engines.Engine, briefed bool) error {
	commands, err := s.commandsAllowed(ctx)
	if err != nil {
		return err
	}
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
	session := engines.Session{
		RunID: run.ID, SessionID: run.SessionID, Attempt: run.Attempt, MCPURL: s.d.MCPURL, Token: o.token,
		Model: run.Model, SystemPrompt: systemPrompt(set.Responder, commands), Recap: o.recap,
	}
	if limit := set.Responder.MaxCostUSD; limit > 0 {
		session.CostLeftUSD = limit - run.CostUSD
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
	var memories string
	var shown []string
	if !briefed {
		memories, shown = s.briefMemories(ctx, inc)
	}
	err := s.d.Store.Tx(ctx, func(ctx context.Context) (err error) {
		if err := s.d.Store.ClaimRun(ctx, run, id.Hash(o.token)); err != nil {
			return err
		}
		if !briefed {
			if err := s.sendBrief(ctx, set, run, inc, memories, shown); err != nil {
				return err
			}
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
		for _, m := range queued[:min(len(queued), inboxSize)] {
			ready, err := s.forModel(ctx, m)
			if err != nil {
				return err
			}
			o.messages, o.queued = append(o.messages, ready), append(o.queued, m.ID)
		}
		return s.runChanged(ctx, run)
	})
	if err == nil {
		s.countMemories(ctx, shown)
	}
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

func (s *Service) play(t *turn, engine engines.Engine, session engines.Session) {
	defer t.stop()
	defer s.forget(t)
	log := s.d.Log.With("run", t.run.ID, "attempt", t.run.Attempt)
	res, err := takeTurn(t.ctx, engine, session, t.inbox, recorder{s: s, t: t})
	t.used.stop(s.d.Clock.Now())
	if err == nil && !slices.ContainsFunc(res.Consumed, func(id string) bool { return slices.Contains(t.first, id) }) {
		err = engines.Failed(engines.FailureOther, "The engine finished without reading its messages.")
	}
	if err != nil && t.ctx.Err() == nil {
		log.Warn("responder turn failed", "kind", failure(err).Kind, "error", err)
	}
	// Giving up would look like an interruption to the next tick, which would start the
	// engine again and forget why it stopped.
	for wait := time.Second; ; wait *= 2 {
		unsettled := s.settle(t, res, err)
		if unsettled == nil {
			return
		}
		log.Error("can't record the responder's turn", "error", unsettled)
		if t.ctx.Err() != nil || wait > lastSettleWait {
			return
		}
		select {
		case <-t.ctx.Done():
		case <-time.After(wait):
		}
	}
}

// takeTurn turns a panic into an error, so a broken engine can't take everything down.
func takeTurn(ctx context.Context, engine engines.Engine, session engines.Session, inbox <-chan domain.Message, sink engines.Sink) (res engines.TurnResult, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v\n%s", r, debug.Stack())
		}
	}()
	return engine.Turn(ctx, session, inbox, sink)
}

// settle records how a turn ended, even if this replica stopped leading meanwhile. What
// it used counts however it ended.
func (s *Service) settle(t *turn, res engines.TurnResult, turnErr error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.ctx), settleLimit)
	defer cancel()
	if err := s.record(ctx, t, res); err != nil {
		return err
	}
	var err error
	switch {
	case turnErr == nil:
		err = s.finish(ctx, t.run, res)
	case t.ctx.Err() != nil:
		// Someone stopped it, a limit ended it, or this replica no longer leads. In the
		// last case the next leader finds the run working with nobody on it.
		err = domain.ErrConflict
	default:
		failed := failure(turnErr)
		session := t.run.SessionID
		if failed.Kind == engines.FailureContext {
			session = uuid.NewString()
		}
		err = s.retry(ctx, t.run, session, failed.Message, failed.Fatal())
	}
	if errors.Is(err, domain.ErrConflict) {
		return s.keepHeard(ctx, t.run.ID, res.Consumed)
	}
	return err
}

// keepHeard marks what a turn took in as delivered if its run has ended, so that a later
// run doesn't take it for something new to do. A run that goes on hears it again.
func (s *Service) keepHeard(ctx context.Context, runID string, consumed []string) error {
	run, err := s.d.Store.Run(ctx, runID)
	if err != nil || run.Status.Live() {
		return err
	}
	return s.d.Store.MarkDelivered(ctx, consumed)
}

// finish records a successful turn and what the agent heard in it.
func (s *Service) finish(ctx context.Context, run domain.Run, res engines.TurnResult) error {
	return s.d.Store.Tx(ctx, func(ctx context.Context) error {
		// The token stops working here, so a call that has shown it gets to be recorded first.
		if err := s.hold(ctx, run.IncidentID); err != nil {
			return err
		}
		if err := s.d.Store.FinishTurn(ctx, run, res.SessionID, s.d.Host); err != nil {
			return err
		}
		if err := s.d.Store.MarkDelivered(ctx, res.Consumed); err != nil {
			return err
		}
		run.Status, run.Turns = domain.RunWaiting, run.Turns+1
		if err := s.runChanged(ctx, run); err != nil {
			return err
		}
		return s.followUp(ctx, run)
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
func (r recorder) Used(ctx context.Context, total engines.TurnResult) error {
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
	if set.Responder.MaxCostUSD <= 0 || run.CostUSD*2 < set.Responder.MaxCostUSD {
		return nil
	}
	if err := r.s.runChanged(ctx, run); err != nil {
		return err
	}
	if !overCost(set.Responder, run) {
		return nil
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
