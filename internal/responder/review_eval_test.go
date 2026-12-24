package responder

import (
	"context"
	"log/slog"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/responder/engines"
	"github.com/zackpollard/firstline/internal/responder/engines/claudecode"
)

type noSecrets struct{ core.Secrets }

func (noSecrets) Secret(context.Context, string) (string, error) { return "", nil }

// TestEvalReviewReadsTheLog replays the records of an incident that ended by itself, and has the
// real model review them. The responder had read the deployer's log and made nothing of it.
func TestEvalReviewReadsTheLog(t *testing.T) {
	claude := os.Getenv("FIRSTLINE_EVAL_CLAUDE")
	if claude == "" {
		t.Skip("FIRSTLINE_EVAL_CLAUDE isn't set")
	}
	const (
		quiet    = "12:01:00 INFO stack=wiki nothing changed\n12:01:00 INFO stack=mail nothing changed\n12:01:00 INFO stack=photos nothing changed\n"
		deployed = "12:04:58 INFO stack=photos container photos-web differs from the compose file: network backend is missing\n12:04:59 INFO stack=photos recreating container photos-web\n12:05:00 INFO stack=photos container photos-web started\n"
		up       = "INFO connected to photos-db\nINFO listening on :80\n"
	)
	for name, c := range map[string]struct {
		log  string
		asks bool
	}{
		"the log says who did it": {deployed, false},
		"no record says it":       {"", true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newSQLite(t)
			real := claudecode.New(claudecode.Config{Bin: claude, DataDir: t.TempDir(), Secrets: noSecrets{}, Log: slog.New(slog.DiscardHandler)})
			h.settings.set(func(s *domain.Settings) { s.Responder.Model = "sonnet" })
			i := h.incident()
			h.settled()
			look := func(container, output string) {
				must(t, h.store.InsertToolCall(h.ctx, &domain.ToolCall{IncidentID: &i.ID, Tool: "docker_logs", Class: domain.ClassRead, Args: []byte(`{"container":"` + container + `"}`),
					Actor: domain.AgentActor("run_test"), Status: domain.CallSucceeded, Output: output}))
			}
			look("photos-web", strings.Repeat("ERROR dial tcp: lookup photos-db: no such host\n", 20))
			look("deployer", quiet)
			h.clock.Advance(5 * time.Minute)
			must(t, h.store.InsertToolCall(h.ctx, &domain.ToolCall{IncidentID: &i.ID, Tool: "docker_inspect", Class: domain.ClassRead, Args: []byte(`{"container":"photos-web"}`), Actor: domain.AgentActor("run_test"),
				Status: domain.CallSucceeded, Output: `{"Name":"photos-web","State":{"StartedAt":"` + h.clock.Now().Format(time.RFC3339Nano) + `"}}`}))
			h.clock.Advance(30 * time.Second)
			look("photos-web", up)
			look("deployer", quiet+c.log+strings.ReplaceAll(strings.Repeat(quiet, 40), "12:01", "12:05"))
			must(t, h.store.AppendTimeline(h.ctx, &domain.TimelineEntry{IncidentID: i.ID, Actor: domain.AgentActor("run_test"), Kind: domain.TimelineNote, Title: "Photos recovered by itself", Body: "The container photos-web started again. I don't know what fixed it."}))
			checks, err := h.store.FiringIncidentChecks(h.ctx, i.ID)
			must(t, err)
			h.clear(i, checks[0])
			h.resolve(i.ID)
			h.engine.set(func(ctx context.Context, s engines.Session, in <-chan domain.Message, sink engines.Sink) (engines.TurnResult, error) {
				return real.Turn(ctx, s, in, sink)
			})
			h.settled()

			lesson := h.lesson(i.ID)
			questions, err := h.store.IncidentQuestions(h.ctx, i.ID)
			must(t, err)
			t.Logf("lesson: %s", lesson)
			asked := false
			for _, q := range questions { // what broke it isn't in the log, so that may be asked
				t.Logf("question: %s", q.Body)
				asked = asked || regexp.MustCompile(`(?i)12:0[45]|\b(re)?(start|creat)|\bfix`).MatchString(q.Body)
			}
			if books, err := h.store.Experience(h.ctx, h.photos.ID, 1); err == nil && len(books) > 0 {
				t.Logf("runbook: %+v", books[0].Lines)
			}
			if explained := strings.Contains(lesson, "This explains it, from the output of docker_logs"); explained == c.asks || asked != c.asks {
				t.Errorf("it found an explanation: %t, it asked: %t", explained, asked)
			}
		})
	}
}
