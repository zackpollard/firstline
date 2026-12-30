package store

import (
	"fmt"
	"io/fs"
	"path"
	"strings"
	"testing"
)

// A database goes by the highest number it has seen, so a migration that arrives later with a
// lower number, or with one that's taken, would never run.
func TestMigrationsAreNumberedWithoutAGap(t *testing.T) {
	names, err := fs.Glob(migrationFiles, "migrations/*.sql")
	if err != nil || len(names) == 0 {
		t.Fatal(names, err)
	}
	for i, name := range names {
		if want := fmt.Sprintf("%04d_", i+1); !strings.HasPrefix(path.Base(name), want) {
			t.Fatalf("%s should start with %s", name, want)
		}
	}
}
