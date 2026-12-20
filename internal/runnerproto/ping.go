package runnerproto

import (
	"context"
	"time"
)

// KeepAlive runs alongside a reader, which processes the pong frames.
func KeepAlive(ctx context.Context, sendPing func(context.Context) error, seen func(context.Context) error) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			ping, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := sendPing(ping)
			if err == nil && seen != nil {
				err = seen(ping)
			}
			cancel()
			if err != nil {
				return
			}
		}
	}
}
