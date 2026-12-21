// Package settings validates repository edits from files and the API.
package settings

import (
	"net/url"
	"path"
	"regexp"
	"strings"

	"github.com/go-git/go-git/v5/plumbing"
	"golang.org/x/crypto/ssh"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/secretbox"
)

type RepositoryInput struct {
	Name        string                `json:"name"`
	URL         string                `json:"url"`
	Branch      string                `json:"branch"`
	Description string                `json:"description,omitempty"`
	Hidden      []string              `json:"hidden,omitempty"`
	Public      bool                  `json:"public,omitempty" doc:"An HTTPS repository that anyone can read. No credential is sent, and a stored one is deleted."`
	Changes     *ChangeInput          `json:"changes,omitempty"`
	Credential  *RepositoryCredential `json:"credential,omitempty" doc:"Required on creation and URL changes unless public is true. Otherwise omit to keep the stored credential."`
}

type RepositoryCredential struct {
	GitHubApp  bool   `json:"githubApp,omitempty"`
	Username   string `json:"username,omitempty"`
	Token      string `json:"token,omitempty"`
	PrivateKey string `json:"privateKey,omitempty"`
	KnownHosts string `json:"knownHosts,omitempty"`
}

var slug = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
var sshPath = regexp.MustCompile(`^/[a-zA-Z0-9._/+~-]+$`)

func (b RepositoryInput) Apply(box *secretbox.Box, old domain.Repository) (domain.Repository, error) {
	if len(b.Name) > 64 || !slug.MatchString(b.Name) {
		return old, domain.Invalid("name", "use a lowercase slug of up to 64 characters")
	}
	u, err := url.Parse(b.URL)
	if err != nil || u.Hostname() == "" || len(u.Path) < 2 || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Scheme != "https" && u.Scheme != "ssh" {
		return old, domain.Invalid("url", "use an HTTPS or SSH repository URL without a query or fragment")
	}
	if _, password := u.User.Password(); password || u.Scheme == "https" && u.User != nil {
		return old, domain.Invalid("url", "keep credentials out of URLs")
	}
	if u.Scheme == "ssh" && !sshPath.MatchString(u.Path) {
		return old, domain.Invalid("url", "use a simple SSH repository path")
	}
	if b.Branch == "" || len(b.Branch) > 255 || plumbing.NewBranchReferenceName(b.Branch).Validate() != nil || strings.HasPrefix(b.Branch, "-") {
		return old, domain.Invalid("branch", "give a Git branch name")
	}
	if len(b.Description) > 4096 {
		return old, domain.Invalid("description", "use at most 4096 bytes")
	}
	for _, p := range b.Hidden {
		if _, err := path.Match(p, ""); err != nil || p == "" || strings.HasPrefix(p, "/") {
			return old, domain.Invalid("hidden", "use relative file patterns")
		}
	}
	if b.Public && (b.Credential != nil || u.Scheme != "https") {
		return old, domain.Invalid("public", "only an HTTPS repository without a credential can be public")
	}
	// An empty field never counts as public, and a credential never goes to another address.
	if b.Credential == nil && !b.Public && (old.URL != b.URL || old.CredentialEnc == "") {
		return old, domain.Invalid("credential", "supply the credential for this URL, or set public if it needs none")
	}
	v := domain.Repository{ID: old.ID, Name: b.Name, URL: b.URL, Branch: b.Branch, Description: b.Description, Hidden: append([]string{}, b.Hidden...), Public: b.Public, GitHubApp: old.GitHubApp, CredentialEnc: old.CredentialEnc}
	if v.ID == "" {
		v.ID = id.New("repo")
	}
	if ch := b.Changes; ch != nil {
		if !onGitHub(u) {
			return old, domain.Invalid("url", "use a GitHub owner and repository name")
		}
		if ch.Branch == "" || len(ch.Branch) > 255 || strings.HasPrefix(ch.Branch, "-") || plumbing.NewBranchReferenceName(ch.Branch).Validate() != nil {
			return old, domain.Invalid("changes.branch", "give a Git branch name")
		}
		if !workflow.MatchString(ch.Workflow) {
			return old, domain.Invalid("changes.workflow", "give a workflow file name ending in .yml or .yaml")
		}
		if len(ch.Paths) == 0 {
			return old, domain.Invalid("changes.paths", "give at least one file pattern")
		}
		for _, p := range ch.Paths {
			if _, err := path.Match(p, ""); err != nil || p == "" || path.Clean(p) != p || strings.HasPrefix(p, "/") || strings.HasPrefix(p, "../") || p == ".." || p == "." {
				return old, domain.Invalid("changes.paths", "use relative file patterns")
			}
		}
		v.Changes = &domain.ChangeSettings{Branch: ch.Branch, Workflow: ch.Workflow, Paths: ch.Paths}
		v.TokenEnc = old.TokenEnc
		if ch.GitHubApp {
			if ch.Token != "" {
				return old, domain.Invalid("changes.token", "choose the GitHub App or a token")
			}
			v.Changes.GitHubApp = true
			if old.Changes == nil || !old.Changes.GitHubApp || old.URL != b.URL {
				v.TokenEnc = box.Seal(v.ID, "")
			}
		} else if ch.Token == "" {
			if old.Changes != nil && old.Changes.GitHubApp {
				return old, domain.Invalid("changes.token", "supply a workflow token")
			}
			if old.URL != b.URL || v.TokenEnc == "" {
				return old, domain.Invalid("changes.token", "supply the workflow token for this URL")
			}
		} else {
			if strings.ContainsAny(ch.Token, " \t\r\n") {
				return old, domain.Invalid("changes.token", "use a token without spaces or line breaks")
			}
			if prior, err := box.Open(v.ID, old.TokenEnc); err != nil || prior != ch.Token || old.URL != b.URL {
				v.TokenEnc = box.Seal(v.ID, ch.Token)
			}
		}
	}
	if b.Public {
		v.GitHubApp = false
		v.CredentialEnc = ""
	}
	if b.Credential == nil {
		return v, nil
	}
	c := *b.Credential
	v.GitHubApp = c.GitHubApp
	if c.GitHubApp {
		if c != (RepositoryCredential{GitHubApp: true}) || u.Scheme != "https" || !onGitHub(u) {
			return old, domain.Invalid("credential", "use the GitHub App alone with an HTTPS repository URL")
		}
	} else if u.Scheme == "https" {
		if c.Token == "" || c.KnownHosts != "" || c.PrivateKey != "" || strings.Contains(c.Username, ":") {
			return old, domain.Invalid("credential", "HTTPS needs a token and optionally a username")
		}
	} else {
		if _, err := ssh.ParsePrivateKey([]byte(c.PrivateKey)); err != nil || strings.TrimSpace(c.KnownHosts) == "" || c.Token != "" || c.Username != "" {
			return old, domain.Invalid("credential", "SSH needs a private key and knownHosts lines")
		}
		if _, _, _, _, _, err := ssh.ParseKnownHosts([]byte(c.KnownHosts)); err != nil {
			return old, domain.Invalid("credential", "check the knownHosts lines")
		}
	}
	var before RepositoryCredential
	if old.URL == b.URL && box.OpenJSON(v.ID, v.CredentialEnc, &before) == nil && before == c {
		return v, nil
	}
	v.CredentialEnc, err = box.SealJSON(v.ID, c)
	return v, err
}

type ChangeInput struct {
	GitHubApp bool     `json:"githubApp,omitempty"`
	Branch    string   `json:"branch"`
	Workflow  string   `json:"workflow"`
	Paths     []string `json:"paths" minItems:"1"`
	Token     string   `json:"token,omitempty" doc:"Workflow token. Supply it when enabling changes or changing the URL. Omit to keep it otherwise."`
}

var githubPath = regexp.MustCompile(`^/[a-zA-Z0-9_-]+/\.?[a-zA-Z0-9_-][a-zA-Z0-9_.-]*/?$`)

// onGitHub reports whether an address has an owner and a repository. GitHub takes a name like .github, but not .git.
func onGitHub(u *url.URL) bool {
	return githubPath.MatchString(u.Path) && u.RawPath == "" && !strings.HasSuffix(strings.TrimSuffix(u.Path, "/"), "/.git")
}

var workflow = regexp.MustCompile(`^[a-zA-Z0-9_.-]+\.ya?ml$`)
