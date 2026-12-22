package importerstest

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/monitor/importers"
)

// asker is an importer with a key that breaks in one way, or none.
func asker(broken string) importers.Definition {
	return importers.Definition{
		Info: integration.Info{
			Kind: "good", Name: "Good", Description: "A test.", Docs: "docs/integrations.md",
			Fields: []integration.Field{integration.Required("address", "Address", "url"), integration.Required("key", "Key", "secret")},
		},
		Read: func(ctx context.Context, r importers.Request) ([]importers.Proposal, error) {
			if broken == "deadline" {
				ctx = context.WithoutCancel(ctx)
			}
			if broken == "log" {
				slog.Info("asking", "with", r.Settings["key"])
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.Settings["address"], nil)
			if err != nil {
				return nil, err
			}
			res, err := r.HTTP().Do(req)
			if err != nil {
				if broken == "plain" {
					return nil, errors.New("it didn't answer")
				}
				return nil, integration.Invalid("address", "didn't answer")
			}
			defer res.Body.Close()
			body, _ := io.ReadAll(res.Body)
			switch broken {
			case "status":
				return nil, nil
			case "echo":
				return nil, integration.Invalid("address", "said %s", body)
			case "field":
				return nil, integration.Invalid("password", "is wrong")
			}
			return nil, integration.Invalid("address", "isn't the right one")
		},
		Example: map[string]string{"address": "https://example.invalid", "key": "private-value"},
	}
}

// reader is one with a file.
func reader(broken string) importers.Definition {
	return importers.Definition{
		Info: integration.Info{Kind: "good", Name: "Good", Description: "A test.", Docs: "docs/integrations.md", Capabilities: []integration.Capability{{Name: importers.File}}},
		Read: func(_ context.Context, r importers.Request) ([]importers.Proposal, error) {
			text, err := os.ReadFile(r.File)
			switch {
			case err != nil:
				return nil, err
			case broken == "trusting":
				return []importers.Proposal{{}}, nil
			case broken == "echo":
				return nil, integration.Invalid(importers.File, "can't have %s", text)
			case broken == "litter":
				_ = os.WriteFile(r.File+"-journal", nil, 0o600)
			}
			return nil, integration.Invalid(importers.File, "isn't the right one")
		},
	}
}

func TestProblems(t *testing.T) {
	for name, d := range map[string]importers.Definition{"with a key": asker(""), "with a file": reader("")} {
		if got := Problems(d, t.TempDir()); len(got) > 0 {
			t.Error(name, got)
		}
	}
	unmarked, plain := asker(""), asker("")
	unmarked.Fields[1].Secret = false
	plain.Fields[0].Type = "text"
	for want, d := range map[string]importers.Definition{
		"it goes on after its time is up":      asker("deadline"),
		"it logs a credential":                 asker("log"),
		"isn't from integration.Invalid":       asker("plain"),
		"it takes status 503 for success":      asker("status"),
		"has a credential, an answer":          asker("echo"),
		"about password, which it doesn't ask": asker("field"),
		"key isn't marked as a secret":         unmarked,
		"address says where the login goes":    plain,
		"it takes a picture for success":       reader("trusting"),
		"or a part of the file in its error":   reader("echo"),
		"it leaves something beside the file":  reader("litter"),
	} {
		t.Run(want, func(t *testing.T) {
			if got := strings.Join(Problems(d, t.TempDir()), "\n"); !strings.Contains(got, want) {
				t.Errorf("got %q", got)
			}
		})
	}
}
