// Package enginestest is the contract that every kind of engine has to keep.
package enginestest

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"

	"github.com/zackpollard/firstline/internal/integration/integrationtest"
	"github.com/zackpollard/firstline/internal/responder/engines"
)

// Problems says how an engine breaks the contract. It's empty for a good one. It needs an
// empty folder. The engine gets no program and no time, so it can't reach anyone.
func Problems(d engines.Definition, dir string) []string {
	var out integrationtest.Findings
	stored := secrets{}
	key := ""
	if d.Display.SignIn != nil {
		key = d.Display.SignIn.Key.Secret
	}
	open := func(log *slog.Logger) engines.Engine {
		return d.New(engines.Setup{Secrets: stored, DataDir: dir, Program: "firstline-has-no-such-program", Log: log})
	}
	if _, installs := open(slog.New(slog.DiscardHandler)).(engines.Installer); installs != d.Has("install") {
		out.Add("it declares install but isn't an Installer, or the other way round")
	}
	if _, searches := open(slog.New(slog.DiscardHandler)).(engines.Searcher); searches != d.Has("search") {
		out.Add("it declares search but isn't a Searcher, or the other way round")
	}
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	for _, signedIn := range []bool{false, true} {
		if signedIn {
			if key == "" {
				continue
			}
			maps.Copy(stored, secrets{key: integrationtest.Secret})
		}
		said := integrationtest.Logged(func(log *slog.Logger) {
			e := open(log)
			st := e.Status(ended)
			if st.Name != d.Kind || st.Title == "" {
				out.Add("its status is about %q, called %q", st.Name, st.Title)
			}
			if raw, err := json.Marshal(st); err != nil || integrationtest.Holds(string(raw)) {
				out.Add("its key is in its status")
			}
			if !signedIn && key != "" && st.SignedIn {
				out.Add("it says it's signed in without a key")
			}
			if usable := st.Installed && st.SignedIn && st.Problem == ""; usable && len(st.Models) == 0 {
				out.Add("it works and has no models")
			}
		})
		if integrationtest.Holds(said) {
			out.Add("it logs its key")
		}
		var err error
		if !integrationtest.Notices(func(context.Context, *integrationtest.Server) {
			inbox := make(chan engines.Message, 1)
			inbox <- engines.Message{ID: "msg_1", Body: "Are you there?"}
			_, err = open(slog.New(slog.DiscardHandler)).Turn(ended, engines.Session{SessionID: "1f0c1b9e-2f0e-4d9b-9b0a-0f1c2d3e4f5a", Model: "test", SystemPrompt: "You are a test."}, inbox, silent{})
		}) {
			out.Add("a turn goes on after its time is up")
		} else if err != nil && integrationtest.Holds(err.Error()) {
			out.Add("its key is in its error")
		}
		searcher, ok := open(slog.New(slog.DiscardHandler)).(engines.Searcher)
		if !ok {
			continue
		}
		if !integrationtest.Notices(func(context.Context, *integrationtest.Server) {
			_, err = searcher.Search(ended, "restart a program", "test", 0)
		}) {
			out.Add("a search goes on after its time is up")
		} else if err != nil && integrationtest.Holds(err.Error()) {
			out.Add("its key is in the error of a search")
		}
	}
	return out
}

type silent struct{}

func (silent) Text(context.Context, string) error { return nil }

type secrets map[string]string

func (s secrets) Secret(_ context.Context, name string) (string, error) { return s[name], nil }

func (s secrets) Ensure(_ context.Context, name string, generate func() (string, error)) (string, error) {
	if s[name] == "" {
		return generate()
	}
	return s[name], nil
}
