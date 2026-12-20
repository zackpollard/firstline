package auth_test

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/api"
	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/config"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

var _ api.Accounts = (*auth.Service)(nil)

type decisions struct {
	core.Tools
	approver string
}

func (d *decisions) Decide(_ context.Context, userID, callID string, _ core.ApprovalDecision) (*domain.ToolCall, error) {
	d.approver = userID
	return &domain.ToolCall{ID: callID, Status: domain.CallApproved}, nil
}

func TestApprovalsRequireAPerson(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		cfg, err := config.Load(func(string) (string, bool) { return "", false })
		if err != nil {
			t.Fatal(err)
		}
		cfg.SetupToken = "setup"
		service := auth.New(auth.Deps{Store: db, Config: cfg, Clock: clk, Log: slog.Default()})
		mux := http.NewServeMux()
		calls := new(decisions)
		api.New(mux, api.Deps{Config: cfg, Store: db, Clock: clk, Log: slog.Default(), Accounts: service, Tools: calls})
		handler := service.Middleware(mux)
		post := func(path, body, token string, c *http.Cookie) *httptest.ResponseRecorder {
			r := httptest.NewRequest("POST", "/api/v1/"+path, strings.NewReader(body))
			r.Header.Set("Content-Type", "application/json")
			if c != nil {
				r.AddCookie(c)
			}
			if token != "" {
				r.Header.Set("Authorization", "Bearer "+token)
			} else {
				r.Header.Set("Origin", cfg.PublicURL.String())
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			return w
		}
		w := post("auth/setup", `{"token":"setup","name":"Owner","email":"owner@example.org","password":"long enough for test"}`, "", nil)
		if w.Code != 200 || len(w.Result().Cookies()) != 1 {
			t.Fatalf("setup returned %d %s", w.Code, w.Body)
		}
		c := w.Result().Cookies()[0]
		u, err := db.UserByEmail(t.Context(), "owner@example.org")
		if err != nil {
			t.Fatal(err)
		}
		_, secret, err := service.CreateToken(t.Context(), domain.UserActor(u.ID), "automation", domain.ScopeAdmin, nil)
		if err != nil {
			t.Fatal(err)
		}
		const path = "toolcalls/call/decide"
		const body = `{"approve":true}`
		if got := post(path, body, secret, c); got.Code != 403 || calls.approver != "" {
			t.Fatalf("admin token got %d", got.Code)
		}
		for _, role := range []domain.Role{domain.RoleViewer, domain.RoleResponder, domain.RoleAdmin} {
			u.Role = role
			if err := db.PutUser(t.Context(), &u); err != nil {
				t.Fatal(err)
			}
			got := post(path, body, "", c)
			if role == domain.RoleViewer {
				if got.Code != 403 || calls.approver != "" {
					t.Fatal("viewer allowed to approve")
				}
			} else if got.Code != 200 || calls.approver != u.ID {
				t.Fatalf("%s approval got %d", role, got.Code)
			}
			calls.approver = ""
		}
	})
}
