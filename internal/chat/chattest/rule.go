package chattest

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/paging/channels/channelstest"
)

// Rule plays what becomes of a rule that the responder suggests, in a group and in private. Somebody
// answers it days after the incident. The settings are those of Night.
func Rule(t *testing.T, d channels.Definition, group map[string]string, app func() channelstest.App) {
	play(t, d, group, app, (*World).rule)
}

func (w *World) rule(config map[string]string, code string, private bool) {
	ch := w.Channel(config, code)
	app, err := w.Pager.Chat(w.Context(), w.Stored(ch.ID))
	w.must(err)
	can := app.Features()

	i := w.Open("Photos is down")
	w.Call(i, "page_human", `{"reason":"Uploads fail.","urgent":true}`)
	w.Pass()
	w.Press(w.Account, "Acknowledge", "Uploads fail.")
	w.Call(i, "docker_restart", `{"runner":"web-1","container":"photos","reason":"Clears the queue."}`)
	w.Pass()
	w.Press(w.Account, "Approve", "Restart photos")
	w.Press(w.Account, "Yes, run it")
	w.Pass()

	const (
		words = "Restart photos or films on any host, up to 2 times per incident"
		claim = "*Often* <b>yes</b> @everyone [the docs](https://example.com) `x` _all_"
	)
	loud := func() (n int) {
		for _, p := range w.App.Posts() {
			if p.Loud {
				n++
			}
		}
		return n
	}
	posts, before := len(w.App.Posts()), loud()
	w.Call(i, domain.SuggestRule, `{"name":"Restart the apps","tools":["docker_restart"],"hosts":["*"],"args":{"container":["photos","films"]},"limit":2,"needed":"One restart.","also":"The same for films.","why":"`+claim+`"}`)
	w.Pass()
	if n := loud(); n != before {
		w.Errorf("%d messages make a sound, and it was %d", n, before)
	}
	_, err = w.incidents.SetStatus(w.Context(), i.caller.Actor, i.ID, core.StatusChange{To: domain.IncidentResolved})
	w.must(err)
	w.Pass()
	days := func() {
		time.Sleep(3 * 24 * time.Hour)
		w.Settle()
		w.Pass()
	}
	days()
	if can.Rings {
		w.onCard(words, posts)
		days()
		w.declines(i)
		w.Post("Photos is down", words, "Declined by Sam")
		if n := len(w.App.Posts()); n != posts || loud() != before {
			w.Errorf("there are %d messages, and it was %d", n, posts)
		}
		return
	}

	card, asked := w.Post("Photos is down", "Resolved after"), w.Post("Suggested rule", words, "Approve", "Decline")
	if n := len(w.App.Posts()); n != posts+1 {
		w.Errorf("%d messages came for one suggestion", n-posts)
	}
	if (asked.Thread != "") != can.Threads || !can.Threads && asked.Reply != card.ID {
		w.Errorf("it isn't in the incident's thread: %+v and %+v", asked, card)
	}
	if code := strings.Join(asked.Code, "\n"); !strings.Contains(code, "container: photos\ncontainer: films") {
		w.Errorf("the exact pattern isn't there as code: %q", code)
	}
	for _, text := range []string{"Directly above “Restarts”", "Restart photos on web-1. Sam approved it.", "1 approved", "One restart.", "The same for films.", claim, "the responder says"} {
		if !strings.Contains(asked.Text, text) {
			w.Errorf("it doesn't say %q: %s", text, asked.Text)
		}
	}
	if len(asked.Mentions) > 0 || slices.ContainsFunc(asked.Links, func(l channelstest.Link) bool { return l.Text == "the docs" }) {
		w.Errorf("the responder's words did something: %+v", asked)
	}
	if !private {
		w.Press(w.Stranger, "Approve", words)
		w.Heard(w.Stranger, "aren’t linked")
	}
	w.Press(w.Account, "Approve", words)
	w.App.Again()
	w.Settle()
	w.Pass()
	w.Press(w.Account, "Approve", words) // the minute is over by now
	if !private {
		w.Press(w.Stranger, "Yes, add the rule")
	}
	if w.added() {
		w.Fatal("it was added before it was confirmed")
	}
	w.Press(w.Account, "Yes, add the rule", words)
	w.App.Again()
	w.Settle()
	w.Pass()
	if !w.added() {
		w.Fatalf("it wasn't added: %q", w.App.Told(w.Account))
	}
	if p := w.Post("Suggested rule", words, "Added by Sam"); p.ID != asked.ID || slices.ContainsFunc(p.Buttons, func(b channelstest.Button) bool { return !b.Dead && b.URL == "" }) {
		w.Errorf("it still asks for something: %+v", p)
	}
	if n := loud(); n != before {
		w.Errorf("%d messages make a sound, and it was %d", n, before)
	}
}

// onCard checks a chat where every new message makes a sound.
func (w *World) onCard(words string, posts int) {
	w.Helper()
	if n := len(w.App.Posts()); n != posts {
		w.Errorf("%d messages came where each makes a sound", n-posts)
	}
	card := w.Post("Photos is down", "Suggested rule", words, "Review the rule")
	if slices.ContainsFunc(card.Buttons, func(b channelstest.Button) bool { return b.Label == "Approve" }) {
		w.Errorf("a card has no room for all there is to check: %+v", card.Buttons)
	}
}

// declines has the person on call decline what's suggested in the console.
func (w *World) declines(i Incident) {
	w.Helper()
	list, err := w.tools.Suggestions(w.Context(), core.SuggestionQuery{IncidentID: i.ID, Open: true})
	w.must(err)
	for _, v := range list {
		_, err := w.tools.AnswerSuggestion(w.Context(), w.User.ID, v.ID, core.SuggestionAnswer{})
		w.must(err)
	}
	w.Pass()
}

// added reports whether the suggested rule is in the list, above the one that asked.
func (w *World) added() bool {
	w.Helper()
	rules, err := w.DB.PolicyRules(w.Context())
	w.must(err)
	return rules[0].Name == "Restart the apps" && rules[1].Name == "Restarts"
}
