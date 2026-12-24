package api

import (
	"context"
	"reflect"
	"testing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// bots keeps what it was asked, and by whom.
type bots struct {
	ChannelService
	user  string
	asked core.ChatSetup
}

func (b *bots) LinkChat(_ context.Context, user string, in core.ChatSetup) (core.ChatLink, error) {
	b.user, b.asked = user, in
	return core.ChatLink{URL: "https://example.com/bot", Text: "say this", Code: "once"}, nil
}
func (b *bots) LinkedChat(_ context.Context, user, code string) (string, error) {
	b.user = user
	return "account of " + code, nil
}
func (b *bots) ChatRooms(_ context.Context, user string, in core.ChatSetup) (core.ChatRooms, error) {
	b.user, b.asked = user, in
	return core.ChatRooms{Rooms: []core.ChatRoom{{ID: "1", Name: "On call"}}, Add: "https://example.com/add"}, nil
}

// What somebody entered so far, or their channel, reaches the bot as it is, and always as theirs.
func TestSettingUpAChat(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		c, b := newConsole(db, clk), &bots{}
		c.Channels = b
		for body, want := range map[string]core.ChatSetup{
			`{"kind":"example","config":{"key":"a","other":"b"}}`: {Kind: "example", Config: map[string]string{"key": "a", "other": "b"}},
			`{"kind":"example","channelId":"chn_1"}`:              {Kind: "example", ChannelID: "chn_1"},
		} {
			var link ChatLinkResult
			c.request(t, domain.RoleViewer, "POST", "/channels/link", body, 200, &link)
			if link != (ChatLinkResult{Link: "https://example.com/bot", Text: "say this", Code: "once"}) || b.user != "ada" || !reflect.DeepEqual(b.asked, want) {
				t.Errorf("%s: %+v, for %s with %+v", body, link, b.user, b.asked)
			}
			b.asked, b.user = core.ChatSetup{}, ""
			var found core.ChatRooms
			c.request(t, domain.RoleViewer, "POST", "/channels/rooms", body, 200, &found)
			if len(found.Rooms) != 1 || found.Add != "https://example.com/add" || b.user != "ada" || !reflect.DeepEqual(b.asked, want) {
				t.Errorf("%s: %+v, for %s with %+v", body, found, b.user, b.asked)
			}
		}
		var used ChatLinkResult
		c.request(t, domain.RoleViewer, "POST", "/channels/link", `{"kind":"example","code":"once"}`, 200, &used)
		if used.Account != "account of once" || b.user != "ada" {
			t.Errorf("%+v, for %s", used, b.user)
		}
		for _, path := range []string{"/channels/link", "/channels/rooms"} {
			c.request(t, "", "POST", path, `{"kind":"example"}`, 401, nil)
		}
	})
}
