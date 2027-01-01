//go:build !linux

package module

import "context"

// spare says that nobody knows. Nothing is locked here, so there's no limit to run into.
func spare() int64 { return 0 }

// with leaves it to the engine.
func (*room) with(ctx context.Context, _ *bool) (context.Context, func()) { return ctx, func() {} }
