package enginestest

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/responder/engines"
)

type engine struct {
	engines.Setup
	broken string
}

func (e engine) Status(ctx context.Context) engines.Status {
	key, _ := e.Secrets.Secret(ctx, "test_key")
	st := engines.Status{Name: "good", Title: "Good", Installed: true, SignedIn: key != "", Models: []string{"small"}}
	switch e.broken {
	case "name":
		st.Name = "other"
	case "status":
		st.Problem = "refused " + key
	case "signed in":
		st.SignedIn = true
	case "models":
		st.Models = nil
	case "log":
		e.Log.Info("asked", "key", key)
	}
	return st
}

func (e engine) Turn(ctx context.Context, _ engines.Session, _ <-chan engines.Message, _ engines.Sink) (engines.TurnResult, error) {
	switch e.broken {
	case "error":
		key, _ := e.Secrets.Secret(ctx, "test_key")
		return engines.TurnResult{}, errors.New("refused " + key)
	case "deadline":
		select {}
	}
	<-ctx.Done()
	return engines.TurnResult{}, ctx.Err()
}

type installer struct{ engine }

func (installer) Install(context.Context) error { return nil }

func definition(broken string) engines.Definition {
	return engines.Definition{
		Info: integration.Info{
			Kind: "good", Name: "Good", Description: "A test.", Docs: "docs/integrations.md",
			Display: integration.Display{SignIn: &integration.SignIn{Help: "It needs a key.", Key: integration.Key{Secret: "test_key", Label: "Key", Help: "Make one."}}},
		},
		New: func(s engines.Setup) engines.Engine {
			if broken == "install" {
				return installer{engine{s, broken}}
			}
			return engine{s, broken}
		},
	}
}

func TestProblems(t *testing.T) {
	if got := Problems(definition(""), t.TempDir()); len(got) > 0 {
		t.Fatal("a good engine:", got)
	}
	for broken, want := range map[string]string{
		"install":   "it declares install",
		"name":      `its status is about "other"`,
		"status":    "its key is in its status",
		"signed in": "it says it's signed in without a key",
		"models":    "it works and has no models",
		"log":       "it logs its key",
		"error":     "its key is in its error",
		"deadline":  "a turn goes on after its time is up",
	} {
		t.Run(broken, func(t *testing.T) {
			if got := strings.Join(Problems(definition(broken), t.TempDir()), "\n"); !strings.Contains(got, want) {
				t.Errorf("got %q", got)
			}
		})
	}
}
