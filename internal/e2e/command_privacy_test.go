package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/domain"
)

func TestCommandPrivacy(t *testing.T) {
	for name, script := range map[string]string{
		"stdout": `printf %s "$TOKEN"`,
		"stderr": `printf %s "$TOKEN" >&2`,
		"split":  `printf %s "${TOKEN%/*}"; sleep .02; printf '/%s' "${TOKEN##*/}" >&2`,
		"error":  `"$TOKEN"`,
		"json":   `printf %s "$TOKEN" | sed 's|/|\\/|g'`,
		"url":    `printf %s "$TOKEN" | sed 's|/|%2F|g;s|+|%2B|g'`,
		"base64": `printf %s "$TOKEN" | base64`,
		"limit":  `head -c 131065 /dev/zero | tr '\000' x; printf %s "$TOKEN"`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			raw, err := json.Marshal(script)
			if err != nil {
				t.Fatal(err)
			}
			w := newWorld(t, options{play: fmt.Sprintf(`{"rules":[{"when":"Photos","do":[{"tool":"run_command","args":{"runner":"atlas","command":%s,"secrets":"TOKEN=queue","expected":"masked","seconds":4,"reason":"test masking"}}]}]}`, raw)})
			w.givePhone()
			w.allowQueueSecret()
			w.call("PUT", "/policy/rules", []any{map[string]any{"name": "Approve scripts", "tools": []string{"run_command"}, "effect": "ask"}}, nil)
			incident, _ := w.outage("error", nil)
			var id string
			w.eventually("script approval", func() bool {
				for _, c := range w.room(incident).ToolCalls {
					if c.Tool == "run_command" && c.Status == domain.CallPendingApproval {
						id = c.ID
						return true
					}
				}
				return false
			})
			w.call("POST", "/toolcalls/"+id+"/decide", map[string]any{"approve": true}, nil)
			var output string
			w.eventually("script answer", func() bool {
				for _, c := range w.room(incident).ToolCalls {
					if c.ID == id && c.FinishedAt != nil {
						output = c.Output
						return true
					}
				}
				return false
			})
			want := "[redacted]"
			if name == "limit" {
				want = "withheld"
			}
			if !strings.Contains(output, want) {
				t.Fatal("missing mask")
			}
			w.checkCommandPrivacy()
		})
	}
}

func (w *world) checkCommandPrivacy() {
	t := w.t
	t.Helper()
	w.logs.mu.Lock()
	logs := w.logs.captured.String()
	w.logs.mu.Unlock()
	logs += w.trace()
	db := strings.TrimPrefix(w.env["FIRSTLINE_DATABASE_URL"], "sqlite://")
	files := []string{db}
	for _, suffix := range []string{"-wal", "-journal"} {
		if _, err := os.Stat(db + suffix); err == nil {
			files = append(files, db+suffix)
		}
	}
	for _, dir := range w.runnerDirs {
		files = append(files, filepath.Join(dir, "runner.json"))
	}
	for _, file := range files {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, form := range queueForms {
			if bytes.Contains(b, []byte(form)) || strings.Contains(logs, form) {
				t.Fatal("value in logs, state or database")
			}
		}
	}
	checkDatabase(t, w, "", queueForms...)
}
