package store_test

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func TestRetryTxDeadlock(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, _ *clock.Fake) {
		if !db.Replicated() {
			t.Skip("SQLite serializes writers")
		}
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		for _, key := range []string{"a", "b"} {
			must(t, db.PutSetting(ctx, key, 0, false))
		}
		var attempts, hooks atomic.Int32
		ready := make(chan struct{}, 2)
		start := make(chan struct{})
		done := make(chan error, 2)
		write := func(first, second string) {
			n := 0
			done <- db.RetryTx(ctx, func(ctx context.Context) error {
				n++
				attempts.Add(1)
				db.AfterCommit(ctx, func() { hooks.Add(1) })
				if err := db.AppendEvent(ctx, domain.Event{Type: first}); err != nil {
					return err
				}
				if err := db.PutSetting(ctx, first, n, false); err != nil {
					return err
				}
				if n == 1 {
					ready <- struct{}{}
					select {
					case <-start:
					case <-ctx.Done():
						return ctx.Err()
					}
				}
				return db.PutSetting(ctx, second, n, false)
			})
		}
		go write("a", "b")
		go write("b", "a")
		for range 2 {
			select {
			case <-ready:
			case err := <-done:
				t.Fatalf("before deadlock: %v", err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
		close(start)
		for range 2 {
			must(t, <-done)
		}
		events, err := db.EventsAfter(ctx, 0, 10)
		must(t, err)
		if attempts.Load() != 3 || hooks.Load() != 2 || len(events) != 2 || events[0].Type == events[1].Type {
			t.Fatal(attempts.Load(), hooks.Load(), events)
		}
	})
}

func TestRetryTxLimits(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, _ *clock.Fake) {
		for _, code := range []string{"40001", "40P01", "23505"} {
			failure := &pgconn.PgError{Code: code}
			calls := 0
			fail := func(context.Context) error {
				calls++
				return fmt.Errorf("write: %w", failure)
			}
			want := 1
			if db.Replicated() && code != "23505" {
				want = 4
			}
			if err := db.RetryTx(t.Context(), fail); !errors.Is(err, failure) || calls != want {
				t.Fatal(code, calls, err)
			}
			calls = 0
			err := db.Tx(t.Context(), func(ctx context.Context) error { return db.RetryTx(ctx, fail) })
			if !errors.Is(err, failure) || calls != 1 {
				t.Fatal(code, calls, err)
			}
		}
	})
}
