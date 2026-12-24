package discord_test

import (
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/zackpollard/firstline/internal/chat/chattest"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/paging/channels/channelstest"
	"github.com/zackpollard/firstline/internal/paging/channels/discord"
)

func (s *service) shows(id string) channelstest.Post {
	for _, p := range s.Posts() {
		if p.ID == id {
			return p
		}
	}
	return channelstest.Post{}
}

var alarm = channels.Message{
	Title: "Photos is down", Body: "Uploads fail.", URL: "https://firstline.example/app/incidents/9",
	AckURL: "https://firstline.example/ack/code", Button: "dlv_1.code", Account: "@" + sam,
}

// A page only reaches somebody's phone if it calls them, and everything else mustn't.
func TestAPageCallsOnePerson(t *testing.T) {
	inBubble(t, group, func(t *testing.T, s *service, b bot) {
		sent, err := b.Send(t.Context(), alarm)
		if err != nil {
			t.Fatal(err)
		}
		m := s.messages[0]
		if !m.loud || len(m.Mentions.Users) != 1 || m.Mentions.Users[0] != sam || m.Flags&(1<<12) != 0 {
			t.Errorf("a page calls %v, with the flags %b", m.Mentions.Users, m.Flags)
		}
		if m.Content == "" {
			t.Error("a page isn't an ordinary message, so nobody knows what a locked phone shows of it")
		}
		if m.Flags&(1<<2) == 0 {
			t.Error("Discord looks up the addresses in a page to show previews")
		}
		nobody := alarm
		nobody.Account = ""
		if _, err := b.Send(t.Context(), nobody); err != nil || len(s.messages[1].Mentions.Users) > 0 {
			t.Errorf("without somebody to call it calls %v: %v", s.messages[1].Mentions.Users, err)
		}
		// Editing one is quiet, and it's still an ordinary message.
		write(t, b, channels.ChatPost{Kind: "ack", Message: sent.Ref, Title: "Photos is down", Text: "Uploads fail.", Buttons: []channels.Button{{Label: "Acknowledged by Sam", Done: true}}})
		if len(m.Mentions.Users) > 0 || m.Content == "" {
			t.Errorf("an edit calls %v", m.Mentions.Users)
		}
	})
}

// Somebody has to be told, whatever Discord has against the form of a page.
func TestARefusedPageGoesOutSimpler(t *testing.T) {
	inBubble(t, group, func(t *testing.T, s *service, b bot) {
		isLink := func(c part) bool { return c.URL != "" }
		for what, refuse := range map[string]func(form) bool{
			"a link": func(f form) bool {
				return slices.ContainsFunc(f.Components, func(row part) bool { return slices.ContainsFunc(row.Components, isLink) })
			},
			"any button": func(f form) bool { return len(f.Components) > 0 },
		} {
			s.refuse = refuse
			sent, err := b.Send(t.Context(), alarm)
			if err != nil {
				t.Fatal(err)
			}
			p := s.shows(sent.Ref)
			if !p.Loud || !strings.Contains(p.Text, "Photos is down") || !strings.Contains(p.Text, "Uploads fail.") || !strings.Contains(p.Text, alarm.URL) {
				t.Errorf("without %s it says %q", what, p.Text)
			}
			if (len(p.Buttons) == 1) != (what == "a link") {
				t.Errorf("without %s it has %+v", what, p.Buttons)
			}
		}
		// Nothing that was refused can be approved, because nobody knows what's wrong with it.
		s.refuse = func(f form) bool { return len(f.Components[0].Components) > 2 }
		p := s.shows(write(t, b, channels.ChatPost{Kind: "approval", Title: "Restart photos?", Code: "docker restart photos", Buttons: []channels.Button{{Label: "Approve", Value: "b_1"}, {Label: "Open", URL: alarm.URL}}}))
		if len(p.Buttons) > 0 || !strings.Contains(p.Text, "console") || !strings.Contains(p.Text, alarm.URL) || !strings.Contains(p.Text, "docker restart photos") {
			t.Errorf("a refused approval is %+v", p)
		}
		s.refuse = func(form) bool { return true }
		if _, err := b.Send(t.Context(), alarm); !errors.Is(err, channels.StatusError(400)) {
			t.Errorf("a page that can't be sent at all: %v", err)
		}
	})
}

// Somebody who reads a card that was cut knows that there's more.
func TestACutCardSaysSo(t *testing.T) {
	inBubble(t, group, func(t *testing.T, s *service, b bot) {
		for _, text := range []string{"Uploads fail.", strings.Repeat("Uploads fail. ", 2000)} {
			first := s.refused
			s.refuse = func(form) bool { return s.refused == first }
			p := s.shows(write(t, b, channels.ChatPost{Kind: "card", Title: "Photos is down", Body: []channels.Block{{Text: text}}}))
			if strings.Contains(p.Text, channels.Rest) != (len(text) > 1000) || !strings.Contains(p.Text, "Uploads fail.") {
				t.Errorf("a card with %d characters says %.200q", len(text), p.Text)
			}
		}
	})
}

// Discord may not take a button that leads to a name without a dot.
func TestLinksInAHomeNetwork(t *testing.T) {
	inBubble(t, group, func(t *testing.T, s *service, b bot) {
		home := alarm
		home.URL = "http://firstline:8080/app/incidents/9"
		sent, err := b.Send(t.Context(), home)
		if err != nil {
			t.Fatal(err)
		}
		card := write(t, b, channels.ChatPost{Kind: "card", Title: "Photos is down", Buttons: []channels.Button{{Label: "Open", URL: home.URL}, {Label: "Take over", Value: "b_1"}}})
		for _, id := range []string{sent.Ref, card} {
			if p := s.shows(id); !strings.Contains(p.Text, "Open: "+home.URL) || len(p.Buttons) != 1 || p.Buttons[0].URL != "" {
				t.Errorf("it shows %+v", p)
			}
		}
		if s.refused > 0 {
			t.Error("Discord refused one")
		}
	})
}

// A form asks for the same as the button that opens it, whatever that is.
func TestAFormSaysWhatItsButtonSays(t *testing.T) {
	inBubble(t, group, func(t *testing.T, s *service, b bot) {
		conn := connect(t, b)
		defer conn.Close()
		for label, want := range map[string]string{"Give a reason": "Firstline: Give a reason", strings.Repeat("long ", 14): "Firstline: " + strings.Repeat("long ", 8) + "long…"} {
			id := write(t, b, channels.ChatPost{Kind: "question", Text: "Which disk?", Buttons: []channels.Button{{Label: "The first", Value: "b_1"}, {Label: label, Value: "b_2", Asks: true}}})
			if !s.Press("@"+sam, id, strings.TrimSpace(label), "The second") {
				t.Fatal("there's no such button")
			}
			if got := hears(t, conn); len(got) != 1 || got[0].Form != "The second" || got[0].Token != "b_2" {
				t.Errorf("it heard %+v", got)
			}
			if s.window != want {
				t.Errorf("the form says %q", s.window)
			}
		}
	})
}

// A thread that nobody wrote in for a while is put away. A message opens it, and an edit has to.
func TestThreads(t *testing.T) {
	inBubble(t, group, func(t *testing.T, s *service, b bot) {
		card := write(t, b, channels.ChatPost{Kind: "card", Title: "Photos is down"})
		thread := write(t, b, channels.ChatPost{Kind: "topic", Message: card, Title: strings.Repeat("🔥", 150)})
		asked := write(t, b, channels.ChatPost{Kind: "question", Text: "Which disk?", Thread: thread})
		s.threads[thread].archived = true
		write(t, b, channels.ChatPost{Kind: "question", Text: "Which one?", Thread: thread, Message: asked})
		if p := s.shows(asked); p.Text != "\nWhich one?" {
			t.Errorf("in a thread that was put away, an edit makes %q", p.Text)
		}
		// Its answer got lost, or a person was faster.
		if again := write(t, b, channels.ChatPost{Kind: "topic", Message: card, Title: "Photos is down"}); again != thread {
			t.Errorf("a thread that's there already is %q", again)
		}
		s.threads[thread].locked = true
		_, err := b.Write(t.Context(), channels.ChatPost{Kind: "text", Text: "It works again.", Thread: thread})
		if _, says := errors.AsType[channels.ChatProblem](err); !says || !errors.Is(err, channels.StatusError(400)) {
			t.Errorf("in a locked thread: %v", err)
		}
		s.RemoveThread(thread)
		if _, err := b.Write(t.Context(), channels.ChatPost{Kind: "topic", Message: card, Title: "Photos is down"}); !errors.Is(err, channels.StatusError(400)) {
			t.Errorf("a thread that was deleted can't be made again, and it says: %v", err)
		}
	})
}

func TestWhatSomebodyHasToChange(t *testing.T) {
	inBubble(t, group, func(t *testing.T, s *service, b bot) {
		post := channels.ChatPost{Kind: "card", Title: "Photos is down"}
		for want, change := range map[string]func(){
			"permission": func() { s.may &^= sendMessages },
			"deleted":    func() { b = open(t, s, strings.Replace(group, room, "100000000000000009", 1)) },
			"server":     func() { b, s.alone = open(t, s, private), true },
		} {
			before, may := b, s.may
			change()
			_, err := b.Write(t.Context(), post)
			if problem, _ := errors.AsType[channels.ChatProblem](err); !strings.Contains(problem.Error(), want) || !channels.Refused(err) {
				t.Errorf("it should say something about %s: %v", want, err)
			}
			b, s.may, s.alone = before, may, false
		}
	})
}

// Asking for a private chat is limited, so it's asked for once. It can still turn out to be gone.
func TestPrivateChatsAreOpenedOnce(t *testing.T) {
	inBubble(t, private, func(t *testing.T, s *service, b bot) {
		s.names["200000000000000099"] = "Ada"
		settings := strings.Replace(private, sam, "200000000000000099", 1)
		for range 3 { // a bot is made anew for each post
			write(t, open(t, s, settings), channels.ChatPost{Kind: "text", Text: "Hello"})
		}
		if n := s.count("POST /users/@me/channels"); n != 1 {
			t.Errorf("it asked %d times", n)
		}
		for channel, who := range s.private {
			if who == "200000000000000099" {
				delete(s.private, channel)
			}
		}
		write(t, open(t, s, settings), channels.ChatPost{Kind: "text", Text: "Hello"})
		if n := s.count("POST /users/@me/channels"); n != 2 {
			t.Errorf("after the chat was gone it had asked %d times", n)
		}
	})
}

// Discord only allows so many edits of a message that's older than an hour. A card that had enough
// mustn't hold up what's asked in the same chat, and mustn't be taken for one that's gone.
func TestAnOldCardHoldsUpNothing(t *testing.T) {
	inBubble(t, group, func(t *testing.T, s *service, b bot) {
		card := write(t, b, channels.ChatPost{Kind: "card", Title: "Photos is down"})
		time.Sleep(2 * time.Hour)
		s.oldEdits = 400 // nobody says which status it has
		for range 2 {
			if _, err := b.Write(t.Context(), channels.ChatPost{Kind: "card", Title: "Photos is slow", Message: card}); !errors.Is(err, channels.StatusError(429)) {
				t.Errorf("too many edits are %v", err)
			}
		}
		if n := s.count("PATCH /channels/" + room + "/messages/" + card); n != 1 {
			t.Errorf("it tried %d times", n)
		}
		write(t, b, channels.ChatPost{Kind: "approval", Title: "Restart photos?"})
	})
}

// Discord stops a bot that writes too fast, and a page could then have to wait.
func TestPostsTakeTurns(t *testing.T) {
	inBubble(t, group, func(t *testing.T, s *service, b bot) {
		for range 12 {
			write(t, b, channels.ChatPost{Kind: "text", Text: "Hello"})
		}
	})
}

func TestShowsWhatItHas(t *testing.T) {
	inBubble(t, group, func(t *testing.T, s *service, b bot) {
		at := time.Date(2026, 12, 24, 2, 0, 0, 0, time.UTC)
		var folds []channels.Block
		for range 12 {
			folds = append(folds, channels.Block{Kind: "fold", At: at, Children: []channels.Block{{Kind: "list", Children: []channels.Block{{Spans: []channels.Span{{At: at, Text: " Paged Sam"}}}}}}})
		}
		id := write(t, b, channels.ChatPost{
			Kind: "card", Title: "Photos\nis down", State: channels.State{Severity: "critical", Description: "Investigating"}, Since: at,
			Facts: []channels.Fact{{Label: "Affected", Value: "web-1"}, {Label: "Paged", Value: "Sam", At: at, After: "."}},
			Body: append([]channels.Block{
				{Kind: "heading", Text: "What’s wrong"},
				{Kind: "quote", Credit: "Sam", Text: "One\nTwo"},
				{Spans: []channels.Span{{Text: "Run "}, {Text: "df -h", Code: true}, {Text: " now", Bold: true}}},
				{Spans: []channels.Span{{Text: "echo `date` *", Code: true}}},
				{Kind: "diff", Summary: strings.Repeat("long/", 30) + "compose.yaml", Language: "diff", Text: "+image: photos:2"},
			}, folds...),
		})
		m := s.messages[0]
		box := m.Components[0]
		if box.Type != 17 || box.Accent != 0xdc2626 {
			t.Errorf("a critical card is %+v", box)
		}
		p := s.shows(id)
		for _, want := range []string{
			"🔴 Photos is down\nInvestigating · Opened 24 Dec 02:00\n", "Affected: web-1\nPaged: Sam 24 Dec 02:00.\n", "What’s wrong\nSam:\nOne\nTwo\nRun df -h now\necho `date` *\n",
			strings.Repeat("long/", 30) + "compose.yaml", "24 Dec 02:00 UTC\n24 Dec 02:00 Paged Sam",
		} {
			if !strings.Contains(p.Text, want) {
				t.Errorf("it doesn't show %q in\n%s", want, p.Text)
			}
		}
		if len(p.Code) != 1 || p.Code[0] != "+image: photos:2" {
			t.Errorf("its code is %q", p.Code)
		}
		n := len(box.Components)
		if first := box.Components[n-2].Items; len(first) != 10 || !first[0].Expanded || first[1].Expanded || len(box.Components[n-1].Items) != 3 {
			t.Errorf("a change has to be open and a list of steps closed: %+v", box.Components)
		}
	})
}

// Somebody says yes to all that an approval shows. So nothing may be missing without a word.
func TestAnApprovalShowsAllOfItOrCantBeGiven(t *testing.T) {
	inBubble(t, group, func(t *testing.T, s *service, b bot) {
		for size, whole := range map[int]bool{100: true, 5000: false} {
			for _, kind := range []string{"approval", "confirmation"} {
				p := s.shows(write(t, b, channels.ChatPost{
					Kind: kind, Title: "Change compose.yaml?", Buttons: []channels.Button{{Label: "Approve", Value: "b_1"}, {Label: "Open", URL: alarm.URL}},
					Body: []channels.Block{{Kind: "fold", Summary: "The change", Children: []channels.Block{{Text: strings.Repeat("x", size) + " and the end"}}}},
				}))
				if shown := strings.Contains(p.Text, "and the end"); shown != whole || whole != slices.ContainsFunc(p.Buttons, func(b channelstest.Button) bool { return b.Label == "Approve" }) {
					t.Errorf("a %s with %d characters is %+v", kind, size, p)
				}
			}
		}
	})
}

func TestALongOutputIsAFile(t *testing.T) {
	inBubble(t, group, func(t *testing.T, s *service, b bot) {
		write(t, b, channels.ChatPost{Kind: "detail", Title: "Last output", File: strings.Repeat("out\n", 5000)})
		if !s.messages[0].file || !strings.Contains(s.shows(s.messages[0].id).Text, "Last output") {
			t.Error("the output isn't there")
		}
		s.may &^= attachFiles
		if _, err := b.Write(t.Context(), channels.ChatPost{Kind: "detail", Title: "Last output", File: "out"}); !errors.Is(err, channels.StatusError(403)) {
			t.Errorf("without the permission: %v", err)
		}
	})
}

// The link that adds the bot asks for what the bot uses, no more and no less.
func TestTheInvitationAsksForWhatItNeeds(t *testing.T) {
	inBubble(t, group, func(t *testing.T, s *service, b bot) {
		found, err := b.Find(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if len(found.Rooms) != 1 || found.Rooms[0] != (channels.Room{ID: room, Name: "#incidents in Home"}) {
			t.Errorf("it can post in %+v", found.Rooms)
		}
		u, err := url.Parse(found.Add)
		if err != nil || u.Host != "discord.com" || u.Query().Get("client_id") != appID || u.Query().Get("scope") != "bot" {
			t.Fatalf("the link is %s", found.Add)
		}
		asked, _ := strconv.ParseUint(u.Query().Get("permissions"), 10, 64)
		everything := func() error {
			card, err := b.Write(t.Context(), channels.ChatPost{Kind: "card", Title: "Photos is down"})
			if err != nil {
				return err
			}
			thread, err := b.Write(t.Context(), channels.ChatPost{Kind: "topic", Message: card, Title: "Photos is down"})
			_, e1 := b.Write(t.Context(), channels.ChatPost{Kind: "detail", Thread: thread, Title: "Last output", File: "out"})
			_, e2 := b.Write(t.Context(), channels.ChatPost{Kind: "text", Reply: card, Text: "An answer."})
			_, e3 := b.Write(t.Context(), channels.ChatPost{Kind: "reaction", Message: card})
			return errors.Join(err, e1, e2, e3)
		}
		s.may = asked
		if err := everything(); err != nil {
			t.Errorf("with what the link asks for: %v", err)
		}
		if err := b.Configure(t.Context(), "", true); err != nil {
			t.Errorf("with what the link asks for, the channel's page says: %v", err)
		}
		for bit := uint64(1); bit > 0; bit <<= 1 {
			if asked&bit == 0 {
				continue
			}
			s.may = asked &^ bit
			if everything() == nil {
				t.Errorf("nothing needs %b", bit)
			}
			problem, _ := errors.AsType[channels.ChatProblem](b.Configure(t.Context(), "", true))
			if bit != viewChannel && !strings.Contains(problem.Error(), "missing a permission in this Discord channel: ") || problem == "" {
				t.Errorf("without %b it only says %q", bit, problem)
			}
			if found, _ := b.Find(t.Context()); len(found.Rooms) > 0 && bit != sendMessages { // which that channel gives it
				t.Errorf("without %b it offers %+v", bit, found.Rooms)
			}
		}
		s.may = 1 << 3
		if found, _ := b.Find(t.Context()); len(found.Rooms) != 2 {
			t.Errorf("an administrator may post in %+v", found.Rooms)
		}
		for _, settings := range []string{strings.Replace(group, room, voice, 1), strings.Replace(group, room, "900000000000000001", 1)} {
			s.threads["900000000000000001"] = &branch{parent: room, owner: kim}
			if problem, _ := errors.AsType[channels.ChatProblem](open(t, s, settings).Configure(t.Context(), "", true)); !strings.Contains(problem.Error(), "text channel") {
				t.Errorf("for something that isn't a text channel it says %q", problem)
			}
		}
	})
}

// Only a bot that people share a server with can be written to, so that comes first.
func TestLinking(t *testing.T) {
	inBubble(t, private, func(t *testing.T, s *service, b bot) {
		s.alone, s.flags = true, 1<<13|1<<14 // the second one can't be changed
		invite, err := b.Link(t.Context(), "code")
		if err != nil || !strings.HasPrefix(invite.URL, "https://discord.com/oauth2/authorize?") || invite.Text != "code" {
			t.Errorf("without a server: %+v %v", invite, err)
		}
		if s.flags != 1<<13|reading {
			t.Errorf("it should turn the intent on and leave the others, and it's %b", s.flags)
		}
		s.alone = false
		if invite, err = b.Link(t.Context(), "code"); err != nil || invite.URL != "https://discord.com/users/"+botID || invite.Text != "code" {
			t.Errorf("in a server: %+v %v", invite, err)
		}
		if n := s.count("PATCH /applications/@me"); n != 1 {
			t.Errorf("it changed the app %d times", n)
		}
		s.flags, s.fixed = 0, true
		if _, err := b.Link(t.Context(), "code"); err == nil || !strings.Contains(err.Error(), "Message Content Intent") {
			t.Errorf("when it can't turn it on: %v", err)
		}
	})
}

func TestSettings(t *testing.T) {
	d := discord.Definition()
	for settings, ok := range map[string]bool{
		`{"url":"https://discord.com/api/webhooks/1/a"}`: true, // from before there was a bot
		group:   true,
		private: true,
		`{"botToken":"` + token + `","channel":"general"}`:                                                   false,
		`{"botToken":"` + token + `","channel":"https://discord.com/channels/1/2"}`:                          false,
		`{"botToken":"Bot x","channel":"` + room + `"}`:                                                      false,
		`{"botToken":"` + token + `"}`:                                                                       false,
		`{"botToken":"` + token + `","channel":"` + room + `","url":"https://discord.com/api/webhooks/1/a"}`: false,
		`{"botToken":"` + token + `","channel":"` + d.Display.Chat.Unlinked + `"}`:                           true,
	} {
		if err := d.Validate([]byte(settings)); (err == nil) != ok {
			t.Errorf("%s: %v", settings, err)
		}
	}
	plain, err := d.Open(channels.Setup{Runtime: channelstest.Runtime(t, newService())}, []byte(`{"url":"https://discord.com/api/webhooks/1/a"}`))
	if _, chat := plain.(channels.Chat); err != nil || chat {
		t.Errorf("a webhook is a chat: %v", err)
	}
	b := open(t, newService(), private)
	if got := b.Preferences(); got != (channels.Preferences{Topics: true}) {
		t.Errorf("without a choice it has %+v", got)
	}
	if room, account := b.Address(); room != "@"+sam || account != room {
		t.Errorf("a private chat is %q of %q", room, account)
	}
}

// night is an incident that waits for an approval, in a channel whose owner has linked an account.
func night(t *testing.T, settings map[string]string, test func(*chattest.World, *service)) {
	t.Helper()
	app := faults(t)
	synctest.Test(t, func(t *testing.T) {
		s := app().(*service)
		w := chattest.New(t, discord.Definition(), s)
		config := map[string]string{"botToken": token}
		code := w.Link(config)
		config["channel"] = room
		for k, v := range settings {
			config[k] = v
		}
		if strings.HasPrefix(config["channel"], "@") {
			code = ""
		}
		w.Channel(config, code)
		i := w.Open("Photos is down")
		w.Call(i, "docker_restart", `{"runner":"web-1","container":"photos","reason":"Clears the queue."}`)
		w.Pass()
		test(w, s)
	})
}

func TestApprovingIsOffUntilSomebodyWantsIt(t *testing.T) {
	night(t, nil, func(w *chattest.World, s *service) {
		p := w.Post("Restart photos on web-1")
		if slices.ContainsFunc(p.Buttons, func(b channelstest.Button) bool { return b.URL == "" }) {
			w.Errorf("nobody switched it on, and it offers %+v", p.Buttons)
		}
	})
}

// A yes belongs to the message that shows the action. Discord doesn't let people press what they
// forwarded. This makes sure that it wouldn't count if somebody found a way.
func TestApprovingFromACopy(t *testing.T) {
	for name, change := range map[string]func(*service, *message){
		"forwarded by the owner":    func(_ *service, m *message) { m.author, m.forwarded = sam, true },
		"sent again by another bot": func(_ *service, m *message) { m.author = kim },
		"copied to another message": func(*service, *message) {},
		"copied to a private chat":  func(s *service, m *message) { m.channel = s.direct(sam) },
		"copied to another channel": func(_ *service, m *message) { m.channel = other },
		"copied out of its thread":  func(_ *service, m *message) { m.channel = room },
	} {
		night(t, map[string]string{"approve": "true"}, func(w *chattest.World, s *service) {
			for _, label := range []string{"Approve", "Yes, run it"} {
				p := w.Post("Restart photos on web-1", label)
				s.with(func() {
					m, b := s.button(p.ID, label)
					copied := *m
					copied.id = s.id()
					change(s, &copied)
					s.interact(sam, &copied, 3, "", dict{"custom_id": b.ID})
				})
				w.Settle()
				w.Post("Restart photos on web-1", label) // it still waits
				if label == "Approve" {
					w.Press(w.Account, label, "Restart photos")
				}
			}
			w.Pass()
			if w.Run > 0 {
				w.Errorf("an approval that was %s ran it", name)
			}
		})
	}
}

// Nobody else can approve, and neither can the owner with an account that isn't linked, or too late.
func TestApprovingTakesTheOwnerAndAMinute(t *testing.T) {
	night(t, map[string]string{"approve": "true"}, func(w *chattest.World, s *service) {
		w.Press(w.Stranger, "Approve", "Restart photos")
		w.Heard(w.Stranger, "aren’t linked")
		w.Press(w.Account, "Approve", "Restart photos")
		w.Press(w.Stranger, "Yes, run it")
		p := w.Post("Yes, run it")
		var pressed func()
		s.with(func() {
			m, b := s.button(p.ID, "Yes, run it")
			pressed = func() { s.interact(sam, m, 3, "", dict{"custom_id": b.ID}) }
		})
		time.Sleep(61 * time.Second)
		s.with(pressed)
		w.Settle()
		w.Pass()
		if w.Run > 0 {
			w.Error("it ran for a stranger, or a minute later")
		}
		w.Press(w.Account, "Approve", "Restart photos")
		w.Press(w.Account, "Yes, run it")
		w.Pass()
		if w.Run != 1 {
			w.Errorf("it ran %d times", w.Run)
		}
	})
}

// An incident can go on for longer than Discord lets its card be edited. What it asks still arrives.
func TestAnOldCardDoesNotHoldUpAnApproval(t *testing.T) {
	night(t, map[string]string{"approve": "true"}, func(w *chattest.World, s *service) {
		i := w.Open("Films is down")
		w.Call(i, "docker_restart", `{"runner":"web-1","container":"films","reason":"It may be stuck."}`)
		w.Pass()
		w.Post("Restart films on web-1", "Approve")
		time.Sleep(2 * time.Hour)
		w.Settle()
		s.with(func() { s.oldEdits = 429 })
		w.Call(i, "set_summary", `{"summary":"The database behind it is stuck."}`)
		w.Call(i, "docker_restart", `{"runner":"web-1","container":"films-db","reason":"It may be stuck."}`)
		w.Pass()
		w.Post("Restart films-db on web-1", "Approve")
	})
}

// gone cuts the line without a word, has Sam press each of the labels while nothing gets through, and
// waits until it's back. Discord says after three seconds that a press failed.
func gone(w *chattest.World, s *service, post string, labels ...string) {
	s.with(func() {
		s.deaf, s.resumed = true, 0
		for _, v := range s.sessions {
			v.line = nil
		}
	})
	for _, label := range labels {
		s.with(func() {
			m, b := s.button(post, label)
			s.interact(sam, m, 3, "", dict{"custom_id": b.ID})
		})
		time.Sleep(4 * time.Second)
	}
	for back := false; !back; s.with(func() { back = s.resumed > 0; s.deaf = !back }) {
		time.Sleep(time.Second / 4)
		w.Keep()
	}
	w.Settle()
}

// Discord brings a press again once the line is back, also one that it called failed long ago. What
// the person did after that is what counts.
func TestAPressThatFailedDoesNotCountLater(t *testing.T) {
	night(t, map[string]string{"approve": "true", "everyIncident": "true"}, func(w *chattest.World, s *service) {
		var next time.Time
		// The line is back 42 seconds after the heartbeat that nobody answers, and yes counts for a minute.
		s.with(func() {
			for _, v := range s.sessions {
				if v.line != nil {
					next = v.line.beat.Add(2 * beats)
				}
			}
		})
		time.Sleep(time.Until(next) - 13*time.Second)
		w.Press(w.Account, "Approve", "Restart photos")
		began := time.Now()
		gone(w, s, w.Post("Yes, run it").ID, "Yes, run it", "Back")
		if back := time.Since(began); back > time.Minute {
			w.Fatalf("this shows nothing after %v", back)
		}
		w.Pass()
		if w.Run > 0 {
			w.Error("it ran, although Discord said that the yes had failed, and Sam pressed Back")
		}

		q := w.Asks(w.Open("Films is down"), "Which disk may I wipe?", "sda", "sdb")
		w.Pass()
		post := w.Post("Which disk may I wipe?", "sda").ID
		gone(w, s, post, "sda", "sdb")
		if got, err := w.DB.Question(w.Context(), q.ID); err != nil || got.Answer != "" {
			w.Errorf("the answer is %q, and Discord called both presses failed: %v", got.Answer, err)
		}
		w.Press(w.Account, "sdb", "Which disk may I wipe?")
		if got, err := w.DB.Question(w.Context(), q.ID); err != nil || got.Answer != "sdb" {
			w.Errorf("then the answer is %q: %v", got.Answer, err)
		}
	})
}

// A line that's back within those three seconds loses no press.
func TestAPressWhileTheLineComesBack(t *testing.T) {
	inBubble(t, group, func(t *testing.T, s *service, b bot) {
		conn := connect(t, b)
		card := write(t, b, channels.ChatPost{Kind: "card", Title: "Photos is down", Buttons: []channels.Button{{Label: "Take over", Value: "b_1"}}})
		for wait, want := range map[time.Duration]int{time.Second: 1, 4 * time.Second: 0} {
			conn.Close()
			s.Press("@"+sam, card, "Take over", "")
			time.Sleep(wait)
			conn = connect(t, b)
			if got := hears(t, conn); len(got) != want {
				t.Errorf("%v later it heard %+v", wait, got)
			}
		}
	})
}

// A line can be slow too, and Discord counts from the press.
func TestAPressThatTookLong(t *testing.T) {
	inBubble(t, group, func(t *testing.T, s *service, b bot) {
		conn := connect(t, b)
		card := write(t, b, channels.ChatPost{Kind: "card", Title: "Photos is down", Buttons: []channels.Button{{Label: "Take over", Value: "b_1"}}})
		for _, took := range []time.Duration{time.Second, 2500 * time.Millisecond, 4 * time.Second} {
			s.with(func() {
				line := s.sessions[0].line
				s.sessions[0].line = nil
				m, button := s.button(card, "Take over")
				s.interact(sam, m, 3, "", dict{"custom_id": button.ID})
				s.sessions[0].line = line
			})
			time.Sleep(took)
			s.with(s.last)
			got, want := hears(t, conn), 1
			if took > 3*time.Second {
				want = 0
			}
			if len(got) != want {
				t.Errorf("%v after the press it heard %+v", took, got)
			}
			for _, u := range got {
				if left := time.Until(u.AnswerBy); u.AnswerBy.IsZero() == (took < 2*time.Second) {
					t.Errorf("%v after the press %v is left to confirm it", took, left)
				}
			}
		}
	})
}

// Discord limits new threads by themselves. What's asked, also about another incident, doesn't wait.
func TestALimitOnThreads(t *testing.T) {
	night(t, map[string]string{"approve": "true", "everyIncident": "true", "topics": "true"}, func(w *chattest.World, s *service) {
		photos := w.Post("Restart photos", "Approve")
		s.refuseWith("POST /channels/"+room+"/messages/", 429)
		films := w.Open("Films is down")
		w.Call(films, "docker_restart", `{"runner":"web-1","container":"films","reason":"It may be stuck."}`)
		w.Asks(films, "Did you change anything?", "Yes", "No")
		w.Pass()
		for _, text := range []string{"Restart films", "Did you change anything?"} {
			if p := w.Post(text); p.Thread != "" || p.Reply != w.Post("Films is down", "Timeline").ID {
				w.Errorf("without a thread %q isn't under the card: %+v", text, p)
			}
		}
		w.Press(w.Account, "Approve", "Restart films")
		w.Press(w.Account, "Yes, run it")
		if w.Pass(); w.Run != 1 {
			w.Errorf("it was approved, and ran %d times", w.Run)
		}
		if p := w.Post("Restart photos"); p.ID != photos.ID || p.Thread == "" {
			w.Errorf("the other incident was posted again: %+v", p)
		}
		s.refuseWith("", 0)
		time.Sleep(time.Minute)
		w.Pass()
		w.Asks(films, "Is it better now?", "Yes", "No")
		w.Pass()
		if p := w.Post("Is it better now?"); p.Thread == "" {
			w.Error("once it may, it still doesn't start the thread")
		}
	})
}
