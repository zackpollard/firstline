// Package targetstest is the contract that every kind of publish target has to keep.
package targetstest

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/zackpollard/firstline/internal/integration/integrationtest"
	"github.com/zackpollard/firstline/internal/publish/targets"
)

// Problems says how a target breaks the contract. It's empty for a good one. It needs an
// empty folder.
func Problems(d targets.Definition, dir string) []string {
	var out integrationtest.Findings
	t := d.Example(dir)
	if field, why := d.Check(settings(t)); why != "" {
		out.Add("its example isn't valid: %s %s", field, why)
	}
	if d.Has("credential") != (d.ExampleSecret != "") || d.ExampleSecret != "" && !integrationtest.Holds(d.ExampleSecret) {
		out.Add("the example secret of a target with the credential capability, and of no other, has %s in it", integrationtest.Secret)
	}
	secrets := []string{d.ExampleSecret}
	page := targets.Files{"index.html": []byte("<h1>Ready</h1>"), "assets/style.css": []byte("h1{color:red}")}

	upload := func(ctx context.Context, s *integrationtest.Server, files targets.Files, secret string) error {
		var err error
		said := integrationtest.Logged(func(log *slog.Logger) {
			err = d.Upload(ctx, s.Runtime(log), t, files, secret)
		})
		if integrationtest.Holds(said, secrets...) {
			out.Add("it logs a credential or an answer")
		}
		if err != nil && integrationtest.Holds(err.Error(), secrets...) {
			out.Add("it has a credential or an answer in its error")
		}
		return err
	}

	// Somebody else's file, for a target that works on this machine.
	const theirs = "theirs.txt"
	if err := os.WriteFile(filepath.Join(dir, theirs), []byte("theirs"), 0o600); err != nil {
		out.Add("%v", err)
	}
	remote := false
	for _, status := range []int{0, 403, 429, 503} {
		s := &integrationtest.Server{Status: status}
		err := upload(context.Background(), s, page, d.ExampleSecret)
		if len(s.Sent()) == 0 {
			break
		}
		if remote = true; err == nil {
			out.Add("it takes status %d for success", status)
		}
	}
	if !remote {
		for _, files := range []targets.Files{page, page, {"index.html": []byte("<h1>Changed</h1>")}} {
			if err := upload(context.Background(), &integrationtest.Server{}, files, d.ExampleSecret); err != nil {
				out.Add("it asks nobody and still fails: %v", err)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(dir, theirs)); err != nil {
		out.Add("it removes files that aren't Firstline's")
	}
	var err error
	if !integrationtest.Notices(func(ctx context.Context, s *integrationtest.Server) {
		err = d.Upload(ctx, s.Runtime(nil), t, page, d.ExampleSecret)
	}) {
		out.Add("it goes on after its time is up")
	} else if remote && err == nil {
		out.Add("it takes no answer for success")
	}
	return out
}

func settings(t targets.Target) map[string]string {
	raw, _ := json.Marshal(t) // strings always encode
	var values map[string]any
	_ = json.Unmarshal(raw, &values)
	out := map[string]string{}
	for name, v := range values {
		if text, ok := v.(string); ok && text != "" {
			out[name] = text
		}
	}
	return out
}
