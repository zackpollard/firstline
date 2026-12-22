package runner

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestHostStorage(t *testing.T) {
	h := testHost(t, "")
	t.Setenv("PATH", h.root)
	put(t, filepath.Join(h.root, "proc/spl/kstat/zfs/data/state"), "DEGRADED\n")
	out := execute(t, h, "zfs_status", "{}", false)
	if !strings.Contains(out, "data: DEGRADED") || !strings.Contains(out, "zpool") {
		t.Fatal(out)
	}
	put(t, filepath.Join(h.root, "proc/1/mountinfo"), `1 0 0:1 / / ro - zfs data/root ro
2 0 0:2 / /home ro - zfs data/home ro
3 0 0:3 / /net ro - nfs4 share ro
4 0 0:4 / /containers ro - overlay overlay ro
5 0 0:5 / /other\040mount ro - ext4 /dev/test ro
6 0 0:5 / /duplicate ro - ext4 /dev/test ro`)
	out = execute(t, h, "disk_usage", "{}", false)
	if strings.Contains(out, "/home") || strings.Contains(out, "overlay") || strings.Contains(out, "duplicate") || !strings.Contains(out, "/net (nfs4)") || !strings.Contains(out, "/other mount (ext4): not visible") {
		t.Fatal(out)
	}
}

func TestJournalBoots(t *testing.T) {
	h := testHost(t, "kernel: true")
	t.Setenv("PATH", h.root)
	put(t, filepath.Join(h.root, "var/log/journal/boots"), "-1 0123456789abcdef0123456789abcdef yesterday\n")
	executable(t, filepath.Join(h.root, "journalctl"), `case "$*" in
*--list-boots*) read -r line < "$4/var/log/journal/boots"; echo "$line";;
*MESSAGE_ID*) echo shutdown;;
*) echo "$*";;
esac`)
	out := execute(t, h, "journal", `{"unit":"kernel","boot":-1}`, false)
	if !strings.Contains(out, "_TRANSPORT=kernel") || !strings.Contains(out, "--boot=-1") {
		t.Fatal(out)
	}
	put(t, filepath.Join(h.root, "proc/stat"), "cpu 1 2\nbtime 1767600000\n")
	if out := execute(t, h, "journal", `{"unit":"boots"}`, false); !strings.Contains(out, "shutdown requested") || !strings.Contains(out, "last started at Mon 2026-01-05 08:00:00 UTC") {
		t.Fatal(out)
	}
	executable(t, filepath.Join(h.root, "journalctl"), "echo 'Insufficient permissions' >&2; exit 1")
	if out := execute(t, h, "journal", `{"unit":"kernel"}`, true); !strings.Contains(out, "systemd-journal") {
		t.Fatal(out)
	}
	put(t, h.configFile, "units: ['*']")
	execute(t, h, "journal", `{"unit":"kernel"}`, true)
}

func TestScriptArguments(t *testing.T) {
	h := testHost(t, `scripts:
  copy:
    class: operate
    description: Copy a file
    command: [printf, '%s|%s', 'file={file}', '{mode}']
    args:
      file: {description: File, pattern: '.+'}
      mode: {description: Mode, values: ['-a', '-b'], default: '-a'}
`)
	if out := execute(t, h, "script_copy", `{"file":"one two; echo hi"}`, false); out != "file=one two; echo hi|-a" {
		t.Fatal(out)
	}
	for _, args := range []string{`{}`, `{"file":"-x"}`, `{"file":"x","mode":"-x"}`} {
		execute(t, h, "script_copy", args, true)
	}
}

func TestDeploymentGuard(t *testing.T) {
	for _, state := range []string{"starting", "healthy"} {
		h := engineHost(t, "containers: [web]\ntools: {enable: ['docker_*']}", func(w http.ResponseWriter, r *http.Request) {
			if r.Method == "POST" {
				t.Error("unexpected action")
			}
			if r.URL.Path == "/containers/json" {
				fmt.Fprint(w, `[{"Created":960}]`)
				return
			}
			fmt.Fprintf(w, `{"Id":"abc","Name":"/web","Config":{"Labels":{"com.docker.compose.project":"test"}},"State":{"StartedAt":"then","Health":{"Status":%q}}}`, state)
		})
		for _, name := range []string{"docker_restart", "docker_stop"} {
			out := execute(t, h, name, `{"container":"web"}`, true)
			if !strings.Contains(out, "Check") {
				t.Fatal(out)
			}
		}
	}
}

func TestScriptConfiguration(t *testing.T) {
	for _, script := range []string{
		"command: [echo, '{missing}']",
		"command: [echo], args: {x: {description: Value, pattern: '.+'}}",
		"command: [echo, '{x}'], args: {x: {description: Value, values: [one], pattern: '.+'}}",
		"command: [echo, '{x}'], args: {x: {description: Value, pattern: '.+', default: '-x'}}",
		"command: [echo, '{x}'], args: {x: {description: Value, pattern: '['}}",
		"command: [echo], description: " + strings.Repeat("x", 301),
		// Beside another host's own runner argument, this would leave no name for Firstline's.
		"command: [echo, '{firstline_runner}'], args: {firstline_runner: {description: Value, pattern: '.+'}}",
	} {
		h := testHost(t, "scripts: {test: {class: operate, "+script+"}}")
		if _, err := loadConfig(h.configFile); err == nil {
			t.Error(script)
		}
	}
}

func deviceOf(t *testing.T, path string) string {
	t.Helper()
	var st unix.Stat_t
	if err := unix.Stat(path, &st); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%d:%d", unix.Major(st.Dev), unix.Minor(st.Dev))
}

func TestDiskUsageLooksPastHiddenMounts(t *testing.T) {
	h := testHost(t, "")
	mounts := func(lines ...string) string {
		t.Helper()
		body := ""
		for i, line := range lines {
			body += fmt.Sprintf("%d 0 %s\n", i+1, strings.ReplaceAll(line, "DEV", deviceOf(t, h.root)))
		}
		put(t, filepath.Join(h.root, "proc/1/mountinfo"), body)
		return execute(t, h, "disk_usage", "{}", false)
	}
	put(t, filepath.Join(h.root, "data/file"), "")
	put(t, filepath.Join(h.root, "home/file"), "")

	out := mounts("DEV / /gone rw - ext4 /dev/a rw", "DEV /x /home rw - ext4 /dev/a rw", "DEV / /data rw - ext4 /dev/a rw")
	if strings.Count(out, "\n") != 1 || !strings.Contains(out, "/home (ext4): ") || !strings.Contains(out, "bytes total") {
		t.Error(out)
	}
	out = mounts("0:1 / /gone rw - zfs data/gone rw", "DEV / /home rw - zfs data/home\\040dir rw")
	if strings.Count(out, "\n") != 1 || !strings.Contains(out, "/home (zfs data): ") || !strings.Contains(out, "free in data/home dir. A quota or reservation") {
		t.Error(out)
	}
	// Whatever is mounted first, the pool's own dataset knows the pool best.
	out = mounts("DEV / /home rw - zfs data/home rw", "DEV / /data rw - zfs data rw")
	if strings.Count(out, "\n") != 1 || !strings.Contains(out, "/data (zfs data): ") || !strings.Contains(out, "free in the pool") || strings.Contains(out, "total") {
		t.Error(out)
	}
}

func TestFilesystemReplacedWhileItIsRead(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "mount")
	point := func(target string) {
		if err := os.Symlink(target, link+".new"); err != nil {
			t.Error(err)
		} else if err := os.Rename(link+".new", link); err != nil {
			t.Error(err)
		}
	}
	point(dir)
	h, m := host{root: "/"}, mount{point: link, kind: "ext4", device: deviceOf(t, dir)}
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			default:
				point("/proc") // its size is 0 bytes
				point(dir)
			}
		}
	}()
	for range 20000 {
		if out := h.filesystemUsage(t.Context(), m); strings.HasPrefix(out, "0 bytes total") {
			t.Error("another filesystem's figures: ", out)
			break
		}
	}
	close(stop)
	<-stopped
}

// What took a mount's place can be a network filesystem that never answers.
func TestOnlyTheListedFilesystemIsAsked(t *testing.T) {
	real, asked := fstatfs, 0
	defer func() { fstatfs = real }()
	fstatfs = func(fd int, fs *unix.Statfs_t) error { asked++; return real(fd, fs) }
	dir := t.TempDir()
	if out := (mount{kind: "ext4", device: "0:1"}).usage(dir); out != notVisible || asked != 0 {
		t.Errorf("%s, asked %d times", out, asked)
	}
	if out := (mount{kind: "ext4", device: deviceOf(t, dir)}).usage(dir); !strings.Contains(out, "bytes total") || asked != 1 {
		t.Errorf("%s, asked %d times", out, asked)
	}
}

func TestAStuckMountHoldsUpNoOther(t *testing.T) {
	h := testHost(t, "")
	device := deviceOf(t, h.root)
	put(t, filepath.Join(h.root, "data/file"), "")
	put(t, filepath.Join(h.root, "proc/1/mountinfo"), "1 0 0:1 / /stuck rw - ext4 /dev/a rw\n2 0 "+device+" / /data rw - ext4 /dev/b rw\n")
	release := make(chan struct{})
	defer close(release)
	// A disk that has stopped answering keeps the first call's probe in the kernel.
	probes.DoChan("0:1 "+filepath.Join(h.root, "stuck"), func() (any, error) { <-release; return "", nil })
	before := runtime.NumGoroutine()
	for range 20 {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Millisecond)
		if out := h.filesystemUsage(ctx, mount{point: "/stuck", kind: "ext4", device: "0:1"}); out != "timed out" {
			t.Error(out)
		}
		cancel()
	}
	if n := runtime.NumGoroutine(); n > before+5 {
		t.Errorf("%d probes were left behind", n-before)
	}
	if out := execute(t, h, "disk_usage", "{}", false); !strings.Contains(out, "/stuck (ext4): timed out") || !strings.Contains(out, "/data (ext4): ") || !strings.Contains(out, "bytes total") {
		t.Error(out)
	}
}

func TestJournalSaysWhatItCannotRead(t *testing.T) {
	h := testHost(t, "kernel: true\nunits: [web]")
	t.Setenv("PATH", h.root)
	// As journalctl does it: --quiet hides why there is nothing.
	fake := func(says string) {
		executable(t, filepath.Join(h.root, "journalctl"), `case "$*" in *--quiet*) ;; *) echo "`+says+`" >&2; echo "-- No entries --";; esac`)
	}
	for _, args := range []string{`{"unit":"kernel"}`, `{"unit":"web"}`, `{"unit":"web","grep":"oom"}`} {
		fake("No journal files were found.")
		if out := execute(t, h, "journal", args, true); !strings.Contains(out, "No journal files were found") || !strings.Contains(out, "/run/log/journal") {
			t.Error(args, out)
		}
		fake("-- Journal begins at Mon 2026-01-05, ends at Tue 2026-01-06. --")
		if out := execute(t, h, "journal", args, false); !strings.HasPrefix(out, "No") {
			t.Error(args, out)
		}
	}
}

func TestJournalSaysHowFarBackItGoes(t *testing.T) {
	h := testHost(t, "kernel: true")
	t.Setenv("PATH", h.root)
	executable(t, filepath.Join(h.root, "journalctl"), `case "$*" in
*--list-boots*) echo "-1 0123456789abcdef0123456789abcdef Mon 2026-01-05 08:00:00 UTC Tue 2026-01-06 08:00:00 UTC"
	echo "0 1123456789abcdef0123456789abcdef Tue 2026-01-06 09:00:00 UTC Wed 2026-01-07 08:00:00 UTC";;
*--boot=-2*) echo "No journal boot entry found" >&2; exit 1;;
*--boot=-1*) echo "Input/output error" >&2; exit 1;;
esac`)
	for args, want := range map[string]string{
		`{"unit":"kernel","grep":"oom","tail":9}`: "None of the last 9 entries match. Raise tail to search further back. The journal starts at Mon 2026-01-05 08:00:00 UTC, and anything older is gone.",
		`{"unit":"kernel"}`:                       "No matching entries. The journal starts at Mon 2026-01-05 08:00:00 UTC, and anything older is gone.",
		`{"unit":"kernel","boot":-2}`:             "That boot isn't in the journal any more. The journal starts at Mon 2026-01-05 08:00:00 UTC, and anything older is gone.",
	} {
		if out := execute(t, h, "journal", args, false); out != want {
			t.Error(args, out)
		}
	}
	if out := execute(t, h, "journal", `{"unit":"kernel","boot":-1}`, true); !strings.Contains(out, "Input/output error") {
		t.Error(out)
	}
}

func TestScriptsHaveToFitInAMessage(t *testing.T) {
	var yaml strings.Builder
	yaml.WriteString("scripts:\n")
	for i := range 100 {
		fmt.Fprintf(&yaml, "  s%d: {class: read, command: [echo, '{x}'], args: {x: {description: %s, values: [a]}}}\n", i, strings.Repeat("x", 3000))
	}
	_, err := loadConfig(testHost(t, yaml.String()).configFile)
	if err == nil || !strings.Contains(err.Error(), "KiB") {
		t.Fatal(err)
	}
}

func TestFilesystemsThatStoreNothingAreLeftOut(t *testing.T) {
	real := fstatfs
	defer func() { fstatfs = real }()
	fstatfs = func(_ int, fs *unix.Statfs_t) error { *fs = unix.Statfs_t{}; return nil }
	h := testHost(t, "")
	put(t, filepath.Join(h.root, "proc/1/mountinfo"), "1 0 "+deviceOf(t, h.root)+" / / rw - nfsd nfsd rw\n")
	if out := execute(t, h, "disk_usage", "{}", false); out != "" {
		t.Error(out)
	}
}
