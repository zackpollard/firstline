package settings

import (
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/domain"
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
