package providers

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/zackpollard/firstline/internal/codehost"
	"github.com/zackpollard/firstline/internal/codehost/codehosttest"
	"github.com/zackpollard/firstline/internal/ingest/sources"
	"github.com/zackpollard/firstline/internal/ingest/sources/sourcestest"
	"github.com/zackpollard/firstline/internal/monitor/importers"
	"github.com/zackpollard/firstline/internal/monitor/importers/importerstest"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/paging/channels/channelstest"
	"github.com/zackpollard/firstline/internal/publish/targets"
	"github.com/zackpollard/firstline/internal/publish/targets/targetstest"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
	"github.com/zackpollard/firstline/internal/requests/secretstores/secretstorestest"
	"github.com/zackpollard/firstline/internal/responder/engines"
	"github.com/zackpollard/firstline/internal/responder/engines/enginestest"
)

// Everything registered keeps its family's contract.
func TestContracts(t *testing.T) {
	check := func(name string, problems func(*testing.T) []string) {
		t.Run(name, func(t *testing.T) {
			for _, problem := range problems(t) {
				t.Error(problem)
			}
		})
	}
	for _, e := range sources.Providers.List() {
		check("source "+e.Kind, func(*testing.T) []string { return sourcestest.Problems(e.Provider) })
	}
	for _, e := range channels.Providers.List() {
		check("channel "+e.Kind, func(*testing.T) []string { return channelstest.Problems(e.Provider) })
	}
	for _, e := range targets.Providers.List() {
		check("target "+e.Kind, func(t *testing.T) []string { return targetstest.Problems(e.Provider, t.TempDir()) })
	}
	for _, e := range engines.Providers.List() {
		check("engine "+e.Kind, func(t *testing.T) []string { return enginestest.Problems(e.Provider, t.TempDir()) })
	}
	for _, e := range codehost.Providers.List() {
		check("code host "+e.Kind, func(*testing.T) []string { return codehosttest.Problems(e.Provider) })
	}
	for _, e := range importers.Providers.List() {
		check("importer "+e.Kind, func(t *testing.T) []string { return importerstest.Problems(e.Provider, t.TempDir()) })
	}
	for _, e := range secretstores.Providers.List() {
		check("secret store "+e.Kind, func(*testing.T) []string { return secretstorestest.Problems(e.Provider) })
	}
}

// The rest of a chat's contract needs a copy of its service, so its own package runs that.
func TestEveryChatRunsItsContract(t *testing.T) {
	for _, kind := range channels.Providers.With("chat") {
		files, err := filepath.Glob(filepath.Join("..", "paging", "channels", kind, "*_test.go"))
		if err != nil {
			t.Fatal(err)
		}
		runs := false
		for _, file := range files {
			code, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			runs = runs || bytes.Contains(code, []byte("channelstest.ChatProblems(t, "))
		}
		if !runs {
			t.Errorf("no test in paging/channels/%s runs channelstest.ChatProblems", kind)
		}
	}
}
