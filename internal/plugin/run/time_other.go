//go:build !linux

package run

import "time"

// worked can't be known here, so the time on the clock has to do.
func worked(int) (time.Duration, bool) { return 0, false }
