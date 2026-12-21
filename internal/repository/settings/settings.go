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
	Credential  *RepositoryCredential `json:"credential,omitempty" doc:"Required on creation and URL changes unless public is true. Otherwise omit to keep the stored credential."`
}

type RepositoryCredential struct {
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
	v := domain.Repository{ID: old.ID, Name: b.Name, URL: b.URL, Branch: b.Branch, Description: b.Description, Hidden: append([]string{}, b.Hidden...), Public: b.Public, CredentialEnc: old.CredentialEnc}
	if v.ID == "" {
		v.ID = id.New("repo")
	}
	if b.Public {
		v.CredentialEnc = ""
	}
	if b.Credential == nil {
		return v, nil
	}
	c := *b.Credential
	if u.Scheme == "https" {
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
