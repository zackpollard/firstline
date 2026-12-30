package chattest

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/paging/channels/channelstest"
)

// Night plays an incident in a group and in private, with everything that can go wrong with a
// connection on the way, and approvals of people who confirm with a passkey. The settings are those of
// a group whose owner may approve there.
func Night(t *testing.T, d channels.Definition, group map[string]string, app func() channelstest.App) {
	play(t, d, group, app, (*World).night)
	t.Run("merge", func(t *testing.T) { play(t, d, group, app, (*World).merge) })
	t.Run("passkeys", func(t *testing.T) { play(t, d, group, app, (*World).passkeys) })
}

// play has a World for a group and one for a private chat.
func play(t *testing.T, d channels.Definition, group map[string]string, app func() channelstest.App, run func(w *World, config map[string]string, code string, private bool)) {
	for name, private := range map[string]bool{"in a group": false, "in private": true} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := New(t, d, app())
				bot := maps.Clone(group)
				for _, f := range d.Fields {
					if f.Type == "boolean" || f.Name == d.Display.Chat.Address {
						delete(bot, f.Name) // linking comes before those
					}
				}
				config := maps.Clone(group)
				code := w.Link(bot)
				if private {
					config[d.Display.Chat.Address], code = w.Account, ""
				}
				run(w, config, code, private)
			})
		})
	}
}

func (w *World) night(config map[string]string, code string, private bool) {
	ch := w.Channel(config, code)
	app, err := w.Pager.Chat(w.Context(), w.Stored(ch.ID))
	w.must(err)
	can := app.Features()

	i := w.Open("Photos is down")
	w.Call(i, "page_human", `{"reason":"Uploads fail.","urgent":true}`)
	w.Pass()
	if p := w.Post("Photos is down", "Uploads fail.", "Acknowledge"); !p.Loud {
		w.Error("nobody hears a page")
	}
	if !private {
		w.Press(w.Stranger, "Acknowledge", "Uploads fail.")
		w.Heard(w.Stranger, "aren’t linked")
	}
	w.Press(w.Account, "Acknowledge", "Uploads fail.")
	w.Heard(w.Account, "Acknowledged by Sam")
	w.Pass()
	w.Post("Uploads fail.", "Acknowledged by Sam")
	card := w.Post("Photos is down", "Take over")
	if card.Loud != can.Rings {
		w.Errorf("the card makes a sound: %t", card.Loud)
	}

	// Two presses, both of them twice, and it runs once.
	w.Call(i, "docker_restart", `{"runner":"web-1","container":"photos","reason":"Clears the queue."}`)
	w.Pass()
	asked := w.Post("Restart photos on web-1", "Approve")
	if (asked.Thread != "") != can.Threads || can.Threads && can.Under && card.Thread != "" {
		w.Errorf("the approval isn't in the incident's thread: %+v and %+v", asked, card)
	}
	w.rings(asked)
	if !private {
		w.Press(w.Stranger, "Approve", "Restart photos")
	}
	w.Press(w.Account, "Approve", "Restart photos")
	w.App.Again()
	w.Settle()
	w.Pass()
	if w.Run != 0 {
		w.Fatal("it ran before it was confirmed")
	}
	w.Press(w.Account, "Approve", "Restart photos") // the minute is over by now
	if !private {
		w.Press(w.Stranger, "Yes, run it")
	}
	w.Press(w.Account, "Yes, run it")
	w.App.Again()
	w.Settle()
	w.Pass()
	if w.Run != 1 {
		w.Fatalf("it ran %d times", w.Run)
	}
	w.Post("Restart photos on web-1", "Approved by Sam")

	// The connection breaks, and the app wants another one. Everything goes on after that.
	w.App.Drop()
	w.Settle()
	w.Press(w.Account, "Timeline", "Take over")
	w.Post("Timeline")
	time.Sleep(2 * time.Minute)
	w.App.Renew()
	w.Settle()
	w.answers(i, can)
	w.denies(i, can)

	// Another replica takes over. What somebody wrote in between isn't lost.
	w.Deaf()
	if n := w.App.Lines(); n != 0 {
		w.Errorf("a replica that doesn't lead any more still has %d connections", n)
	}
	w.says("Are you there?")
	w.Listen()
	if !can.Queue && w.App.Lines() != 1 {
		w.Errorf("%d connections are open", w.App.Lines())
	}
	if n := count(w.Said(i), "Are you there?"); n != 1 {
		w.Fatalf("a text from when nobody listened arrived %d times", n)
	}
	w.says("Leave the disk alone.")
	if n := count(w.Said(i), "Leave the disk alone."); n != 1 {
		w.Fatalf("a text arrived %d times", n)
	}
	w.App.Again()
	w.Settle()
	if n := count(w.Said(i), "Leave the disk alone."); n != 1 {
		w.Fatalf("a text that came twice counted %d times", n)
	}

	if can.Threads {
		w.loses(i)
	}

	// It ends from the chat, in two presses.
	w.Press(w.Account, "Resolve", "Take over")
	w.Press(w.Account, "Yes, resolve it")
	w.App.Again()
	w.Pass()
	got, err := w.DB.Incident(w.Context(), i.ID)
	w.must(err)
	if got.Status != domain.IncidentResolved {
		w.Fatal("it isn't resolved")
	}
	w.Post("Photos is down", "Resolved after")
	for _, p := range w.App.Posts() {
		if p.Loud && !can.Rings && p.Room == card.Room && !strings.Contains(p.Text, "Resolved at") && !slices.Contains(w.rang, p.ID) {
			w.Errorf("only the page and what stands in for one may make a sound: %+v", p)
		}
		if slices.ContainsFunc(p.Buttons, func(b channelstest.Button) bool { return b.Label == "Take over" || b.Label == "Approve" }) {
			w.Errorf("this still asks for something: %+v", p)
		}
	}
	if n := w.App.Unconfirmed(); n > 0 {
		w.Errorf("the app didn't hear in time about %d", n)
	}
}

// Stored is a channel the way it is in the database now.
func (w *World) Stored(id string) domain.Channel {
	w.Helper()
	ch, err := w.DB.Channel(w.Context(), id)
	w.must(err)
	return ch
}

func count(list []string, text string) (n int) {
	for _, s := range list {
		if strings.Contains(s, text) {
			n++
		}
	}
	return n
}

// replies answers a message.
func (w *World) replies(to channelstest.Post, text string) {
	w.Helper()
	w.App.Say(channelstest.Said{Account: w.Account, Room: to.Room, Thread: to.Thread, Reply: to.ID, Text: text})
	w.Settle()
}

// rings checks that whoever is there hears a request from its own post, and isn't paged for it too.
func (w *World) rings(asked channelstest.Post) {
	w.Helper()
	w.rang = append(w.rang, asked.ID)
	if !asked.Loud || slices.ContainsFunc(asked.Mentions, func(who string) bool { return who != w.Account }) {
		w.Errorf("only %s has to hear this: %+v", w.Account, asked)
	}
	for _, p := range w.App.Posts() {
		if slices.ContainsFunc(p.Buttons, func(b channelstest.Button) bool { return b.Label == "Acknowledge" }) {
			w.Errorf("there's one more to acknowledge: %+v", p)
		}
	}
}

// Asked plays what whoever is there gets asked in a group that somebody else follows too.
func Asked(t *testing.T, d channels.Definition, group map[string]string, app func() channelstest.App) {
	play(t, d, group, app, func(w *World, config map[string]string, code string, private bool) {
		w.Channel(config, code)
		if !private {
			sam := w.User
			w.User = domain.User{Name: "Kim", Email: "kim@example.org", Role: domain.RoleResponder}
			w.must(w.DB.PutUser(w.Context(), &w.User))
			w.Channel(config, "")
			w.User = sam
		}
		i := w.Open("Photos is down")
		w.Call(i, "page_human", `{"reason":"Uploads fail.","urgent":true}`)
		w.Pass()
		w.Press(w.Account, "Acknowledge", "Uploads fail.")
		w.Pass()
		w.Call(i, "docker_restart", `{"runner":"web-1","container":"photos","reason":"Clears the queue."}`)
		w.Pass()
		w.rings(w.Post("Restart photos on web-1", "Approve"))
		w.Press(w.Account, "Approve", "Restart photos on web-1")
		w.Press(w.Account, "Yes, run it")
		w.Pass()

		// What's asked in the middle of that waits to see whether it worked, and then has to be heard.
		q := w.Asks(i, "Was that disk replaced?")
		later := time.Now().Add(10 * time.Minute)
		w.must(w.DB.PageQuestionAt(w.Context(), q.ID, &later))
		w.Pass()
		if slices.ContainsFunc(w.App.Posts(), func(p channelstest.Post) bool { return strings.Contains(p.Text, "Was that disk replaced?") }) {
			w.Error("it's asked without a sound, and too early")
		}
		w.says("Try the other one.") // Sam is still there
		time.Sleep(time.Until(later))
		w.Pass()
		w.rings(w.Post("Was that disk replaced?", "Answer"))
	})
}

// denies says no, and why, in a form or as a reply.
func (w *World) denies(i Incident, can channels.Features) {
	w.Helper()
	w.Call(i, "docker_restart", `{"runner":"web-1","container":"films","reason":"It may be stuck."}`)
	w.Pass()
	time.Sleep(3 * time.Minute) // by now a page would have gone out if nobody had heard it
	w.Pass()
	w.rings(w.Post("Restart films on web-1", "Deny"))
	w.Press(w.Account, "Deny", "Restart films on web-1")
	if can.Forms {
		w.Enter(w.Account, "Give a reason", "The backup still runs.", "restart films")
	} else {
		w.replies(w.Post("Denied", "Reply to give the responder a reason"), "The backup still runs.")
	}
	w.App.Again()
	w.Settle()
	if n := count(w.Said(i), "The backup still runs."); n != 1 {
		w.Fatalf("the reason arrived %d times: %q", n, w.Said(i))
	}
}

// answers answers a question in words, in a form or as a reply.
func (w *World) answers(i Incident, can channels.Features) {
	w.Helper()
	q := w.Asks(i, "Which disk is new?", "The first")
	w.Pass()
	if can.Forms {
		w.Enter(w.Account, "Other answer", "The second", "Which disk is new?")
	} else {
		w.Press(w.Account, "Other answer", "Which disk is new?")
		w.replies(w.Post("Reply with your answer."), "The second")
	}
	w.Pass()
	got, err := w.DB.Question(w.Context(), q.ID)
	w.must(err)
	if got.Answer != "The second" || got.AnsweredBy != w.User.ID {
		w.Fatalf("the answer didn't arrive: %+v", got)
	}
	w.Post("Which disk is new?", "The second")
}

// says writes to the responder, in the incident's thread or as a reply to its card.
func (w *World) says(text string) {
	w.Helper()
	p := w.Post("Restart photos on web-1", "Approved by Sam")
	s := channelstest.Said{Account: w.Account, Room: p.Room, Thread: p.Thread, Text: text}
	if s.Thread == "" {
		s.Reply = p.ID
	}
	w.App.Say(s)
	w.Settle()
}

// loses has somebody delete the incident's card, and then the thread if the app lets them. What waits
// for an answer comes back each time, and there's one card.
func (w *World) loses(i Incident) {
	w.Helper()
	asked := []string{"Is it over?", "Can the old disk go?", "Is there a spare one?"}
	card := func() (id string) {
		w.Helper()
		for _, p := range w.App.Posts() {
			if slices.ContainsFunc(p.Buttons, func(b channelstest.Button) bool { return b.Label == "Take over" }) {
				if id != "" {
					w.Error("there are two cards")
				}
				id = p.ID
			}
		}
		return id
	}
	w.Asks(i, asked[0], "Yes")
	w.Pass()
	for n, gone := range []func() bool{func() bool { w.App.Remove(card()); return true }, func() bool { return w.App.RemoveThread(w.Post(asked[1]).Thread) }} {
		if !gone() {
			return
		}
		w.Asks(i, asked[n+1], "Yes")
		_, err := w.incidents.SetStatus(w.Context(), i.caller.Actor, i.ID, core.StatusChange{To: []domain.IncidentStatus{domain.IncidentIdentified, domain.IncidentMonitoring}[n]})
		w.must(err)
		for range 3 {
			w.Pass()
		}
		if card() == "" {
			w.Fatal("the card didn't come back")
		}
		for _, q := range asked[:n+2] {
			if p := w.Post(q); p.Thread == "" && p.Reply != card() {
				w.Errorf("%q is neither in a thread nor a reply to the card: %+v", q, p)
			}
		}
	}
}
