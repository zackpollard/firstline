package chat_test

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/zackpollard/firstline/internal/chat/chattest"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/paging/channels/channelstest"
	"github.com/zackpollard/firstline/internal/providers/examples/intercom"
	"github.com/zackpollard/firstline/internal/providers/examples/intercom/house"
)

// tap watches the connections that the services open to the intercom.
type tap struct {
	mu   sync.Mutex
	open int // now
	most int // at the same time
	// tries are when each connection was asked for, and what for.
	tries []try
	// refuse is what the app says to the next ones, or only to those with the settings of that room, and
	// blind to a look at what was missed there.
	refuse error
	only   string
	blind  func(channels.Place) error
}

// try is a connection, and what was looked up on it.
type try struct {
	at     time.Time
	since  time.Time
	places []channels.Place
}

type bothWays interface {
	channels.Channel
	channels.Chat
	channels.Linker
	channels.Finder
}

type tapped struct {
	bothWays
	tap *tap
}

func (c tapped) Connect(ctx context.Context) (channels.Connection, error) {
	c.tap.mu.Lock()
	c.tap.tries = append(c.tap.tries, try{at: time.Now()})
	err := c.tap.refuse
	if room, _ := c.Address(); c.tap.only != "" && c.tap.only != room {
		err = nil
	}
	c.tap.mu.Unlock()
	if err != nil {
		return nil, err
	}
	conn, err := c.bothWays.Connect(ctx)
	if err != nil {
		return nil, err
	}
	c.tap.mu.Lock()
	defer c.tap.mu.Unlock()
	c.tap.open++
	c.tap.most = max(c.tap.most, c.tap.open)
	return watched{conn, c.tap}, nil
}

// Link says what's wrong too.
func (c tapped) Link(ctx context.Context, code string) (channels.Invite, error) {
	c.tap.mu.Lock()
	defer c.tap.mu.Unlock()
	if c.tap.refuse != nil {
		return channels.Invite{}, c.tap.refuse
	}
	return c.bothWays.Link(ctx, code)
}

type watched struct {
	channels.Connection
	tap *tap
}

func (w watched) Missed(ctx context.Context, where channels.Place, since time.Time) ([]channels.Incoming, error) {
	w.tap.mu.Lock()
	last := &w.tap.tries[len(w.tap.tries)-1]
	last.since, last.places = since, append(last.places, where)
	err := w.tap.blind
	w.tap.mu.Unlock()
	if err != nil {
		if err := err(where); err != nil {
			return nil, err
		}
	}
	return w.Connection.Missed(ctx, where, since)
}

func (w watched) Close() {
	w.Connection.Close()
	w.tap.mu.Lock()
	defer w.tap.mu.Unlock()
	w.tap.open--
}

func (t *tap) seen() []try {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.tries)
}

func (t *tap) say(err error) { t.sayTo("", err) }
func (t *tap) sayTo(room string, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.refuse, t.only = err, room
}

func (t *tap) blinded(by func(channels.Place) error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.blind = by
}

var bot = map[string]string{"key": house.Key, "room": "hall", "approve": "true"}

func with(name, value string) map[string]string {
	config := maps.Clone(bot)
	config[name] = value
	return config
}

// listening is a group with somebody who's linked, in a house whose lines are watched.
func listening(t *testing.T, test func(*testing.T, *chattest.World, *tap)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		d, watch := intercom.Definition(), &tap{}
		d.Kind = "tapped-" + strings.ToLower(t.Name())
		build := d.Build
		d.Build = func(s channels.Setup, cfg map[string]string) channels.Channel {
			if app, ok := build(s, cfg).(bothWays); ok {
				return tapped{app, watch}
			}
			return build(s, cfg)
		}
		test(t, chattest.New(t, d, house.New()), watch)
	})
}

// Each bot has one connection, however many channels it has, and the old one is closed before the
// next one is opened.
func TestOneConnectionPerBot(t *testing.T) {
	listening(t, func(t *testing.T, w *chattest.World, watch *tap) {
		if len(watch.seen()) != 0 {
			t.Fatal("it connected for nobody")
		}
		w.Channel(bot, w.Link(bot))
		w.Channel(with("room", "attic"), "")
		w.Channel(map[string]string{"speaker": "https://intercom.invalid/speak/1"}, "")
		if w.App.Lines() != 1 || watch.most != 1 {
			t.Errorf("%d connections are open, and it was %d at once", w.App.Lines(), watch.most)
		}
		w.Deaf()
		if w.App.Lines() != 0 {
			t.Error("the connection outlived the readers")
		}
	})
}

// Somebody else's phone may still ring a bot that nobody uses, so its connection goes with its channel.
func TestAConnectionEndsWithItsChannel(t *testing.T) {
	listening(t, func(t *testing.T, w *chattest.World, _ *tap) {
		ch := w.Channel(bot, w.Link(bot))
		ch.Enabled = false
		if _, err := w.Pager.Channels().Update(t.Context(), domain.UserActor(w.User.ID), ch, nil); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		w.Settle()
		if w.App.Lines() != 0 {
			t.Error("it still listens for a channel that's off")
		}
	})
}

// Only an admin's channel may connect to a private address, and that ends with the role.
func TestAConnectionEndsWithTheRole(t *testing.T) {
	listening(t, func(t *testing.T, w *chattest.World, watch *tap) {
		w.Channel(bot, w.Link(bot))
		before := len(watch.seen())
		w.User.Role = domain.RoleResponder
		if err := w.DB.PutUser(t.Context(), &w.User); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		w.Settle()
		if n := len(watch.seen()); n != before+1 || w.App.Lines() != 1 || watch.most != 1 {
			t.Errorf("it connected %d times more, and %d connections are open", n-before, w.App.Lines())
		}
	})
}

// A bot that can't get in tries again, more slowly each time, or when the app says so. One that was
// in for a while is back at once.
func TestTheNextConnection(t *testing.T) {
	listening(t, func(t *testing.T, w *chattest.World, watch *tap) {
		w.Channel(bot, w.Link(bot))
		pauses := func() (list []int) {
			tries := watch.seen()
			for n := 1; n < len(tries); n++ {
				list = append(list, int(tries[n].at.Sub(tries[n-1].at).Seconds()))
			}
			return list
		}
		time.Sleep(time.Minute)
		before := len(watch.seen())
		watch.say(errors.New("no"))
		w.App.Drop()
		time.Sleep(5 * time.Minute)
		if got := pauses()[before:]; !slices.Equal(got[:6], []int{2, 4, 8, 16, 32, 60}) {
			t.Error("the pauses are", got)
		}
		watch.say(channels.RateLimit(10 * time.Minute))
		time.Sleep(2 * time.Minute) // until it hears that
		before = len(watch.seen())
		time.Sleep(7 * time.Minute)
		if n := len(watch.seen()); n != before {
			t.Errorf("it tried %d times when it should wait", n-before)
		}
		watch.say(nil)
		time.Sleep(4 * time.Minute)
		if w.App.Lines() != 1 {
			t.Fatal("it isn't back")
		}
		at := time.Now()
		w.App.Drop()
		synctest.Wait()
		if tries := watch.seen(); tries[len(tries)-1].at.Sub(at) > time.Second {
			t.Error("it waited after a connection that lasted")
		}
	})
}

// What keeps a bot out is often changed in the app itself, so nothing else tells Firstline that it's
// over.
func TestAProblemThatSomebodySolvedInTheApp(t *testing.T) {
	listening(t, func(t *testing.T, w *chattest.World, watch *tap) {
		ch := w.Channel(bot, w.Link(bot))
		shows := func(want string) {
			t.Helper()
			time.Sleep(2 * time.Minute)
			w.Settle()
			if got := w.Stored(ch.ID).LastError; got != want {
				t.Errorf("the channel's page says %q and not %q", got, want)
			}
		}
		const off = "Turn on what it needs."
		watch.say(channels.ChatProblem(off))
		w.App.Drop()
		shows(off)
		watch.say(nil)
		shows("")
		// It can also be solved while Firstline restarts, or before another replica takes over.
		watch.say(channels.ChatProblem(off))
		w.App.Drop()
		shows(off)
		w.Deaf()
		watch.say(nil)
		w.Listen()
		shows("")
		for _, again := range []func(){w.App.Drop, func() { w.Deaf(); w.Listen() }} {
			if err := w.DB.NoteProblem(t.Context(), w.Stored(ch.ID), "Something else."); err != nil {
				t.Fatal(err)
			}
			again()
			shows("Something else.")
		}
		watch.say(channels.ChatProblem(off))
		w.App.Drop()
		shows(off)
		if err := w.DB.NoteProblem(t.Context(), w.Stored(ch.ID), "Something else."); err != nil {
			t.Fatal(err)
		}
		watch.say(nil)
		shows("Something else.")
	})
}

// The channels of a bot can have different settings for the connection, and somebody can replace a
// token in one and forget the other. That's a problem of the one that's out of date, and of nobody else.
func TestOldSettingsOfOneChannel(t *testing.T) {
	listening(t, func(t *testing.T, w *chattest.World, watch *tap) {
		const old = "The token is no longer valid."
		rooms := map[string]string{"hall": w.Channel(bot, w.Link(bot)).ID, "attic": w.Channel(with("room", "attic"), "").ID}
		// The attic's settings aren't used as long as the hall's work, so nothing is wrong yet.
		for room, says := range map[string]string{"hall": old, "attic": ""} {
			watch.sayTo(room, channels.ChatProblem(old))
			w.App.Drop()
			time.Sleep(2 * time.Minute)
			w.Settle()
			if w.App.Lines() != 1 || watch.most != 1 {
				t.Errorf("with old settings for the %s, %d connections are open, and it was %d at once", room, w.App.Lines(), watch.most)
			}
			for name, id := range rooms {
				want := ""
				if name == room {
					want = says
				}
				if got := w.Stored(id).LastError; got != want {
					t.Errorf("with old settings for the %s, the page of the %s says %q", room, name, got)
				}
			}
			watch.say(nil)
			w.App.Drop()
			time.Sleep(time.Minute)
			w.Settle()
			for name, id := range rooms {
				if got := w.Stored(id).LastError; got != "" {
					t.Errorf("then the page of the %s still says %q", name, got)
				}
			}
		}
	})
}

// Whoever listens next has to know since when nobody did, and where people could have written.
func TestTheGap(t *testing.T) {
	listening(t, func(t *testing.T, w *chattest.World, watch *tap) {
		w.Channel(bot, w.Link(bot))
		if first := watch.seen()[0]; len(first.places) > 0 {
			t.Error("there's a gap before anybody listened:", first)
		}
		over, open := w.Open("Films is down"), w.Open("Photos is down")
		for _, i := range []chattest.Incident{open, over} {
			w.Call(i, "page_human", `{"reason":"Look.","urgent":true}`)
		}
		w.Pass()
		w.Press(w.Account, "Resolve", "Films is down")
		w.Press(w.Account, "Yes, resolve it")
		time.Sleep(20 * time.Minute)
		w.Pass()
		gap := func(away time.Duration) try {
			t.Helper()
			w.Deaf()
			time.Sleep(away)
			w.Listen()
			tries := watch.seen()
			return tries[len(tries)-1]
		}
		got := gap(time.Hour)
		// A line can be dead for 80 seconds before anybody notices, and it counts as heard until then.
		if away := time.Since(got.since); away < time.Hour+2*time.Minute || away > time.Hour+5*time.Minute {
			t.Error("it looks back", away)
		}
		thread := w.Post("Photos is down", "Take over").ID
		if !slices.Contains(got.places, channels.Place{Room: "hall"}) || !slices.Contains(got.places, channels.Place{Room: "hall", Thread: thread}) || len(got.places) != 3 {
			t.Errorf("it looks in %v", got.places)
		}
		if away := time.Since(gap(80 * time.Hour).since); away < 24*time.Hour || away > 25*time.Hour {
			t.Error("it looks back", away)
		}
	})
}

// What people wrote while nobody listened is looked up until that works, also after another restart.
// Nothing else waits for it, and the channel's page says so if it takes long.
func TestALookThatFails(t *testing.T) {
	for name, refused := range map[string]error{"a limit": channels.RateLimit(5 * time.Second), "an error": channels.StatusError(503), "no network": errors.New("no")} {
		listening(t, func(t *testing.T, w *chattest.World, watch *tap) {
			ch := w.Channel(bot, w.Link(bot))
			i := w.Open("Photos is down")
			w.Call(i, "page_human", `{"reason":"Uploads fail.","urgent":true}`)
			w.Pass()
			card := w.Post("Photos is down", "Take over")
			say := func(text string) {
				w.App.Say(channelstest.Said{Account: w.Account, Room: card.Room, Reply: card.ID, Text: text})
				time.Sleep(time.Second)
			}
			away := func() {
				w.Deaf()
				time.Sleep(10 * time.Minute)
			}
			away()
			say("First")
			tried := map[channels.Place]int{}
			watch.blinded(func(p channels.Place) error {
				watch.mu.Lock()
				defer watch.mu.Unlock()
				if tried[p]++; tried[p] == 1 {
					return refused
				}
				return nil
			})
			w.Listen()
			w.Settle()
			if got := w.Said(i); !slices.Equal(got, []string{"First"}) {
				t.Errorf("after %s in one look the responder got %q", name, got)
			}

			away()
			say("Second")
			watch.blinded(func(channels.Place) error { return refused })
			w.Listen()
			say("Third")
			w.Settle()
			if got := w.Said(i); !slices.Equal(got, []string{"First", "Third"}) {
				t.Errorf("during %s the responder got %q", name, got)
			}
			time.Sleep(3 * time.Minute)
			w.Settle()
			if w.Stored(ch.ID).LastError == "" {
				t.Errorf("after minutes of %s the channel's page says nothing", name)
			}
			w.App.Drop()
			time.Sleep(3 * time.Minute)
			away()
			watch.blinded(nil)
			w.Listen()
			w.Settle()
			if got := w.Said(i); !slices.Equal(got, []string{"First", "Third", "Second"}) {
				t.Errorf("after %s the responder got %q", name, got)
			}
			if got := w.Stored(ch.ID).LastError; got != "" {
				t.Errorf("after %s the channel's page still says %q", name, got)
			}
		})
	}
}

// Somebody can go on writing as soon as the bot is back. What they wrote before comes first.
func TestWhatWasMissedComesFirst(t *testing.T) {
	listening(t, func(t *testing.T, w *chattest.World, watch *tap) {
		w.Channel(bot, w.Link(bot))
		i := w.Open("Photos is down")
		w.Call(i, "page_human", `{"reason":"Uploads fail.","urgent":true}`)
		w.Pass()
		card := w.Post("Photos is down", "Take over")
		say := func(text string) {
			w.App.Say(channelstest.Said{Account: w.Account, Room: card.Room, Reply: card.ID, Text: text})
		}
		for _, slow := range []time.Duration{20 * time.Second, 2 * time.Minute} {
			w.Deaf()
			before, told := len(w.Said(i)), len(w.App.Told(w.Account))
			time.Sleep(time.Minute)
			say("Restart it.")
			var looked sync.Map
			watch.blinded(func(p channels.Place) error {
				if _, again := looked.LoadOrStore(p, true); !again {
					time.Sleep(slow)
				}
				return nil
			})
			go w.Listen()
			time.Sleep(3 * time.Second)
			say("No, wait.")
			w.App.Press(w.Account, card.ID, "Timeline", "")
			time.Sleep(5 * time.Second)
			if len(w.App.Told(w.Account)) != told+1 || w.App.Unconfirmed() > 0 {
				t.Errorf("with %v for a look, a press waits for it", slow)
			}
			time.Sleep(time.Minute)
			got, want := w.Said(i)[before:], []string{"Restart it.", "No, wait."}
			if slow > opening {
				want = want[1:] // it can't wait for ever
			}
			if !slices.Equal(got, want) {
				t.Errorf("with %v for a look, the responder got %q", slow, got)
			}
			time.Sleep(3 * time.Minute)
			if got := w.Said(i)[before:]; len(got) != 2 {
				t.Errorf("in the end the responder got %q", got)
			}
		}
	})
}

// opening is how long what's new waits at most for what was missed.
const opening = 30 * time.Second

// Something in between can cut every line that's quiet for less than a minute. What people write while
// the next one isn't there yet is looked up all the same.
func TestLinesThatNeverLast(t *testing.T) {
	listening(t, func(t *testing.T, w *chattest.World, watch *tap) {
		cut := make(chan struct{})
		go func() {
			defer close(cut)
			for range 5 {
				time.Sleep(40 * time.Second)
				w.App.Drop()
			}
		}()
		w.Channel(bot, "")
		<-cut
		time.Sleep(20 * time.Second)
		tries := watch.seen()
		if len(tries) < 5 || len(tries[0].places) > 0 {
			t.Fatal("the lines are", tries)
		}
		for n, next := range tries[1:] {
			if before := tries[n]; next.since.IsZero() || next.since.After(before.at.Add(40*time.Second)) {
				t.Errorf("line %d looks back to %v, and the one before began at %v", n+2, next.since, before.at)
			}
		}
	})
}

// The app hears in time that a press got here, also while something else takes long. It's carried out
// all the same, and once.
func TestAPressIsConfirmedInTime(t *testing.T) {
	listening(t, func(t *testing.T, w *chattest.World, _ *tap) {
		w.Channel(bot, w.Link(bot))
		i := w.Open("Photos is down")
		w.Call(i, "page_human", `{"reason":"Uploads fail.","urgent":true}`)
		w.Pass()
		w.Hears(func(string) error { time.Sleep(10 * time.Second); return nil })
		card := w.Post("Photos is down", "Take over")
		w.App.Say(channelstest.Said{Account: w.Account, Room: card.Room, Reply: card.ID, Text: "Leave the disk alone."})
		time.Sleep(time.Second)
		w.Press(w.Account, "Timeline", "Take over")
		if n := w.App.Unconfirmed(); n != 0 {
			t.Errorf("the app didn't hear about %d in time", n)
		}
		w.Heard(w.Account, "Here are the latest steps.")
		if n := len(w.Said(i)); n != 1 {
			t.Errorf("the text arrived %d times", n)
		}
	})
}

// What can't be stored isn't confirmed, so the app can say so, or bring it again.
func TestAPressThatCannotBeStored(t *testing.T) {
	listening(t, func(t *testing.T, w *chattest.World, _ *tap) {
		w.Channel(bot, w.Link(bot))
		i := w.Open("Photos is down")
		w.Call(i, "page_human", `{"reason":"Uploads fail.","urgent":true}`)
		w.Pass()
		q := w.Asks(i, "Which disk is new?", "The first")
		w.Pass()
		full := func(string) error { return errors.New("the disk is full") }
		w.Hears(full)
		w.Press(w.Account, "The first", "Which disk is new?")
		w.Heard(w.Account, "That didn’t work")
		if n := w.App.Unconfirmed(); n != 1 {
			t.Errorf("%d are unconfirmed", n)
		}
		w.Hears(nil)
		w.App.Again()
		w.Settle()
		got, err := w.DB.Question(t.Context(), q.ID)
		if err != nil || got.Answer != "The first" {
			t.Error("the press didn't count when it came again:", got.Answer, err)
		}

		// A text is tried again for a while, because nobody would notice that it's lost.
		w.Hears(full)
		card := w.Post("Photos is down", "Take over")
		w.App.Say(channelstest.Said{Account: w.Account, Room: card.Room, Reply: card.ID, Text: "Leave the disk alone."})
		time.Sleep(10 * time.Second)
		w.Hears(nil)
		w.Settle()
		if n := len(w.Said(i)); n != 1 {
			t.Errorf("the text arrived %d times", n)
		}
		w.Hears(full)
		w.App.Say(channelstest.Said{Account: w.Account, Room: card.Room, Reply: card.ID, Text: "Are you there?"})
		time.Sleep(time.Minute)
		w.Post("That didn’t work, because Firstline has a problem.")
	})
}

// An account is linked with a code that somebody sends themselves, in private.
func TestLinkingWithACode(t *testing.T) {
	listening(t, func(t *testing.T, w *chattest.World, _ *tap) {
		code := func() string {
			t.Helper()
			return w.Invite(bot).Code
		}
		who := func(code string) string {
			t.Helper()
			w.Settle()
			got, err := w.Pager.Channels().LinkedChat(t.Context(), w.User.ID, code)
			if err != nil && !errors.Is(err, domain.ErrNotFound) {
				t.Fatal(err)
			}
			return got
		}
		first := code()
		w.App.Say(channelstest.Said{Account: w.Stranger, Room: "hall", Text: first})
		w.App.Say(channelstest.Said{Account: w.Stranger, Room: w.Stranger, Text: first, Forwarded: true})
		if got := who(first); got != "" {
			t.Errorf("%s is linked with a code in a group, or one that was forwarded", got)
		}
		w.App.Say(channelstest.Said{Account: w.Account, Room: w.Account, Text: " " + first + "\n"})
		if got := who(first); got != w.Account {
			t.Errorf("%q is linked", got)
		}
		w.Post("Linked. Save the channel in Firstline to finish.")
		w.App.Say(channelstest.Said{Account: w.Stranger, Room: w.Stranger, Text: first})
		if got := who(first); got != w.Account {
			t.Errorf("%q took the link over", got)
		}
		if p := w.Post("This code is too old"); p.Room != w.Stranger {
			t.Error("somebody else heard it:", p)
		}
		late := code()
		time.Sleep(time.Hour)
		w.App.Say(channelstest.Said{Account: w.Account, Room: w.Account, Text: late})
		if got := who(late); got != "" {
			t.Error("a code from an hour ago still links")
		}
	})
}

// A kind can also have a way that only sends pages. It works beside a bot of the same person, and
// nothing takes it for a conversation.
func TestAWayWithoutABot(t *testing.T) {
	listening(t, func(t *testing.T, w *chattest.World, watch *tap) {
		w.Channel(map[string]string{"speaker": "https://intercom.invalid/speak/1"}, "")
		i := w.Open("Photos is down")
		w.Call(i, "page_human", `{"reason":"Uploads fail.","urgent":true}`)
		w.Pass()
		if p := w.Post("Uploads fail."); p.Room != "speaker" || w.App.Requests() != 1 || len(watch.seen()) != 0 {
			t.Errorf("only the speaker should have it: %+v", p)
		}
		w.Channel(bot, w.Link(bot))
		i = w.Open("Films is down")
		w.Call(i, "page_human", `{"reason":"Nothing plays.","urgent":true}`)
		w.Pass()
		if !slices.ContainsFunc(w.App.Posts(), func(p channelstest.Post) bool {
			return p.Room == "hall" && strings.Contains(p.Text, "Nothing plays.") && slices.Equal(p.Mentions, []string{w.Account})
		}) {
			t.Errorf("the bot didn't page anybody: %+v", w.App.Posts())
		}
		pages, err := w.DB.IncidentPages(t.Context(), i.ID)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, p := range pages {
			ids = append(ids, p.ID)
		}
		list, err := w.DB.PageDeliveries(t.Context(), ids...)
		if err != nil || slices.ContainsFunc(list, func(d domain.PageDelivery) bool { return d.Status != domain.DeliverySent }) {
			t.Errorf("not all of them were sent: %+v, %v", list, err)
		}
	})
}
