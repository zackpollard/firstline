package targetstest

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/integration/integrationtest"
	"github.com/zackpollard/firstline/internal/publish/targets"
)

func put(ctx context.Context, rt integration.Runtime, t targets.Target, files targets.Files, secret string) error {
	for name, data := range files {
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, t.Endpoint+"/"+name, bytes.NewReader(data))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+secret)
		res, err := rt.HTTP().Do(req)
		if err != nil {
			return errors.New("the server can't be reached")
		}
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return errors.New("the server refused a file")
		}
	}
	return nil
}

func definition() targets.Definition {
	return targets.Definition{
		Info: integration.Info{
			Kind: "good", Name: "Good", Description: "A test.", Docs: "docs/integrations.md",
			Fields:       []integration.Field{integration.Required("endpoint", "Address", "url"), integration.Optional("secretName", "Secret", "text")},
			Capabilities: []integration.Capability{{Name: "credential"}},
		},
		Upload:        put,
		Example:       func(string) targets.Target { return targets.Target{Endpoint: "https://example.invalid"} },
		ExampleSecret: integrationtest.Secret,
	}
}

type upload = func(context.Context, integration.Runtime, targets.Target, targets.Files, string) error

func TestProblems(t *testing.T) {
	if got := Problems(definition(), t.TempDir()); len(got) > 0 {
		t.Fatal("a good target:", got)
	}
	for want, change := range map[string]func(*targets.Definition){
		"its example isn't valid": func(d *targets.Definition) { d.Example = func(string) targets.Target { return targets.Target{} } },
		"the example secret":      func(d *targets.Definition) { d.ExampleSecret = "" },
		"it takes status 403 for success": uploading(func(ctx context.Context, rt integration.Runtime, t targets.Target, f targets.Files, s string) error {
			_ = put(ctx, rt, t, f, s)
			return nil
		}),
		"it has a credential or an answer in its error": uploading(func(ctx context.Context, rt integration.Runtime, t targets.Target, f targets.Files, s string) error {
			if err := put(ctx, rt, t, f, s); err != nil {
				return errors.New("refused with " + s)
			}
			return nil
		}),
		"it logs a credential or an answer": uploading(func(ctx context.Context, rt integration.Runtime, t targets.Target, f targets.Files, s string) error {
			slog.Info("signing in", "with", s)
			return put(ctx, rt, t, f, s)
		}),
		"it goes on after its time is up": uploading(func(ctx context.Context, rt integration.Runtime, t targets.Target, f targets.Files, s string) error {
			return put(context.WithoutCancel(ctx), rt, t, f, s)
		}),
		"it takes no answer for success": uploading(func(ctx context.Context, rt integration.Runtime, t targets.Target, f targets.Files, s string) error {
			if err := put(ctx, rt, t, f, s); ctx.Err() == nil {
				return err
			}
			return nil
		}),
		"it asks nobody and still fails": uploading(func(context.Context, integration.Runtime, targets.Target, targets.Files, string) error {
			return errors.New("not today")
		}),
	} {
		t.Run(want, func(t *testing.T) {
			d := definition()
			change(&d)
			if got := strings.Join(Problems(d, t.TempDir()), "\n"); !strings.Contains(got, want) {
				t.Errorf("got %q", got)
			}
		})
	}
	t.Run("removes files", func(t *testing.T) {
		d, dir := definition(), t.TempDir()
		d.Upload = func(context.Context, integration.Runtime, targets.Target, targets.Files, string) error {
			return os.RemoveAll(dir)
		}
		if got := strings.Join(Problems(d, dir), "\n"); !strings.Contains(got, "it removes files that aren't Firstline's") {
			t.Errorf("got %q", got)
		}
	})
}

func uploading(do upload) func(*targets.Definition) {
	return func(d *targets.Definition) { d.Upload = do }
}
