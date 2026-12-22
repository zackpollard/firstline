// Package localrunner is an example of a code host. It needs no credential, asks nobody and
// refuses every change.
package localrunner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/codehost"
	"github.com/zackpollard/firstline/internal/integration"
)

const home = "https://code.example.invalid/"

type host struct{ web string }

func (host) Prepare(c codehost.Change) ([]byte, error) { return json.Marshal(c) }

func (host) Start(ctx context.Context, _ []byte) (int64, string) {
	if ctx.Err() != nil {
		return 0, "The run didn't start in time."
	}
	return 1, ""
}

func (host) Find(context.Context, string, string, time.Time) ([]int64, string) {
	return []int64{1}, ""
}

func (host) Follow(context.Context, string) ([]byte, string) {
	return []byte(`{"state":"refused","reason":"This is an example."}`), ""
}

func (h host) RunURL(n int64) string  { return fmt.Sprintf("%s/runs/%d", h.web, n) }
func (h host) PullURL(n int64) string { return fmt.Sprintf("%s/reviews/%d", h.web, n) }
func (host) RetryAt() time.Time       { return time.Time{} }
func (host) Started() string          { return "The local run started." }

func Definition() codehost.Definition {
	return codehost.Definition{
		Info: integration.Info{Kind: "local-runner", Name: "Local runner", Description: "Runs that end at once.", Docs: "docs/integrations.md#code-hosts"},
		Address: func(raw string) (string, error) {
			if name, ok := strings.CutPrefix(raw, home); !ok || name == "" || strings.Contains(name, "/") {
				return "", errors.New("use an address like " + home + "app")
			}
			return raw, nil
		},
		Workflow: func(name string) error {
			if name != "preview" {
				return errors.New("the only workflow is called preview")
			}
			return nil
		},
		Open: func(_ integration.Runtime, web, _ string, _ codehost.Access) (codehost.Host, error) {
			return host{web}, nil
		},
		Example: codehost.Example{
			Address: home + "app", NotAddresses: []string{home, "https://elsewhere.example.invalid/app"},
			Workflow: "preview", NotWorkflows: []string{"apply.yml"},
		},
	}
}
