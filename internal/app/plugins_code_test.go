package app

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/plugin/file"
	"github.com/zackpollard/firstline/internal/plugin/run"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func TestMain(m *testing.M) {
	// A plugin's code runs in this binary, started again.
	if len(os.Args) > 1 && os.Args[1] == run.Command {
		os.Exit(run.Child(os.Args[2:]))
	}
	os.Exit(m.Run())
}

// The command has to be able to do all that the server does with the same files.
func TestApplyInstallsAPlugin(t *testing.T) {
	cfg, ctx, dir := configure(t, nil), t.Context(), t.TempDir()
	db, err := store.Open(ctx, cfg.DatabaseURL, clock.NewFake(storetest.Start))
	must(t, err)
	defer db.Close()
	must(t, db.Migrate(ctx))
	raw, err := os.ReadFile("../plugin/file/testdata/1/whole.json")
	must(t, err)
	must(t, os.WriteFile(filepath.Join(dir, "acme.json"), raw, 0600))
	apply := func(yaml string, args ...string) string {
		t.Helper()
		must(t, os.WriteFile(filepath.Join(dir, "firstline.yaml"), []byte(yaml), 0600))
		var out strings.Builder
		must(t, ApplyCommand(ctx, cfg, quiet, append(args, "--dir", dir), &out))
		return out.String()
	}
	pinned := "plugins: [{from: acme.json, sha256: " + file.Digest(raw) + "}]\n"
	for _, step := range []struct{ yaml, want string }{
		{pinned, "Create plugin acme"},
		{pinned, "Nothing to change."},
		{"components: []\n", "Remove plugin acme"},
	} {
		if out := apply(step.yaml, "--dry-run"); !strings.Contains(out, step.want) {
			t.Fatal(out)
		}
		if out := apply(step.yaml); !strings.Contains(out, step.want) {
			t.Fatal(out)
		}
	}
	must(t, ApplyCommand(ctx, cfg, quiet, []string{"--dir", dir}, io.Discard))
}

// A look runs the code. Without the lock around it, that takes what installing it takes.
func TestALookWithoutTheLock(t *testing.T) {
	raw, err := os.ReadFile("../plugin/file/testdata/1/code/lockers-1.0.0.json")
	must(t, err)
	servers(t, func(s *server) {
		b, d := s.signing(s.cookie)
		look := map[string]string{"file": string(raw)}
		if w := b.call("POST", "/plugins/look", look, nil); question(w) != nil {
			t.Fatal("the lock is there, or the code doesn't run", w.Body)
		}
		if w := b.confirm(d, "PUT", "/plugin-lock", map[string]bool{"allowed": true}, nil); w.Code != http.StatusOK {
			t.Fatal(w.Code, w.Body)
		}
		w := b.call("POST", "/plugins/look", look, nil)
		if q := question(w); q == nil || !strings.Contains(string(mustJSON(t, q)), "Acme") {
			t.Fatal(w.Code, w.Body)
		}
		if w := b.confirm(d, "POST", "/plugins/look", look, nil); w.Code != http.StatusOK {
			t.Fatal(w.Code, w.Body)
		}
		log, err := s.app.store.Audit(t.Context(), 0, 50)
		must(t, err)
		looks := 0
		for _, e := range log {
			if e.Action == "plugin.look" && e.Actor.ID == s.admin.ID && e.ObjectID == "acme" {
				looks++
			}
		}
		if looks != 2 {
			t.Fatal("the audit log has", looks)
		}
	})
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	must(t, err)
	return raw
}
