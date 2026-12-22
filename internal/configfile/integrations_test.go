package configfile

import (
	"os"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// The fixture is a dump of the rows written by 0.5.0 when it applied firstline.yaml
// with fixture's key and environment. Re-sealing a credential counts as a change.
func TestIntegrations050(t *testing.T) {
	storetest.EachExec(t, func(t *testing.T, db *store.Store, clk *clock.Fake, exec storetest.Exec) {
		rows, err := os.ReadFile("testdata/v050/rows.sql")
		must(t, err)
		for row := range strings.Lines(string(rows)) {
			exec(row)
		}
		d := fixture(db, clk)
		plan, err := New(d).Apply(t.Context(), "testdata/v050", false)
		must(t, err)
		if len(plan) != 0 {
			t.Fatal(plan)
		}
		// A deployment keeps one engine at a time. Load the other 0.5.0 settings row.
		other, err := os.ReadFile("testdata/v050/claude.sql")
		must(t, err)
		exec(string(other))
		file, err := os.ReadFile("testdata/v050/firstline.yaml")
		must(t, err)
		if changes := newFolder(t, d).apply(strings.Replace(string(file), "engine: anthropic", "engine: claude-code", 1)); len(changes) != 0 {
			t.Fatal(changes)
		}
	})
}
