package store_test

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
)

// SQLite lets whoever asks at the right moment write next, so on a slow disk one
// writer can lose every time until it gives up.
func TestSQLiteWritersTakeTurns(t *testing.T) {
	s, err := store.Open(ctx, "sqlite://"+filepath.Join(t.TempDir(), "firstline.db"), clock.System)
	must(t, err)
	defer s.Close()
	must(t, s.Migrate(ctx))
	const writers, rounds = 12, 8
	slowest := make([]time.Duration, writers)
	var wg sync.WaitGroup
	for w := range writers {
		wg.Go(func() {
			for range rounds {
				asked := time.Now()
				err := s.Tx(ctx, func(ctx context.Context) error {
					slowest[w] = max(slowest[w], time.Since(asked))
					time.Sleep(5 * time.Millisecond) // a slow disk
					return s.AppendAudit(ctx, domain.System, "test", "test", "", "", nil)
				})
				if err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	for w, waited := range slowest {
		// Everyone else goes once before it's a writer's turn again: 12 turns of 5 ms.
		if waited > 250*time.Millisecond {
			t.Errorf("writer %d waited %s for its turn", w, waited)
		}
	}
}

func TestAWriterThatGivesUpLeavesTheQueue(t *testing.T) {
	s, err := store.Open(ctx, "sqlite://"+filepath.Join(t.TempDir(), "firstline.db"), clock.System)
	must(t, err)
	defer s.Close()
	must(t, s.Migrate(ctx))
	must(t, s.Tx(ctx, func(context.Context) error {
		short, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
		defer cancel()
		if err := s.Tx(short, func(context.Context) error { return nil }); err == nil {
			t.Error("two transactions wrote at once")
		}
		return nil
	}))
	must(t, s.Tx(ctx, func(ctx context.Context) error { return s.AppendAudit(ctx, domain.System, "test", "test", "", "", nil) }))
}
