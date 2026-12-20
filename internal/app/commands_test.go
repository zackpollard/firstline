package app

import (
	"errors"
	"io"
	"log/slog"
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
