// Package examples_test registers the examples beside everything else, which nothing outside
// this test does, so they never turn up in the console or in the API's description.
package examples_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/codehost"
	"github.com/zackpollard/firstline/internal/codehost/codehosttest"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/ingest"
	"github.com/zackpollard/firstline/internal/ingest/sources"
	"github.com/zackpollard/firstline/internal/ingest/sources/sourcestest"
	"github.com/zackpollard/firstline/internal/monitor"
	"github.com/zackpollard/firstline/internal/monitor/importers"
	"github.com/zackpollard/firstline/internal/monitor/importers/importerstest"
	"github.com/zackpollard/firstline/internal/paging"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/paging/channels/channelstest"
	_ "github.com/zackpollard/firstline/internal/providers"
	"github.com/zackpollard/firstline/internal/providers/examples/bell"
	"github.com/zackpollard/firstline/internal/providers/examples/bookmarks"
	"github.com/zackpollard/firstline/internal/providers/examples/doorbell"
	"github.com/zackpollard/firstline/internal/providers/examples/intercom"
	"github.com/zackpollard/firstline/internal/providers/examples/intercom/house"
	"github.com/zackpollard/firstline/internal/providers/examples/localrunner"
	"github.com/zackpollard/firstline/internal/providers/examples/locker"
	"github.com/zackpollard/firstline/internal/providers/examples/preview"
	"github.com/zackpollard/firstline/internal/providers/examples/quiet"
	"github.com/zackpollard/firstline/internal/publish/targets"
	"github.com/zackpollard/firstline/internal/publish/targets/targetstest"
	"github.com/zackpollard/firstline/internal/repository/settings"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
	"github.com/zackpollard/firstline/internal/requests/secretstores/secretstorestest"
	"github.com/zackpollard/firstline/internal/responder/engines"
	"github.com/zackpollard/firstline/internal/responder/engines/enginestest"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func init() {
	sources.Register(doorbell.Definition())
	channels.Register(bell.Definition())
	channels.Register(intercom.Definition())
	targets.Register(preview.Definition())
	engines.Register(quiet.Definition())
	codehost.Register(localrunner.Definition())
	secretstores.Register(locker.Definition())
	importers.Register(bookmarks.Definition())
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

func TestIntercom(t *testing.T) {
	d := intercom.Definition()
	none(t, channelstest.Problems(d))
	none(t, channelstest.ChatProblems(t, d, d.Example, func() channelstest.App { return house.New() }))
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

// A list of bookmarks can be previewed like what any other tool has.
func TestBookmarks(t *testing.T) {
	none(t, importerstest.Problems(bookmarks.Definition(), t.TempDir()))
	db, clk := storetest.New(t)
	s := monitor.New(monitor.Deps{Store: db, Clock: clk, DataDir: t.TempDir()})
	found, err := s.PreviewImportFile(t.Context(), "bookmarks", strings.NewReader("https://photos.example/ Photos\n\nhttps://mail.example/\n"), -1)
	if err != nil || len(found) != 2 || found[0].Monitor.Name != "Photos" || found[1].Monitor.Name != "https://mail.example/" {
		t.Fatal(found, err)
	}
	if len(found[0].Changed) != 0 || len(found[1].Changed) != 1 {
		t.Error(found)
	}
}

// A request gets its key out of a locker like out of any other store.
func TestLocker(t *testing.T) {
	hall := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/queue" {
			fmt.Fprint(w, r.Header.Get("X-Key") == "long-enough")
			return
		}
		if r.Header.Get("Authorization") != "Bearer letmein" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		fmt.Fprint(w, map[string]string{"/me": `{}`, "/lockers": `[{"number":"12","label":"Queue"}]`, "/lockers/12": `{"secret":"long-enough"}`}[r.URL.Path])
	})
	none(t, secretstorestest.Problems(locker.Definition()))
	none(t, secretstorestest.ServiceProblems(locker.Definition(), secretstorestest.Service{
		New: func() http.Handler { return hall }, Settings: map[string]string{"address": "https://lockers.example.invalid", "token": "letmein"}, Value: "long-enough",
	}))
	server := httptest.NewServer(hall)
	defer server.Close()
	db, _ := storetest.New(t)
	box, err := secretbox.New("0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	s := requests.Service{DB: db, Box: box}
	saved, err := s.Save(t.Context(), domain.System, requests.Settings{}, requests.Catalog{
		Stores:   []requests.SecretStore{{Name: "hall", Kind: "locker", Config: map[string]string{"address": server.URL, "token": "letmein"}}},
		Secrets:  []requests.RequestSecret{{Name: "queue", Store: "hall", Key: "12", Hosts: []string{server.Listener.Addr().String()}}},
		Requests: []requests.Request{{Name: "jobs", Description: "Jobs", Method: "GET", Class: "read", URL: server.URL + "/queue", Headers: map[string]string{"X-Key": "{{secret.queue}}"}, Answer: requests.Answer{Text: true}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	found, err := s.Test(t.Context(), domain.System, "hall")
	if err != nil || !slices.Equal(found, []secretstores.StoreKey{{Key: "12", Name: "Queue"}}) {
		t.Error(found, err)
	}
	got, err := s.Try(t.Context(), domain.System, "try", "jobs", saved.Revision, nil)
	if err != nil || !strings.HasSuffix(got.Output, "true") {
		t.Error(got, err)
	}
}
