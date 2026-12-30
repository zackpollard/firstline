package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	_ "github.com/zackpollard/firstline/internal/providers"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/vault"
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
	open := map[string]bool{"signInOptions": true, "setup": true, "login": true, "logout": true, "askWhoItIs": true, "loginWithPasskey": true, "recordChange": true}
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

type overviewResponder struct{ ResponderAdmin }

func (overviewResponder) Status(context.Context) (core.ResponderStatus, error) {
	return core.ResponderStatus{}, nil
}

func TestOverviewProblemAndApproval(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		r := domain.Runner{Name: "atlas", PublicKey: "key"}
		if err := db.CreateRunner(ctx, &r); err != nil {
			t.Fatal(err)
		}
		c := domain.ToolCall{Actor: domain.AgentActor("run"), Tool: "docker_stop", Class: domain.ClassWrite, Args: json.RawMessage(`{"container":"photos"}`), Reason: "reason", Status: domain.CallPendingApproval, RunnerID: &r.ID}
		if err := db.InsertToolCall(ctx, &c); err != nil {
			t.Fatal(err)
		}
		a := New(http.NewServeMux(), Deps{Clock: clk, Store: db, Settings: vault.New(db, nil, nil), Tools: realTools(db, clk), Responder: overviewResponder{}, ConfigProblem: func() string { return "config.yaml:4: A name is required" }})
		for _, role := range []domain.Role{domain.RoleViewer, domain.RoleResponder, domain.RoleAdmin} {
			p := &auth.Principal{User: &domain.User{Role: role}}
			o, err := a.overview(auth.WithPrincipal(ctx, p), nil)
			if err != nil {
				t.Fatal(err)
			}
			if (o.ConfigProblem != "") != (role == domain.RoleAdmin) {
				t.Fatal(role, o.ConfigProblem)
			}
			if len(o.Waiting.Approvals) != 1 || o.Waiting.Approvals[0].Action != c.ApprovalAction(r.Name) || o.Waiting.Approvals[0].Claim != c.ApprovalClaim() || o.Waiting.Approvals[0].Words != "Stop photos on atlas" {
				t.Fatal(o.Waiting)
			}
		}
	})
}

// The console has the same text as a page, for a command as for a restart.
func TestApprovingWhatWasTriedBefore(t *testing.T) {
	for tool, args := range map[string]string{
		"docker_restart":         `{"container":"photos"}`,
		"docker_network_connect": `{"container":"photos","network":"edge","containerId":"aa","image":"i","expected":"It answers."}`,
		"run_command":            `{"command":"` + strings.Repeat(`echo waiting >> /srv/app.log\n`, 40) + `echo end","expected":"end","seconds":5}`,
	} {
		storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
			runner, app := domain.Runner{Name: "atlas", PublicKey: "key"}, domain.Component{Slug: "photos", Name: "Photos"}
			must(t, db.CreateRunner(t.Context(), &runner))
			must(t, db.PutComponent(t.Context(), &app))
			var c domain.ToolCall
			for _, status := range []domain.IncidentStatus{domain.IncidentResolved, domain.IncidentInvestigating} {
				i := domain.Incident{Title: "Down", Status: status, Severity: domain.SeverityMajor, Components: []domain.IncidentComponent{{ComponentID: app.ID, Impact: domain.ImpactOutage, AddedAt: clk.Now()}}}
				must(t, db.CreateIncident(t.Context(), &i))
				now := clk.Now()
				c = domain.ToolCall{IncidentID: &i.ID, Actor: domain.AgentActor("run"), Tool: tool, Class: domain.ClassWrite, Args: json.RawMessage(args), RunnerID: &runner.ID, Status: domain.CallPendingApproval}
				if status == domain.IncidentResolved {
					c.Status, c.StartedAt, c.FinishedAt = domain.CallSucceeded, &now, &now
				}
				must(t, db.InsertToolCall(t.Context(), &c))
				clk.Advance(time.Hour)
			}
			var o Overview
			newConsole(db, clk).request(t, domain.RoleResponder, "GET", "/overview", "", 200, &o)
			if len(o.Waiting.Approvals) != 1 {
				t.Fatalf("%s: %+v", tool, o.Waiting)
			}
			request, history, _ := strings.Cut(o.Waiting.Approvals[0].Action, "\nTried before: ")
			if request != c.ApprovalAction("atlas") || tool == "run_command" && strings.Count(request, "│ echo") != 41 {
				t.Errorf("%s: %s", tool, request)
			}
			if !strings.Contains(history, " UTC, unclear (#") || strings.Contains(history, "echo") {
				t.Errorf("%s: %s", tool, history)
			}
		})
	}
}

func TestPublicRoutesDocumented(t *testing.T) {
	doc, err := os.ReadFile("../../docs/architecture.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, _ := bytes.Cut(doc, []byte("## 11."))
	section, _, _ = bytes.Cut(section, []byte("## 12."))
	for _, path := range []string{"/assets/", "/history/{month}"} {
		if !bytes.Contains(section, []byte("`"+path+"`")) {
			t.Errorf("section 11 does not list %s", path)
		}
	}
}
