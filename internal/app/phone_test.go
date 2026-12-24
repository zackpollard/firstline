package app

import (
	"net/http"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

// It wakes somebody, so it's theirs to ask for, or an admin's.
func TestWhoMayAskForANightTest(t *testing.T) {
	servers(t, func(s *server) {
		body := map[string]any{"kind": "ntfy", "name": "Phone", "config": map[string]string{"topic": "pages"}}
		grace, hers := s.person("grace@example.com", domain.RoleViewer)
		_, other := s.person("tom@example.com", domain.RoleResponder)
		var ch domain.Channel
		s.call("POST", "/api/v1/users/"+grace.ID+"/channels", body, &ch)
		path := "/api/v1/channels/" + ch.ID + "/night-test"

		admin := s.cookie
		s.cookie = other
		for _, method := range []string{"POST", "DELETE"} {
			if w := s.call(method, path, nil, nil); w.Code != http.StatusForbidden {
				s.t.Errorf("%s by somebody else: %d", method, w.Code)
			}
		}
		for _, cookie := range []string{hers, admin} {
			s.cookie = cookie
			before := s.app.clock.Now()
			var planned domain.Channel
			s.call("POST", path, nil, &planned)
			if in := planned.NightTestAt.Sub(before); in < 2*time.Hour-time.Second || in > 2*time.Hour+time.Minute {
				s.t.Error("it comes in", in)
			}
			if w := s.call("DELETE", path, nil, nil); w.Code != http.StatusNoContent && w.Code != http.StatusOK {
				s.t.Error(w.Code, w.Body)
			}
			var list []domain.Channel
			s.call("GET", "/api/v1/users/"+grace.ID+"/channels", nil, &list)
			if len(list) != 1 || list[0].NightTestAt != nil {
				s.t.Errorf("%+v", list)
			}
		}
	})
}

// The console counts down to this. Using the session puts its end off, but only until then.
func TestMeSaysWhenTheSignInEnds(t *testing.T) {
	servers(t, func(s *server) {
		began := s.app.clock.Now().AddDate(0, 0, -85)
		s.cookie = id.Token("")
		must(s.t, s.app.store.InsertSession(s.t.Context(), domain.Session{
			ID: id.New("ses"), UserID: s.admin.ID, TokenHash: id.Hash(s.cookie), CreatedAt: began, LastSeenAt: began, ExpiresAt: s.app.clock.Now().Add(time.Hour),
		}))
		var me struct{ SignInEnds time.Time }
		s.call("GET", "/api/v1/me", nil, &me)
		if !me.SignInEnds.Equal(began.Add(domain.SessionMax).Truncate(time.Millisecond)) {
			s.t.Error(me.SignInEnds)
		}
	})
}
