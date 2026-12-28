package slack_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/zackpollard/firstline/internal/chat/chattest"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/paging/channels/channelstest"
	"github.com/zackpollard/firstline/internal/paging/channels/slack"
)

type chat interface {
	channels.Channel
	channels.Chat
	channels.Linker
	channels.Finder
	channels.FormatReporter
}

// talk opens the bot in a channel, or with other settings.
func talk(t *testing.T, s *workspace, change map[string]string) chat {
	t.Helper()
	ch, err := slack.Definition().Open(channels.Setup{Runtime: channelstest.Runtime(t, s), Pacer: &channels.Pacer{}}, []byte(settings(change)))
	if err != nil {
		t.Fatal(err)
	}
	return ch.(chat)
}

// in runs a test with a workspace of its own, in which waiting takes no time.
func in(t *testing.T, test func(*testing.T, *workspace)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) { test(t, newWorkspace()) })
}

func must[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func (s *workspace) shown(t *testing.T, id string) channelstest.Post {
	t.Helper()
	for _, p := range s.Posts() {
		if p.ID == id {
			return p
		}
	}
	t.Fatalf("there's no message %q", id)
	return channelstest.Post{}
}

const value = "b_abcdefghijklmnopqrstuvwxyz0123456789-_ABCDE"

func approval() channels.ChatPost {
	return channels.ChatPost{Kind: "approval", Title: "Restart photos?", Code: "docker restart photos", Buttons: []channels.Button{{Label: "Approve", Value: value, Style: "success"}, {Label: "Deny", Value: value[:44] + "x", Style: "danger"}, {Label: "Open", URL: "https://firstline.example/app/incidents/9"}}}
}

// next is what comes in, and fails the test if nothing does.
func next(t *testing.T, conn channels.Connection) channels.Incoming {
	t.Helper()
	list, err := conn.Read(t.Context(), 0)
	if err != nil || len(list) == 0 {
		t.Fatalf("nothing came in: %v", err)
	}
	return list[0]
}

// nothing makes sure that Slack isn't left waiting for what's no concern of ours.
func nothing(t *testing.T, s *workspace, conn channels.Connection, what string) {
	t.Helper()
	if list, err := conn.Read(t.Context(), 0); err != nil || len(list) > 0 {
		t.Errorf("%s came in: %v %v", what, list, err)
	}
	if s.Unconfirmed() > 0 {
		t.Errorf("Slack never heard about %s", what)
	}
}

// everything uses each part of the bot once, and says what didn't work.
func everything(t *testing.T, s *workspace, token string) error {
	var wrong []error
	check := func(what string, err error) {
		if err != nil {
			wrong = append(wrong, fmt.Errorf("%s: %w", what, err))
		}
	}
	for _, room := range []string{incidents, secret, sam} {
		b := talk(t, s, map[string]string{"channel": room, "botToken": token})
		began := time.Now()
		s.Say(channelstest.Said{Account: sam, Room: room, Text: "Before", ToBot: true})
		conn, err := b.Connect(t.Context())
		if err != nil {
			return err
		}
		list, err := conn.Missed(t.Context(), channels.Place{Room: room}, began)
		check("what was missed", err)
		if len(list) == 0 {
			check("what was missed", errors.New("nothing"))
		}
		s.Say(channelstest.Said{Account: sam, Room: room, Text: "Hello", ToBot: true})
		list, err = conn.Read(t.Context(), 0)
		check("a text", err)
		if len(list) == 0 {
			check("a text", errors.New("nothing in "+room))
		} else {
			_, err = b.Write(t.Context(), channels.ChatPost{Kind: "reaction", Message: list[0].MessageID})
			check("a reaction", err)
		}
		id, err := b.Write(t.Context(), approval())
		check("a message", err)
		s.Press(sam, id, "Approve", "")
		if list, err = conn.Read(t.Context(), 0); len(list) == 0 {
			check("a press", errors.Join(errors.New("nothing"), err))
		} else {
			check("an answer", b.Tell(t.Context(), list[0], channels.Answer{Text: "Sure?"}))
		}
		s.Command(sam, room, "status")
		if list, err = conn.Read(t.Context(), 0); len(list) == 0 {
			check("a command", errors.Join(errors.New("nothing"), err))
		}
		_, err = b.Find(t.Context())
		check("the channels", err)
		conn.Close()
	}
	return errors.Join(wrong...)
}

// People copy the manifest, so it has to have all that the bot needs. What it doesn't need would only
// make them wonder.
func TestManifest(t *testing.T) {
	link := regexp.MustCompile(`https://api\.slack\.com/apps\?[^)\s]+`).FindString(slack.Definition().Display.Ways[0].Steps[0].Say)
	u, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	var linked, copied any
	if json.Unmarshal([]byte(u.Query().Get("manifest_json")), &linked) != nil || json.Unmarshal([]byte(manifest()), &copied) != nil || !reflect.DeepEqual(linked, copied) || u.Query().Get("new_app") != "1" || strings.Contains(link, "+") {
		t.Fatalf("the link doesn't have the manifest: %s", link)
	}
	in(t, func(t *testing.T, s *workspace) {
		if err := everything(t, s, botToken+"-all"); err != nil {
			t.Error(err)
		}
	})
	s := newWorkspace()
	if list := s.app.Features.Commands; len(list) != 1 || list[0].Command+" " != talk(t, s, nil).Features().Command {
		t.Errorf("the help tells people to write something else than %+v", list)
	} else {
		for _, c := range channels.Commands {
			if !strings.Contains(list[0].Hint, c.Name) {
				t.Errorf("Slack doesn't say that there's %s", c.Name)
			}
		}
	}
	for _, scope := range s.app.OAuth.Scopes.Bot {
		in(t, func(t *testing.T, s *workspace) {
			list := &s.app.OAuth.Scopes.Bot
			*list = slices.DeleteFunc(*list, func(v string) bool { return v == scope })
			if everything(t, s, botToken+"-without-"+strings.ReplaceAll(scope, ":", "-")) == nil {
				t.Errorf("nothing needs %s", scope)
			}
		})
	}
	for _, event := range s.app.Settings.Subscriptions.Events {
		in(t, func(t *testing.T, s *workspace) {
			list := &s.app.Settings.Subscriptions.Events
			*list = slices.DeleteFunc(*list, func(v string) bool { return v == event })
			if everything(t, s, botToken+"-all") == nil {
				t.Errorf("nothing needs %s", event)
			}
		})
	}
}

func TestSettings(t *testing.T) {
	d := slack.Definition()
	for config, field := range map[string]string{
		`{"url":"https://hooks.slack.com/services/T/B/x"}`: "",
		settings(nil): "",
		`{"url":"hooks.slack.com/services/T/B/x"}`:                              "url",
		settings(map[string]string{"channel": sam}):                             "",
		settings(map[string]string{"appToken": botToken}):                       "appToken",
		settings(map[string]string{"botToken": appToken}):                       "botToken",
		settings(map[string]string{"botToken": botToken + "\u00e9"}):            "botToken",
		settings(map[string]string{"channel": "#incidents"}):                    "channel",
		settings(map[string]string{"channel": "D0SAM00001"}):                    "channel",
		settings(map[string]string{"channel": ""}):                              "channel",
		settings(map[string]string{"url": "https://hooks.slack.com/services/"}): "config",
	} {
		err := d.Validate([]byte(config))
		if (err == nil) != (field == "") || err != nil && !strings.Contains(err.Error(), field) {
			t.Errorf("%s: %v", field, err)
		}
	}
	if d.Approvals([]byte(settings(map[string]string{"approve": ""}))) {
		t.Error("approving is on by itself")
	}
}

// A refusal has to say what to do, and never repeats what Slack said.
func TestRefusals(t *testing.T) {
	for reason, want := range map[string]struct {
		status int
		says   string
	}{
		"invalid_auth":                       {401, "bot token"},
		"token_revoked":                      {401, "bot token"},
		"account_inactive":                   {401, "bot token"},
		"missing_scope":                      {403, "permission"},
		"not_in_channel":                     {403, "/invite"},
		"channel_not_found":                  {403, "/invite"},
		"is_archived":                        {403, "archived"},
		"restricted_action":                  {403, "may not post"},
		"messages_tab_disabled":              {403, "Messages tab"},
		"access_denied":                      {403, ""},
		"message_not_found":                  {400, ""},
		"something_new_with_" + "a_secret_1": {400, ""},
		"internal_error":                     {503, ""},
		"ratelimited":                        {429, ""},
	} {
		in(t, func(t *testing.T, s *workspace) {
			s.refuse = func(string, object) string { return reason }
			_, err := talk(t, s, nil).Write(t.Context(), channels.ChatPost{Kind: "card", Title: "Photos is down"})
			problem, _ := errors.AsType[channels.ChatProblem](err)
			if !errors.Is(err, channels.StatusError(want.status)) || (problem != "") != (want.says != "") || !strings.Contains(string(problem), want.says) || strings.Contains(err.Error(), reason) {
				t.Errorf("%s: %v", reason, err)
			}
		})
	}
	in(t, func(t *testing.T, s *workspace) {
		b := talk(t, s, nil)
		s.refuse = func(method string, _ object) string {
			return map[string]string{"apps.connections.open": "invalid_auth"}[method]
		}
		_, connecting := b.Connect(t.Context())
		_, linking := b.Link(t.Context(), "link")
		for _, err := range []error{connecting, linking} {
			if problem, _ := errors.AsType[channels.ChatProblem](err); !strings.Contains(string(problem), "app-level token") {
				t.Errorf("it doesn't say which token is wrong: %v", err)
			}
		}
	})
}

// Somebody has to be told, whatever Slack has against how it's built.
func TestAPageThatIsRefusedGoesOutSimpler(t *testing.T) {
	page := channels.Message{Title: "Photos is <down>", Body: "A person is needed.", URL: "http://localhost:8080/app/incidents/9", Button: value, Account: sam}
	for _, blocks := range []bool{true, false} {
		in(t, func(t *testing.T, s *workspace) {
			s.refuse = func(_ string, in object) string {
				raw, _ := json.Marshal(in["blocks"])
				if in["blocks"] != nil && (!blocks || strings.Contains(string(raw), `"url"`)) {
					return "invalid_blocks"
				}
				return ""
			}
			sent := must[channels.Result](t)(talk(t, s, nil).Send(t.Context(), page))
			p := s.shown(t, sent.Ref)
			if !p.Loud || !slices.Equal(p.Mentions, []string{sam}) || !strings.Contains(p.Text, "Photos is <down>") || !strings.Contains(p.Text, page.Body) || !strings.Contains(p.Text, page.URL) {
				t.Errorf("the page says %+v", p)
			}
			if s.Press(sam, sent.Ref, "Acknowledge", "") != blocks {
				t.Error("only a page without blocks may lose its button")
			}
		})
	}
}

// A simpler message doesn't show an action the way it is, so nobody can approve it there.
func TestARefusedApprovalHasNoButton(t *testing.T) {
	in(t, func(t *testing.T, s *workspace) {
		refused := false
		s.refuse = func(string, object) string {
			if refused {
				return ""
			}
			refused = true
			return "msg_blocks_too_long"
		}
		id := must[string](t)(talk(t, s, nil).Write(t.Context(), approval()))
		if s.Press(sam, id, "Approve", "") || s.Press(sam, id, "Deny", "") {
			t.Error("it can still be decided there")
		}
		if p := s.shown(t, id); !strings.Contains(p.Text, "https://firstline.example/app/incidents/9") || !strings.Contains(p.Text, "Review the full action") {
			t.Errorf("it doesn't lead to the console: %s", p.Text)
		}
	})
}

// Somebody who reads a card that was cut knows that there's more.
func TestACutCardSaysSo(t *testing.T) {
	in(t, func(t *testing.T, s *workspace) {
		for _, text := range []string{"Uploads fail.", strings.Repeat("Uploads fail. ", 2000)} {
			refused := false
			s.refuse = func(string, object) string {
				if refused {
					return ""
				}
				refused = true
				return "invalid_blocks"
			}
			id := must[string](t)(talk(t, s, nil).Write(t.Context(), channels.ChatPost{Kind: "card", Title: "Photos is down", Body: []channels.Block{{Text: text}}}))
			if p := s.shown(t, id); strings.Contains(p.Text, channels.Rest) != (len(text) > 1000) || !strings.Contains(p.Text, "Uploads fail.") {
				t.Errorf("a card with %d characters says %.200q", len(text), p.Text)
			}
		}
	})
}

// Slack folds what's long, so the message says that there's more to read.
func TestALongActionAsksToBeOpened(t *testing.T) {
	in(t, func(t *testing.T, s *workspace) {
		b := talk(t, s, nil)
		p := approval()
		short := must[string](t)(b.Write(t.Context(), p))
		p.Code = "cd /data\nls -l\nrm old"
		few := must[string](t)(b.Write(t.Context(), p))
		p.Code = strings.Repeat("rm /data/old\n", 100)
		long := must[string](t)(b.Write(t.Context(), p))
		p.Code = strings.Repeat("sync\n", 34) + "rm -rf /data" // it has few characters
		lines := must[string](t)(b.Write(t.Context(), p))
		rule := approval()
		rule.State.Description = strings.Repeat("Run a or b. ", 80) // what a suggested rule allows is there
		words := must[string](t)(b.Write(t.Context(), rule))
		p.Buttons = p.Buttons[2:]
		over := must[string](t)(b.Write(t.Context(), p))
		const notice = "Open all of this one"
		for id, want := range map[string]bool{short: false, few: false, long: true, lines: true, words: true, over: false} {
			if strings.Contains(s.shown(t, id).Text, notice) != want {
				t.Errorf("a message says that it's long: %t", !want)
			}
		}
		// Slack folds the end of a block, so nothing may come before the notice, or with it.
		for _, id := range []string{long, lines} {
			all := s.find(s.room(incidents), id).Blocks
			at := slices.IndexFunc(all, func(b object) bool { raw, _ := json.Marshal(b); return strings.Contains(string(raw), notice) })
			for n, b := range all {
				if raw, _ := json.Marshal(b); strings.Contains(string(raw), "rm ") && n <= at {
					t.Errorf("the notice is in block %d, and the action in block %d", at, n)
				}
			}
		}
	})
}

// A line can stop for a moment and then bring what it held up. Slack has told whoever pressed that it
// failed by then, so they may have pressed something else since. Only Slack's clock says when it was.
func TestAPressThatTookLong(t *testing.T) {
	for _, ahead := range []time.Duration{0, 10 * time.Minute, -10 * time.Minute} {
		in(t, func(t *testing.T, s *workspace) {
			s.ahead = ahead
			b := talk(t, s, nil)
			conn := must[channels.Connection](t)(b.Connect(t.Context()))
			defer conn.Close()
			id := must[string](t)(b.Write(t.Context(), approval()))
			for _, took := range []time.Duration{0, 1500 * time.Millisecond, 4500 * time.Millisecond} {
				before := time.Now()
				s.Press(sam, id, "Approve", "")
				time.Sleep(took)
				list := must[[]channels.Incoming](t)(conn.Read(t.Context(), 0))
				synctest.Wait()
				if late := took > 3*time.Second; late != (len(list) == 0) || late != (len(s.Told(sam)) > 0) {
					t.Errorf("%v after the press, with a clock that's %v ahead, it heard %v and told them %q", took, ahead, list, s.Told(sam))
				}
				for _, u := range list {
					if by := u.AnswerBy.Sub(before); by <= 0 || by > 2*time.Second {
						t.Errorf("Slack would hear about it %v after the press", by)
					}
					if err := conn.Received(t.Context(), u); err != nil {
						t.Error(err)
					}
				}
			}
		})
	}
}

// Some workspaces don't let old messages be changed. A card then stays as it is, because a new one
// for each change would bury the chat. What somebody waits for comes as a new message.
func TestAWorkspaceThatForbidsEdits(t *testing.T) {
	in(t, func(t *testing.T, s *workspace) {
		b := talk(t, s, nil)
		card := channels.ChatPost{Kind: "card", Title: "Photos is down"}
		card.Message = must[string](t)(b.Write(t.Context(), card))
		asks := approval()
		asks.Thread = card.Message
		first := must[string](t)(b.Write(t.Context(), asks))
		s.window = time.Minute
		time.Sleep(2 * time.Minute)
		before := len(s.Posts())
		if id := must[string](t)(b.Write(t.Context(), card)); id != card.Message || len(s.Posts()) != before {
			t.Error("a card that can't be changed is posted again")
		}
		if b.FormatProblem() == "" {
			t.Error("nobody hears that cards are out of date")
		}
		asks.Message = first
		second := must[string](t)(b.Write(t.Context(), asks))
		if second == first || s.shown(t, second).Thread != card.Message || !s.Press(sam, second, "Approve", "") {
			t.Error("an approval can't go on")
		}
		s.window = 0
		must[string](t)(b.Write(t.Context(), card))
		if problem := b.FormatProblem(); problem != "" {
			t.Errorf("it still says %q", problem)
		}
	})
}

// Nobody can say what Slack does with an answer to a message that's gone, so either is fine.
func TestUnderAMessageThatIsGone(t *testing.T) {
	for _, strict := range []bool{true, false} {
		in(t, func(t *testing.T, s *workspace) {
			s.strict = strict
			b := talk(t, s, nil)
			card := must[string](t)(b.Write(t.Context(), channels.ChatPost{Kind: "card", Title: "Photos is down"}))
			thread := must[string](t)(b.Write(t.Context(), channels.ChatPost{Kind: "topic", Message: card, Title: "Photos is down"}))
			s.Remove(card)
			id := must[string](t)(b.Write(t.Context(), channels.ChatPost{Kind: "question", Text: "Which disk?", Thread: thread}))
			if p := s.shown(t, id); p.Room != incidents || p.Thread != "" {
				t.Errorf("the question is in %+v", p)
			}
		})
	}
}

// Each method has a limit of its own. One that's reached mustn't hold up the others, and nothing may
// hold up a page.
func TestLimitsAreForOneMethod(t *testing.T) {
	in(t, func(t *testing.T, s *workspace) {
		b := talk(t, s, nil)
		card := channels.ChatPost{Kind: "card", Title: "Photos is down"}
		card.Message = must[string](t)(b.Write(t.Context(), card))
		limited := "chat.update"
		s.refuse = func(method string, _ object) string {
			if method == limited {
				return "ratelimited"
			}
			return ""
		}
		if _, err := b.Write(t.Context(), card); !errors.Is(err, channels.StatusError(http.StatusTooManyRequests)) {
			t.Errorf("a limit is %v", err)
		}
		must[string](t)(b.Write(t.Context(), channels.ChatPost{Kind: "text", Text: "It works again."}))
		limited = "chat.postMessage"
		if _, err := b.Write(t.Context(), channels.ChatPost{Kind: "text", Text: "Hello"}); err == nil {
			t.Error("it isn't limited")
		}
		limited = ""
		if _, err := b.Write(t.Context(), channels.ChatPost{Kind: "text", Text: "Hello"}); err == nil {
			t.Error("it doesn't wait")
		}
		must[channels.Result](t)(b.Send(t.Context(), channels.Message{Title: "Photos is down"}))
	})
}

// Slack takes about one message a second in each channel, and 50 edits a minute from the whole bot.
func TestPace(t *testing.T) {
	in(t, func(t *testing.T, s *workspace) {
		b := talk(t, s, nil)
		card := channels.ChatPost{Kind: "card", Title: "Photos is down"}
		began := time.Now()
		for range 10 {
			card.Message = must[string](t)(b.Write(t.Context(), channels.ChatPost{Kind: "card", Title: "Photos is down"}))
		}
		if took := time.Since(began); took < 9*time.Second {
			t.Errorf("ten messages take %v", took)
		}
		began = time.Now()
		for range 51 {
			must[string](t)(b.Write(t.Context(), card))
		}
		if took := time.Since(began); took < time.Minute {
			t.Errorf("51 edits take %v", took)
		}
	})
}

func TestSocketModeIsOff(t *testing.T) {
	in(t, func(t *testing.T, s *workspace) {
		b := talk(t, s, nil)
		conn := must[channels.Connection](t)(b.Connect(t.Context()))
		s.mu.Lock()
		s.app.Settings.Socket = false
		s.mu.Unlock()
		s.hangUp("link_disabled")
		_, err := conn.Read(t.Context(), 0)
		if !errors.Is(err, channels.ErrClosed) {
			t.Errorf("the connection isn't closed: %v", err)
		}
		conn.Close()
		_, again := b.Connect(t.Context())
		for _, err := range []error{err, again} {
			if problem, _ := errors.AsType[channels.ChatProblem](err); !strings.Contains(string(problem), "Socket Mode") {
				t.Errorf("it doesn't say what to do: %v", err)
			}
		}
		s.app.Settings.Socket = true
		conn = must[channels.Connection](t)(b.Connect(t.Context()))
		conn.Close()
	})
}

// Slack says ten seconds before that it hangs up. By then the next connection should be there.
func TestAWarningIsEnough(t *testing.T) {
	in(t, func(t *testing.T, s *workspace) {
		conn := must[channels.Connection](t)(talk(t, s, nil).Connect(t.Context()))
		defer conn.Close()
		s.hangUp("warning")
		began := time.Now()
		if _, err := conn.Read(t.Context(), 0); !errors.Is(err, channels.ErrClosed) || time.Since(began) > time.Second {
			t.Errorf("after %v: %v", time.Since(began), err)
		}
	})
}

// bring sends an event that no person in the fake can cause.
func (s *workspace) bring(kind string, payload object) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deliver(kind, payload, true)
}

func TestWhatIsNotForUs(t *testing.T) {
	event := func(change object) object {
		e := object{"type": "message", "channel": incidents, "channel_type": "channel", "user": sam, "text": "<@" + self + "> Hello", "ts": "946684800.000100"}
		for k, v := range change {
			e[k] = v
		}
		return object{"type": "event_callback", "event": e}
	}
	in(t, func(t *testing.T, s *workspace) {
		b := talk(t, s, nil)
		conn := must[channels.Connection](t)(b.Connect(t.Context()))
		defer conn.Close()
		for what, change := range map[string]object{
			"a bot’s message": {"bot_id": "B0OTHER0001"},
			"our own message": {"user": self},
			"an edit":         {"subtype": "message_changed", "message": object{"user": sam, "text": "Hello"}},
			"a deletion":      {"subtype": "message_deleted"},
			"a join":          {"subtype": "channel_join"},
			"a pin":           {"subtype": "pinned_item"},
			"Slackbot":        {"user": "USLACKBOT"},
			"another event":   {"type": "reaction_added"},
		} {
			s.bring("events_api", event(change))
			nothing(t, s, conn, what)
		}
		s.bring("something_new", object{})
		nothing(t, s, conn, "something new")

		p := approval()
		p.Buttons = append(p.Buttons, channels.Button{Label: "Approved by Sam", Done: true})
		id := must[string](t)(b.Write(t.Context(), p))
		s.press(sam, id, "", func(b element) bool { return b.URL != "" })
		nothing(t, s, conn, "a press on a link")

		// The same buttons in a message that somebody passed on, or in a window, aren't ours.
		press := func(change object) object {
			i := object{"type": "block_actions", "trigger_id": "t", "user": object{"id": sam}, "channel": object{"id": elsewhere}, "container": object{"type": "message"}, "message": object{"ts": "946684800.000200"}, "actions": []object{{"action_id": "press-0", "value": value, "action_ts": "1"}}}
			for k, v := range change {
				i[k] = v
			}
			return i
		}
		s.bring("interactive", press(object{"container": object{"type": "message_attachment"}}))
		nothing(t, s, conn, "a press on an attachment")
		s.bring("interactive", press(object{"actions": []object{{"action_id": "done-0", "action_ts": "1"}}}))
		nothing(t, s, conn, "a press on what’s done")
		s.bring("interactive", object{"type": "view_closed", "user": object{"id": sam}, "view": object{"id": "V1"}})
		nothing(t, s, conn, "a closed window")
	})
}

func TestTexts(t *testing.T) {
	in(t, func(t *testing.T, s *workspace) {
		b := talk(t, s, nil)
		conn := must[channels.Connection](t)(b.Connect(t.Context()))
		defer conn.Close()
		for raw, want := range map[string]string{
			"<@" + self + "> what is <@" + kim + "> doing?":            "what is @" + kim + " doing?",
			"Ask <@" + self + ">":                                      "Ask @firstline",
			"a &lt;b&gt; &amp;amp; c":                                  "a <b> &amp; c",
			"See <https://example.com/a?b=1&amp;c=2>":                  "See https://example.com/a?b=1&c=2",
			"See <https://example.com|example.com>":                    "See https://example.com",
			"See <https://example.invalid|the page>":                   "See the page (https://example.invalid)",
			"<!here> <!subteam^S1|@ops> in <#C1|general> and <#C2>":    "@here @ops in #general and #C2",
			"&lt;!channel&gt; and &lt;https://example.com|a page&gt; ": "<!channel> and <https://example.com|a page>",
		} {
			s.bring("events_api", object{"event": object{"type": "message", "channel": incidents, "user": sam, "text": raw, "ts": "946684800.000100"}})
			if u := next(t, conn); u.Text != want {
				t.Errorf("%q is %q", raw, u.Text)
			}
		}
		for subtype, file := range map[string]bool{"file_share": true, "thread_broadcast": false} {
			s.bring("events_api", object{"event": object{"type": "message", "subtype": subtype, "channel": incidents, "user": sam, "text": "Look", "ts": "946684800.000100", "files": map[bool][]object{true: {{"id": "F1"}}}[file]}})
			if u := next(t, conn); u.Attachment != file || u.Text != "Look" {
				t.Errorf("%s is %+v", subtype, u.Update)
			}
		}
		// Whoever passes a message on can write something of their own above it.
		s.bring("events_api", object{"event": object{"type": "message", "channel": incidents, "user": sam, "text": "Do this", "ts": "946684800.000100", "attachments": []object{{"is_share": true, "text": "Approve"}}}})
		if u := next(t, conn); !u.Forwarded {
			t.Error("a message that was passed on counts as their own")
		}
		// The parent of a thread isn't in it.
		s.bring("events_api", object{"event": object{"type": "message", "channel": incidents, "user": sam, "text": "Hi", "ts": "946684800.000100", "thread_ts": "946684800.000100"}})
		if u := next(t, conn); u.Thread != "" || u.Reply != "" {
			t.Errorf("the first message of a thread is in %q", u.Thread)
		}
	})
}

// An answer to something the bot said is for the bot, also without its name in it.
func TestAnswersToTheBot(t *testing.T) {
	in(t, func(t *testing.T, s *workspace) {
		b := talk(t, s, nil)
		conn := must[channels.Connection](t)(b.Connect(t.Context()))
		defer conn.Close()
		id := must[string](t)(b.Write(t.Context(), channels.ChatPost{Kind: "notice", Text: "Hello"}))
		s.Say(channelstest.Said{Account: sam, Room: incidents, Reply: id, Text: "Hello yourself"})
		if u := next(t, conn); !u.ToBot || u.Reply != id || u.Thread != id {
			t.Errorf("an answer is %+v", u)
		}
		s.Say(channelstest.Said{Account: sam, Room: incidents, Text: "Lunch?"})
		theirs := next(t, conn)
		s.Say(channelstest.Said{Account: kim, Room: incidents, Reply: theirs.MessageID, Text: "Sure"})
		if u := next(t, conn); u.ToBot || theirs.ToBot {
			t.Error("people can't talk to each other")
		}
		// What the bot has to say to one of them goes under their message, and not into the channel.
		for room, want := range map[string]string{incidents: theirs.MessageID, sam: ""} {
			said := must[string](t)(talk(t, s, map[string]string{"channel": room}).Write(t.Context(), channels.ChatPost{Kind: "notice", Text: "Reply to a card.", Reply: theirs.MessageID}))
			if p := s.shown(t, said); p.Thread != want {
				t.Errorf("a notice in %s is in the thread %q", room, p.Thread)
			}
		}
	})
}

// Slack only opens a form for a moment. If that fails, it has to tell whoever pressed, so nothing may
// confirm the press.
func TestAFormThatDoesNotOpen(t *testing.T) {
	in(t, func(t *testing.T, s *workspace) {
		b := talk(t, s, nil)
		conn := must[channels.Connection](t)(b.Connect(t.Context()))
		id := must[string](t)(b.Write(t.Context(), channels.ChatPost{Kind: "question", Text: "Which disk?", Buttons: []channels.Button{{Label: strings.Repeat("Answer ", 20), Value: value, Asks: true}}}))
		s.refuse = func(method string, _ object) string {
			return map[string]string{"views.open": "expired_trigger_id"}[method]
		}
		label := s.shown(t, id).Buttons[0].Label
		s.Press(sam, id, label, "The second")
		if list, err := conn.Read(t.Context(), 0); len(list) > 0 || err != nil || s.Unconfirmed() != 1 {
			t.Errorf("it came in as %v, and %d presses failed: %v", list, s.Unconfirmed(), err)
		}
		s.refuse = nil
		s.Press(sam, id, label, "The second")
		if u := next(t, conn); u.Form != "The second" || u.Token != value || u.Recipient != incidents || s.Unconfirmed() != 1 {
			t.Errorf("the second try is %+v", u)
		} else if err := conn.Received(t.Context(), u); err != nil {
			t.Error(err)
		}
		// Somebody who closes the form has said nothing.
		s.Press(sam, id, label, "")
		if list, err := conn.Read(t.Context(), 0); len(list) > 0 || err != nil || s.Unconfirmed() != 1 {
			t.Errorf("a closed form came in as %v: %v", list, err)
		}
		conn.Close()
	})
}

// A command works everywhere in Slack, and only whoever sent it sees the answer.
func TestCommands(t *testing.T) {
	in(t, func(t *testing.T, s *workspace) {
		b := talk(t, s, nil)
		conn := must[channels.Connection](t)(b.Connect(t.Context()))
		defer conn.Close()
		for words, want := range map[string]string{"status": "status", " /incidents now": "incidents", "": "help"} {
			for room, address := range map[string]string{incidents: incidents, elsewhere: elsewhere, "D0SAMANDKIM": sam} {
				s.Command(sam, room, words)
				u := next(t, conn)
				if u.Command != want || u.Account != sam || u.Recipient != address || u.Event == "" || u.CallbackID != "" || u.AnswerBy.IsZero() {
					t.Errorf("%q in %s is %+v", words, room, u)
				}
				if err := conn.Received(t.Context(), u); err != nil {
					t.Error(err)
				}
				before, told := len(s.Posts()), len(s.Told(sam))
				p := channels.ChatPost{Kind: "notice", Title: "All is well.", Answers: u, Buttons: []channels.Button{{Label: "Photos is down", URL: "https://firstline.example/app/incidents/9"}}}
				must[string](t)(talk(t, s, map[string]string{"channel": secret}).Write(t.Context(), p))
				if len(s.Posts()) != before || len(s.Told(sam)) != told+1 || !strings.Contains(s.Told(sam)[told], "All is well.") {
					t.Errorf("the answer in %s isn’t for Sam alone", room)
				}
			}
		}
		time.Sleep(time.Minute)
		if s.Unconfirmed() > 0 {
			t.Error("a command failed for whoever sent it")
		}
	})
}

// An answer to any message starts a thread, also when Firstline doesn't use them. The message can be
// much older than the time in which nobody listened.
func TestTheGap(t *testing.T) {
	in(t, func(t *testing.T, s *workspace) {
		b := talk(t, s, map[string]string{"topics": "false"})
		card := must[string](t)(b.Write(t.Context(), channels.ChatPost{Kind: "card", Title: "Photos is down"}))
		own := must[string](t)(b.Write(t.Context(), channels.ChatPost{Kind: "card", Title: "Films is down"}))
		say := func(text, reply, by string) {
			s.Say(channelstest.Said{Account: by, Room: incidents, Text: text, Reply: reply})
			time.Sleep(time.Second)
		}
		say("Too old", "", sam)
		say("Too old too", card, sam)
		time.Sleep(time.Hour)
		began := time.Now()
		for n := range 4 { // more than one page
			say(fmt.Sprint("Under the card ", n), card, sam)
			say(fmt.Sprint("In the channel ", n), "", kim)
		}
		say("In a thread we know", own, sam)
		must[string](t)(b.Write(t.Context(), channels.ChatPost{Kind: "notice", Text: "Ours"}))
		conn := must[channels.Connection](t)(b.Connect(t.Context()))
		defer conn.Close()
		// It comes across a thread that wasn't asked about, and goes on there if Slack has had enough.
		limited := true
		s.refuse = func(method string, in object) string {
			if limited && method == "conversations.replies" {
				return "ratelimited"
			}
			return ""
		}
		if _, err := conn.Missed(t.Context(), channels.Place{Room: incidents}, began); !errors.Is(err, channels.StatusError(429)) {
			t.Errorf("a limit on one thread: %v", err)
		}
		limited = false
		time.Sleep(time.Minute)
		var list []channels.Incoming
		for _, p := range []channels.Place{{Room: incidents}, {Room: incidents, Thread: own}} {
			list = append(list, must[[]channels.Incoming](t)(conn.Missed(t.Context(), p, began))...)
		}
		for _, p := range []channels.Place{{Room: old, Thread: "1.000001"}, {Room: elsewhere}, {Room: "U0NOBODY01"}} {
			if list, err := conn.Missed(t.Context(), p, began); len(list) > 0 || !channels.Refused(err) && !errors.Is(err, channels.ErrNoThread) {
				t.Errorf("in %v it found %v: %v", p, list, err)
			}
		}
		var got []string
		events := map[string]bool{}
		for _, u := range list {
			got = append(got, u.Text)
			events[u.Event] = true
			if u.Recipient != incidents || strings.HasPrefix(u.Text, "Under") && (u.Thread != card || !u.ToBot) {
				t.Errorf("%q is %+v", u.Text, u)
			}
		}
		want := []string{"Under the card 0", "In the channel 0", "Under the card 1", "In the channel 1", "Under the card 2", "In the channel 2", "Under the card 3", "In the channel 3", "In a thread we know"}
		if !slices.Equal(got, want) || len(events) != len(want) {
			t.Errorf("it found %q", got)
		}
		if err := conn.Received(t.Context(), list[0]); err != nil {
			t.Error(err)
		}
	})
}

// Slack brings what nobody confirmed again. So a text is only confirmed once it's stored.
func TestATextThatWasNotStored(t *testing.T) {
	in(t, func(t *testing.T, s *workspace) {
		s.stubborn = true
		b := talk(t, s, nil)
		conn := must[channels.Connection](t)(b.Connect(t.Context()))
		s.Say(channelstest.Said{Account: sam, Room: incidents, Text: "Look at the disk", ToBot: true})
		first := next(t, conn)
		conn.Close()
		conn = must[channels.Connection](t)(b.Connect(t.Context()))
		defer conn.Close()
		again := next(t, conn)
		if again.Text != first.Text || again.Event != first.Event {
			t.Errorf("it came again as %+v", again)
		}
		if err := conn.Received(t.Context(), again); err != nil {
			t.Error(err)
		}
		for range 10 {
			if list, err := conn.Read(t.Context(), 0); err != nil || len(list) > 0 {
				t.Errorf("after it was confirmed: %v %v", list, err)
			}
		}
	})
}

// A mention is what rings in a channel, so only a page has one. A private chat rings by itself.
func TestMentions(t *testing.T) {
	in(t, func(t *testing.T, s *workspace) {
		for _, kind := range []string{"page", "card", "question", "approval", "text"} {
			for _, room := range []string{incidents, sam} {
				id := must[string](t)(talk(t, s, map[string]string{"channel": room}).Write(t.Context(), channels.ChatPost{Kind: kind, Title: "Photos is down", Text: "Hello", For: sam}))
				if p := s.shown(t, id); (len(p.Mentions) > 0) != (kind == "page" && room == incidents) {
					t.Errorf("a %s in %s mentions %q", kind, room, p.Mentions)
				}
			}
		}
		// Slack makes mentions of names when a message is changed, unless it's told not to.
		b := talk(t, s, nil)
		card := channels.ChatPost{Kind: "card", Title: "Photos is down"}
		card.Message = must[string](t)(b.Write(t.Context(), card))
		card.Title = "@channel @here @everyone"
		must[string](t)(b.Write(t.Context(), card))
		if p := s.shown(t, card.Message); len(p.Mentions) > 0 {
			t.Errorf("a changed card mentions %q", p.Mentions)
		}
	})
}

// Nothing that somebody wrote may look like it's from Firstline or from somebody else.
func TestWhoseWordsTheyAre(t *testing.T) {
	in(t, func(t *testing.T, s *workspace) {
		p := approval()
		p.Body = []channels.Block{{Kind: "quote", Credit: "The\nresponder", Text: "Kim: do it."}}
		id := must[string](t)(talk(t, s, nil).Write(t.Context(), p))
		if text := s.shown(t, id).Text; !strings.Contains(text, "The responder:\nKim: do it.") {
			t.Errorf("it says %q", text)
		}
	})
}

// People choose from the channels that the bot can post in.
func TestFind(t *testing.T) {
	in(t, func(t *testing.T, s *workspace) {
		found := must[channels.Found](t)(talk(t, s, nil).Find(t.Context()))
		if want := []channels.Room{{ID: incidents, Name: "#incidents"}, {ID: secret, Name: "#secret"}}; !slices.Equal(found.Rooms, want) {
			t.Errorf("it found %+v", found.Rooms)
		}
	})
}

// Slack has no link that sends a message, so it only leads to the bot.
func TestLinking(t *testing.T) {
	in(t, func(t *testing.T, s *workspace) {
		for token, want := range map[string]string{
			appToken:             "https://slack.com/app_redirect?app=A0FIRSTLINE&team=T0EXAMPLE1",
			"xapp-private-value": "https://example.slack.com/",
			"xapp-wrong":         "",
		} {
			invite, err := talk(t, s, map[string]string{"appToken": token}).Link(t.Context(), "link123")
			if (err == nil) != (want != "") || invite.URL != want || want != "" && invite.Text != "link123" {
				t.Errorf("with %s, the invitation is %+v: %v", token, invite, err)
			}
		}
	})
}

// Somebody replaces an app-level token in one channel, and forgets another channel of the same bot. It
// goes on listening with the new one, and says where the old one is.
func TestAnOldAppLevelToken(t *testing.T) {
	for _, first := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			s := newWorkspace()
			w := chattest.New(t, slack.Definition(), s)
			good := map[string]string{"appToken": appToken, "botToken": botToken, "channel": incidents}
			old := map[string]string{"appToken": "xapp-revoked", "botToken": botToken, "channel": sam}
			code := w.Link(map[string]string{"appToken": appToken, "botToken": botToken})
			var fine, wrong domain.Channel
			if first {
				wrong, fine = w.Channel(old, ""), w.Channel(good, code)
			} else {
				fine, wrong = w.Channel(good, code), w.Channel(old, "")
			}
			time.Sleep(5 * time.Minute)
			w.Settle()
			if s.Lines() != 1 {
				t.Errorf("it has %d connections", s.Lines())
			}
			if says := w.Stored(fine.ID).LastError; says != "" {
				t.Errorf("the channel with the new token says %q", says)
			}
			if says := w.Stored(wrong.ID).LastError; first && !strings.Contains(says, "app-level token") {
				t.Errorf("the channel with the old token says %q", says)
			}
		})
	}
}

// Slack limits each look at a thread, and has trouble at times. What people wrote meanwhile isn't lost.
func TestATextWhenALookFails(t *testing.T) {
	for _, why := range []string{"ratelimited", "internal_error"} {
		synctest.Test(t, func(t *testing.T) {
			s := newWorkspace()
			w := chattest.New(t, slack.Definition(), s)
			w.Channel(map[string]string{"appToken": appToken, "botToken": botToken, "channel": incidents}, w.Link(map[string]string{"appToken": appToken, "botToken": botToken}))
			i := w.Open("Photos is down")
			w.Call(i, "page_human", `{"reason":"Uploads fail.","urgent":true}`)
			w.Pass()
			card := w.Post("Photos is down", "Take over")
			w.Deaf()
			s.Say(channelstest.Said{Account: sam, Room: incidents, Thread: card.ID, Text: "Leave the disk alone."})
			time.Sleep(10 * time.Minute)
			refused := 0
			s.mu.Lock()
			s.refuse = func(method string, _ object) string {
				if method != "conversations.replies" || refused > 0 {
					return ""
				}
				refused++
				return why
			}
			s.mu.Unlock()
			w.Listen()
			time.Sleep(2 * time.Minute)
			if got := w.Said(i); refused == 0 || !slices.Equal(got, []string{"Leave the disk alone."}) {
				t.Errorf("after %q the responder got %q", why, got)
			}
		})
	}
}

// What docs/security.md says about approving has to hold in Slack too, with the real services.
func TestApproving(t *testing.T) {
	restart := `{"runner":"web-1","container":"photos","reason":"Clears the queue."}`
	open := func(t *testing.T, change map[string]string) (*workspace, *chattest.World, chattest.Incident) {
		s := newWorkspace()
		w := chattest.New(t, slack.Definition(), s)
		code := w.Link(map[string]string{"appToken": appToken, "botToken": botToken})
		config := map[string]string{"appToken": appToken, "botToken": botToken, "channel": incidents, "approve": "true"}
		for k, v := range change {
			config[k] = v
		}
		if config["channel"] == sam {
			code = ""
		}
		w.Channel(config, code)
		i := w.Open("Photos is down")
		w.Call(i, "page_human", `{"reason":"Uploads fail.","urgent":true}`)
		w.Pass()
		return s, w, i
	}
	synctest.Test(t, func(t *testing.T) { // it's off by itself
		_, w, i := open(t, map[string]string{"approve": ""})
		w.Call(i, "docker_restart", restart)
		w.Pass()
		if p := w.Post("Restart photos on web-1"); slices.ContainsFunc(p.Buttons, func(b channelstest.Button) bool { return b.Label == "Approve" }) {
			t.Error("it offers to approve without having been asked to")
		}
	})
	synctest.Test(t, func(t *testing.T) {
		s, w, i := open(t, nil)
		w.Call(i, "docker_restart", restart)
		w.Pass()
		asked := w.Post("Restart photos on web-1", "Approve")

		// Somebody who isn't linked, and a copy of the message with the same button.
		w.Press(kim, "Approve", "Restart photos")
		w.Heard(kim, "aren’t linked")
		s.mu.Lock()
		copied := *s.find(s.room(incidents), asked.ID)
		copied.TS = s.stamp()
		s.posts = append(s.posts, &copied)
		s.mu.Unlock()
		s.Press(sam, copied.TS, "Approve", "")
		w.Settle()
		w.Heard(sam, "expired or was already used")
		s.Remove(copied.TS)

		// Words don't approve anything, whoever they're from.
		for _, passed := range []bool{true, false} {
			s.Say(channelstest.Said{Account: sam, Room: incidents, Thread: asked.Thread, Text: "Approve", Forwarded: passed})
			w.Settle()
		}
		w.Pass()
		if w.Run != 0 || !strings.Contains(strings.Join(buttonsOf(w.Post("Restart photos on web-1")), " "), "Approve") {
			t.Fatal("it was approved without the button")
		}

		// The second press has a minute.
		w.Press(sam, "Approve", "Restart photos")
		if yes := w.Post("Restart photos", "Yes, run it"); yes.ID != asked.ID {
			t.Error("the second press isn't on the same message")
		}
		late := w.Post("Yes, run it")
		button := s.valueOf(late.ID, "Yes, run it")
		time.Sleep(2 * time.Minute)
		w.Pass()
		if slices.Contains(buttonsOf(s.shown(t, late.ID)), "Yes, run it") {
			t.Error("the second press waits for more than a minute")
		}
		s.bring("interactive", object{"type": "block_actions", "trigger_id": "t", "user": object{"id": sam}, "channel": object{"id": incidents}, "container": object{"type": "message"}, "message": object{"ts": late.ID, "thread_ts": asked.Thread}, "actions": []object{{"action_id": "press-0", "value": button, "action_ts": "1"}}})
		w.Settle()
		w.Pass()
		if w.Run != 0 {
			t.Fatal("a press that came too late counted")
		}
		w.Press(sam, "Approve", "Restart photos")
		w.Press(sam, "Yes, run it")
		w.Pass()
		if w.Run != 1 {
			t.Errorf("it ran %d times", w.Run)
		}
	})
}

// Whatever is missing, nobody can decide about it from there.
func TestWholeOrNothing(t *testing.T) {
	long := strings.Repeat("rm /data/old\n", 1200)
	var files []channels.Block
	for n := range 40 {
		files = append(files, channels.Block{Kind: "diff", Summary: fmt.Sprint("file ", n), Text: "+ a line"})
	}
	for what, change := range map[string]func(*channels.ChatPost){
		"nothing":    func(*channels.ChatPost) {},
		"the action": func(p *channels.ChatPost) { p.Code = long },
		"the text":   func(p *channels.ChatPost) { p.Text = long },
		"a fact":     func(p *channels.ChatPost) { p.Facts = []channels.Fact{{Label: "Files", Value: long}} },
		"the reason": func(p *channels.ChatPost) {
			p.Body = []channels.Block{{Kind: "quote", Credit: "The responder", Text: long}}
		},
		"a file’s diff": func(p *channels.ChatPost) { p.Body = []channels.Block{{Kind: "diff", Summary: "main.go", Text: long}} },
		"a file’s name": func(p *channels.ChatPost) {
			p.Body = []channels.Block{{Kind: "diff", Summary: strings.Repeat("a/", 100), Text: "+"}}
		},
		"one of many": func(p *channels.ChatPost) { p.Body = files },
		"a list": func(p *channels.ChatPost) {
			p.Body = []channels.Block{{Kind: "list", Children: []channels.Block{{Text: long}}}}
		},
	} {
		for _, kind := range []string{"approval", "confirmation"} {
			in(t, func(t *testing.T, s *workspace) {
				p := approval()
				p.Kind = kind
				change(&p)
				got := buttonsOf(s.shown(t, must[string](t)(talk(t, s, nil).Write(t.Context(), p))))
				want := []string{"Open"}
				if what == "nothing" {
					want = []string{"Approve", "Deny", "Open"}
				}
				if !slices.Equal(got, want) {
					t.Errorf("without %s as a whole, the %s has %q", what, kind, got)
				}
			})
		}
	}
}

func buttonsOf(p channelstest.Post) (labels []string) {
	for _, b := range p.Buttons {
		if !b.Dead {
			labels = append(labels, b.Label)
		}
	}
	return labels
}

func (s *workspace) valueOf(id, label string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.posts {
		for _, b := range pressable(m.Blocks) {
			if m.TS == id && b.Text.Text == label {
				return b.Value
			}
		}
	}
	return ""
}

// A connection that's being replaced mustn't leave anything behind that waits.
func TestClosingWhileAFormOpens(t *testing.T) {
	in(t, func(t *testing.T, s *workspace) {
		b := talk(t, s, nil)
		conn := must[channels.Connection](t)(b.Connect(t.Context()))
		id := must[string](t)(b.Write(t.Context(), channels.ChatPost{Kind: "question", Text: "Which disk?", Buttons: []channels.Button{{Label: "Answer", Value: value, Asks: true}}}))
		s.Press(sam, id, "Answer", "The second")
		ctx, cancel := context.WithTimeout(t.Context(), 0)
		defer cancel()
		_, _ = conn.Read(ctx, 0)
		began := time.Now()
		conn.Close()
		if took := time.Since(began); took > 2*time.Second {
			t.Errorf("closing took %v", took)
		}
	})
}
