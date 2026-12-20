package loop

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
)

type fakeBus struct{ ch chan domain.Event }

func (b fakeBus) Subscribe(...string) (<-chan domain.Event, func()) { return b.ch, func() {} }

type ticker struct {
	n  atomic.Int32
	do func(n int32) (time.Time, error)
}

func (t *ticker) Name() string                            { return "test" }
func (t *ticker) Wakes() []string                         { return []string{"x"} }
func (t *ticker) Tick(context.Context) (time.Time, error) { return t.do(t.n.Add(1)) }

func TestWakesSchedulesAndSurvivesPanics(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	bus := fakeBus{ch: make(chan domain.Event, 10)}
	health := NewHealth()
	tk := &ticker{do: func(n int32) (time.Time, error) {
		switch n {
		case 1:
			return clock.System.Now().Add(60 * time.Millisecond), nil // asks to run again soon
		case 2:
			panic("bad row")
		case 3:
			return time.Time{}, errors.New("still bad")
		}
		return time.Time{}, nil // idle until woken
	}}
	done := make(chan struct{})
	go func() {
		defer close(done)
		Run(ctx, clock.System, bus, slog.New(slog.NewTextHandler(io.Discard, nil)), health, tk)
	}()
	wait := func(n int32) {
		t.Helper()
		for end := time.Now().Add(6 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			if tk.n.Load() >= n {
				return
			}
		}
		t.Fatalf("only %d ticks, want %d", tk.n.Load(), n)
	}
	wait(2)
	time.Sleep(20 * time.Millisecond)
	if s := health.Snapshot()["test"]; s.Failures != 1 || s.LastError == "" {
		t.Fatalf("%+v", s)
	}
	bus.ch <- domain.Event{}
	wait(3)
	bus.ch <- domain.Event{}
	wait(4)
	time.Sleep(20 * time.Millisecond)
	if s := health.Snapshot()["test"]; s.Failures != 0 || s.LastError != "" {
		t.Fatalf("a good tick must clear the failure: %+v", s)
	}
	cancel()
	<-done
}
