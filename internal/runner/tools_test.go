package runner

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

func put(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func testHost(t *testing.T, yaml string) host {
	t.Helper()
	root := t.TempDir()
	file := filepath.Join(root, "config")
	put(t, file, yaml)
	return host{root: root, socket: filepath.Join(root, "absent.sock"), configFile: file}
}

func execute(t *testing.T, h host, name, args string, fail bool) string {
	t.Helper()
	class := runnerproto.Builtins[name].Class
	if strings.HasPrefix(name, "script_") {
		class = domain.ClassOperate
	}
	call := runnerproto.Call{ID: "one", Tool: name, Class: class, Args: []byte(args)}
	result := h.execute(t.Context(), call, clock.NewFake(time.Unix(1000, 0)).Now())
	if result.IsError != fail {
		t.Fatalf("%s %s: %+v", name, args, result)
	}
	return result.Output
}

func TestConfig(t *testing.T) {
	for _, bad := range []string{
		"unknown: 34", "tools: {unknown: []}", "tools: {enable: '['}", "shell: {allow: ['[']}", "paths: [relative]", "paths: [/a/../b]",
		"scripts: {invalid: {class: platform, command: [echo]}}", "scripts: {ABC: {class: operate, command: [echo]}}", "scripts: {bad: {class: read, command: []}}",
		"tools: {enable: [shell]}\n---\npaths: [/]", "scripts: {bad: {class: read, command: [echo], ignored: true}}",
	} {
		h := testHost(t, bad)
		if _, err := loadConfig(h.configFile); err == nil {
			t.Error(bad)
		}
	}
	h := testHost(t, "")
	c, _ := loadConfig(h.configFile)
	for name, spec := range runnerproto.Builtins {
		if c.enabled(name) != (spec.Class == domain.ClassRead) {
			t.Fatal(name)
		}
	}
	if c.enabled("invented") || c.enabled("script_fake") {
		t.Fatal("unknown name enabled")
	}
	t.Setenv("PATH", h.root)
	v, err := h.capabilities(false)
	if err != nil || !slices.Equal(v.Tools, []string{"disk_usage"}) {
		t.Fatal(v, err)
	}
	put(t, h.configFile, "tools: {enable: ['docker_*', shell], disable: [docker_stop]}\nshell: {allow: ['echo ok']}\n")
	c, err = loadConfig(h.configFile)
	if err != nil || !c.enabled("docker_restart") || c.enabled("docker_stop") || h.available(c, "docker_restart") {
		t.Fatal(c, err)
	}
	if out := execute(t, h, "shell", `{"command":"echo ok"}`, false); out != "ok\n" {
		t.Fatal(out)
	}
	execute(t, h, "shell", `{"command":"echo ok; echo more"}`, true)
	put(t, h.configFile, "shell: {allow: ['.*']}")
	execute(t, h, "shell", `{"command":"echo ok"}`, true)
}

func TestUnitNames(t *testing.T) {
	c := config{Units: []string{"nginx", "php8.2-fpm", "backup.timer"}}
	for unit, want := range map[string]bool{
		"nginx.service": true, "php8.2-fpm.service": true, "backup.timer": true,
		"backup.timer.service": false, "nginx.socket": false, "php8.2.service": false,
	} {
		if c.allowsUnit(unit) != want {
			t.Errorf("%s: allowed is %v", unit, !want)
		}
	}
}

func TestFilesAndReload(t *testing.T) {
	h := testHost(t, "paths: [/allowed]")
	put(t, filepath.Join(h.root, "allowed/file"), "abcdef")
	put(t, filepath.Join(h.root, "allowed/binary"), "abc\x00x")
	put(t, filepath.Join(h.root, "outside"), "private")
	if err := os.Symlink("../outside", filepath.Join(h.root, "allowed/link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("file", filepath.Join(h.root, "allowed/safe")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(h.root, "allowed/fifo"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/allowed/link", "/allowed/../outside", "/outside", "/allowed", "/allowed/binary", "/allowed/fifo", "--help"} {
		execute(t, h, "read_file", fmt.Sprintf(`{"path":%q}`, p), true)
	}
	execute(t, h, "read_file", `{"path":"/allowed/binary","limit":2}`, true)
	execute(t, h, "read_file", `{"path":"/allowed/binary","offset":4}`, true)
	if out := execute(t, h, "read_file", `{"path":"/allowed/safe","offset":2,"limit":3}`, false); out != "cde" {
		t.Fatal(out)
	}
	if out := execute(t, h, "list_dir", `{"path":"/allowed"}`, false); !strings.Contains(out, "file") {
		t.Fatal(out)
	}
	execute(t, h, "list_dir", `{"path":"/"}`, true)
	put(t, h.configFile, "paths: []")
	execute(t, h, "read_file", `{"path":"/allowed/file"}`, true)
	put(t, h.configFile, "paths: [/allowed]\nextra: invalid")
	execute(t, h, "read_file", `{"path":"/allowed/file"}`, true)
}

func TestNetwork(t *testing.T) {
	var hits atomic.Int32
	blocked := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer blocked.Close()
	allowed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength > 0 || r.Header.Get("Authorization") != "" {
			t.Error("unexpected body or credentials")
		}
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, blocked.URL, http.StatusFound)
		case "/same":
			http.Redirect(w, r, "/", http.StatusFound)
		case "/head":
			if r.Method != "HEAD" {
				t.Error(r.Method)
			}
		default:
			if r.Method != "GET" {
				t.Error(r.Method)
			}
		}
	}))
	defer allowed.Close()
	address := allowed.Listener.Addr().String()
	h := testHost(t, fmt.Sprintf("network: [%q]", address))
	for _, tc := range []struct {
		url, extra string
		fail       bool
	}{
		{allowed.URL, "", false}, {allowed.URL + "/same", "", false}, {allowed.URL + "/head", `,"method":"HEAD"`, false},
		{allowed.URL + "/redirect", "", true}, {blocked.URL, "", true}, {"http://unlisted.invalid", "", true},
		{"http://user:pass@" + address, "", true}, {allowed.URL, `,"method":"POST"`, true}, {allowed.URL, `,"headers":{"Authorization":"test"}`, true}, {allowed.URL, `,"body":"test"`, true},
	} {
		execute(t, h, "http_check", fmt.Sprintf(`{"url":%q%s}`, tc.url, tc.extra), tc.fail)
	}
	if hits.Load() != 0 {
		t.Fatal("unlisted host contacted")
	}
	execute(t, h, "tcp_check", fmt.Sprintf(`{"address":%q}`, address), false)
	execute(t, h, "tcp_check", fmt.Sprintf(`{"address":%q}`, blocked.Listener.Addr().String()), true)
}

func TestScripts(t *testing.T) {
	h := testHost(t, `scripts:
  rerun-backup:
    command: [/bin/echo, 'literal; password=hidden']
    class: operate
`)
	v, err := h.capabilities(false)
	if err != nil || v.Scripts["rerun-backup"] != domain.ClassOperate {
		t.Fatal(v, err)
	}
	if out := execute(t, h, "script_rerun-backup", "{}", false); out != "literal; password=[redacted]\n" {
		t.Fatal(out)
	}
	execute(t, h, "script_rerun-backup", `{"extra":"x"}`, true)
	execute(t, h, "script_unknown", "{}", true)
	put(t, h.configFile, "scripts: {rerun-backup: {command: [/bin/echo], class: write}}")
	execute(t, h, "script_rerun-backup", "{}", true)
}

func TestCommands(t *testing.T) {
	h := testHost(t, "")
	work := filepath.Join(h.root, "work")
	put(t, filepath.Join(work, "compose.yml"), "services: {}")
	put(t, h.configFile, "tools: {enable: [compose_up, systemd_restart]}\nunits: ['web*', php8.3-fpm, backup.timer]\npaths: [/dev]\nprojects: ["+work+"]")
	t.Setenv("PATH", h.root)
	for _, name := range []string{"docker", "journalctl", "systemctl", "smartctl", "zpool"} {
		executable(t, filepath.Join(h.root, name), knownUnits+"printf '%s\\n' \"$@\"\n")
	}
	for _, tc := range []struct{ name, args, want string }{
		{"compose_up", fmt.Sprintf(`{"project":%q}`, work), "compose\nup\n-d\n"},
		{"systemd_status", `{"unit":"web.service"}`, "status\n--\nweb.service"},
		{"systemd_restart", `{"unit":"web.service"}`, "restart\n--\nweb.service"},
		{"systemd_restart", `{"unit":"php8.3-fpm.service"}`, "restart\n--\nphp8.3-fpm.service"},
		{"journal", `{"unit":"web","tail":5,"since":"1m"}`, "--unit\nweb.service\n--lines\n5\n--root\n" + h.root + "\n--since\n@940"},
		{"journal", `{"unit":"web","grep":"web"}`, "web.service\n"},
		{"smart_status", `{"device":"/dev/sda"}`, "-a\n/dev/sda"},
		{"zfs_status", "{}", "status"},
	} {
		if got := execute(t, h, tc.name, tc.args, false); !strings.Contains(got, tc.want) {
			t.Error(tc.name, got)
		}
	}
	execute(t, h, "compose_up", `{"project":"/unknown"}`, true)
	execute(t, h, "systemd_restart", `{"unit":"other"}`, true)
	execute(t, h, "systemd_restart", `{"unit":"backup.timer.service"}`, true)
	execute(t, h, "systemd_restart", `{"unit":"--help"}`, true)
	execute(t, h, "journal", `{"unit":"web","since":"--follow"}`, true)
	execute(t, h, "smart_status", `{"device":"--all"}`, true)
	put(t, filepath.Join(h.root, "systemctl"), "#!/bin/sh\necho web.service failed\necho secret.service failed\n")
	if out := execute(t, h, "systemd_failed", "{}", false); out != "web.service failed" {
		t.Fatal(out)
	}
}

func TestMetrics(t *testing.T) {
	h := testHost(t, "")
	for file, data := range map[string]string{"loadavg": "1.0", "meminfo": "memory", "sys/kernel/osrelease": "kernel", "uptime": "60 1"} {
		put(t, filepath.Join(h.root, "proc", file), data)
	}
	for _, pid := range []int{1, 2} {
		fields := strings.Fields(strings.Repeat("0 ", 22))
		fields[11] = fmt.Sprint(3 - pid)
		fields[21] = fmt.Sprint(pid)
		put(t, filepath.Join(h.root, "proc", fmt.Sprint(pid), "stat"), fmt.Sprintf("%d (proc %d) %s", pid, pid, strings.Join(fields, " ")))
	}
	info := execute(t, h, "host_info", "{}", false)
	for _, s := range []string{"1.0", "memory", "kernel", "60 1"} {
		if !strings.Contains(info, s) {
			t.Error(info)
		}
	}
	execute(t, h, "disk_usage", "{}", false)
	for _, order := range []string{"memory", "cpu"} {
		out := execute(t, h, "processes", fmt.Sprintf(`{"sort":%q,"limit":1}`, order), false)
		if strings.Contains(out, "proc 1") != (order == "cpu") || strings.Contains(out, "proc 2") != (order == "memory") {
			t.Fatal(out)
		}
	}
}

func TestDockerBounds(t *testing.T) {
	if out, err := dockerLogs(strings.NewReader("tty"), true, ""); out != "tty" || err != nil {
		t.Fatal(out, err)
	}
	if _, err := dockerLogs(strings.NewReader("\x01\x00\x00\x00\x00\x00\x00\x0aabc"), false, ""); err == nil {
		t.Fatal("short frame accepted")
	}
	var buf capture
	for range 500 {
		buf.Write([]byte(strings.Repeat("a", 1000)))
	}
	buf.Write([]byte("end"))
	r := runnerproto.Result{Output: buf.String()}
	r.Sanitize()
	if !r.Truncated || len(r.Output) > runnerproto.MaxOutput || !strings.HasSuffix(r.Output, "end") {
		t.Fatal(len(r.Output))
	}
}

func TestGrepBeforeTruncation(t *testing.T) {
	var b capture
	b.grep = "important"
	for _, s := range []string{strings.Repeat("ignore\n", 50000), "imp", "ortant line\n", strings.Repeat("ignore\n", 50000), "important end"} {
		if _, err := b.Write([]byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	if got := b.String(); got != "important line\nimportant end" {
		t.Fatal(got)
	}
}

func TestScriptTimeouts(t *testing.T) {
	for _, tc := range []struct {
		setting string
		want    time.Duration
	}{
		{"", 5 * time.Minute}, {", timeout: 1m30s", 90 * time.Second}, {", timeout: 15m", 15 * time.Minute},
		{", timeout: -1s", 0}, {", timeout: 0s", 0}, {", timeout: 15m1ms", 0}, {", timeout: forever", 0}, {", timeout: 1ns", 0},
	} {
		t.Run(tc.setting, func(t *testing.T) {
			h := testHost(t, "scripts: {backup: {command: [/bin/echo], class: operate"+tc.setting+"}}")
			c, err := loadConfig(h.configFile)
			if tc.want == 0 {
				if err == nil || !strings.Contains(err.Error(), "backup.timeout") {
					t.Fatal(err)
				}
				return
			}
			if err != nil || c.Scripts["backup"].limit != tc.want {
				t.Fatal(c, err)
			}
			caps, err := h.capabilities(false)
			if err != nil || caps.Scripts["backup"] != domain.ClassOperate {
				t.Fatal(caps, err)
			}
			if ms := caps.ScriptTimeoutsMS["backup"]; tc.want != 5*time.Minute && ms != tc.want.Milliseconds() {
				t.Fatal(ms)
			}
		})
	}
}

func TestLocalScriptTimeoutAndEarlierDeadline(t *testing.T) {
	for _, tc := range []struct {
		setting  string
		deadline time.Duration
	}{
		{"30ms", time.Minute}, {"2m", 30 * time.Millisecond},
	} {
		e := enrolledClient(t)
		put(t, e.host.configFile, "scripts: {fixed: {class: operate, command: [/bin/sleep, '2'], timeout: "+tc.setting+"}}")
		e.start(t.Context(), e.call("work", tc.deadline), nil)
		e.workers.Wait()
		if got := e.state.pending(); len(got) != 1 || !got[0].IsError || !strings.Contains(got[0].Output, "too long") {
			t.Fatal(got)
		}
	}
}

func TestReadOnlyUnits(t *testing.T) {
	h := testHost(t, "units: ['*']\nread_only: {units: [web, 'worker.*', db.service]}\ntools: {enable: [systemd_restart]}")
	t.Setenv("PATH", h.root)
	executable(t, filepath.Join(h.root, "systemctl"), knownUnits+"echo web.service failed\n")
	for _, unit := range []string{"web.service", "web", "worker.service", "worker", "db.service", "db"} {
		if out := execute(t, h, "systemd_restart", fmt.Sprintf(`{"unit":%q}`, unit), true); !strings.Contains(out, "read_only.units") {
			t.Errorf("%s: %s", unit, out)
		}
	}
	put(t, h.configFile, "read_only: {units: [web]}")
	execute(t, h, "systemd_status", `{"unit":"web"}`, false)
	if out := execute(t, h, "systemd_failed", "{}", false); !strings.Contains(out, "read-only") {
		t.Fatal(out)
	}
}

// knownUnits is the start of a systemctl that answers as the real one does when it's asked for
// names: ssh has the alias sshd, also as a template, and a template by itself is no unit.
const knownUnits = `for unit; do :; done
if [ "$2" = show ]; then
	case $unit in
	ssh.service | sshd.service) echo Id=ssh.service && echo Names=ssh.service sshd.service ;;
	ssh@1.service | sshd@1.service) echo Id=ssh@1.service && echo Names=ssh@1.service sshd@1.service ;;
	*@.service) echo "Failed to get properties: Unit name $unit is neither a valid invocation ID nor unit name." >&2 && exit 1 ;;
	*) echo "Id=$unit" && echo "Names=$unit" ;;
	esac
	exit
fi
`

func TestUnitAliases(t *testing.T) {
	h := testHost(t, "")
	t.Setenv("PATH", h.root)
	executable(t, filepath.Join(h.root, "systemctl"), knownUnits+"echo \"$2 $unit\"\n")
	for _, tc := range []struct{ units, readOnly, unit, want string }{
		{"'*'", "ssh", "sshd", "read_only.units"},
		{"'*'", "sshd.service", "ssh", "read_only.units"},
		{"sshd", "ssh", "sshd", "read_only.units"},
		{"'*'", "'ssh@*'", "sshd@1", "read_only.units"},
		{"web", "backup", "sshd", "not allowed"},
		{"sshd", "backup", "sshd", ""},
		{"sshd", "ssh", "ssh", "read_only.units"},
		{"ssh", "backup", "sshd", "not allowed"}, // the core's policy knows only the name in the call
		{"'*'", "backup", "sshd@", "action didn't run"},
	} {
		put(t, h.configFile, fmt.Sprintf("units: [%s]\nread_only: {units: [%s]}\ntools: {enable: [systemd_restart]}", tc.units, tc.readOnly))
		out := execute(t, h, "systemd_restart", fmt.Sprintf(`{"unit":%q}`, tc.unit), tc.want != "")
		if tc.want == "" && out != "restart ssh.service\n" || !strings.Contains(out, tc.want) || tc.want != "" && strings.Contains(out, "restart ssh") {
			t.Errorf("%+v: %s", tc, out)
		}
	}
	// Looking goes by the name in the call, whatever else the unit is called.
	put(t, h.configFile, "read_only: {units: [sshd]}")
	if out := execute(t, h, "systemd_status", `{"unit":"sshd"}`, false); out != "status sshd.service\n" {
		t.Error(out)
	}
	execute(t, h, "systemd_status", `{"unit":"ssh"}`, true)
}

func TestFailedUnitsAreMarkedByTheirAliases(t *testing.T) {
	h := testHost(t, "units: ['*']\nread_only: {units: [sshd, 'sshd@*']}")
	t.Setenv("PATH", h.root)
	executable(t, filepath.Join(h.root, "systemctl"), knownUnits+"echo ssh.service failed\necho ssh@1.service failed\necho web.service failed\necho odd@.service failed\n")
	if out := execute(t, h, "systemd_failed", "{}", false); out != "ssh.service failed (read-only)\nssh@1.service failed (read-only)\nweb.service failed\nodd@.service failed" {
		t.Error(out)
	}
	// It's marked by any name, but only listed by the one it has here.
	put(t, h.configFile, "units: [web]\nread_only: {units: [sshd]}")
	if out := execute(t, h, "systemd_failed", "{}", false); out != "web.service failed" {
		t.Error(out)
	}
}

func TestUnitWithoutARealName(t *testing.T) {
	h := testHost(t, "units: ['*']\ntools: {enable: [systemd_restart]}")
	t.Setenv("PATH", h.root)
	restarted := filepath.Join(h.root, "restarted")
	for name, tc := range map[string]struct {
		show, want string
		limit      time.Duration
	}{
		"without systemd":   {"echo \"System has not been booted with systemd as init system (PID 1). Can't operate.\" >&2; exit 1", "not been booted with systemd", time.Minute},
		"an empty answer":   {"exit 0", "didn't say", time.Minute},
		"half an answer":    {"echo Id=web.service; exit 0", "didn't say", time.Minute},
		"no answer in time": {"while :; do :; done", "took too long", 200 * time.Millisecond},
	} {
		t.Run(name, func(t *testing.T) {
			executable(t, filepath.Join(h.root, "systemctl"), "if [ \"$2\" = show ]; then "+tc.show+"; fi\n: >"+restarted+"\n")
			ctx, cancel := context.WithTimeout(t.Context(), tc.limit)
			defer cancel()
			call := runnerproto.Call{ID: "one", Tool: "systemd_restart", Class: domain.ClassOperate, Args: []byte(`{"unit":"web"}`)}
			result := h.execute(ctx, call, time.Unix(1000, 0))
			if !result.IsError || !strings.Contains(result.Output, "the action didn't run") || !strings.Contains(result.Output, tc.want) || strings.Contains(result.Output, "may still") {
				t.Error(result)
			}
			if _, err := os.Stat(restarted); !os.IsNotExist(err) {
				t.Error("restarted it all the same")
			}
		})
	}
}
