package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"testing"

	"github.com/danielgtaylor/huma/v2"

	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/domain"
)

// The web client is generated from web/openapi.json. Run with UPDATE_OPENAPI=1 to refresh it.
func TestOpenAPIFileIsCurrent(t *testing.T) {
	got, err := json.MarshalIndent(New(http.NewServeMux(), Deps{}).OpenAPI(), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	const path = "../../web/openapi.json"
	if os.Getenv("UPDATE_OPENAPI") != "" {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("web/openapi.json is out of date (%v); run: UPDATE_OPENAPI=1 go test ./internal/api -run OpenAPI, then npm run api in web/", err)
	}
}

// Every operation must say who may call it. Only these are open to anyone.
func TestOnlyKnownOperationsAreOpen(t *testing.T) {
	open := map[string]bool{"signInOptions": true, "setup": true, "login": true, "logout": true, "recordChange": true}
	for path, item := range New(http.NewServeMux(), Deps{}).OpenAPI().Paths {
		raw, _ := json.Marshal(item)
		var ops map[string]struct {
			OperationID string
			Security    []any
		}
		if err := json.Unmarshal(raw, &ops); err != nil {
			t.Fatal(path, err)
		}
		for method, op := range ops {
			if len(op.Security) == 0 && !open[op.OperationID] {
				t.Errorf("%s %s (%s) has no role", method, path, op.OperationID)
			}
		}
	}
}

// A conflict with a reason shows it. Others carry names from the database, which mean nothing to people.
func TestConflictReasons(t *testing.T) {
	a := New(http.NewServeMux(), Deps{})
	for want, err := range map[string]error{
		"checks are firing: Web": fmt.Errorf("resolve: %w", domain.Conflict("checks are firing: %s", "Web")),
		"it clashes with something that already exists, or it changed since you loaded it": fmt.Errorf("%w: components_slug_key", domain.ErrConflict),
	} {
		got, ok := errors.AsType[huma.StatusError](a.httpError(t.Context(), "test", err))
		if !ok || got.GetStatus() != http.StatusConflict || got.Error() != want {
			t.Errorf("got %v, want %s", got, want)
		}
	}
}

func TestTokenScopes(t *testing.T) {
	for scope, want := range map[domain.TokenScope][3]bool{
		domain.ScopeRead:    {true, false, false},
		domain.ScopeAdmin:   {true, true, true},
		domain.ScopeAgent:   {false, false, false},
		domain.ScopeChanges: {false, false, false},
	} {
		p := &auth.Principal{Token: &domain.APIToken{Scope: scope}}
		for i, role := range []domain.Role{domain.RoleViewer, domain.RoleResponder, domain.RoleAdmin} {
			if p.Can(role) != want[i] {
				t.Errorf("a %s token acting as %s: %v", scope, role, p.Can(role))
			}
		}
	}
}
