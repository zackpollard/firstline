package api

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// A plugin's runbook becomes an instruction to the responder here, so it takes a person who has
// read what's there now.
func TestTakingADraftOver(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		c := newConsole(s, clk)
		component, _ := learned(t, c, clk, "It needs its network.")
		draft := domain.Runbook{Slug: "photos", Title: "Photos", Body: "Restart it.", Draft: true}
		must(t, s.PutRunbook(t.Context(), &draft))
		body := func(change map[string]any) string {
			v := map[string]any{"slug": "photos", "title": "Photos", "body": "Restart it."}
			for key, value := range change {
				v[key] = value
			}
			raw, err := json.Marshal(v)
			must(t, err)
			return string(raw)
		}
		still := func(want bool) {
			t.Helper()
			if got, err := s.Runbook(t.Context(), draft.ID); err != nil || got.Draft != want {
				t.Fatal(got, err)
			}
		}
		path := "/runbooks/" + draft.ID
		c.request(t, domain.RoleResponder, "PUT", path, body(map[string]any{"body": "Restart it twice."}), 200, nil)
		still(true) // correcting it isn't standing behind it
		c.request(t, domain.RoleResponder, "PUT", path, body(map[string]any{"draft": false}), 422, nil)
		c.request(t, domain.RoleResponder, "PUT", path, body(map[string]any{"draft": false, "updatedAt": draft.UpdatedAt.Add(-time.Second)}), 409, nil)
		c.request(t, domain.RoleResponder, "PUT", path, body(map[string]any{"draft": true}), 422, nil)
		read, err := s.Runbook(t.Context(), draft.ID)
		must(t, err)
		over := body(map[string]any{"draft": false, "updatedAt": read.UpdatedAt})
		c.request(t, domain.RoleViewer, "PUT", path, over, 403, nil)
		req := httptest.NewRequest("PUT", "/api/v1"+path, strings.NewReader(over))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		c.mux.ServeHTTP(w, req.WithContext(auth.WithPrincipal(req.Context(), &auth.Principal{Token: &domain.APIToken{ID: "tok_1", Scope: domain.ScopeAdmin}})))
		if w.Code != 403 {
			t.Fatal("an API token took it over", w.Code)
		}
		// What the responder learned would never reach it there.
		line := `{"runbookId":"` + draft.ID + `","line":"It needs its network."}`
		c.request(t, domain.RoleResponder, "POST", "/components/"+component.ID+"/experience/accept", line, 409, nil)
		still(true)
		c.request(t, domain.RoleResponder, "PUT", path, over, 200, nil)
		still(false)
		c.request(t, domain.RoleResponder, "POST", "/components/"+component.ID+"/experience/accept", line, 200, nil)
	})
}
