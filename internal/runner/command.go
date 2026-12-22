package runner

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"syscall"
	"time"

	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

type commandSession struct{}
type secureSession struct{}

func checkSession(ctx context.Context, c config, call runnerproto.Call) error {
	nonce, _ := ctx.Value(commandSession{}).(string)
	if nonce == "" || call.Revision != id.Hash(nonce+c.revision) || call.Reason == "" {
		return errors.New("the command has no matching approval for this runner session")
	}
	return nil
}

func runApproved(ctx context.Context, a runnerproto.Arguments, values map[string]string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(a.Int("seconds", 0))*time.Second)
	defer cancel()
	start := time.Now()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "--", a.String("command")) //nolint:gosec // Explicit host opt-in and one signed approval per script.
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C"}
	for k, v := range values {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	kill := func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.Cancel = kill
	cmd.WaitDelay = stopDelay
	buf := capture{private: len(values) > 0}
	cmd.Stdout, cmd.Stderr = &buf, &buf
	if err := cmd.Start(); err != nil {
		return "", err
	}
	err := cmd.Wait()
	_ = kill()
	out := fmt.Sprintf("Exit code %d after %s\n"+groupNotice+"\n%s", cmd.ProcessState.ExitCode(), time.Since(start).Round(time.Millisecond), buf.String())
	if ctx.Err() != nil {
		return out, interrupted(ctx)
	}
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil
	}
	return out, err
}
