package app

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// It's the way back in for the last admin, so nobody is signed in to allow it.
func TestResetPasswordCommand(t *testing.T) {
	cfg, log := settings(t, nil), slog.New(slog.DiscardHandler)
	c, err := Open(t.Context(), cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	u := domain.User{Email: "ada@example.com", Name: "Ada", Role: domain.RoleAdmin, PasswordHash: "lost"}
	if err := c.Store.PutUser(t.Context(), &u); err != nil {
		t.Fatal(err)
	}
	if err := c.Store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := ResetPasswordCommand(t.Context(), cfg, log, []string{"ada@example.com"}, strings.NewReader("correct horse battery\n"), io.Discard); err != nil {
		t.Fatal(err)
	}
	c, err = Open(t.Context(), cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Store.Close() }()
	if _, _, err := auth.New(auth.Deps{Store: c.Store, Config: cfg, Secrets: c.Vault, Clock: c.Clock, Log: log}).Login(t.Context(), u.Email, "correct horse battery", "", ""); err != nil {
		t.Fatal(err)
	}
}

func TestApplyPreview(t *testing.T) {
	cfg := configure(t, nil)
	ctx := t.Context()
	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, "file.yaml"), []byte("components:\n  - slug: photos\n    name: Photos\n"), 0600))
	preview := func() error { return ApplyCommand(ctx, cfg, quiet, []string{"--dry-run", "--dir", dir}, io.Discard) }
	db, err := store.Open(ctx, cfg.DatabaseURL, clock.NewFake(storetest.Start))
	must(t, err)
	defer db.Close()
	for range 2 {
		if err := preview(); err == nil || !strings.Contains(err.Error(), "behind") {
			t.Fatal(err)
		}
	}
	must(t, db.Migrate(ctx))
	must(t, preview())
	if _, err := db.Source(ctx, domain.BuiltinSourceID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatal("preview created a source", err)
	}
	if list, err := db.Components(ctx); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
	must(t, ApplyCommand(ctx, cfg, quiet, []string{"--dir", dir}, io.Discard))
	if list, err := db.Components(ctx); err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
}

// Whoever reads a preview without complaints shouldn't think that the login works.
func TestPreviewDoesntTryALogin(t *testing.T) {
	asked := make(chan string, 8)
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { asked <- r.URL.Path }))
	defer server.Close()
	cfg := configure(t, nil)
	ctx := t.Context()
	db, err := store.Open(ctx, cfg.DatabaseURL, clock.NewFake(storetest.Start))
	must(t, err)
	defer db.Close()
	must(t, db.Migrate(ctx))
	dir := t.TempDir()
	files := func(yaml string) { must(t, os.WriteFile(filepath.Join(dir, "file.yaml"), []byte(yaml), 0600)) }
	apply := func(args ...string) string {
		t.Helper()
		var out strings.Builder
		must(t, ApplyCommand(ctx, cfg, quiet, append(args, "--dir", dir), &out))
		return out.String()
	}
	const said = "doesn't try the login of a secret store"
	secrets := func(login string) string {
		return "secretStores:\n  - {name: operations, kind: infisical, config: {address: '" + server.URL + "', projectId: jobs, environment: prod, clientId: id, clientSecret: " + login + "}}\n"
	}
	files("components:\n  - {slug: photos, name: Photos}\n")
	if out := apply("--dry-run"); strings.Contains(out, said) {
		t.Errorf("there's no store: %s", out)
	}
	files(secrets("one"))
	if out := apply("--dry-run"); !strings.Contains(out, "Create store operations") || !strings.Contains(out, said) {
		t.Error(out)
	}
	if out := apply(); strings.Contains(out, "preview") {
		t.Error(out)
	}
	if out := apply("--dry-run"); strings.Contains(out, said) {
		t.Errorf("nothing changes: %s", out)
	}
	files(secrets("two"))
	if out := apply("--dry-run"); !strings.Contains(out, "Update store operations") || !strings.Contains(out, said) {
		t.Error(out)
	}
	if len(asked) != 0 {
		t.Error("it asked the store for", <-asked)
	}
	var help strings.Builder
	must(t, ApplyCommand(ctx, cfg, quiet, []string{"--help"}, &help))
	if !strings.Contains(help.String(), "a secret store's login") {
		t.Error(help.String())
	}
}

func TestPreviewWritesNothing(t *testing.T) {
	cfg := configure(t, nil)
	cfg.SecretKey = ""
	ctx := t.Context()
	files := t.TempDir()
	must(t, os.WriteFile(filepath.Join(files, "file.yaml"), []byte("components: []\n"), 0600))
	preview := func(want string) {
		t.Helper()
		before, err := os.ReadDir(cfg.DataDir)
		must(t, err)
		err = ApplyCommand(ctx, cfg, quiet, []string{"--dry-run", "--dir", files}, io.Discard)
		if after, _ := os.ReadDir(cfg.DataDir); len(after) != len(before) {
			t.Fatalf("%s before, %s after", before, after)
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatal(err)
		}
	}
	preview("firstline.db")
	db, err := store.Open(ctx, cfg.DatabaseURL, clock.NewFake(storetest.Start))
	must(t, err)
	defer db.Close()
	must(t, db.Migrate(ctx))
	preview("secret.key")
}
