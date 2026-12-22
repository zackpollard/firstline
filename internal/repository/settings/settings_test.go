package settings

import (
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/codehost"
	"github.com/zackpollard/firstline/internal/domain"
	_ "github.com/zackpollard/firstline/internal/providers"
	"github.com/zackpollard/firstline/internal/providers/examples/localrunner"
	"github.com/zackpollard/firstline/internal/secretbox"
)

func TestGitHubAddresses(t *testing.T) {
	box, err := secretbox.New(strings.Repeat("k", 32))
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{
		"/team/deploy": true, "/team/deploy.git": true, "/team/deploy.git/": true,
		"/team/.github": true, "/team/.github.git": true, "/team/.github-private.git": true,
		"/team/": false, "/team/.": false, "/team/..": false, "/team/.git": false, "/team/.git/": false,
		"/team/%2egithub": false, "/team/a%2fb": false, "/team/deploy/extra": false, "/.github/deploy": false,
	} {
		in := RepositoryInput{Name: "deploy", Branch: "main", URL: "https://github.com" + path}
		in.Credential = &RepositoryCredential{GitHubApp: true}
		if _, err := in.Apply(box, domain.Repository{}); (err == nil) != want {
			t.Errorf("reading %s with the app: %v", path, err)
		}
		in.Public, in.Credential = true, nil
		in.Changes = &ChangeInput{Branch: "main", Workflow: "apply.yml", Paths: []string{"*.yaml"}, Token: "example"}
		if _, err := in.Apply(box, domain.Repository{}); (err == nil) != want {
			t.Errorf("changing %s: %v", path, err)
		}
	}
}

// init adds a code host that needs no credential and can't use the GitHub App.
func init() { codehost.Register(localrunner.Definition()) }

func TestACodeHostGetsOnlyTheAccessItTakes(t *testing.T) {
	box, err := secretbox.New(strings.Repeat("k", 32))
	if err != nil {
		t.Fatal(err)
	}
	address := localrunner.Definition().Example.Address
	for want, change := range map[string]func(*RepositoryInput){
		"":                                       func(*RepositoryInput) {},
		"Local runner can't use the GitHub App":  func(in *RepositoryInput) { in.Changes.GitHubApp = true },
		"Local runner takes no workflow token":   func(in *RepositoryInput) { in.Changes.Token = "example" },
		"the only workflow is called preview":    func(in *RepositoryInput) { in.Changes.Workflow = "apply.yml" },
		"use the GitHub App alone with an HTTPS": func(in *RepositoryInput) { in.Public, in.Credential = false, &RepositoryCredential{GitHubApp: true} },
	} {
		in := RepositoryInput{Name: "deploy", Branch: "main", URL: address, Public: true, Changes: &ChangeInput{Branch: "main", Workflow: "preview", Paths: []string{"*.yaml"}}}
		change(&in)
		// A token for another host never moves here.
		v, err := in.Apply(box, domain.Repository{ID: "repo_1", URL: "https://github.com/team/deploy", TokenEnc: "sealed", Changes: &domain.ChangeSettings{}})
		if want == "" {
			if err != nil || v.TokenEnc != "" {
				t.Errorf("without a credential: %+v %v", v, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %s", err, want)
		}
	}
}
