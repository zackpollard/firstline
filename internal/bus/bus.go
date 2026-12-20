// Package bus publishes events through the database, so every replica sees the
// same stream in the same order, and wakes local listeners as soon as they commit.
package bus

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

// Store is the part of the database the bus needs.
type Store interface {
	AppendEvent(ctx context.Context, e domain.Event) (domain.Event, error)
	EventsAfter(ctx context.Context, seq int64, limit int) ([]domain.Event, error)
	LastEventSeq(ctx context.Context) (int64, error)
	AfterCommit(ctx context.Context, f func())
}

const (
	pollEvery = time.Second
	batchSize = 500
	// A subscriber this far behind is cut off and has to catch up from the database.
	queueSize = 1024
)

type Bus struct {
	store Store
	log   *slog.Logger
	kick  chan struct{}

	mu   sync.Mutex
	subs map[*subscription]struct{}
}

type subscription struct {
	types []string
	ch    chan domain.Event
}

func New(store Store, log *slog.Logger) *Bus {
	return &Bus{store: store, log: log, kick: make(chan struct{}, 1), subs: map[*subscription]struct{}{}}
}

// Publish records an event in the current transaction. Data must not hold secrets.
func (b *Bus) Publish(ctx context.Context, eventType, incidentID, objectID string, data any) error {
	raw := json.RawMessage(`{}`)
	if data != nil {
		var err error
		if raw, err = json.Marshal(data); err != nil {
			return err
		}
	}
	if _, err := b.store.AppendEvent(ctx, domain.Event{Type: eventType, IncidentID: incidentID, ObjectID: objectID, Data: raw}); err != nil {
		return err
	}
	b.store.AfterCommit(ctx, b.poke)
	return nil
}

func (b *Bus) poke() {
	select {
	case b.kick <- struct{}{}:
	default:
	}
}

// Subscribe delivers events of the given types, or all of them, from now on. The
// channel closes on cancel, or when the subscriber falls too far behind.
func (b *Bus) Subscribe(types ...string) (events <-chan domain.Event, cancel func()) {
	sub := &subscription{types: types, ch: make(chan domain.Event, queueSize)}
	b.mu.Lock()
	b.subs[sub] = struct{}{}
	b.mu.Unlock()
	return sub.ch, func() { b.drop(sub) }
}

func (b *Bus) drop(sub *subscription) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.subs[sub]; ok {
		delete(b.subs, sub)
		close(sub.ch)
	}
}

// Run delivers events until the context ends.
func (b *Bus) Run(ctx context.Context) error {
	last, err := b.store.LastEventSeq(ctx)
	for err != nil {
		b.log.Warn("can't read events yet", "error", err)
		if !sleep(ctx, pollEvery) {
			return nil
		}
		last, err = b.store.LastEventSeq(ctx)
	}
	for {
		batch, err := b.store.EventsAfter(ctx, last, batchSize)
		if err != nil && ctx.Err() == nil {
			b.log.Warn("can't read events", "error", err)
		}
		for _, e := range batch {
			last = e.Seq
			b.deliver(e)
		}
		if len(batch) == batchSize {
			continue
		}
		timer := time.NewTimer(pollEvery)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-b.kick:
		case <-timer.C:
		}
		timer.Stop()
	}
}

func (b *Bus) deliver(e domain.Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for sub := range b.subs {
		if len(sub.types) > 0 && !slices.Contains(sub.types, e.Type) {
			continue
		}
		select {
		case sub.ch <- e:
		default:
			delete(b.subs, sub)
			close(sub.ch)
		}
	}
}

func sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
