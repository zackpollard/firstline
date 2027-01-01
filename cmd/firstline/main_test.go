package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	plugin "github.com/zackpollard/firstline/internal/plugin/run"
	"github.com/zackpollard/firstline/internal/store"
)

// The test binary stands in for firstline when it's started with this set.
const asFirstline = "FIRSTLINE_TEST_MAIN"

func TestMain(m *testing.M) {
	// A plugin's process gets no environment.
	if os.Getenv(asFirstline) != "" || len(os.Args) > 1 && os.Args[1] == plugin.Command {
		main()
		return
	}
	os.Exit(m.Run())
}

// Whoever runs apply from a deployment goes by its exit code.
func TestInterruptedApplyFails(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	files := filepath.Join(dir, "files")
	if err := os.Mkdir(files, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(files, "firstline.yaml"), []byte("components:\n  - slug: photos\n    name: Photos\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(ctx, "sqlite://"+filepath.Join(dir, "firstline.db"), clock.System)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	apply := exec.Command(os.Args[0], "apply", "--dir", files)
	apply.Env = []string{asFirstline + "=1", "FIRSTLINE_DATA_DIR=" + dir}
	// It waits for this transaction, and is told to stop while it does.
	err = s.Tx(ctx, func(context.Context) error {
		if err := apply.Start(); err != nil {
			return err
		}
		time.Sleep(time.Second)
		if err := apply.Process.Signal(syscall.SIGTERM); err != nil {
			return err
		}
		if apply.Wait() == nil {
			t.Error("it says it succeeded, though nothing was applied")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if found, err := s.Components(ctx); err != nil || len(found) != 0 {
		t.Fatal(found, err)
	}
}

func TestResponderCommand(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		command string
		code    int
	}{{"status", 0}, {"off", 0}, {"status", 2}, {"on", 0}, {"status", 0}, {"unknown", 1}} {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "responder", tc.command)
		cmd.Env = []string{asFirstline + "=1", "FIRSTLINE_DATA_DIR=" + dir, "TMPDIR=" + os.TempDir()}
		output, err := cmd.CombinedOutput()
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != tc.code {
			t.Fatalf("%s: %s %v", tc.command, output, err)
		}
	}
}
