package runner

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func executable(t *testing.T, path, script string) {
	t.Helper()
	put(t, path, "#!/bin/sh\n"+script)
	if err := os.Chmod(path, 0700); err != nil {
		t.Fatal(err)
	}
}

// systemctl and smartctl use their exit status to describe what they found.
func TestBadNewsIsNotAFailedCommand(t *testing.T) {
	h := testHost(t, "units: [web.service]\npaths: [/dev]")
	t.Setenv("PATH", h.root)
	for _, tc := range []struct {
		command, tool, args string
		status              int
		fail                bool
	}{
		{"systemctl", "systemd_status", `{"unit":"web.service"}`, 3, false},
		{"systemctl", "systemd_status", `{"unit":"web.service"}`, 1, true}, // it can't reach systemd, as in a container
		{"systemctl", "systemd_status", `{"unit":"web.service"}`, 4, true},
		{"smartctl", "smart_status", `{"device":"/dev/sda"}`, 8 | 64, false},
		{"smartctl", "smart_status", `{"device":"/dev/sda"}`, 2, true},
		{"smartctl", "smart_status", `{"device":"/dev/sda"}`, 8 | 2, true},
	} {
		executable(t, filepath.Join(h.root, tc.command), fmt.Sprintf("echo report\nexit %d\n", tc.status))
		if out := execute(t, h, tc.tool, tc.args, tc.fail); !strings.HasPrefix(out, "report") {
			t.Error(tc, out)
		}
	}
}

func TestScriptThatLeavesAProcessBehind(t *testing.T) {
	h := testHost(t, "")
	start := filepath.Join(h.root, "start")
	executable(t, start, "sleep 5 &\necho started\n")
	put(t, h.configFile, "scripts: {start: {command: ["+start+"], class: operate}}")
	if out := execute(t, h, "script_start", "{}", false); out != "started\n" {
		t.Fatal(out)
	}
}

// A pattern that keeps a command free of ; and & is meant to keep it to one command.
func TestShellTakesOneLine(t *testing.T) {
	h := testHost(t, "tools: {enable: [shell]}\nshell: {allow: ['echo [^;&|]*']}")
	execute(t, h, "shell", `{"command":"echo one"}`, false)
	if out := execute(t, h, "shell", `{"command":"echo one\necho two"}`, true); strings.Contains(out, "two") {
		t.Fatal(out)
	}
}

func TestComposeRunsOnlyTheListedProject(t *testing.T) {
	h := testHost(t, "")
	t.Setenv("PATH", h.root)
	executable(t, filepath.Join(h.root, "docker"), "pwd\n")
	project, empty := filepath.Join(h.root, "srv/app"), filepath.Join(h.root, "srv/app/empty")
	put(t, filepath.Join(project, "compose.yaml"), "services: {}")
	if err := os.Mkdir(empty, 0700); err != nil {
		t.Fatal(err)
	}
	put(t, h.configFile, fmt.Sprintf("tools: {enable: [compose_up]}\nprojects: [%s, %s, /srv/app]", project, empty))
	if out := execute(t, h, "compose_up", fmt.Sprintf(`{"project":%q}`, project), false); out != project+"\n" {
		t.Fatal(out)
	}
	// Compose would go up to the parent's file and start a project nobody listed.
	execute(t, h, "compose_up", fmt.Sprintf(`{"project":%q}`, empty), true)
	// Run from <host root>/srv/app, Compose would bind that path on the host, which is empty.
	if out := execute(t, h, "compose_up", `{"project":"/srv/app"}`, true); !strings.Contains(out, "same path") {
		t.Fatal(out)
	}
}

func TestReadFileAcrossBoundaries(t *testing.T) {
	h := testHost(t, "paths: [/log]")
	key := "-----BEGIN PRIVATE KEY-----\nc2VjcmV0LWtleS1ib2R5\nbW9yZS1rZXktYm9keQ==\n-----END PRIVATE KEY-----\n"
	for name, body := range map[string]string{"words": "日本語", "colour": "\x1b[31merror\x1b[0m\n", "latin": "caf\xe9\n", "key": "before\n" + key + "after\n", "password": "password=hunter2secret\nafter\n"} {
		put(t, filepath.Join(h.root, "log", name), body)
	}
	read := func(name string, offset, limit int) string {
		return execute(t, h, "read_file", fmt.Sprintf(`{"path":"/log/%s","offset":%d,"limit":%d}`, name, offset, limit), false)
	}
	if out := read("words", 1, 6); out != "本" {
		t.Errorf("split characters: %q", out)
	}
	if out := read("colour", 0, 100); !strings.Contains(out, "error") {
		t.Errorf("coloured log: %q", out)
	}
	if out := read("latin", 0, 100); !strings.HasPrefix(out, "caf") {
		t.Errorf("stray byte: %q", out)
	}
	for offset := range len("before\n" + key) {
		if out := read("key", offset, 1000); strings.Contains(out, "ZXk") || strings.Contains(out, "c2Vj") || strings.Contains(out, "bW9y") || strings.Contains(out, "a2V5") || strings.Contains(out, "Ym9k") || !strings.HasSuffix(out, "after\n") {
			t.Fatalf("offset %d: %q", offset, out)
		}
	}
	for offset := range len("password=hunter2secret") {
		if out := read("password", offset, 1000); strings.Contains(out, "secret") || !strings.HasSuffix(out, "after\n") {
			t.Fatalf("offset %d: %q", offset, out)
		}
	}
}

func TestGrepCannotUncoverSecrets(t *testing.T) {
	h := testHost(t, "units: [web]")
	t.Setenv("PATH", h.root)
	executable(t, filepath.Join(h.root, "journalctl"), `case "$*" in *--lines=0*) exit;; esac
echo '-----BEGIN PRIVATE KEY-----'
echo 'c2VjcmV0LWtleS1ib2R5'
echo '-----END PRIVATE KEY-----'
echo 'password=hunter2'
echo 'c2 is down'
`)
	if out := execute(t, h, "journal", `{"unit":"web","grep":"c2"}`, false); out != "c2 is down\n" {
		t.Errorf("part of a key: %q", out)
	}
	if out := execute(t, h, "journal", `{"unit":"web","grep":"password=h"}`, false); !strings.HasPrefix(out, "None of the last 100 entries match.") {
		t.Errorf("confirmed a guess at a password: %q", out)
	}
}

func TestOwnKeyStaysPrivate(t *testing.T) {
	h := testHost(t, "paths: [/data]")
	s, err := openState(filepath.Join(h.root, "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.dir.Close()
	if out := execute(t, h, "read_file", `{"path":"/data/runner.json"}`, false); !strings.Contains(out, "[redacted]") {
		t.Fatal(out)
	}
}

// One name must not be able to look like several rows.
func TestHostileNamesStayOnOneLine(t *testing.T) {
	h := testHost(t, "paths: [/files]")
	put(t, filepath.Join(h.root, "files/a\nb"), "")
	if out := execute(t, h, "list_dir", `{"path":"/files/"}`, false); strings.Contains(out, "\n") {
		t.Errorf("file name: %q", out)
	}
	put(t, filepath.Join(h.root, "proc/uptime"), "60 1")
	put(t, filepath.Join(h.root, "proc/7/stat"), "7 (x\n1\t99.0\t1\tinit) "+strings.Repeat("0 ", 22))
	if out := execute(t, h, "processes", "{}", false); strings.Count(out, "\n") != 2 {
		t.Errorf("process name: %q", out)
	}
}

func TestChecksSayWhatFailed(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := listener.Addr().String()
	listener.Close()
	secure := httptest.NewTLSServer(http.NotFoundHandler())
	defer secure.Close()
	secure.Config.ErrorLog = nil
	h := testHost(t, fmt.Sprintf("network: [%q, %q]", closed, secure.Listener.Addr()))
	if out := execute(t, h, "tcp_check", fmt.Sprintf(`{"address":%q}`, closed), true); !strings.Contains(out, "refused") {
		t.Error(out)
	}
	if out := execute(t, h, "http_check", fmt.Sprintf(`{"url":"http://%s/?token=x"}`, closed), true); !strings.Contains(out, "refused") || strings.Contains(out, "token") {
		t.Error(out)
	}
	if out := execute(t, h, "http_check", fmt.Sprintf(`{"url":%q}`, secure.URL), true); !strings.Contains(out, "certificate") {
		t.Error(out)
	}
}

func TestRefusalSaysWhatIsListed(t *testing.T) {
	h := testHost(t, "units: [nginx.service]")
	t.Setenv("PATH", h.root)
	executable(t, filepath.Join(h.root, "systemctl"), "")
	if out := execute(t, h, "systemd_status", `{"unit":"postgresql"}`, true); !strings.Contains(out, "nginx.service") {
		t.Fatal(out)
	}
}

func TestConfigErrorsNameTheSetting(t *testing.T) {
	for yaml, want := range map[string]string{
		"network: [db.internal]":                   "db.internal",
		"network: ['db:*']":                        "db:*",
		"containers: ['web[']":                     "containers",
		"paths: [logs]":                            "logs",
		"contaners: [web]":                         "contaners",
		"scripts: {Backup: {command: [x]}}":        "Backup",
		"scripts: {backup: {command: [x]}}":        "class",
		"shell: {allow: ['(']}":                    "shell",
		"scripts: {b: {command: [], class: read}}": "command",
	} {
		h := testHost(t, yaml)
		if _, err := loadConfig(h.configFile); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", yaml, err)
		}
	}
}
