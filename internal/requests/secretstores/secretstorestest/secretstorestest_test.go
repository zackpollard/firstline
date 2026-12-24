package secretstorestest

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
)

type store struct {
	client integration.HTTP
	cfg    map[string]string
	broken string
}

func (s store) ask(ctx context.Context, path string) (string, error) {
	if s.broken == "deadline" {
		ctx = context.WithoutCancel(ctx)
	}
	if s.broken == "log" {
		slog.Info("signing in", "with", s.cfg["token"])
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.cfg["address"]+path, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+s.cfg["token"])
	res, err := s.client.Do(req)
	if err != nil {
		if s.broken == "silence" && ctx.Err() != nil {
			return "", nil
		}
		return "", errors.New("it didn't answer")
	}
	defer res.Body.Close()
	from := io.LimitReader(res.Body, 1<<10)
	if s.broken == "large" {
		from = res.Body
	}
	body, _ := io.ReadAll(from)
	if len(body) == 1<<10 {
		return "", errors.New("its answer is too large")
	}
	if res.StatusCode != http.StatusOK && s.broken != "status" {
		if s.broken == "echo" {
			return "", errors.New("it said " + string(body))
		}
		return "", errors.New("it refused")
	}
	return string(body), nil
}

func (s store) Check(ctx context.Context) error { _, err := s.ask(ctx, "/me"); return err }

func (s store) List(ctx context.Context) ([]secretstores.StoreKey, error) {
	names, err := s.ask(ctx, "/names")
	return []secretstores.StoreKey{{Key: "1", Name: names}}, err
}

func (s store) Fetch(ctx context.Context, key string) (string, error) { return s.ask(ctx, "/"+key) }

func definition(broken string) secretstores.Definition {
	return secretstores.Definition{
		Info: integration.Info{
			Kind: "good", Name: "Good", Description: "A test.", Docs: "docs/integrations.md",
			Fields:  []integration.Field{integration.Required("address", "Address", "url"), integration.Required("token", "Token", "secret")},
			Display: integration.Display{Key: &integration.Field{Name: "key", Label: "Number", Type: "text", Required: true, Pattern: "^[0-9]+$"}},
		},
		Build: func(rt integration.Runtime, cfg map[string]string) (secretstores.Store, error) {
			s := store{rt.HTTP(), cfg, broken}
			if broken == "eager" {
				_ = s.Check(context.Background())
			}
			return s, nil
		},
		Example:    map[string]string{"address": "https://example.invalid", "token": "private-value"},
		ExampleKey: "1", NotKeys: []string{"one"},
	}
}

func TestProblems(t *testing.T) {
	if got := Problems(definition("")); len(got) > 0 {
		t.Fatal("a good store:", got)
	}
	for broken, want := range map[string]string{
		"eager":    "opening it asks somebody",
		"log":      "logs a credential",
		"echo":     "has a credential or an answer in its error",
		"status":   "takes status 403 for success",
		"deadline": "goes on after its time is up",
		"silence":  "takes no answer for success",
		"large":    "reads an answer without an end",
	} {
		t.Run(broken, func(t *testing.T) {
			if got := strings.Join(Problems(definition(broken)), "\n"); !strings.Contains(got, want) {
				t.Errorf("got %q", got)
			}
		})
	}
	if got := strings.Join(Problems(definition("status")), "\n"); !strings.Contains(got, "listing shows a value") {
		t.Errorf("got %q", got)
	}
	for want, change := range map[string]func(*secretstores.Definition){
		"it refuses its own example":              func(d *secretstores.Definition) { d.Example = nil },
		"it refuses its own key":                  func(d *secretstores.Definition) { d.ExampleKey = "one" },
		"the plain spelling of its key isn't one": func(d *secretstores.Definition) { d.Plain = func(string) string { return "" } },
		`it takes "2" as a key`:                   func(d *secretstores.Definition) { d.NotKeys = []string{"2"} },
		"token isn't marked as a secret":          func(d *secretstores.Definition) { d.Fields[1].Secret = false },
		"address is marked as a secret":           func(d *secretstores.Definition) { d.Fields[0].Secret = true },
		"the example has no private-value in tok": func(d *secretstores.Definition) { d.Example["token"] = "something" },
		"address says where the login goes":       func(d *secretstores.Definition) { d.Fields[0].Type = "text" },
	} {
		t.Run(want, func(t *testing.T) {
			d := definition("")
			change(&d)
			if got := strings.Join(Problems(d), "\n"); !strings.Contains(got, want) {
				t.Errorf("got %q", got)
			}
		})
	}
}
