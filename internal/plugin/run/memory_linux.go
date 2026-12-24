package run

import (
	"os"
	"path"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// memory is how much this server may use: the smallest limit of its container and what's above
// that, or what the computer has.
func memory() uint64 {
	var info unix.Sysinfo_t
	least := uint64(0)
	if unix.Sysinfo(&info) == nil {
		least = uint64(info.Totalram) * uint64(info.Unit) //nolint:unconvert // it's another type on 32 bits
	}
	groups, _ := os.ReadFile("/proc/self/cgroup")
	for _, limit := range limits(string(groups), func(name string) string { b, _ := os.ReadFile(name); return string(b) }) {
		if least == 0 || limit < least {
			least = limit
		}
	}
	return least
}

// limits reads what's set for a process and everything that it's in. In a container the path is
// usually just a slash.
func limits(groups string, read func(string) string) (out []uint64) {
	for line := range strings.Lines(groups) {
		parts := strings.SplitN(strings.TrimSpace(line), ":", 3)
		if len(parts) != 3 {
			continue
		}
		root, file := "/sys/fs/cgroup", "memory.max"
		if parts[1] == "memory" { // version 1
			root, file = "/sys/fs/cgroup/memory", "memory.limit_in_bytes"
		} else if parts[1] != "" {
			continue
		}
		for at := path.Clean("/" + parts[2]); ; at = path.Dir(at) {
			if n, err := strconv.ParseUint(strings.TrimSpace(read(path.Join(root, at, file))), 10, 64); err == nil && n > 0 {
				out = append(out, n) // "max" isn't a number
			}
			if at == "/" {
				break
			}
		}
	}
	return out
}
