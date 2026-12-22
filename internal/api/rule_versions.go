package api

import (
	"encoding/json"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/repository/settings"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/store"
)

// Keep the list bodies compatible with clients that predate conditional edits.
type ruleEdit[T any] struct {
	Version string `header:"If-Match" doc:"Send the ETag returned with the list. A stale version returns 409."`
	Body    []T
}

// repositoryEdit always says what it was based on, so that nobody undoes a pattern for hidden
// files that they never saw.
type repositoryEdit struct {
	ID      string `path:"id" maxLength:"64"`
	Version string `header:"If-Match" required:"true" doc:"Send the ETag returned with the repository. A stale version returns 409."`
	Body    settings.RepositoryInput
}

func versionOf(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	// Nobody reads it, but a stale form mustn't replace or delete one that it never knew of.
	if r, ok := v.(domain.Repository); ok {
		raw = append(raw, r.CredentialEnc...)
		raw = append(raw, r.TokenEnc...)
	}
	return `"` + id.Hash(string(raw)) + `"`, nil
}

const (
	rulesChanged      = "The rules have changed. Reload them before saving."
	repositoryChanged = "The repository's settings have changed. Reload them before saving."
)

// checkVersion runs under the lock for edits. A client that sends no version replaces
// whatever is there.
func checkVersion(version string, current any, changed string) error {
	if version == "" || version == "*" {
		return nil
	}
	tag, err := versionOf(current)
	if err != nil {
		return err
	}
	// A proxy that compresses the answer marks its tag as weak or adds a suffix to it, but
	// keeps the hash.
	if !strings.Contains(version, strings.Trim(tag, `"`)) {
		return domain.Conflict("%s", changed)
	}
	return nil
}

func versionHeaders(ctx huma.Context, _ string, v any) (any, error) {
	switch v.(type) {
	case requests.Catalog, []domain.PolicyRule, []domain.CheckRule, domain.Repository, store.GitHubApp:
		tag, err := versionOf(v)
		if err != nil {
			return nil, err
		}
		ctx.SetHeader("ETag", tag)
	}
	return v, nil
}

func (a *API) documentVersions() {
	document := func(what string, operations ...*huma.Operation) {
		for _, op := range operations {
			op.Responses["200"].Headers = map[string]*huma.Param{"ETag": {
				Description: "Version of " + what + ". Send it as If-Match when saving.",
				Schema:      &huma.Schema{Type: "string"},
			}}
		}
	}
	for _, path := range []string{"/policy/rules", "/check-rules"} {
		item := a.OpenAPI().Paths["/api/v1"+path]
		document("this ordered list", item.Get, item.Put)
	}
	document("the GitHub connection", a.OpenAPI().Paths["/api/v1/github-app"].Get)
	r := a.OpenAPI().Paths["/api/v1/requests"]
	document("the requests and secrets", r.Get, r.Put)
	list, item := a.OpenAPI().Paths["/api/v1/repositories"], a.OpenAPI().Paths["/api/v1/repositories/{id}"]
	document("these settings", list.Post, item.Get, item.Put)
}
