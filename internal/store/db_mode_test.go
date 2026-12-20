package store_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/store"
)

func TestOnlyTheOwnerCanReadTheDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "firstline.db")
	s, err := store.Open(t.Context(), "sqlite://"+path, clock.System)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{path, path + "-wal", path + "-shm"} {
		info, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != 0o600 {
			t.Errorf("%s has mode %o", filepath.Base(name), got)
		}
	}
}
