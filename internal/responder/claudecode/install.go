package claudecode

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

const installLogSize = 4 << 10

type installState struct {
	mu      sync.Mutex
	running bool
	log     *tail
}

func (s *installState) snapshot() (running bool, log string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.log == nil {
		return s.running, ""
	}
	return s.running, strings.ToValidUTF8(s.log.String(), "")
}

func (s *installState) begin() (*tail, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running {
		return nil, false
	}
	s.running, s.log = true, &tail{max: installLogSize}
	return s.log, true
}

func (s *installState) end() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.running = false
}

// Install runs Anthropic's install script for the pinned version, with a home of its
// own inside the data directory. The end of its output is in Status.
func (e *Engine) Install(ctx context.Context) error {
	if e.c.Bin != "" {
		return domain.Invalid("", "FIRSTLINE_CLAUDE_BIN names your own Claude Code, so there's nothing to install.")
	}
	log, ok := e.install.begin()
	if !ok {
		return fmt.Errorf("%w: it's already being installed", domain.ErrConflict)
	}
	defer e.install.end()
	err := e.runInstaller(ctx, log)
	if err != nil {
		log.say("\nThe installation failed: %v\n", err)
	}
	return err
}

func (e *Engine) runInstaller(ctx context.Context, log *tail) error {
	p := e.paths()
	if err := os.MkdirAll(p.home, 0o700); err != nil {
		return err
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		return fmt.Errorf("the installer needs bash: %w", err)
	}
	log.say("Downloading %s\n", e.installer)
	script, err := download(ctx, e.installer)
	if err != nil {
		return fmt.Errorf("download the installer: %w", err)
	}
	cmd := exec.CommandContext(ctx, bash, "-s", e.c.Version) //nolint:gosec // Anthropic's installer, over HTTPS
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(script), log, log
	cmd.Dir, cmd.Env = p.home, p.env()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err != nil {
		return err
	}
	if _, ok := p.find(); !ok {
		return fmt.Errorf("the installer finished, but there's no program at %s", p.bin)
	}
	return nil
}

func download(ctx context.Context, url string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the server answered %s", resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
}
