package responder

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/responder/engines"
	"github.com/zackpollard/firstline/internal/store"
)

type Deps struct {
	Store     *store.Store
	Publisher core.Publisher
	Incidents core.Incidents
	Pager     core.Pager
	Tools     core.Tools // what a review saves goes through it, like any other call
	Settings  core.SettingsReader
	Clock     clock.Clock
	Log       *slog.Logger
	Engines   *integration.Registry[engines.Engine]
	MCPURL    string
	Host      string // names this machine, for session files
}

// Service decides when a responder works, what it hears and when it stops.
type Service struct {
	d Deps

	mu      sync.Mutex
	turns   map[string]*turn              // by run ID
	reviews map[string]context.CancelFunc // by claim
	seen    map[string]*seenStatus        // by engine
	inTurn  sync.WaitGroup
}

var (
	_ core.Conversation = (*Service)(nil)
	_ core.Ticker       = (*Service)(nil)
)

func New(d Deps) *Service {
	return &Service{d: d, turns: map[string]*turn{}, reviews: map[string]context.CancelFunc{}, seen: map[string]*seenStatus{}}
}

func (s *Service) Name() string { return "responder" }

func (s *Service) Wakes() []string {
	return []string{
		core.EventIncidentOpened, core.EventIncidentUpdated, core.EventIncidentResolved, core.EventIncidentMerged, core.EventIncidentReopened,
		core.EventCheckChanged, core.EventMessage, core.EventRunChanged, core.EventToolCallChanged, core.EventSettingsChanged, core.EventMaintenance,
	}
}

// Wait returns once every turn has ended. Call it after ending the context given to
// Tick, so no engine outlives the process.
func (s *Service) Wait() { s.inTurn.Wait() }

func (s *Service) engine(name string) engines.Engine {
	e, _ := s.d.Engines.Lookup(name)
	return e.Provider
}

func (s *Service) runChanged(ctx context.Context, run domain.Run) error {
	return s.d.Publisher.Publish(ctx, core.EventRunChanged, run.IncidentID, run.ID, nil)
}

func (s *Service) note(ctx context.Context, by domain.Actor, incidentID, title, body string) error {
	_, err := s.d.Incidents.Note(ctx, by, incidentID, core.TimelineNote{Kind: domain.TimelineResponder, Title: title, Body: body})
	return err
}

// moved drops the error that means someone else changed a row first. The next tick
// reads it again.
func moved(err error) error {
	if errors.Is(err, domain.ErrConflict) {
		return nil
	}
	return err
}

// wake collects the earliest time the next tick is needed.
type wake struct{ next time.Time }

func (w *wake) at(t time.Time) {
	if w.next.IsZero() || t.Before(w.next) {
		w.next = t
	}
}
