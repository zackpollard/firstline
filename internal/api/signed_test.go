package api

import (
	"encoding/json"
	"testing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// An admin's channel can send to any address that Firstline reaches, whatever the field with it is called.
func TestWhichChannelsAreAnAdminsAddress(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, _ *clock.Fake) {
		a := &API{Deps: Deps{Store: db}}
		admin, viewer := domain.User{Name: "Ada", Email: "ada@example.com", Role: domain.RoleAdmin}, domain.User{Name: "Vic", Email: "vic@example.com", Role: domain.RoleViewer}
		for _, u := range []*domain.User{&admin, &viewer} {
			if err := db.PutUser(t.Context(), u); err != nil {
				t.Fatal(err)
			}
		}
		for _, tc := range []struct {
			kind, config string
			want         bool
		}{
			{"webhook", `{"url":"https://10.0.0.1/stop"}`, true},
			{"slack", `{"url":"http://10.0.0.1/stop"}`, true},
			{"discord", `{"url":"HTTPS://10.0.0.1/stop"}`, true},
			{"discord", `{"url":"https:\u002f\u002f10.0.0.1/stop"}`, true},
			{"slack", `{"url":"\u0068ttp://10.0.0.1/stop"}`, true},
			{"slack", `{"appToken":"xapp-1","botToken":"xoxb-1","channel":"C0123456789"}`, false},
			{"telegram", `{"botToken":"1:a","chatId":"5"}`, false},
			{"slack", ``, false},
		} {
			for _, u := range []domain.User{admin, viewer} {
				got, err := a.adminsAddress(t.Context(), u.ID, channelBody{Kind: domain.ChannelKind(tc.kind), Config: json.RawMessage(tc.config)})
				if err != nil || got != (tc.want && u.Role == domain.RoleAdmin) {
					t.Errorf("%s %s for a %s: %v %v", tc.kind, tc.config, u.Role, got, err)
				}
			}
		}
	})
}
