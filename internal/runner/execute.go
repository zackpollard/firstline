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
		return "", errors.New("this host's runner configuration is invalid, and the runner's log says why")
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
		// The file may have changed since the core learned this script's timeout.
		script := c.Scripts[scriptName]
		ctx, cancel := context.WithTimeout(ctx, script.limit)
		defer cancel()
		return command(ctx, "", script.Command...)
	}
	if strings.HasPrefix(call.Tool, "kube_") {
		return h.cluster.run(ctx, c.Namespaces, call.Tool, a, now)
	}
	if strings.HasPrefix(call.Tool, "docker_") {
		return h.docker(ctx, c, call.Tool, a, now)
	}
	unit := a.String("unit")
	if unit != "" && !c.allowsUnit(unit) {
		return "", denied("units", c.Units)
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
		out, err := command(ctx, "", "systemctl", "--no-pager", "status", "--", unit)
		if exitCode(err) == 3 {
			err = nil // The unit is stopped or has failed, which is the answer.
		}
		return out, err
	case "systemd_restart":
		return command(ctx, "", "systemctl", "--no-pager", "restart", "--", unit)
	case "systemd_failed":
		out, err := command(ctx, "", "systemctl", "--no-pager", "--no-legend", "--plain", "--failed", "list-units")
		if err != nil {
			return "", err
		}
		var filtered []string
		for line := range strings.SplitSeq(out, "\n") {
			if fields := strings.Fields(line); len(fields) > 0 && c.allowsUnit(fields[0]) {
				filtered = append(filtered, line)
			}
		}
		return strings.Join(filtered, "\n"), nil
	case "zfs_status":
		return command(ctx, "", "zpool", "status")
	case "smart_status":
		device := a.String("device")
		if !slices.ContainsFunc(c.Paths, func(dir string) bool { return beneath(dir, device) }) {
			return "", denied("paths", c.Paths)
		}
		out, err := command(ctx, "", "smartctl", "-a", device)
		if code := exitCode(err); code > 0 && code&7 == 0 {
			err = nil // The low three bits mean smartctl failed. The others describe the disk.
		}
		return out, err
	case "compose_up":
		dir := a.String("project")
		if !slices.Contains(c.Projects, dir) {
			return "", denied("projects", c.Projects)
		}
		return h.composeUp(ctx, dir)
	case "shell":
		cmd := a.String("command")
		for _, re := range c.commands {
			if re.MatchString(cmd) {
				return command(ctx, "", "/bin/sh", "-c", cmd)
			}
		}
		return "", denied("shell.allow", c.Shell.Allow)
	}
	return "", errDenied
}

func (c config) allowsUnit(unit string) bool {
	short, service := strings.CutSuffix(unit, ".service")
	return matches(c.Units, unit) || service && runnerproto.UnitName(short) == unit && matches(c.Units, short)
}

var composeFiles = []string{"compose.yaml", "compose.yml", "docker-compose.yml", "docker-compose.yaml"}

// composeUp runs Compose in the project's own path, never below the host root. Compose
// turns relative bind mounts into host paths from where it runs, so from /host/srv/app
// it would recreate the containers with empty directories in place of their data.
//
// It also insists on a compose file, because Compose looks for one in the parent
// directories too and would start a project that isn't listed.
func (h host) composeUp(ctx context.Context, dir string) (string, error) {
	if !slices.ContainsFunc(composeFiles, func(name string) bool {
		_, err := os.Stat(filepath.Join(dir, name))
		return err == nil
	}) {
		return "", fmt.Errorf("the runner sees no compose file in %s. If the runner is in a container, mount the project there at the same path as on the host", dir)
	}
	argv := []string{"docker"}
	if isSocket(h.socket) {
		argv = append(argv, "--host", "unix://"+h.socket) // the same Engine the docker_ tools use
	}
	return command(ctx, dir, append(argv, "compose", "up", "-d")...)
}

// denied says what is listed, so that the next attempt can name something that is.
func denied(setting string, listed []string) error {
	if len(listed) == 0 {
		return fmt.Errorf("%w: its runner configuration has nothing under %s", errDenied, setting)
	}
	return fmt.Errorf("%w. Its runner configuration lists these %s: %s", errDenied, setting, strings.Join(listed, ", "))
}

// cutShort says why a tool didn't get to finish.
func cutShort(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return errors.New("it took too long, so the runner stopped waiting")
	}
	return errors.New("the runner was shut down while this was running")
}

// interrupted explains a tool that was cut short after it may have started something.
func interrupted(ctx context.Context) error {
	return fmt.Errorf("%w. What it started may still take effect, so check before repeating it", cutShort(ctx))
}

func since(s string, now time.Time) (string, error) {
	at, err := time.Parse(time.RFC3339, s)
	if err != nil {
		d, err := time.ParseDuration(s)
		if err != nil || d < 0 {
			return "", errors.New("since must be a time like 2026-01-31T15:04:05Z or a duration like 90m")
		}
		at = now.Add(-d)
	}
	return strconv.FormatInt(max(at.Unix(), 0), 10), nil
}

// stopDelay is how long a killed command may take to let go of its output.
const stopDelay = time.Second

func command(ctx context.Context, dir string, argv ...string) (string, error) {
	return runCommand(ctx, dir, "", argv...)
}

func runCommand(ctx context.Context, dir, grep string, argv ...string) (string, error) {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...) //nolint:gosec // Only fixed commands, configured scripts and explicitly allowed shell commands reach here.
	cmd.Dir = dir
	cmd.Env = slices.DeleteFunc(os.Environ(), func(s string) bool { return strings.HasPrefix(s, "FIRSTLINE_") })
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = stopDelay
	buf := capture{grep: grep}
	cmd.Stdout, cmd.Stderr = &buf, &buf
	err := cmd.Run()
	switch {
	case err == nil:
		return buf.String(), nil
	case ctx.Err() != nil:
		return buf.String(), interrupted(ctx)
	case errors.Is(err, exec.ErrWaitDelay): // It succeeded, and left a process holding its output.
		return buf.String(), nil
	}
	return buf.String(), fmt.Errorf("command failed: %w", err)
}

// exitCode returns 0 unless err is a command that ran and exited with another status.
func exitCode(err error) int {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}
	return 0
}
