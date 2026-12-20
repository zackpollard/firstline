package runner

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHealthcheckFollowsTheConnection(t *testing.T) {
	dir := t.TempDir()
	env := func(k string) (string, bool) { return dir, k == "FIRSTLINE_RUNNER_DATA" }
	if Healthcheck(env) == nil {
		t.Fatal("healthy before it ever connected")
	}
	s, err := openState(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.dir.Close()
	(&client{state: s}).connected()
	if err := Healthcheck(env); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-3 * time.Minute)
	if err := os.Chtimes(filepath.Join(dir, connectedFile), old, old); err != nil {
		t.Fatal(err)
	}
	if Healthcheck(env) == nil {
		t.Fatal("healthy though the core went quiet")
	}
	(&client{state: s}).connected()
	if err := Healthcheck(env); err != nil {
		t.Fatal(err)
	}
}
