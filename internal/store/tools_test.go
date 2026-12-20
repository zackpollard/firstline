package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// Calls of one turn can share a millisecond, and the next page begins before it.
func TestPagesOfToolCallsMissNone(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		made := 0
		for _, burst := range []int{2, 5, 1} {
			for range burst {
				if err := s.InsertToolCall(t.Context(), &domain.ToolCall{Actor: domain.AgentActor("run"), Tool: "search", Status: domain.CallSucceeded}); err != nil {
					t.Fatal(err)
				}
				made++
			}
			clk.Advance(time.Minute)
		}
		const limit = 3
		seen := map[string]bool{}
		for before, full := clk.Now(), true; full; {
			page, err := s.RecentToolCalls(t.Context(), before, limit)
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range page {
				seen[c.ID], before = true, c.RequestedAt
			}
			full = len(page) >= limit
		}
		if len(seen) != made {
			t.Fatalf("found %d of %d", len(seen), made)
		}
	})
}

// A runner's answer that lands while a call is being settled must not be wiped by it.
func TestReadingARunnersResultHoldsItsRow(t *testing.T) {
	storetest.EachExec(t, func(t *testing.T, s *store.Store, _ *clock.Fake, exec storetest.Exec) {
		ctx := context.Background()
		r := &domain.Runner{Name: "web-1", PublicKey: "k"}
		if err := s.CreateRunner(ctx, r); err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO runner_calls (id, runner_id, tool, args, status, created_at, deadline_at) VALUES ('tcl_1', ?, 't', '{}', 'sent', 0, 0)`, r.ID)
		answered := make(chan struct{})
		err := s.Tx(ctx, func(ctx context.Context) error {
			if _, _, done, err := s.ToolCallRunnerResult(ctx, "tcl_1"); done || err != nil {
				t.Errorf("%v %v", done, err)
			}
			go func() {
				defer close(answered)
				exec(`UPDATE runner_calls SET status = 'done', output = 'late' WHERE id = 'tcl_1'`)
			}()
			select {
			case <-answered:
				t.Error("the answer was written in the middle")
			case <-time.After(100 * time.Millisecond):
			}
			return s.DropToolCallRunnerOutput(ctx, "tcl_1")
		})
		if err != nil {
			t.Fatal(err)
		}
		<-answered
		if output, _, done, err := s.ToolCallRunnerResult(ctx, "tcl_1"); output != "late" || !done || err != nil {
			t.Fatalf("%q %v %v", output, done, err)
		}
	})
}
