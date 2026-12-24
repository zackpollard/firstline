package words

import (
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/repository"
	"github.com/zackpollard/firstline/internal/runnerproto"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/tools"
)

func TestToolsInPlainWords(t *testing.T) {
	for _, tc := range []struct {
		tool, args string
		local      bool
		ask, doing string
	}{
		{"docker_restart", `{"container":"photos","duringDeployment":false}`, false, "Restart photos on web-1", "Restarting photos on web-1"},
		{"docker_stop", `{"container":"photos"}`, false, "Stop photos on web-1", "Stopping photos on web-1"},
		{"docker_logs", `{"container":"photos","grep":"error","since":"10m"}`, false, "Read the log of photos on web-1", "Reading the log of photos on web-1"},
		{"shell", `{"command":"df -h"}`, false, "Run a command on web-1", "Running a command on web-1"},
		{"run_command", `{"command":"rm -f /srv/app.lock","expected":"The app starts.","seconds":10}`, false, "Run a script on web-1", "Running a script on web-1"},
		{"run_command", `{"command":"rm -f /tmp/app.lock","container":"photos-app","expected":"The app starts.","seconds":10}`, false, "Run a script inside photos-app on web-1", "Running a script inside photos-app on web-1"},
		{"run_command", `{"command":"rm -f /tmp/app.lock","container":"app","secrets":"TOKEN=mail-key","_oneTimeKeys":[{"variable":"TOKEN","secret":"mail-key"}]}`, false, "Run a script inside app on web-1 with a secret for this one run", "Running a script inside app on web-1 with a secret for this one run"},
		{"find_key", `{"store":"vault","text":"queue"}`, true, "Look for a key in the store vault", "Looking for a key in the store vault"},
		{"docker_network_connect", `{"container":"photos-app","network":"edge","expected":"It answers."}`, false, "Connect photos-app to the network edge on web-1", "Connecting photos-app to the network edge on web-1"},
		{"request_scan-library", `{"_request":"POST https://photos.example.org/scan","_version":"cccccccc","library":"photos"}`, false, "Request scan library photos through web-1", "Running “request scan library photos” through web-1"},
		{"zfs_status", `{}`, false, "Look at the storage pools on web-1", "Looking at the storage pools on web-1"},
		{"script_tidy-logs", `{}`, false, "Run the script tidy-logs on web-1", "Running the script tidy-logs on web-1"},
		{"propose_change", `{"title":"More workers","repository":"photos","files":["a"]}`, true, "Change files in photos", "Proposing a change to files in photos"},
		{"repo_read", `{"path":"compose.yaml"}`, true, "Read a file in the repository", "Reading a file in the repository"},
		{"storage__grow_volume", `{"volume":"photos","gigabytes":50}`, true, "Grow volume photos through storage", "Running “grow volume photos” through storage"},
		{"storage__move-volume", `{"from":"a","to":"b"}`, true, "Move volume through storage", "Running “move volume” through storage"},
		{"docker_restart", `{}`, false, "Docker restart on web-1", "Running “docker restart” on web-1"},
		{"read_file", `{"path":"/srv/` + strings.Repeat("a", 100) + `"}`, false, "Read the file /srv/" + strings.Repeat("a", 74) + "… on web-1", "Reading the file /srv/" + strings.Repeat("a", 74) + "… on web-1"},
		{"accounts__set_password", `{"password":"correct horse"}`, true, "Set password [redacted] through accounts", "Running “set password [redacted]” through accounts"},
		{"read_file", `{"path":"/srv/` + strings.Repeat("a", 60) + `?token=ghp_` + strings.Repeat("b", 36) + `"}`, false, "Read the file /srv/" + strings.Repeat("a", 60) + "?token=[redact… on web-1", "Reading the file /srv/" + strings.Repeat("a", 60) + "?token=[redact… on web-1"},
		{"docker_restart", "{\"container\":\"photos\u202e\"}", false, `Restart photos\u202e on web-1`, `Restarting photos\u202e on web-1`},
	} {
		runner := "web-1"
		if tc.local {
			runner = ""
		}
		if w := Of(domain.ToolCall{Tool: tc.tool, Args: []byte(tc.args)}, runner); w.Ask != tc.ask || w.Doing != tc.doing {
			t.Errorf("%s: got %q and %q", tc.tool, w.Ask, w.Doing)
		}
	}
}

type noServers struct{ core.ToolSource }

func (noServers) Tools(context.Context) ([]domain.ToolSpec, error) { return nil, nil }

// A new tool needs its words in web/src/lib/words.ts.
func TestEveryToolHasWords(t *testing.T) {
	db, clk := storetest.New(t)
	if err := db.PutRepository(t.Context(), domain.Repository{ID: "repo", Name: "photos", URL: "https://git.example.invalid/photos", Branch: "main", Hidden: []string{}, Changes: &domain.ChangeSettings{}}); err != nil {
		t.Fatal(err)
	}
	own, err := tools.New(tools.Deps{Store: db, External: noServers{}, Repositories: repository.New(db, nil, clk, t.TempDir()), Clock: clk, Log: slog.Default()}).List(t.Context(), core.ToolCaller{Actor: domain.Actor{Kind: domain.ActorAgent}, RunID: "run"})
	if err != nil || len(own) < 25 {
		t.Fatal("the server's own tools are missing", len(own), err)
	}
	for _, tool := range own {
		if labels["toolAsk"][tool.Name] == "" || labels["toolDoing"][tool.Name] == "" {
			t.Error(tool.Name, "has no words")
		}
	}
	for name, tool := range runnerproto.Builtins {
		ask, doing := labels["toolAsk"][name], labels["toolDoing"][name]
		if ask == "" || doing == "" {
			t.Error(name, "has no words")
		}
		if strings.Contains(ask, "{}") != strings.Contains(doing, "{}") || strings.Contains(ask, "{}") && tool.TargetArg == "" {
			t.Error(name, "has no target to put in its words")
		}
		if !strings.Contains(ask, "{}") && tool.TargetArg != "" && name != "shell" && name != "run_command" {
			t.Error(name, "doesn't say what it acts on")
		}
	}
}
