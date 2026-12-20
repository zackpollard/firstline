package runner

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/zackpollard/firstline/internal/runnerproto"
)

func (h host) diskUsage() (string, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(h.root, &stat); err != nil {
		return "", err
	}
	return fmt.Sprintf("Root filesystem: %d bytes total, %d available", stat.Blocks*uint64(stat.Bsize), stat.Bavail*uint64(stat.Bsize)), nil
}

func (h host) info() (string, error) {
	var out strings.Builder
	for _, file := range []string{"loadavg", "uptime", "sys/kernel/osrelease", "meminfo"} {
		data, err := os.ReadFile(filepath.Join(h.root, "proc", file))
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&out, "%s: %s\n", file, strings.TrimSpace(string(data)))
	}
	return out.String(), nil
}

type process struct {
	pid    int
	name   string
	cpu    float64
	memory int64
}

func (h host) processes(ctx context.Context, a runnerproto.Arguments) (string, error) {
	dir := filepath.Join(h.root, "proc")
	data, err := os.ReadFile(filepath.Join(dir, "uptime"))
	if err != nil {
		return "", err
	}
	first, _, _ := strings.Cut(string(data), " ")
	uptime, err := strconv.ParseFloat(first, 64)
	if err != nil {
		return "", errors.New("cannot read host uptime")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var list []process
	for _, entry := range entries {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || !entry.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, entry.Name(), "stat"))
		if err != nil {
			continue
		} // Processes may exit between listing and reading.
		if p, ok := parseProcess(pid, string(b), uptime); ok {
			list = append(list, p)
		}
	}
	slices.SortFunc(list, func(a1, a2 process) int {
		if a.String("sort") == "memory" {
			return cmp.Compare(a2.memory, a1.memory)
		}
		return cmp.Compare(a2.cpu, a1.cpu)
	})
	var out strings.Builder
	out.WriteString("PID\tCPU %\tRSS bytes\tName\n")
	for _, p := range list[:min(len(list), a.Int("limit", 10))] {
		fmt.Fprintf(&out, "%d\t%.1f\t%d\t%s\n", p.pid, p.cpu, p.memory, oneLine(p.name))
	}
	return out.String(), nil
}

func parseProcess(pid int, stat string, uptime float64) (process, bool) {
	left, right := strings.IndexByte(stat, '('), strings.LastIndexByte(stat, ')')
	if left < 0 || right <= left {
		return process{}, false
	}
	fields := strings.Fields(stat[right+1:])
	if len(fields) < 22 {
		return process{}, false
	}
	// Linux /proc stat fields 14, 15 and 22 use USER_HZ (100 ticks/s).
	user, e1 := strconv.ParseFloat(fields[11], 64)
	system, e2 := strconv.ParseFloat(fields[12], 64)
	start, e3 := strconv.ParseFloat(fields[19], 64)
	pages, e4 := strconv.ParseInt(fields[21], 10, 64)
	if e1 != nil || e2 != nil || e3 != nil || e4 != nil {
		return process{}, false
	}
	p := process{pid: pid, name: stat[left+1 : right], memory: pages * int64(os.Getpagesize())}
	if age := uptime - start/100; age > 0 {
		p.cpu = (user + system) / age
	}
	return p, true
}
