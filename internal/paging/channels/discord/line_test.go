package discord_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/paging/channels/channelstest"
	"github.com/zackpollard/firstline/internal/paging/channels/discord"
)

const private = `{"botToken":"` + token + `","channel":"@` + sam + `"}`

type bot interface {
	channels.Channel
	channels.Chat
	channels.Linker
	channels.Finder
	channels.Configurer
}

// inBubble has a bot and Discord to itself, on a day in 2026.
func inBubble(t *testing.T, settings string, test func(*testing.T, *service, bot)) {
	t.Helper()
	app := faults(t)
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(time.Until(time.Date(2026, 12, 24, 3, 0, 0, 0, time.UTC)))
		s := app().(*service)
		test(t, s, open(t, s, settings))
	})
}

func open(t *testing.T, s *service, settings string) bot {
	t.Helper()
	ch, err := discord.Definition().Open(channels.Setup{Runtime: channelstest.Runtime(t, s), Pacer: &channels.Pacer{}}, []byte(settings))
	if err != nil {
		t.Fatal(err)
	}
	return ch.(bot)
}

func connect(t *testing.T, b bot) channels.Connection {
	t.Helper()
	conn, err := b.Connect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conn.Close)
	return conn
}

// hears reads until nothing comes for a minute.
func hears(t *testing.T, conn channels.Connection) (out []channels.Incoming) {
	t.Helper()
	for {
		list, err := conn.Read(t.Context(), 0)
		if err != nil && !errors.Is(err, channels.ErrClosed) {
			t.Fatal(err)
		}
		if len(list) == 0 {
			return out
		}
		out = append(out, list...)
	}
}

func texts(list []channels.Incoming) string {
	var out []string
	for _, u := range list {
		out = append(out, strings.TrimSpace(u.Text)+u.Command)
	}
	return strings.Join(out, "|")
}

func (s *service) count(what string) (n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.asked {
		if strings.HasPrefix(a, what) {
			n++
		}
	}
	return n
}

func write(t *testing.T, b bot, p channels.ChatPost) string {
	t.Helper()
	id, err := b.Write(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// A login counts against 1000 a day, so a line that broke goes on with the session it had. Discord
// then brings what came in between, a press too.
func TestGoesOnWithItsSession(t *testing.T) {
	inBubble(t, group, func(t *testing.T, s *service, b bot) {
		conn := connect(t, b)
		began := time.Now()
		card := write(t, b, channels.ChatPost{Kind: "card", Title: "Photos is down", Buttons: []channels.Button{{Label: "Take over", Value: "b_1"}}})
		s.Say(channelstest.Said{Account: "@" + sam, Room: room, Text: "Before", ToBot: true})
		if got := texts(hears(t, conn)); got != "Before" {
			t.Fatalf("it heard %q", got)
		}
		for n, end := range []func(){s.Drop, s.Renew, conn.Close} {
			end()
			time.Sleep(time.Second)
			if n < 2 {
				if _, err := conn.Read(t.Context(), 0); !errors.Is(err, channels.ErrClosed) {
					t.Fatalf("after the line ended: %v", err)
				}
			}
			conn.Close()
			s.Say(channelstest.Said{Account: "@" + sam, Room: room, Text: "In between", ToBot: true})
			s.Press("@"+sam, card, "Take over", "")
			conn = connect(t, b)
			if got := hears(t, conn); texts(got) != "In between|" || got[1].Token != "b_1" {
				t.Fatalf("it heard %+v", got)
			}
			if list, err := conn.Missed(t.Context(), channels.Place{Room: room}, began); err != nil || len(list) > 0 {
				t.Errorf("it looks up what came by itself: %+v %v", list, err)
			}
		}
		// Something that came in and that nobody had read yet comes again.
		s.Say(channelstest.Said{Account: "@" + sam, Room: room, Text: "Unread", ToBot: true})
		synctest.Wait()
		conn.Close()
		conn = connect(t, b)
		if got := texts(hears(t, conn)); got != "Unread" {
			t.Errorf("it lost what it hadn't read, and heard %q", got)
		}
		if s.logins != 999 || s.resumed != 4 || s.count("GET /channels/"+room+"/messages") > 0 {
			t.Errorf("it logged in %d times, went on %d times and looked things up", 1000-s.logins, s.resumed)
		}
	})
}

// Neither a network that's gone nor trouble at Discord ends the session, so the line that comes after it
// costs no login and brings what came in.
func TestAnOutageKeepsTheSession(t *testing.T) {
	inBubble(t, group, func(t *testing.T, s *service, b bot) {
		conn := connect(t, b)
		s.Drop()
		s.Fail(503)
		s.Say(channelstest.Said{Account: "@" + sam, Room: room, Text: "In between", ToBot: true})
		conn.Close()
		for range 3 {
			if conn, err := b.Connect(t.Context()); err == nil {
				conn.Close()
				t.Fatal("it connected")
			}
			time.Sleep(10 * time.Second)
		}
		s.Fail(0)
		conn = connect(t, b)
		if got := texts(hears(t, conn)); got != "In between" || s.logins != 999 || s.resumed != 1 {
			t.Errorf("it took %d logins and heard %q", 1000-s.logins, got)
		}
	})
}

// A session that Discord doesn't know any more is over, and so is one that it ends. Then there's a
// new one in the same go.
func TestStartsANewSession(t *testing.T) {
	inBubble(t, group, func(t *testing.T, s *service, b bot) {
		conn := connect(t, b)
		began := time.Now()
		s.Drop()
		s.with(func() { s.sessions = nil })
		time.Sleep(time.Minute)
		s.Say(channelstest.Said{Account: "@" + sam, Room: room, Text: "In between", ToBot: true})
		conn.Close()
		conn = connect(t, b)
		list, err := conn.Missed(t.Context(), channels.Place{Room: room}, began)
		if got := texts(list); got != "In between" || s.logins != 998 {
			t.Errorf("it found %q after %d logins: %v", got, 1000-s.logins, err)
		}
		time.Sleep(time.Minute)
		s.with(func() { s.sessions[0].line.out <- dict{"op": 9, "d": false} })
		if _, err := conn.Read(t.Context(), 0); !errors.Is(err, channels.ErrClosed) {
			t.Fatal(err)
		}
		conn.Close()
		connect(t, b)
		if s.logins != 997 || s.resumed > 0 {
			t.Errorf("it went on with a session that was over")
		}
	})
}

// What can't work must not cost a login, because Discord takes the token of a bot that uses up all
// of them, and a bot that can't connect is tried once a minute.
func TestSparesItsLogins(t *testing.T) {
	inBubble(t, group, func(t *testing.T, s *service, b bot) {
		s.flags = 0
		_, err := b.Connect(t.Context())
		if problem, ok := errors.AsType[channels.ChatProblem](err); !ok || !strings.Contains(problem.Error(), "Message Content Intent") {
			t.Errorf("without the intent: %v", err)
		}
		if s.logins != 1000 {
			t.Error("without the intent it takes a login each time to find out")
		}
		s.flags = reading
		s.logins = 9
		if _, err := b.Connect(t.Context()); channels.RetryAfter(err, time.Now()) != 4*time.Hour {
			t.Errorf("with hardly a login left: %v", err)
		}
		s.logins = 1000
		s.Fail(401)
		if _, err := b.Connect(t.Context()); !errors.Is(err, channels.StatusError(401)) {
			t.Errorf("with a token that's no good: %v", err)
		}
		if s.logins != 1000 || s.lines > 0 {
			t.Errorf("that took %d logins", 1000-s.logins)
		}
		s.Fail(0)
		// The one that can be turned on is for small bots. Discord gives the other one to big ones.
		s.flags = 1 << 18
		if _, err := b.Connect(t.Context()); err == nil || s.logins != 999 {
			t.Errorf("Discord has the last word: %v", err)
		}
	})
}

func TestSaysWhyDiscordHangsUp(t *testing.T) {
	for code, says := range map[int]string{4004: "refused the bot token", 4014: "Message Content Intent", 4011: "too many servers", 4000: "ended", 4008: "ended"} {
		inBubble(t, group, func(t *testing.T, s *service, b bot) {
			s.hangUp = code
			conn, err := b.Connect(t.Context())
			if err == nil {
				conn.Close()
			}
			if err == nil || !strings.Contains(err.Error(), says) {
				t.Errorf("after a %d: %v", code, err)
			}
			if time.Sleep(time.Second); s.Lines() > 0 {
				t.Errorf("after a %d the line is still open", code)
			}
		})
	}
}

// Discord hangs up on whoever forgets a heartbeat, also while nobody reads. If it forgets to answer
// one, the line is dead, although nobody says so.
func TestHeartbeats(t *testing.T) {
	inBubble(t, group, func(t *testing.T, s *service, b bot) {
		conn := connect(t, b)
		time.Sleep(time.Hour)
		if s.Lines() != 1 {
			t.Fatal("the line didn't last while nobody read")
		}
		s.with(func() { s.sessions[0].line.beat = time.Time{}; s.sessions[0].line.out <- dict{"op": 1, "d": nil} })
		time.Sleep(time.Second)
		s.with(func() {
			if time.Since(s.sessions[0].line.beat) > time.Second {
				t.Error("it didn't send the heartbeat that Discord asked for")
			}
			s.deaf = true
		})
		began := time.Now()
		var err error
		for err == nil {
			_, err = conn.Read(t.Context(), 0)
		}
		if !errors.Is(err, channels.ErrClosed) || time.Since(began) > 2*beats+time.Second {
			t.Errorf("it noticed after %v: %v", time.Since(began), err)
		}
		conn.Close()
		s.with(func() { s.deaf = false })
		connect(t, b)
		if s.resumed != 1 {
			t.Error("it couldn't go on after a dead line")
		}
	})
}

// Another replica has no session, so it looks up what people wrote.
func TestLooksUpTheGap(t *testing.T) {
	inBubble(t, group, func(t *testing.T, s *service, b bot) {
		conn := connect(t, b)
		card := write(t, b, channels.ChatPost{Kind: "card", Title: "Photos is down"})
		thread := write(t, b, channels.ChatPost{Kind: "topic", Message: card, Title: "Photos is down"})
		say := func(where, text string, toBot bool) {
			s.Say(channelstest.Said{Account: "@" + sam, Room: room, Thread: where, Text: text, ToBot: toBot})
		}
		say(thread, "Long ago", false)
		time.Sleep(time.Hour)
		began := time.Now()
		say(thread, "Live", false)
		live := hears(t, conn)
		conn.Close()
		time.Sleep(time.Minute)
		write(t, b, channels.ChatPost{Kind: "text", Thread: thread, Text: "The bot’s own"})
		for n := range 230 {
			say(thread, fmt.Sprint(n), false)
		}
		say("", "Not for the bot", false)
		say("", "For the bot", true)
		s.Say(channelstest.Said{Account: "@" + sam, Room: "@" + sam, Text: "In private"})

		conn = connect(t, open(t, s, group))
		var got []channels.Incoming
		for p, want := range map[channels.Place]error{{Room: "@" + kim}: nil, {Room: room, Thread: "123"}: channels.ErrNoThread, {Room: "10"}: channels.StatusError(404)} {
			if list, err := conn.Missed(t.Context(), p, began); len(list) > 0 || !errors.Is(err, want) {
				t.Errorf("in %v it found %+v: %v", p, list, err)
			}
		}
		for _, p := range []channels.Place{{Room: room}, {Room: "@" + sam}, {Room: room, Thread: thread}} {
			list, err := conn.Missed(t.Context(), p, began)
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, list...)
		}
		if len(got) != 233 || texts(got[:4]) != "For the bot|In private|Live|0" || got[232].Text != "229" {
			t.Fatalf("it found %d: %s", len(got), texts(got))
		}
		if live := live[len(live)-1]; got[2] != live {
			t.Errorf("a text isn't the same when it's looked up: %+v and %+v", got[2], live)
		}
		if got[1].Recipient != got[1].Account || got[3].Thread != thread || got[3].Recipient != room {
			t.Errorf("it has the wrong places: %+v and %+v", got[1], got[3])
		}
	})
}

// In a server the bot takes what's for it, and nothing else that people write to each other.
func TestOnlyHearsWhatsForIt(t *testing.T) {
	inBubble(t, group, func(t *testing.T, s *service, b bot) {
		conn := connect(t, b)
		card := write(t, b, channels.ChatPost{Kind: "card", Title: "Photos is down"})
		thread := write(t, b, channels.ChatPost{Kind: "topic", Message: card, Title: "Photos is down"})
		second := write(t, b, channels.ChatPost{Kind: "card", Title: "Films is down"})
		s.Say(channelstest.Said{Account: "@" + sam, Room: room, Text: "Lunch?"})
		var lunch string
		s.with(func() {
			lunch = s.messages[len(s.messages)-1].id
			s.threads[second] = &branch{parent: room, owner: sam} // a person opened it, under a card
			s.threads[lunch] = &branch{parent: room, owner: sam}
			s.threads["9"] = &branch{parent: room, owner: kim} // under nothing
		})
		for _, v := range []channelstest.Said{
			{Text: "a", Thread: thread}, {Text: "b", Thread: second}, {Text: "no", Thread: lunch}, {Text: "no", Thread: "9"},
			{Text: "c", Thread: lunch, ToBot: true}, {Text: "d", Reply: card}, {Text: "no", Reply: lunch}, {Text: "no"},
		} {
			v.Account, v.Room = "@"+sam, room
			s.Say(v)
		}
		got := hears(t, conn) // in the order in which it's known where they were written
		slices.SortFunc(got, func(a, b channels.Incoming) int { return strings.Compare(a.MessageID, b.MessageID) })
		if texts(got) != "a|b|c|d" {
			t.Fatalf("it heard %q", texts(got))
		}
		if got[0].Reply != "" || got[1].Thread != second || got[1].Reply != second || got[3].Reply != card || !got[3].ToBot || got[3].Thread != "" {
			t.Errorf("it doesn't know what they answer: %+v", got)
		}
		if n := s.count("GET /channels/" + thread); n != 1 {
			t.Errorf("it asked %d times where a thread is", n)
		}

		// What isn't from a person, and what Discord says itself.
		s.with(func() {
			for n, change := range []func(dict){
				func(m dict) { m["author"].(dict)["bot"] = true },
				func(m dict) { m["webhook_id"] = "77" },
				func(m dict) { m["type"] = 6 },
				func(m dict) { m["type"] = 21 },
			} {
				m := s.payload(&message{id: fmt.Sprint("8", n), channel: thread, author: kim, form: form{Content: "no"}}, true)
				change(m)
				s.tell("MESSAGE_CREATE", m)
			}
		})
		if got := hears(t, conn); len(got) > 0 {
			t.Errorf("it heard %+v", got)
		}

		// A file or a sticker can't be passed on, and whoever sent it is told so.
		for _, kind := range []string{"attachments", "sticker_items"} {
			s.with(func() {
				m := s.payload(&message{id: s.id(), channel: thread, author: sam}, true)
				m[kind] = []dict{{"id": "1", "url": "https://cdn.example/1"}}
				s.tell("MESSAGE_CREATE", m)
			})
			if u := hears1(t, conn); !u.Attachment {
				t.Errorf("a message with %s is %+v", kind, u)
			}
		}
	})
}

// People write in threads that are nobody's business here. While Discord doesn't say where one is,
// only its own texts wait: neither a press nor what's written elsewhere does.
func TestATextWaitsForItsPlace(t *testing.T) {
	for _, status := range []int{429, 503} {
		inBubble(t, group, func(t *testing.T, s *service, b bot) {
			conn := connect(t, b)
			card := write(t, b, channels.ChatPost{Kind: "card", Title: "Photos is down", Buttons: []channels.Button{{Label: "Take over", Value: "b_1"}}})
			thread := write(t, b, channels.ChatPost{Kind: "topic", Message: card, Title: "Photos is down"})
			second := write(t, b, channels.ChatPost{Kind: "topic", Message: write(t, b, channels.ChatPost{Kind: "card", Title: "Films is down"}), Title: "Films is down"})
			say := func(where, text string) {
				s.Say(channelstest.Said{Account: "@" + sam, Room: room, Thread: where, Text: text})
			}
			s.refuseWith("GET /channels/"+thread, status)
			say(thread, "Look at the disk.")
			say(thread, "The second one.")
			say(second, "Elsewhere")
			s.Press("@"+sam, card, "Take over", "")
			began := time.Now()
			got := []channels.Incoming{hears1(t, conn), hears1(t, conn)}
			slices.SortFunc(got, func(a, b channels.Incoming) int { return strings.Compare(a.Text, b.Text) })
			if got[0].Token != "b_1" || got[1].Text != "Elsewhere" || time.Since(began) > time.Second {
				t.Fatalf("after a %d and %v it heard %+v", status, time.Since(began), got)
			}
			if err := conn.Received(t.Context(), got[0]); err != nil {
				t.Error(err)
			}
			if got := hears(t, conn); len(got) > 0 {
				t.Errorf("it can't know where that was: %+v", got)
			}
			// The next line brings what still waits. The rest can come again too, and only counts once.
			conn.Close()
			conn = connect(t, b)
			s.refuseWith("", 0)
			var texts []string
			for _, u := range hears(t, conn) {
				if u.Thread == thread {
					texts = append(texts, u.Text)
				} else if u.Event != got[0].Event && u.Event != got[1].Event {
					t.Errorf("it also heard %+v", u)
				}
			}
			if !slices.Equal(texts, []string{"Look at the disk.", "The second one."}) {
				t.Errorf("after a %d, once it's known where that was, it heard %q", status, texts)
			}

			// It isn't asked for ever, and what waits doesn't hold up the session for ever.
			third := write(t, b, channels.ChatPost{Kind: "topic", Message: write(t, b, channels.ChatPost{Kind: "card", Title: "Music is down"}), Title: "Music is down"})
			s.refuseWith("GET /channels/"+third, status)
			say(third, "Too late")
			for range 20 { // a Read ends after a minute
				if got := hears(t, conn); len(got) > 0 {
					t.Errorf("it can't know where that was: %+v", got)
				}
			}
			s.refuseWith("", 0)
			if got := hears(t, conn); len(got) > 0 {
				t.Errorf("20 minutes later it heard %+v", got)
			}
			say(third, "In time")
			if u := hears1(t, conn); u.Text != "In time" {
				t.Errorf("then it heard %+v", u)
			}
		})
	}
}

// Names say more than numbers, and the bot's own says nothing.
func TestReadsMentions(t *testing.T) {
	inBubble(t, private, func(t *testing.T, s *service, b bot) {
		conn := connect(t, b)
		s.Say(channelstest.Said{Account: "@" + sam, Room: "@" + sam, Text: "Ask <@" + kim + "> about it.", ToBot: true})
		if got := hears(t, conn); len(got) != 1 || strings.TrimSpace(got[0].Text) != "Ask @Kim about it." || !got[0].ToBot {
			t.Errorf("it heard %+v", got)
		}
	})
}

// A press says where its message is, and only counts for the bot's own messages, in its own chats.
func TestPressesFromElsewhere(t *testing.T) {
	inBubble(t, group, func(t *testing.T, s *service, b bot) {
		conn := connect(t, b)
		card := write(t, b, channels.ChatPost{Kind: "card", Title: "Photos is down", Buttons: []channels.Button{{Label: "Take over", Value: "b_1"}}})
		write(t, b, channels.ChatPost{Kind: "topic", Message: card, Title: "Photos is down"})
		press := func(change func(dict)) []channels.Incoming {
			s.with(func() {
				m, button := s.button(card, "Take over")
				event := dict{
					"id": s.id(), "application_id": appID, "type": 3, "token": "t", "data": dict{"custom_id": button.ID}, "guild_id": server, "context": 0,
					"member": dict{"user": dict{"id": sam}}, "channel": dict{"id": room, "type": 0}, "message": s.payload(m, false),
				}
				change(event)
				s.tell("INTERACTION_CREATE", event)
			})
			return hears(t, conn)
		}
		if got := press(func(dict) {}); len(got) != 1 || got[0].Recipient != room || got[0].Thread != "" {
			t.Fatalf("a press is %+v", got)
		}
		// The card is on top of its thread too, and can be pressed there.
		if got := press(func(e dict) { e["channel"] = dict{"id": card, "type": 11, "parent_id": room} }); len(got) != 1 || got[0].Recipient != room || got[0].Thread != "" || got[0].MessageID != card {
			t.Errorf("a press on top of a thread is %+v", got)
		}
		for name, change := range map[string]func(dict){
			"a copy that somebody else sent": func(e dict) { e["message"].(dict)["author"] = dict{"id": kim} },
			"a private chat of other people": func(e dict) {
				delete(e, "guild_id")
				e["context"], e["user"], e["channel"] = 2, dict{"id": sam}, dict{"id": "55", "type": 1}
			},
			"nobody":          func(e dict) { e["member"] = dict{} },
			"another version": func(e dict) { e["data"] = dict{"custom_id": "x"} },
		} {
			if got := press(change); len(got) > 0 {
				t.Errorf("a press from %s counts: %+v", name, got)
			}
		}
	})
}

func TestCommands(t *testing.T) {
	inBubble(t, group, func(t *testing.T, s *service, b bot) {
		if err := b.Configure(t.Context(), "https://firstline.example/app", true); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(s.commands, []string{"status", "incidents", "oncall", "responder", "help"}) {
			t.Errorf("it has the commands %v", s.commands)
		}
		conn := connect(t, b)
		s.ask("@"+kim, room, "status")
		s.ask("@"+kim, "@"+kim, "help")
		got := hears(t, conn)
		if texts(got) != "status|help" || got[0].Recipient != room || got[1].Recipient != "@"+kim || got[0].CallbackID != "" {
			t.Fatalf("it heard %+v", got)
		}
		s.ask("@"+kim, room, "status")
		u := hears1(t, conn)
		if err := conn.Received(t.Context(), u); err != nil {
			t.Fatal(err)
		}
		// Only whoever asked sees the answer, also if it's for somebody who isn't linked.
		before := len(s.Posts())
		for _, p := range []channels.ChatPost{{Kind: "notice", Title: "All is well.", Answers: u}, {Kind: "notice", PrivateTo: "@" + kim, Text: "You aren’t linked.", Answers: u}} {
			write(t, b, p)
		}
		if told := s.Told("@" + kim); len(told) != 2 || !strings.Contains(told[0], "All is well.") || len(s.Posts()) != before {
			t.Errorf("the answer to a command: %q", told)
		}
		// The chat shows some of what happened anyway, and an answer stays until somebody closes it.
		if err := b.Tell(t.Context(), u, channels.Answer{Text: "Taken over.", Shown: true}); err != nil || len(s.Told("@"+kim)) != 2 {
			t.Errorf("it also said %q: %v", s.Told("@"+kim), err)
		}
		// One that couldn't be confirmed still gets its answer, as long as there's time.
		s.ask("@"+kim, room, "status")
		write(t, b, channels.ChatPost{Kind: "notice", Title: "That didn’t work.", Answers: hears1(t, conn)})
		if told := s.Told("@" + kim); len(told) != 3 || s.Unconfirmed() != 2 { // the first two were left alone
			t.Errorf("a late answer to a command: %q, and %d weren't confirmed", told, s.Unconfirmed())
		}
	})
}

// hears1 waits for one thing.
func hears1(t *testing.T, conn channels.Connection) channels.Incoming {
	t.Helper()
	list, err := conn.Read(t.Context(), 0)
	if err != nil || len(list) != 1 {
		t.Fatalf("it heard %+v: %v", list, err)
	}
	return list[0]
}

// Connecting can't take longer than it's given, whatever Discord does.
func TestGivesUpInTime(t *testing.T) {
	inBubble(t, group, func(t *testing.T, s *service, b bot) {
		s.silent = true
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		began := time.Now()
		if _, err := b.Connect(ctx); err == nil || time.Since(began) > 32*time.Second {
			t.Errorf("after %v: %v", time.Since(began), err)
		}
		if time.Sleep(5 * time.Second); s.Lines() > 0 {
			t.Error("the line is still open")
		}
	})
}
