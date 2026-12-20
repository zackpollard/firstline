package runner

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const connectedFile = "connected"

// connected marks the data directory each time the core answers, for Healthcheck.
func (c *client) connected() {
	path := filepath.Join(c.state.dir.Name(), connectedFile)
	now := time.Now()
	if err := os.Chtimes(path, now, now); errors.Is(err, os.ErrNotExist) {
		err = os.WriteFile(path, nil, 0o600)
		if err != nil {
			c.log.Warn("Cannot record that the runner is connected, so its health check will fail", "error", err)
		}
	}
}

// Healthcheck reports whether the runner using this environment has heard from the
// core in the last two minutes. It runs as a process of its own, beside the runner.
func Healthcheck(lookup func(string) (string, bool)) error {
	dir, _ := lookup("FIRSTLINE_RUNNER_DATA")
	if dir = strings.TrimSpace(dir); dir == "" {
		dir = "/data"
	}
	info, err := os.Stat(filepath.Join(dir, connectedFile))
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("the runner hasn't connected to Firstline yet")
	}
	if err != nil {
		return err
	}
	if age := time.Since(info.ModTime()); age > 2*time.Minute {
		return fmt.Errorf("the runner last heard from Firstline %s ago", age.Round(time.Second))
	}
	return nil
}
