package runnerproto

import (
	"context"
	"testing"
	"testing/synctest"
	"time"
)

func TestKeepAliveDetectsDeadPeer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
		defer cancel()
		pings, seen := 0, 0
		KeepAlive(ctx, func(ping context.Context) error {
			pings++
			if pings == 1 {
				return nil
			}
			<-ping.Done()
			return ping.Err()
		}, func(context.Context) error { seen++; return nil })
		if ctx.Err() != nil || pings != 2 || seen != 1 {
			t.Fatalf("expected one successful ping then a timeout within 45 seconds, got %d pings and %d heartbeats", pings, seen)
		}
	})
}
