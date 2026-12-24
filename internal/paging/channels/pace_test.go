package channels

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestPagesGoFirst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, chats := range [][]string{{"one", "one", "one", "one"}, {"one", "two", "three", "four"}} {
			var pace Pacer
			var mu sync.Mutex
			var order []Priority
			var wg sync.WaitGroup
			for n, priority := range []Priority{Answering, Refreshing, Answering, Paging} {
				wg.Go(func() {
					if err := pace.Wait(t.Context(), "bot", chats[n], time.Now(), time.Second, time.Second, priority); err != nil {
						t.Error(err)
					}
					mu.Lock()
					defer mu.Unlock()
					order = append(order, priority)
				})
				synctest.Wait()
			}
			wg.Wait()
			if !slices.Equal(order, []Priority{Answering, Paging, Answering, Refreshing}) {
				t.Fatal("wrong order", chats, order)
			}
		}
	})
}

func TestHold(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var pace Pacer
		start := time.Now()
		wait := func(chat string, left time.Duration, priority Priority) error {
			ctx, cancel := context.WithTimeout(t.Context(), left)
			defer cancel()
			return pace.Wait(ctx, "bot", chat, time.Now(), 0, 0, priority)
		}
		pace.Hold("bot", "chat", start.Add(40*time.Second), Paging)
		for _, try := range []struct {
			left     time.Duration
			priority Priority
		}{{30 * time.Second, Paging}, {time.Minute, Refreshing}} {
			err := wait("chat", try.left, try.priority)
			if !errors.Is(err, StatusError(429)) || RetryAfter(err, start) != 40*time.Second || time.Now() != start {
				t.Fatal("it should say at once how long to wait", err)
			}
		}
		if err := wait("another", time.Second, Refreshing); err != nil || time.Now() != start {
			t.Fatal("another chat was held", err)
		}
		if left := pace.Held("another bot", "chat", start, Paging); left != 0 {
			t.Fatal("another bot's chat was held", left)
		}
		if err := wait("chat", time.Minute, Answering); err != nil || time.Since(start) != 40*time.Second {
			t.Fatal("the answer wasn't sent after the wait", err, time.Since(start))
		}
	})
}
