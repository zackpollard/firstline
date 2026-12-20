package leader

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/store"
)

// flaky fails every call while broken is set.
type flaky struct {
	*store.Store
	broken atomic.Bool
}

func (f *flaky) AcquireLease(ctx context.Context, name, holder string, ttl time.Duration) (int64, bool, error) {
	if f.broken.Load() {
		return 0, false, errors.New("database is down")
	}
	return f.Store.AcquireLease(ctx, name, holder, ttl)
}

func TestOneLeaderAtATime(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s, err := store.Open(ctx, "sqlite://"+t.TempDir()+"/l.db", clock.System)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	var active, most atomic.Int32
	lead := func(ctx context.Context, _ int64) {
		n := active.Add(1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		<-ctx.Done()
		active.Add(-1)
	}
	stores := []*flaky{{Store: s}, {Store: s}}
	electors := make([]*Elector, 2)
	var wg sync.WaitGroup
	for i := range electors {
		electors[i] = New(stores[i], string(rune('a'+i)), log)
		electors[i].ttl, electors[i].renew, electors[i].margin = 600*time.Millisecond, 100*time.Millisecond, 200*time.Millisecond
		wg.Go(func() { electors[i].Run(ctx, lead) })
	}
	waitFor(t, func() bool { return electors[0].Leading() || electors[1].Leading() })
	first := 0
	if electors[1].Leading() {
		first = 1
	}
	stores[first].broken.Store(true)
	waitFor(t, func() bool { return electors[1-first].Leading() && !electors[first].Leading() })
	if most.Load() != 1 {
		t.Fatalf("%d leaders at once", most.Load())
	}
	cancel()
	wg.Wait()
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("timed out")
}
