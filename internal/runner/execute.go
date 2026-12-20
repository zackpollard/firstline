package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/zackpollard/firstline/internal/runnerproto"
)

func (h host) execute(ctx context.Context, call runnerproto.Call, now time.Time) runnerproto.Result {
	result := runnerproto.Result{ID: call.ID}
	output, err := h.run(ctx, call, now)
	if err != nil {
		result.IsError = true
		if output != "" {
			output += "\n"
		}
		output += err.Error()
	}
	result.Output = output
	result.Sanitize()
	return result
}

func (h host) run(ctx context.Context, call runnerproto.Call, now time.Time) (string, error) {
	c, err := loadConfig(h.configFile)
	if err != nil {
		return "", errors.New("runner configuration is invalid")
	}
	if !h.available(c, call.Tool) {
		return "", errors.New("tool is unavailable or disabled on this host")
	}
	t := runnerproto.Builtins[call.Tool]
	scriptName, isScript := strings.CutPrefix(call.Tool, "script_")
	if isScript {
		t, _ = runnerproto.Script(scriptName, c.Scripts[scriptName].Class)
	}
	if call.Class != t.Class {
		return "", errors.New("tool class changed on this host")
	}
	a, err := t.Arguments(call.Args)
	if err != nil {
		return "", err
	}
	if isScript {
		return command(ctx, "", c.Scripts[scriptName].Command...)
	}
	if strings.HasPrefix(call.Tool, "docker_") {
		return h.docker(ctx, c, call.Tool, a, now)
	}
	unit := a.String("unit")
	if unit != "" && !matches(c.Units, unit) {
		return "", errDenied
	}
	switch call.Tool {
	case "http_check":
		return c.httpCheck(ctx, a)
	case "tcp_check":
		return c.tcpCheck(ctx, a.String("address"))
	case "read_file", "list_dir":
		return h.files(c, call.Tool, a)
	case "host_info":
		return h.info()
	case "processes":
		return h.processes(ctx, a)
	case "disk_usage":
		return h.diskUsage()
	case "journal":
		argv := []string{"journalctl", "--no-pager", "--quiet", "--unit", unit, "--lines", strconv.Itoa(a.Int("tail", 100))}
		if h.root != "/" {
			argv = append(argv, "--root", h.root)
		}
		if s := a.String("since"); s != "" {
			at, err := since(s, now)
			if err != nil {
				return "", err
			}
			argv = append(argv, "--since", "@"+at)
		}
		return runCommand(ctx, "", a.String("grep"), argv...)
	case "systemd_status":
		return command(ctx, "", "systemctl", "--no-pager", "status", "--", unit)
	case "systemd_restart":
		return command(ctx, "", "systemctl", "--no-pager", "restart", "--", unit)
	case "systemd_failed":
		out, err := command(ctx, "", "systemctl", "--no-pager", "--no-legend", "--plain", "--failed", "list-units")
		if err != nil {
			return "", err
		}
		var filtered []string
		for line := range strings.SplitSeq(out, "\n") {
			if fields := strings.Fields(line); len(fields) > 0 && matches(c.Units, fields[0]) {
				filtered = append(filtered, line)
			}
		}
		return strings.Join(filtered, "\n"), nil
	case "zfs_status":
		return command(ctx, "", "zpool", "status")
	case "smart_status":
		device := a.String("device")
		if !slices.ContainsFunc(c.Paths, func(dir string) bool { return beneath(dir, device) }) {
			return "", errDenied
		}
		return command(ctx, "", "smartctl", "-a", device)
	case "compose_up":
		dir := a.String("project")
		if !slices.Contains(c.Projects, dir) {
			return "", errDenied
		}
		return command(ctx, filepath.Join(h.root, dir), "docker", "compose", "up", "-d")
	case "shell":
		cmd := a.String("command")
		for _, re := range c.commands {
			if re.MatchString(cmd) {
				return command(ctx, "", "/bin/sh", "-c", cmd)
			}
		}
	}
	return "", errDenied
}

func since(s string, now time.Time) (string, error) {
	at, err := time.Parse(time.RFC3339, s)
	if err != nil {
		d, err := time.ParseDuration(s)
		if err != nil || d < 0 {
			return "", errors.New("since must be a timestamp or positive duration")
		}
		at = now.Add(-d)
	}
	return strconv.FormatInt(at.Unix(), 10), nil
}

func command(ctx context.Context, dir string, argv ...string) (string, error) {
	return runCommand(ctx, dir, "", argv...)
}

func runCommand(ctx context.Context, dir, grep string, argv ...string) (string, error) {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...) //nolint:gosec // Only fixed commands, configured scripts and explicitly allowed shell commands reach here.
	cmd.Dir = dir
	cmd.Env = slices.DeleteFunc(os.Environ(), func(s string) bool { return strings.HasPrefix(s, "FIRSTLINE_") })
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	buf := capture{grep: grep}
	cmd.Stdout, cmd.Stderr = &buf, &buf
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return buf.String(), ctx.Err()
		}
		return buf.String(), fmt.Errorf("command failed: %w", err)
	}
	return buf.String(), nil
}
