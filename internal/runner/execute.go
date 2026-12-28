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

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

func (h host) execute(ctx context.Context, call runnerproto.Call, now time.Time) (result runnerproto.Result) {
	result.ID = call.ID
	defer func() {
		if recover() != nil {
			result = runnerproto.Result{ID: call.ID, IsError: true, Output: "The runner stopped unexpectedly. The outcome is unknown."}
			if domain.IsCommand(call.Tool) {
				result.Output = runnerproto.OutcomeUnknown + ", because the runner stopped unexpectedly."
			}
		}
	}()
	var output string
	var err error
	if call.Tool == runnerproto.RequestTool {
		output, result.IsError = h.request(ctx, call)
	} else {
		output, err = h.run(ctx, call, now)
	}
	if err != nil {
		result.IsError = true
		var failure commandFailure
		if output == "" {
			output = err.Error()
		} else if errors.As(err, &failure) {
			output = err.Error() + "\n" + output
		} else {
			output += "\n" + err.Error()
		}
	}
	result.Output = call.Mask(output)
	result.Sanitize()
	return result
}

// check compares a call with what this host allows, before anything happens.
func (h host) check(ctx context.Context, call runnerproto.Call) (c config, t runnerproto.Tool, a runnerproto.Arguments, err error) {
	if len(call.Values) > 0 && call.Tool != "run_command" {
		return c, t, nil, errors.New("unexpected secret values")
	}
	if c, err = loadConfig(h.configFile); err != nil {
		return c, t, nil, errors.New("this host's runner configuration is invalid, and the runner's log says why")
	}
	offers := c
	if c.asks = c.AskForTheRest && ctx.Value(askSession{}) == true; c.asks {
		offers = c.open()
	}
	if !h.available(offers, call.Tool) {
		if c.enabled(call.Tool) && runnerproto.Builtins[call.Tool].Class.Acts() {
			if strings.HasPrefix(call.Tool, "docker_") && len(c.Containers) == 0 && len(c.ReadOnly.Containers) > 0 {
				return c, t, nil, fmt.Errorf("%w: only read_only.containers is configured", errDenied)
			}
			if call.Tool == "systemd_restart" && len(c.Units) == 0 && len(c.ReadOnly.Units) > 0 {
				return c, t, nil, fmt.Errorf("%w: only read_only.units is configured", errDenied)
			}
		}
		if domain.IsCommand(call.Tool) {
			return c, t, nil, errors.New("this host's settings don't allow it")
		}
		return c, t, nil, errors.New("tool is unavailable or disabled on this host")
	}
	t = runnerproto.Builtins[call.Tool]
	if name, isScript := strings.CutPrefix(call.Tool, "script_"); isScript {
		t, _ = runnerproto.Script(name, c.Scripts[name].Class)
		d := c.Scripts[name].details()
		if call.Revision != "" && call.Revision != d.Revision {
			return c, t, nil, errors.New("the script changed on this host")
		}
		if t, err = d.Define(t); err != nil {
			return c, t, nil, err
		}
	}
	if call.Class != t.Class {
		return c, t, nil, errors.New("tool class changed on this host")
	}
	if a, err = t.Arguments(call.Args); err != nil {
		return c, t, a, err
	}
	_, builtin := runnerproto.Builtins[call.Tool]
	if builtin && call.Revision != "" && !domain.IsCommand(call.Tool) {
		// Somebody approved it as this file was then, so it doesn't matter what the file says by now.
		if err = checkSession(ctx, c, call); err != nil {
			return c, t, a, errors.New(runnerproto.NotRun(err.Error()))
		}
	}
	if !c.asks {
		return c, t, a, nil
	}
	// The core judged this the same way before it sent the call, and asked somebody if it had to. That
	// shows in the proof, which is only good for this connection and this file.
	switch j := runnerproto.Judge(c.list(), call.Tool, a.String); {
	case j.Never():
		return c, t, a, fmt.Errorf("%w: the runner configuration rules it out", errDenied)
	case j.Asks():
		if err = checkSession(ctx, c, call); err != nil {
			return c, t, a, errors.New(runnerproto.NotRun(err.Error()))
		}
		c = c.including(call.Tool, a)
	case domain.IsCommand(call.Tool):
		c = c.including(call.Tool, a) // prepare insists on the proof
	}
	return c, t, a, err
}

func (h host) run(ctx context.Context, call runnerproto.Call, now time.Time) (string, error) {
	c, t, a, err := h.check(ctx, call)
	if domain.IsCommand(call.Tool) {
		var start func() (string, error)
		if err == nil {
			start, err = h.prepare(ctx, c, call, a)
		}
		if err != nil {
			return "", notStarted(ctx, err)
		}
		return start()
	}
	if err != nil {
		return "", err
	}
	scriptName, isScript := strings.CutPrefix(call.Tool, "script_")
	if isScript {
		// The file may have changed since the core learned this script's timeout.
		script := c.Scripts[scriptName]
		ctx, cancel := context.WithTimeout(ctx, script.limit)
		defer cancel()
		argv, err := script.expand(a)
		if err != nil {
			return "", err
		}
		return command(ctx, "", argv...)
	}
	if strings.HasPrefix(call.Tool, "kube_") {
		return h.cluster.run(ctx, c.Namespaces, call.Tool, a, now)
	}
	if strings.HasPrefix(call.Tool, "docker_") {
		return h.docker(ctx, c, call.Tool, a, now)
	}
	unit := a.String("unit")
	if call.Tool == "journal" && unit == "boots" {
		return h.boots(ctx)
	}
	if call.Tool == "journal" && unit == "kernel" {
		if !on(c.Kernel) {
			return "", errors.New("kernel messages need kernel: true in the runner configuration")
		}
	} else if unit != "" {
		unit = runnerproto.UnitName(unit) // systemd would add the ending too, so both lists see what runs
		if !c.allowsUnit(unit) {
			return "", deniedTarget("units", c.Units, c.ReadOnly.Units)
		}
		if t.Class.Acts() {
			actual, names, err := unitNames(ctx, unit)
			if err != nil {
				return "", fmt.Errorf("the action didn't run, because the runner couldn't get the unit's real name: %w", err)
			}
			if slices.ContainsFunc(names, c.readOnlyUnit) {
				return "", fmt.Errorf("%w: check read_only.units", errDenied)
			}
			unit = actual
		}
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
		return h.diskUsage(ctx)
	case "journal":
		argv := []string{"journalctl", "--no-pager", "--quiet", "--unit", unit, "--lines", strconv.Itoa(a.Int("tail", 100))}
		if unit == "kernel" {
			argv = append(argv[:3], "_TRANSPORT=kernel", "--lines", strconv.Itoa(a.Int("tail", 100)))
		}
		if _, set := a["boot"]; set {
			argv = append(argv, "--boot="+strconv.Itoa(a.Int("boot", 0)))
		}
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
		out, err := runCommand(ctx, "", a.String("grep"), argv...)
		if boot := a.Int("boot", 0); err == nil && out == "" || err != nil && boot < 0 {
			return h.noEntries(ctx, a, out, err)
		}
		return out, journalError(err)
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
			fields := strings.Fields(line)
			if len(fields) > 3 && c.asks && !c.allowsUnit(fields[0]) {
				filtered = append(filtered, strings.Join(fields[:4], " ")+" ("+askFirst+")")
			}
			if len(fields) > 0 && c.allowsUnit(fields[0]) {
				names := []string{fields[0]}
				if len(c.ReadOnly.Units) > 0 {
					// Without an answer only this name counts, and a restart would be refused anyway.
					_, aliases, _ := unitNames(ctx, fields[0])
					names = append(names, aliases...)
				}
				if slices.ContainsFunc(names, c.readOnlyUnit) {
					line += " (read-only)"
				}
				filtered = append(filtered, line)
			}
		}
		return strings.Join(filtered, "\n"), nil
	case "zfs_status":
		if !installed("zpool") {
			return h.poolStates()
		}
		return command(ctx, "", "zpool", "status")
	case "smart_status":
		device := a.String("device")
		if !runnerproto.Beneath(c.Paths, device) {
			return "", denied("paths", c.Paths)
		}
		out, err := command(ctx, "", "smartctl", "-a", device)
		if code := exitCode(err); code > 0 && code&7 == 0 {
			err = nil // The low three bits mean smartctl failed. The others describe the disk.
		}
		return out, err
	case "compose_up":
		dir := a.String("project")
		switch {
		case slices.Contains(c.Projects, dir):
		case dir == "" || dir != c.approved.project:
			return "", denied("projects", c.Projects)
		case !filepath.IsAbs(dir) || filepath.Clean(dir) != dir:
			return "", errors.New("give a clean absolute path")
		}
		if real, err := filepath.EvalSymlinks(dir); err == nil && real != dir && dir == c.approved.project {
			return "", linked(dir, real) // it would lead somewhere that nobody was shown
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

// unitNames asks systemd for a unit's real name and all of its names, because read_only may
// have it under another one than the call. The one in the call is always among them.
func unitNames(ctx context.Context, unit string) (string, []string, error) {
	out, err := command(ctx, "", "systemctl", "--no-pager", "show", "--property=Id,Names", "--", unit)
	if ctx.Err() != nil {
		return "", nil, cutShort(ctx)
	}
	if err != nil {
		return "", nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(out))
	}
	var actual string
	var names []string
	for line := range strings.Lines(out) {
		switch key, value, _ := strings.Cut(strings.TrimSpace(line), "="); key {
		case "Id":
			actual = value
		case "Names":
			names = strings.Fields(value)
		}
	}
	if !slices.Contains(names, actual) {
		return "", nil, errors.New("systemd didn't say")
	}
	return actual, append(names, unit), nil
}

func (c config) allowsUnit(unit string) bool {
	return runnerproto.UnitMatches(c.Units, unit) || c.readOnlyUnit(unit)
}

func (c config) readOnlyUnit(unit string) bool {
	return runnerproto.UnitMatches(c.ReadOnly.Units, unit)
}

// askFirst marks what a list only names, because this host lets people approve the rest.
const askFirst = "not listed, ask first"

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
func deniedTarget(setting string, listed, readOnly []string) error {
	if len(readOnly) == 0 {
		return denied(setting, listed)
	}
	return fmt.Errorf("%w: check %s and read_only.%s in the runner configuration", errDenied, setting, setting)
}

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

func journalError(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w. If access was denied, add the host systemd-journal group by numeric ID and mount /var/log/journal or /run/log/journal read-only under the host root", err)
}

// journalReadable asks for no entries, only for what journalctl says about the journal. It
// succeeds without any files, and --quiet hides that.
func (h host) journalReadable(ctx context.Context) error {
	argv := []string{"journalctl", "--no-pager", "--lines=0"}
	if h.root != "/" {
		argv = append(argv, "--root", h.root)
	}
	out, err := command(ctx, "", argv...)
	if err != nil {
		return err
	}
	var said []string
	for line := range strings.Lines(out) {
		if !strings.HasPrefix(line, "-- ") { // such as "-- No entries --"
			said = append(said, strings.TrimSpace(line))
		}
	}
	if len(said) == 0 {
		return nil
	}
	return errors.New(strings.TrimSuffix(strings.Join(said, " "), "."))
}

// noEntries says how far back the journal goes, because what was asked for may be older than that.
func (h host) noEntries(ctx context.Context, a runnerproto.Arguments, out string, failed error) (string, error) {
	if failed == nil {
		if err := h.journalReadable(ctx); err != nil {
			return "", journalError(err)
		}
	}
	kept, err := h.keptBoots(ctx)
	if failed != nil && (err != nil || len(kept) == 0 || len(kept) > -a.Int("boot", 0)) {
		return out, journalError(failed)
	}
	answer := "No matching entries."
	if a.String("grep") != "" {
		answer = fmt.Sprintf("None of the last %d entries match. Raise tail to search further back.", a.Int("tail", 100))
	}
	if failed != nil {
		answer = "That boot isn't in the journal any more."
	}
	if len(kept) > 0 && len(kept[0]) > 2 {
		answer += " The journal starts at " + strings.Join(kept[0][2:min(6, len(kept[0]))], " ") + ", and anything older is gone."
	}
	return answer, nil
}

// keptBoots lists the boots the journal still has entries of, oldest first: number, ID, and the
// times of the first and last entry.
func (h host) keptBoots(ctx context.Context, options ...string) ([][]string, error) {
	argv := []string{"journalctl", "--no-pager", "--quiet"}
	if h.root != "/" {
		argv = append(argv, "--root", h.root)
	}
	out, err := command(ctx, "", append(append(argv, "--list-boots"), options...)...)
	if err != nil {
		return nil, err
	}
	var boots [][]string
	for line := range strings.Lines(out) {
		if fields := strings.Fields(line); len(fields) > 1 && len(fields[1]) == 32 {
			boots = append(boots, fields)
		}
	}
	return boots, nil
}

// started is when the kernel says the host booted. The journal may not go back that far.
func (h host) started() string {
	data, _ := os.ReadFile(filepath.Join(h.root, "proc/stat"))
	for line := range strings.Lines(string(data)) {
		if s, ok := strings.CutPrefix(line, "btime "); ok {
			if at, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil {
				return time.Unix(at, 0).UTC().Format("Mon 2006-01-02 15:04:05 UTC")
			}
		}
	}
	return ""
}

func (h host) boots(ctx context.Context) (string, error) {
	base := []string{"journalctl", "--no-pager", "--quiet"}
	if h.root != "/" {
		base = append(base, "--root", h.root)
	}
	boots, err := h.keptBoots(ctx, "--lines=5")
	if err != nil {
		return "", journalError(err)
	}
	var result strings.Builder
	if at := h.started(); at != "" {
		fmt.Fprintf(&result, "The host last started at %s.\n", at)
	}
	result.WriteString("The first and last entry kept of each boot, so a boot can have started earlier:\n")
	for _, fields := range boots {
		ending := "end unknown"
		if fields[0] == "0" {
			ending = "latest boot"
		} else {
			// systemd's shutdown message records intent, not proof of a clean shutdown.
			msg, err := command(ctx, "", append(base, "--boot="+fields[1], "--lines=1", "--output=cat", "MESSAGE_ID=98268866d1d54a499c4e98921d93bc40")...)
			if err != nil {
				return result.String(), journalError(err)
			}
			if strings.TrimSpace(msg) != "" {
				ending = "shutdown requested"
			}
		}
		fmt.Fprintf(&result, "%s (%s)\n", strings.Join(fields, " "), ending)
	}
	if len(boots) == 0 {
		return "", journalError(errors.New("no readable boots"))
	}
	return result.String(), nil
}
