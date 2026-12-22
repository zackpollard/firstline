// Package github publishes the status page to a branch that GitHub Pages serves.
package github

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/publish/targets"
)

type gitAPI struct {
	client      integration.HTTP
	base, token string
}

var errMissing = errors.New("GitHub can't find the repository, or the token has no access to it")

func (g gitAPI) call(ctx context.Context, method, resource string, body, out any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	if body == nil {
		data = nil
	}
	req, err := http.NewRequestWithContext(ctx, method, g.base+resource, bytes.NewReader(data))
	if err != nil {
		return errors.New("invalid GitHub request")
	}
	req.Header.Set("Authorization", "Bearer "+g.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := g.client.Do(req)
	if err != nil {
		return errors.New("could not reach GitHub")
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 {
		return errMissing
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("GitHub returned HTTP %d to %s %s", resp.StatusCode, method, resource)
	}
	if out == nil {
		return nil
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(out) != nil {
		return errors.New("invalid response from GitHub")
	}
	return nil
}

var gitName = regexp.MustCompile(`^[a-zA-Z0-9._-]+(/[a-zA-Z0-9._-]+)*$`)

func upload(ctx context.Context, rt integration.Runtime, t targets.Target, files targets.Files, secret string) error {
	branch := t.Branch
	if branch == "" {
		branch = "gh-pages"
	}
	if !gitName.MatchString(t.Repository) || strings.Count(t.Repository, "/") != 1 || !gitName.MatchString(branch) || strings.Contains(t.Repository+branch, "..") {
		return errors.New("invalid GitHub repository or branch")
	}
	base, err := targets.Prefix(t.Prefix)
	if err != nil {
		return err
	}
	git := gitAPI{rt.HTTP(), "https://api.github.com/repos/" + t.Repository + "/git/", secret}
	var head struct{ Object struct{ SHA string } }
	err = git.call(ctx, "GET", "ref/heads/"+branch, nil, &head)
	if err != nil && !errors.Is(err, errMissing) {
		return err
	}
	parent := head.Object.SHA
	if err == nil && parent == "" {
		return errors.New("GitHub returned an empty branch reference")
	}
	old, tree, err := git.current(ctx, parent, base+targets.ManifestName)
	if err != nil {
		return err
	}
	d := files.Diff(old)
	if len(d.Put)+len(d.Remove) == 0 && parent != "" {
		return nil
	}
	entries := []map[string]any{}
	for _, name := range append(d.Put, targets.ManifestName) {
		data := files[name]
		if name == targets.ManifestName {
			data = d.Hashes.Bytes()
		}
		entry := map[string]any{"path": base + name, "mode": "100644", "type": "blob"}
		entries = append(entries, entry)
		// GitHub limits requests that create something, so text goes in with the tree.
		if utf8.Valid(data) && !bytes.ContainsRune(data, 0) {
			entry["content"] = string(data)
			continue
		}
		var blob struct{ SHA string }
		if err := git.call(ctx, "POST", "blobs", map[string]string{"encoding": "base64", "content": base64.StdEncoding.EncodeToString(data)}, &blob); err != nil {
			return err
		}
		entry["sha"] = blob.SHA
	}
	for _, name := range d.Remove {
		entries = append(entries, map[string]any{"path": base + name, "mode": "100644", "type": "blob", "sha": nil})
	}
	body := map[string]any{"tree": entries}
	parents := []string{}
	if parent != "" {
		body["base_tree"] = tree
		parents = append(parents, parent)
	}
	var result struct{ SHA string }
	if err := git.call(ctx, "POST", "trees", body, &result); err != nil {
		return err
	}
	commit := map[string]any{"message": "Publish Firstline status page", "tree": result.SHA, "parents": parents}
	if err := git.call(ctx, "POST", "commits", commit, &result); err != nil {
		return err
	}
	if parent == "" {
		return git.call(ctx, "POST", "refs", map[string]string{"ref": "refs/heads/" + branch, "sha": result.SHA}, nil)
	}
	return git.call(ctx, "PATCH", "refs/heads/"+branch, map[string]any{"sha": result.SHA, "force": false}, nil)
}

func (g gitAPI) current(ctx context.Context, parent, name string) (targets.Manifest, string, error) {
	if parent == "" {
		return targets.Manifest{}, "", nil
	}
	var commit struct{ Tree struct{ SHA string } }
	if err := g.call(ctx, "GET", "commits/"+parent, nil, &commit); err != nil {
		return nil, "", err
	}
	tree := commit.Tree.SHA
	var listing struct {
		Tree      []struct{ Path, SHA string }
		Truncated bool
	}
	if err := g.call(ctx, "GET", "trees/"+tree+"?recursive=1", nil, &listing); err != nil {
		return nil, "", err
	}
	if listing.Truncated {
		return nil, "", errors.New("GitHub returned an incomplete tree")
	}
	for _, file := range listing.Tree {
		if file.Path != name {
			continue
		}
		var blob struct{ Content string }
		if err := g.call(ctx, "GET", "blobs/"+file.SHA, nil, &blob); err != nil {
			return nil, "", err
		}
		data, err := base64.StdEncoding.DecodeString(blob.Content)
		if err != nil {
			return nil, "", err
		}
		m, err := targets.ParseManifest(data)
		return m, tree, err
	}
	return targets.Manifest{}, tree, nil
}

func Definition() targets.Definition {
	return targets.Definition{
		Info: integration.Info{
			Kind: "github", Name: "GitHub Pages", Description: "A branch of a repository, which GitHub then serves.", Docs: "docs/config-files.md",
			Fields: []integration.Field{
				{Name: "repository", Label: "Repository", Help: "As owner/name.", Type: "text", Required: true},
				{Name: "branch", Label: "Branch", Help: "The one GitHub Pages serves. gh-pages when it's empty.", Default: "gh-pages", Type: "text", Width: "short"},
				{Name: "prefix", Label: "Subfolder", Help: "Only if the page isn't at the top.", Type: "text", Width: "medium"},
				{Name: "secretName", Label: "Stored secret", Type: "text"},
			},
			Capabilities: []integration.Capability{{Name: "credential"}},
			Display: integration.Display{
				Place: []integration.Part{{Field: "repository", Empty: "No repository set"}, {Field: "prefix", Before: "/"}, {Field: "branch", Before: ", branch ", Empty: "gh-pages"}},
				Credential: &integration.Credential{Label: "Access token", Fields: []integration.Field{
					{Name: "token", Label: "Token", Help: "A fine-grained token that may read and write the contents of this one repository.", Type: "secret", Required: true, Secret: true},
				}},
			},
		},
		Upload:        upload,
		Example:       func(string) targets.Target { return targets.Target{Repository: "team/pages"} },
		ExampleSecret: "private-value",
	}
}
