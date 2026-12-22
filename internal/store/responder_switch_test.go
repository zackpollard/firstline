package store_test

import (
	"testing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func TestResponderSwitch(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, _ *clock.Fake) {
		ctx := t.Context()
		r := queuedRun(t, s)
		done := make(chan error, 1)
		go func() { done <- s.SwitchResponder(ctx, true) }()
		_ = s.ClaimRun(ctx, r, "test")
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		sw, err := s.ResponderSwitch(ctx)
		if err != nil || sw.OffAt == nil || !sw.Stopping[r.ID] {
			t.Fatal(sw, err)
		}
		if err := s.ClaimRun(ctx, r, "next"); err == nil {
			t.Fatal("claimed while off")
		}
		if err := s.SwitchResponder(ctx, false); err != nil {
			t.Fatal(err)
		}
		sw, err = s.ResponderSwitch(ctx)
		if err != nil || sw.OffAt != nil || !sw.Stopping[r.ID] {
			t.Fatal(sw, err)
		}
	})
}
