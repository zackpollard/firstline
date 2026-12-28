package words_test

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
	"github.com/zackpollard/firstline/internal/words"
)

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
	labels := words.Labels()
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
