package codehosttest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/codehost"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/integration/integrationtest"
)

type host struct {
	client     integration.HTTP
	web, token string
	retry      time.Time
	broken     string
}

func (h *host) ask(ctx context.Context, body []byte) int {
	if h.broken == "deadline" {
		ctx = context.WithoutCancel(ctx)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.web+"/api", bytes.NewReader(body))
	if err != nil {
		return 0
	}
	req.Header.Set("Authorization", "Bearer "+h.token)
	res, err := h.client.Do(req)
	if err != nil {
		return 0
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, res.Body)
	if h.broken == "log" {
		slog.Info("asked", "token", h.token)
	}
	if res.StatusCode == http.StatusTooManyRequests && h.broken != "retry" {
		h.retry = time.Unix(1797768000, 0)
	}
	return res.StatusCode
}

func (h *host) final(status int) string {
	switch {
	case status != 0 && h.broken == "echo":
		return "refused " + h.token
	case status == http.StatusForbidden, status == http.StatusServiceUnavailable && h.broken == "final", status == 0 && h.broken == "silence":
		return "It said no."
	}
	return ""
}

func (h *host) Prepare(c codehost.Change) ([]byte, error) {
	if h.broken == "body" {
		c.Reason = h.token
	}
	return json.Marshal(c)
}

func (h *host) Start(ctx context.Context, body []byte) (int64, string) {
	status := h.ask(ctx, body)
	switch {
	case h.broken == "run":
		return 1, ""
	case h.broken == "lost" && status == 503, status == 429, status == 403 && h.broken != "refusal":
		return 0, "It said no."
	}
	return 0, ""
}

func (h *host) Find(ctx context.Context, _, _ string, _ time.Time) ([]int64, string) {
	status := h.ask(ctx, nil)
	if h.broken == "outcome" {
		return []int64{1}, ""
	}
	return nil, h.final(status)
}

func (h *host) Follow(ctx context.Context, _ string) ([]byte, string) {
	return nil, h.final(h.ask(ctx, nil))
}

func (h *host) RunURL(n int64) string {
	if h.broken == "links" {
		return "https://elsewhere.invalid/1"
	}
	return fmt.Sprintf("%s/runs/%d", h.web, n)
}
func (h *host) PullURL(n int64) string { return fmt.Sprintf("%s/pulls/%d", h.web, n) }
func (h *host) RetryAt() time.Time     { return h.retry }
func (h *host) Started() string        { return "It started." }

func definition(broken string) codehost.Definition {
	return codehost.Definition{
		Info: integration.Info{Kind: "good", Name: "Good", Description: "A test.", Docs: "docs/integrations.md", Capabilities: []integration.Capability{{Name: "token"}}},
		Address: func(raw string) (string, error) {
			web, ok := strings.CutPrefix(raw, "https://code.invalid/")
			if broken == "address" {
				return "https://code.invalid/" + web, nil
			}
			if broken == "slash" && ok {
				return strings.TrimSuffix(raw, "/") + "/", nil
			}
			if !ok || web == "" {
				return "", errors.New("use an address at code.invalid")
			}
			return raw, nil
		},
		Workflow: func(name string) error {
			if name != "apply" && broken != "workflow" {
				return errors.New("it has to be apply")
			}
			return nil
		},
		Open: func(rt integration.Runtime, web, _ string, a codehost.Access) (codehost.Host, error) {
			return &host{client: rt.HTTP(), web: web, token: a.Token, broken: broken}, nil
		},
		Example: codehost.Example{Address: "https://code.invalid/app", NotAddresses: []string{"https://elsewhere.invalid/app"}, Workflow: "apply", NotWorkflows: []string{"other"}},
	}
}

func TestProblems(t *testing.T) {
	if got := Problems(definition("")); len(got) > 0 {
		t.Fatal("a good host:", got)
	}
	for broken, want := range map[string]string{
		"address":  "as an address",
		"slash":    "links are made by adding to it",
		"workflow": "as a workflow",
		"links":    "its links aren't below",
		"body":     answer,
		"echo":     answer,
		"log":      "it logs a credential",
		"run":      "for a run",
		"refusal":  "status 403 doesn't count as refused",
		"lost":     "status 503 counts as refused",
		"retry":    "it loses when to try again",
		"outcome":  "for an outcome",
		"final":    "status 503 counts as the end",
		"deadline": "goes on after its time is up",
		"silence":  "takes no answer for an outcome",
	} {
		t.Run(broken, func(t *testing.T) {
			if got := strings.Join(Problems(definition(broken)), "\n"); !strings.Contains(got, want) {
				t.Errorf("got %q", got)
			}
		})
	}
	t.Run("example", func(t *testing.T) {
		d := definition("")
		d.Example.Address = integrationtest.Secret
		if got := Problems(d); len(got) != 1 || !strings.Contains(got[0], "refuses its own example") {
			t.Error(got)
		}
	})
}
