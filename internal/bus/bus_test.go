package bus

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/store/storetest"
)

func TestDeliversCommittedEventsInOrder(t *testing.T) {
	s, _ := storetest.New(t)
	b := New(s, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := b.Publish(ctx, "old", "", "", nil); err != nil {
		t.Fatal(err)
	}
	everything, stopAll := b.Subscribe()
	defer stopAll()
	only, stopOnly := b.Subscribe("b")
	defer stopOnly()
	go b.Run(ctx)
	time.Sleep(50 * time.Millisecond) // let Run note where the stream is

	boom := errors.New("boom")
	if err := s.Tx(ctx, func(ctx context.Context) error { return errors.Join(b.Publish(ctx, "never", "", "", nil), boom) }); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	for _, typ := range []string{"a", "b", "c"} {
		if err := b.Publish(ctx, typ, "inc_1", "obj", map[string]int{"n": 1}); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []string{"a", "b", "c"} {
		select {
		case e := <-everything:
			if e.Type != want || e.IncidentID != "inc_1" {
				t.Fatalf("got %+v, want %s", e, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("no %s", want)
		}
	}
	if e := <-only; e.Type != "b" {
		t.Fatalf("%+v", e)
	}
	stopOnly()
	if _, open := <-only; open {
		t.Fatal("cancel must close the channel")
	}
	stopOnly()
}
