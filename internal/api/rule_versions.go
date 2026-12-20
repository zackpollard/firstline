package api

import (
	"encoding/json"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

// Keep the list bodies compatible with clients that predate conditional edits.
type ruleEdit[T any] struct {
	Version string `header:"If-Match" doc:"Send the ETag returned with the list. A stale version returns 409."`
	Body    []T
}

func ruleVersion(list any) (string, error) {
	raw, err := json.Marshal(list)
	if err != nil {
		return "", err
	}
	return `"` + id.Hash(string(raw)) + `"`, nil
}

// checkVersion runs under the lock for edits. A client that sends no version replaces
// whatever is there.
func checkVersion(version string, current any) error {
	if version == "" || version == "*" {
		return nil
	}
	tag, err := ruleVersion(current)
	if err != nil {
		return err
	}
	// A proxy that compresses the list marks its tag as weak or adds a suffix to it, but
	// keeps the hash.
	if !strings.Contains(version, strings.Trim(tag, `"`)) {
		return domain.Conflict("The rules have changed. Reload them before saving.")
	}
	return nil
}

func ruleHeaders(ctx huma.Context, _ string, v any) (any, error) {
	switch v.(type) {
	case []domain.PolicyRule, []domain.CheckRule:
		tag, err := ruleVersion(v)
		if err != nil {
			return nil, err
		}
		ctx.SetHeader("ETag", tag)
	}
	return v, nil
}

func (a *API) documentRuleVersions() {
	for _, path := range []string{"/policy/rules", "/check-rules"} {
		item := a.OpenAPI().Paths["/api/v1"+path]
		for _, op := range []*huma.Operation{item.Get, item.Put} {
			op.Responses["200"].Headers = map[string]*huma.Param{"ETag": {
				Description: "Version of this ordered list. Send it as If-Match when saving.",
				Schema:      &huma.Schema{Type: "string"},
			}}
		}
	}
}
