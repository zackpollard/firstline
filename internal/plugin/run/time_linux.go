package run

import (
	"time"

	"golang.org/x/sys/unix"
)

// worked is how much time of a processor a child has had so far, all its threads together. It says
// false if nobody can tell.
func worked(pid int) (time.Duration, bool) {
	var t unix.Timespec
	// The kernel has such a clock for each process. The number of it is made like this.
	err := unix.ClockGettime(int32(^pid<<3|2), &t)
	return time.Duration(t.Nano()), err == nil
}
