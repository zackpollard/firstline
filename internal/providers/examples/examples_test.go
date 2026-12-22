// Package examples_test registers the examples beside everything else, which nothing outside
// this test does, so they never turn up in the console or in the API's description.
package examples_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/zackpollard/firstline/internal/codehost"
	"github.com/zackpollard/firstline/internal/codehost/codehosttest"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/ingest"
	"github.com/zackpollard/firstline/internal/ingest/sources"
	"github.com/zackpollard/firstline/internal/ingest/sources/sourcestest"
	"github.com/zackpollard/firstline/internal/paging"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/paging/channels/channelstest"
	_ "github.com/zackpollard/firstline/internal/providers"
	"github.com/zackpollard/firstline/internal/providers/examples/bell"
	"github.com/zackpollard/firstline/internal/providers/examples/doorbell"
	"github.com/zackpollard/firstline/internal/providers/examples/localrunner"
	"github.com/zackpollard/firstline/internal/providers/examples/preview"
	"github.com/zackpollard/firstline/internal/providers/examples/quiet"
	"github.com/zackpollard/firstline/internal/publish/targets"
	"github.com/zackpollard/firstline/internal/publish/targets/targetstest"
	"github.com/zackpollard/firstline/internal/repository/settings"
	"github.com/zackpollard/firstline/internal/responder/engines"
	"github.com/zackpollard/firstline/internal/responder/engines/enginestest"
	"github.com/zackpollard/firstline/internal/secretbox"
)

func init() {
	sources.Register(doorbell.Definition())
	channels.Register(bell.Definition())
	targets.Register(preview.Definition())
	engines.Register(quiet.Definition())
	codehost.Register(localrunner.Definition())
}

func none(t *testing.T, problems []string) {
	t.Helper()
	for _, problem := range problems {
		t.Error(problem)
	}
}

func TestDoorbell(t *testing.T) {
	none(t, sourcestest.Problems(doorbell.Definition()))
	// The console sends no settings for a source that has none.
	for _, config := range []string{"{}", ""} {
		if err := ingest.ValidateSource(domain.Source{Name: "Front door", Kind: "doorbell", Config: json.RawMessage(config)}); err != nil {
			t.Errorf("%q: %v", config, err)
		}
	}
}

func TestBell(t *testing.T) {
	none(t, channelstest.Problems(bell.Definition()))
	if summary, err := paging.ValidateChannel("bell", json.RawMessage(bell.Definition().Example)); err != nil || summary != "Bell" {
		t.Error(summary, err)
	}
}

func TestPreview(t *testing.T) {
	none(t, targetstest.Problems(preview.Definition(), t.TempDir()))
	if string(preview.Last()["index.html"]) != "<h1>Ready</h1>" {
		t.Error(preview.Last())
	}
}

func TestQuiet(t *testing.T) {
	none(t, enginestest.Problems(quiet.Definition(), t.TempDir()))
	running := engines.Open(engines.Setup{})
	e, ok := running.Lookup("quiet")
	if !ok || !e.Provider.Status(context.Background()).SignedIn {
		t.Error("it isn't there")
	}
}

// The repository settings take it like any other, and ask for no credential that it can't use.
func TestLocalRunner(t *testing.T) {
	none(t, codehosttest.Problems(localrunner.Definition()))
	address := localrunner.Definition().Example.Address
	d, web, err := codehost.Resolve(address)
	if err != nil || d.Kind != "local-runner" || web != address {
		t.Fatal(d.Kind, web, err)
	}
	box, err := secretbox.New("0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	v := settings.RepositoryInput{Name: "app", URL: address, Branch: "main", Public: true, Changes: &settings.ChangeInput{Branch: "main", Workflow: "preview", Paths: []string{"*.yaml"}}}
	saved, err := v.Apply(box, domain.Repository{})
	if err != nil || saved.TokenEnc != "" {
		t.Fatal(saved.TokenEnc, err)
	}
	v.Changes.Token = "workflow-only"
	if _, err := v.Apply(box, domain.Repository{}); err == nil || err.Error() != "changes.token: Local runner takes no workflow token" {
		t.Error(err)
	}
	v.Changes.Token, v.Changes.GitHubApp = "", true
	if _, err := v.Apply(box, domain.Repository{}); err == nil || err.Error() != "changes.githubApp: Local runner can't use the GitHub App" {
		t.Error(err)
	}
}
