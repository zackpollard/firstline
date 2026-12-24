package chat_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/chat/chattest"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

// What somebody has entered is enough to find their chat and to link their account. Their stored
// channel does as well, and nobody else's.
func TestSettingUpAChat(t *testing.T) {
	listening(t, func(t *testing.T, w *chattest.World, _ *tap) {
		ch := w.Channel(bot, w.Link(bot))
		all := w.Pager.Channels()
		other := domain.User{Name: "Kim", Email: "kim@example.invalid", Role: domain.RoleAdmin}
		if err := w.DB.PutUser(t.Context(), &other); err != nil {
			t.Fatal(err)
		}
		stored := core.ChatSetup{Kind: string(ch.Kind), ChannelID: ch.ID}
		for name, setup := range map[string]core.ChatSetup{
			"entered": {Kind: string(ch.Kind), Config: map[string]string{"key": bot["key"]}},
			"stored":  stored,
		} {
			found, err := all.ChatRooms(t.Context(), w.User.ID, setup)
			if err != nil || !slices.Equal(found.Rooms, []core.ChatRoom{{ID: "hall", Name: "Hall"}, {ID: "attic", Name: "Attic"}}) || found.Add == "" {
				t.Errorf("%s: %+v, %v", name, found, err)
			}
			link, err := all.LinkChat(t.Context(), w.User.ID, setup)
			if err != nil || link.Text != link.Code || link.URL == "" {
				t.Errorf("%s: %+v, %v", name, link, err)
			}
		}
		if _, err := all.ChatRooms(t.Context(), other.ID, stored); !errors.Is(err, domain.ErrForbidden) {
			t.Error("somebody else used the bot:", err)
		}
		if _, err := all.LinkChat(t.Context(), other.ID, stored); !errors.Is(err, domain.ErrForbidden) {
			t.Error("somebody else used the bot:", err)
		}
		for name, setup := range map[string]core.ChatSetup{
			"no bot":      {Kind: string(ch.Kind)},
			"no kind":     {Kind: "nothing"},
			"not a chat":  {Kind: "webhook", Config: map[string]string{"url": "https://example.com"}},
			"another way": {Kind: string(ch.Kind), Config: map[string]string{"speaker": "https://intercom.invalid/speak/1"}},
		} {
			if _, err := all.ChatRooms(t.Context(), w.User.ID, setup); err == nil {
				t.Error("it found chats with", name)
			}
		}
		w.App.Fail(401)
		if _, err := all.ChatRooms(t.Context(), w.User.ID, stored); err == nil || !strings.Contains(err.Error(), "Check its token") {
			t.Error("with a refused key it says", err)
		}
	})
}

// An app that knows what's wrong says so while somebody still has the form open.
func TestABotThatNeedsSomething(t *testing.T) {
	listening(t, func(t *testing.T, w *chattest.World, watch *tap) {
		ch := w.Channel(bot, w.Link(bot))
		watch.say(channels.ChatProblem("Turn on what it needs."))
		setup := core.ChatSetup{Kind: string(ch.Kind), ChannelID: ch.ID}
		if _, err := w.Pager.Channels().LinkChat(t.Context(), w.User.ID, setup); err == nil || !strings.Contains(err.Error(), "Turn on what it needs.") {
			t.Error("it says", err)
		}
	})
}

// The switches of a channel that only sends pages would do nothing, so it has none.
func TestTheSwitchesBelongToTheBot(t *testing.T) {
	listening(t, func(t *testing.T, w *chattest.World, _ *tap) {
		w.Channel(bot, w.Link(bot))
		speaker := w.Channel(map[string]string{"speaker": "https://intercom.invalid/speak/1"}, "")
		list, err := w.Pager.Channels().ForUser(t.Context(), w.User.ID)
		if err != nil || len(list) != 2 {
			t.Fatal(list, err)
		}
		for _, ch := range list {
			if (ch.ChatOptions == nil) != (ch.ID == speaker.ID) || ch.Unlinked || ch.LastError != "" {
				t.Errorf("%+v", ch)
			}
		}
		by := domain.UserActor(w.User.ID)
		if _, err := w.Pager.Channels().Update(t.Context(), by, speaker, []byte(`{"approve":"true"}`)); err == nil {
			t.Error("a speaker can approve")
		}
		stored, err := w.DB.Channel(t.Context(), speaker.ID)
		if err != nil || stored.ConfigEnc != speaker.ConfigEnc && speaker.ConfigEnc != "" {
			t.Error("its settings changed", err)
		}
	})
}
