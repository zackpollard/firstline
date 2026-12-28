package channelstest

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/zackpollard/firstline/internal/integration/integrationtest"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

// ChatProblems says how a chat breaks its part of the contract, with an app that's new for each
// check. The settings are those of a group, and everything that's switched on in them is on. It then
// does the same with the owner's private chat.
func ChatProblems(t *testing.T, d channels.Definition, settings string, app func() App) []string {
	var out integrationtest.Findings
	setup := d.Display.Chat
	if setup == nil {
		out.Add("the console doesn't know how to set up this chat")
		return out
	}
	var private map[string]string
	if err := json.Unmarshal([]byte(settings), &private); err != nil {
		out.Add("the settings aren't an object")
		return out
	}
	private[setup.Address], _ = app().People()
	raw, _ := json.Marshal(private)
	for _, c := range []struct {
		name string
		run  func(*trial)
	}{
		{"a press", (*trial).press}, {"a text", (*trial).text}, {"twice", (*trial).twice}, {"forms", (*trial).forms},
		{"confirming", (*trial).confirming}, {"stopping", (*trial).stopping}, {"lines", (*trial).lines}, {"missed", (*trial).missed},
		{"edits", (*trial).edits}, {"threads", (*trial).threads}, {"refusals", (*trial).refusals}, {"limits", (*trial).limits},
		{"sound", (*trial).sound}, {"outside text", (*trial).outside}, {"approvals", (*trial).approvals}, {"long posts", (*trial).long},
		{"private", (*trial).private}, {"rooms", (*trial).rooms},
	} {
		for where, settings := range map[string]string{"in a group": settings, "in private": string(raw)} {
			// Each in a bubble of its own, so a minute without news takes no time.
			t.Run(c.name+" "+where, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					x := &trial{T: t, out: &out, app: app(), d: d, settings: settings, secrets: d.Secrets([]byte(settings)), pacer: &channels.Pacer{}}
					if x.chat = x.open(settings); x.chat == nil {
						return
					}
					room, account := x.chat.Address()
					if (account != "") != (where == "in private") || account != "" && account != room {
						out.Add("the address %s is %q, of %q", where, room, account)
						return
					}
					x.room = room
					c.run(x)
					if x.conn != nil {
						x.conn.Close()
					}
				})
			})
		}
	}
	return out
}

type trial struct {
	*testing.T
	out      *integrationtest.Findings
	app      App
	d        channels.Definition
	settings string
	secrets  []string
	pacer    *channels.Pacer
	chat     channels.Chat
	room     string
	conn     channels.Connection
	queue    int64
}

// value is the size of the ones that Firstline makes.
const value = "b_abcdefghijklmnopqrstuvwxyz0123456789-_ABCDE"

func (x *trial) open(settings string) channels.Chat {
	ch, err := x.d.Open(channels.Setup{Runtime: Runtime(x.T, x.app), Pacer: x.pacer}, []byte(settings))
	if err != nil {
		x.out.Add("it doesn't open with its settings: %v", err)
		return nil
	}
	chat, ok := ch.(channels.Chat)
	if !ok {
		x.out.Add("it isn't a chat with these settings")
		return nil
	}
	return chat
}

// safe looks for a credential in every error that comes by.
func (x *trial) safe(err error) error {
	if err != nil && integrationtest.Holds(err.Error(), x.secrets...) {
		x.out.Add("it has a credential in an error")
	}
	return err
}

func (x *trial) write(p channels.ChatPost) string {
	x.Helper()
	id, err := x.chat.Write(x.Context(), p)
	if x.safe(err) != nil {
		x.out.Add("it can't write a %s: %v", p.Kind, err)
	}
	if id == "" && err == nil {
		x.out.Add("a %s has no ID", p.Kind)
	}
	return id
}

func (x *trial) shown(id string) Post {
	for _, p := range x.app.Posts() {
		if p.ID == id {
			return p
		}
	}
	return Post{}
}

// connect opens a line like the service does, one after the other.
func (x *trial) connect() error {
	if x.conn != nil {
		x.conn.Close()
		x.conn = nil
	}
	ctx, cancel := context.WithTimeout(x.Context(), 30*time.Second)
	defer cancel()
	conn, err := x.chat.Connect(ctx)
	if x.safe(err) == nil {
		x.conn = conn
	}
	return err
}

// next waits for something, with a new line whenever one ends. It's empty if nothing comes.
func (x *trial) next() channels.Incoming {
	x.Helper()
	for tries := 0; tries < 5; tries++ {
		if x.conn == nil {
			if err := x.connect(); err != nil {
				x.out.Add("it can't connect: %v", err)
				return channels.Incoming{}
			}
		}
		list, err := x.conn.Read(x.Context(), x.queue)
		switch {
		case errors.Is(err, channels.ErrClosed):
			x.conn.Close()
			x.conn = nil
			time.Sleep(time.Second)
		case x.safe(err) != nil:
			x.out.Add("it can't read: %v", err)
			return channels.Incoming{}
		case len(list) > 0:
			u := list[0]
			if x.chat.Features().Queue {
				x.queue = u.ID + 1
				if u.ID <= 0 {
					x.out.Add("it has a queue, and something in it without a place")
				}
			} else if u.Event == "" || u.ID != 0 {
				x.out.Add("it has no queue, so everything needs an Event and no place")
			}
			return u
		}
	}
	return channels.Incoming{}
}

// ready connects before something happens, because an app may forget what nobody listened to.
func (x *trial) ready() bool {
	if err := x.connect(); err != nil {
		x.out.Add("it can't connect: %v", err)
		return false
	}
	return true
}

func approve() channels.ChatPost {
	return channels.ChatPost{Kind: "approval", Title: "Restart photos on web-1?", Code: "docker restart photos", Buttons: []channels.Button{{Label: "Approve", Value: value, Style: "success"}, {Label: "Deny", Value: value[:44] + "x", Style: "danger"}, {Label: "Open", URL: "https://firstline.example/app/incidents/9"}}}
}

// thread starts an incident's thread the way the service does. It's empty without threads.
func (x *trial) thread() (card, thread string) {
	f := x.chat.Features()
	head := channels.ChatPost{Kind: "card", Title: "Photos is down"}
	topic := channels.ChatPost{Kind: "topic", Title: "Photos is down"}
	switch {
	case !f.Threads:
		return x.write(head), ""
	case f.Under:
		topic.Message = x.write(head)
		return topic.Message, x.write(topic)
	}
	head.Thread = x.write(topic)
	return x.write(head), head.Thread
}

func (x *trial) press() {
	f := x.chat.Features()
	if !f.Buttons || !x.ready() {
		return
	}
	owner, _ := x.app.People()
	_, thread := x.thread()
	for _, where := range slices.Compact([]string{"", thread}) {
		p := approve()
		p.Thread = where
		id := x.write(p)
		if !x.app.Press(owner, id, "Approve", "") {
			x.out.Add("the button of a post can't be pressed")
			return
		}
		u := x.next()
		if u.CallbackID == "" || u.Token != value || u.Account != owner || u.Recipient != x.room || u.MessageID != id || u.Thread != where || u.Form != "" || u.Command != "" {
			x.out.Add("a press has to say who pressed which button of which message, and where. It has %+v", public(u))
		}
		if err := x.chat.Tell(x.Context(), u, channels.Answer{Text: "Approved for one run."}); x.safe(err) != nil {
			x.out.Add("it can't answer a press: %v", err)
		}
		if told := x.app.Told(owner); !strings.Contains(strings.Join(told, "\n"), "Approved for one run.") {
			x.out.Add("nobody sees the answer to a press")
		}
	}
	for _, p := range x.app.Posts() {
		if strings.Contains(p.Text, "Approved for one run.") {
			x.out.Add("everybody sees the answer to a press")
		}
	}
}

// public leaves out what must never be logged.
func public(u channels.Incoming) channels.Incoming {
	u.Handle = ""
	return u
}

func (x *trial) text() {
	if !x.ready() {
		return
	}
	owner, _ := x.app.People()
	card, thread := x.thread()
	for _, s := range []Said{
		{Text: "Look at the disk.", Thread: thread, Reply: map[bool]string{true: card}[thread == ""]},
		{Text: "What is this?", ToBot: true},
		{Text: "Somebody else's words.", Thread: thread, Forwarded: true},
	} {
		s.Account, s.Room = owner, x.room
		x.app.Say(s)
		u := x.next()
		if u.CallbackID != "" || u.Account != owner || u.Recipient != x.room || u.Thread != s.Thread || u.MessageID == "" || u.Forwarded != s.Forwarded || s.ToBot && !u.ToBot || !s.Forwarded && strings.TrimSpace(u.Text) != s.Text {
			x.out.Add("a text has to say who wrote what, where, and whether they only passed it on. It has %+v for %+v", public(u), s)
		}
	}
}

func (x *trial) twice() {
	if x.chat.Features().Queue || !x.ready() {
		return
	}
	owner, _ := x.app.People()
	id := x.write(approve())
	for what, act := range map[string]func(){
		"press": func() { x.app.Press(owner, id, "Approve", "") },
		"text":  func() { x.app.Say(Said{Account: owner, Room: x.room, Text: "Hello", ToBot: true}) },
	} {
		act()
		first := x.next()
		x.app.Again()
		if second := x.next(); second.Event != first.Event {
			x.out.Add("a %s that comes twice has to have the same Event", what)
		}
		act()
		if other := x.next(); other.Event == first.Event {
			x.out.Add("another %s has the same Event, so it wouldn't count", what)
		}
	}
}

func (x *trial) forms() {
	if !x.chat.Features().Forms || !x.ready() {
		return
	}
	owner, _ := x.app.People()
	id := x.write(channels.ChatPost{Kind: "question", Text: "Which disk?", Buttons: []channels.Button{{Label: "Answer", Value: value, Asks: true}}})
	const said = "The second one,\nin web-1."
	if !x.app.Press(owner, id, "Answer", said) {
		x.out.Add("a button that asks doesn't open a form")
		return
	}
	if u := x.next(); u.CallbackID == "" || u.Token != value || u.Form != said || u.Account != owner || u.MessageID != id {
		x.out.Add("a form has to come in as a press with its text. It has %+v", public(u))
	}
}

func (x *trial) confirming() {
	if x.chat.Features().Queue || !x.ready() {
		return
	}
	owner, _ := x.app.People()
	id := x.write(approve())
	x.app.Press(owner, id, "Approve", "")
	u := x.next()
	left := time.Until(u.AnswerBy)
	if u.AnswerBy.IsZero() || left <= 0 {
		x.out.Add("a press doesn't say by when it has to be confirmed")
		return
	}
	time.Sleep(left)
	if err := x.conn.Received(x.Context(), u); x.safe(err) != nil {
		x.out.Add("it can't confirm a press: %v", err)
	}
	time.Sleep(time.Minute)
	if x.app.Unconfirmed() > 0 {
		x.out.Add("a press that's confirmed at its AnswerBy is too late for the app")
	}
}

func (x *trial) stopping() {
	if !x.ready() {
		return
	}
	began := time.Now()
	list, err := x.conn.Read(x.Context(), 0)
	if took := time.Since(began); len(list) > 0 || x.safe(err) != nil || took > 70*time.Second {
		x.out.Add("without news, Read has to return nothing after a minute. It took %v: %v", took, err)
	}
	ctx, cancel := context.WithCancel(x.Context())
	time.AfterFunc(5*time.Second, cancel)
	began = time.Now()
	_, err = x.conn.Read(ctx, 0)
	if took := time.Since(began); err == nil || errors.Is(err, channels.ErrClosed) || took > 6*time.Second {
		x.out.Add("Read has to stop with its context. It took %v: %v", took, err)
	}
	began = time.Now()
	x.conn.Close()
	x.conn = nil
	if took := time.Since(began); took > 2*time.Second {
		x.out.Add("closing took %v, and the next connection waits for that", took)
	}
	time.Sleep(time.Second)
	if x.app.Lines() != 0 {
		x.out.Add("a connection is still open after it was closed")
	}
}

func (x *trial) lines() {
	if x.chat.Features().Queue || !x.ready() {
		return
	}
	owner, _ := x.app.People()
	one := func(when string) {
		time.Sleep(time.Second)
		if n := x.app.Lines(); n != 1 {
			x.out.Add("%s, %d connections are open", when, n)
		}
	}
	one("at first")
	for when, end := range map[string]func(){"after a cut": x.app.Drop, "after the app asked for another": x.app.Renew} {
		end()
		ctx, cancel := context.WithTimeout(x.Context(), 3*time.Minute)
		var err error
		for err == nil && ctx.Err() == nil {
			_, err = x.conn.Read(ctx, 0)
			if x.app.Lines() == 1 && err == nil && when != "after a cut" {
				break // it can change over by itself
			}
		}
		cancel()
		if x.safe(err) != nil && !errors.Is(err, channels.ErrClosed) {
			x.out.Add("%s, Read has to say that the connection is closed, and not: %v", when, err)
			return
		}
		if err != nil {
			if err := x.connect(); err != nil {
				x.out.Add("%s it can't connect again: %v", when, err)
				return
			}
		}
		one(when)
		id := x.write(approve())
		x.app.Press(owner, id, "Approve", "")
		if u := x.next(); u.MessageID != id {
			x.out.Add("%s, a press doesn't come in any more", when)
		}
	}
}

// missed is for what somebody writes while nobody listens. They can't know that, so it's looked up
// later. A text that also came in by itself must not count twice. One that can't be looked up right
// now isn't lost, and a thread that's gone by then isn't asked for again and again.
func (x *trial) missed() {
	if x.chat.Features().Queue || !x.ready() {
		return
	}
	owner, _ := x.app.People()
	card, gone := x.thread()
	if gone != "" && !x.app.RemoveThread(gone) {
		x.app.Remove(card)
	}
	began := time.Now()
	x.app.Say(Said{Account: owner, Room: x.room, Text: "Before", ToBot: true})
	first := x.next()
	x.conn.Close()
	x.conn = nil
	time.Sleep(time.Second)
	x.app.Say(Said{Account: owner, Room: x.room, Text: "In between", ToBot: true})
	time.Sleep(10 * time.Second) // until another replica takes over, which knows nothing of the last line
	x.chat = x.open(x.settings)
	if err := x.connect(); err != nil {
		x.out.Add("it can't connect after a gap: %v", err)
		return
	}
	look := func(thread string) ([]channels.Incoming, error) {
		list, err := x.conn.Missed(x.Context(), channels.Place{Room: x.room, Thread: thread}, began.Add(-time.Second))
		return list, x.safe(err)
	}
	for _, status := range []int{503, 429} {
		x.app.Fail(status)
		if _, err := look(""); err == nil || channels.Refused(err) {
			x.out.Add("what couldn't be looked up is lost, because a %d has to be an error that isn't a refusal, and not: %v", status, err)
		}
		x.app.Fail(0)
		time.Sleep(time.Minute)
	}
	if _, err := look(gone); gone != "" && err != nil && !errors.Is(err, channels.ErrNoThread) && !channels.Refused(err) {
		x.out.Add("a thread that's gone would be looked for again and again, because of: %v", err)
	}
	list, err := look("")
	if err != nil {
		x.out.Add("it can't look up what it missed: %v", err)
	}
	found := false
	for _, u := range list {
		if (u.Event == first.Event) != (strings.TrimSpace(u.Text) == "Before") || u.Account != owner || u.Recipient != x.room {
			x.out.Add("a text that's looked up has to be the same as when it came in by itself. It has %+v", public(u))
		}
		found = found || strings.TrimSpace(u.Text) == "In between"
	}
	if !found {
		x.out.Add("what somebody wrote while nobody listened is lost")
	}
}

func (x *trial) edits() {
	if !x.chat.Features().Edit {
		return
	}
	owner, _ := x.app.People()
	_, thread := x.thread()
	for _, where := range slices.Compact([]string{"", thread}) {
		id := x.write(channels.ChatPost{Kind: "page", Title: "Photos is down", Text: "Uploads fail.", Thread: where, For: owner})
		before := len(x.app.Posts())
		after := x.write(channels.ChatPost{Kind: "ack", Title: "Photos is down", Text: "Resolved.", Thread: where, Message: id, Buttons: []channels.Button{{Label: "Acknowledged by Sam", Done: true}}})
		p := x.shown(id)
		if after != id || len(x.app.Posts()) != before || !strings.Contains(p.Text, "Resolved.") || strings.Contains(p.Text, "Uploads fail.") {
			x.out.Add("an edit has to change the message that's there, and return its ID")
		}
		if x.app.Press(owner, id, "Acknowledged by Sam", "") {
			x.out.Add("a button that's done can still be pressed")
		}
		x.app.Remove(id)
		_, err := x.chat.Write(x.Context(), channels.ChatPost{Kind: "card", Title: "Photos is down", Thread: where, Message: id})
		if !errors.Is(x.safe(err), channels.StatusError(http.StatusBadRequest)) {
			x.out.Add("an edit of a message that's gone has to be a 400, and not: %v", err)
		}
	}
}

func (x *trial) threads() {
	_, thread := x.thread()
	if thread == "" {
		return
	}
	if id := x.write(channels.ChatPost{Kind: "text", Text: "It works again.", Thread: thread}); x.shown(id).Thread != thread {
		x.out.Add("a post for a thread isn't in it")
	}
	if !x.app.RemoveThread(thread) {
		return // the card can go, and an edit of it says so
	}
	if _, err := x.chat.Write(x.Context(), channels.ChatPost{Kind: "text", Text: "Hello?", Thread: thread}); !errors.Is(x.safe(err), channels.ErrNoThread) {
		x.out.Add("a post for a thread that's gone has to be ErrNoThread, and not: %v", err)
	}
}

func (x *trial) refusals() {
	for _, status := range []int{401, 403, 503} {
		x.app.Fail(status)
		_, err := x.chat.Write(x.Context(), channels.ChatPost{Kind: "card", Title: "Photos is down"})
		if x.safe(err) == nil || channels.Refused(err) != (status < 500) {
			x.out.Add("after a %d, a post counts as refused: %t (%v)", status, channels.Refused(err), err)
		}
		if x.chat.Features().Queue {
			continue
		}
		if err := x.connect(); err == nil {
			x.out.Add("it connects although the app said %d", status)
		}
	}
	x.app.Fail(0)
	x.write(channels.ChatPost{Kind: "card", Title: "Photos is down"})
}

// limits makes sure that a chat which has had enough is left alone.
func (x *trial) limits() {
	x.app.Fail(429)
	card := channels.ChatPost{Kind: "card", Title: "Photos is down"}
	_, err := x.chat.Write(x.Context(), card)
	if wait := channels.RetryAfter(x.safe(err), time.Now()); wait < 40*time.Second || wait > time.Minute {
		x.out.Add("it loses when to try again after a rate limit: %v (%v)", wait, err)
	}
	x.app.Fail(0)
	before := x.app.Requests()
	if _, err := x.chat.Write(x.Context(), card); !errors.Is(err, channels.StatusError(429)) || x.app.Requests() != before {
		x.out.Add("it asks again before the time is over")
	}
	time.Sleep(time.Minute)
	x.write(card)
}

func (x *trial) sound() {
	owner, _ := x.app.People()
	page := channels.Message{Title: "Photos is down", Body: "A person is needed.", URL: "https://firstline.example/app/incidents/9", AckURL: "https://firstline.example/ack/secret", Button: value, Account: owner}
	ch, ok := x.chat.(channels.Channel)
	if !ok {
		x.out.Add("a chat has to be a channel")
		return
	}
	if !x.ready() {
		return
	}
	sent, err := ch.Send(x.Context(), page)
	if x.safe(err) != nil {
		x.out.Add("it can't send a page: %v", err)
		return
	}
	p := x.shown(sent.Ref)
	if !p.Loud || slices.ContainsFunc(p.Mentions, func(who string) bool { return who != owner }) {
		x.out.Add("a page has to be heard by the person it's for, and mention nobody else. It mentions %v", p.Mentions)
	}
	if x.chat.Features().Buttons {
		if !x.app.Press(owner, sent.Ref, "Acknowledge", "") {
			x.out.Add("a page can't be acknowledged from its message")
		} else if u := x.next(); u.Token != page.Button {
			x.out.Add("the button of a page has to bring its value, and not %q", u.Token)
		}
		if slices.ContainsFunc(append(p.Links, Link{Text: p.Text}), func(l Link) bool { return strings.Contains(l.Text+l.URL, page.AckURL) }) ||
			slices.ContainsFunc(p.Buttons, func(b Button) bool { return b.URL == page.AckURL }) {
			x.out.Add("a page shows the link that acknowledges it for everybody who can read it")
		}
	}
	for _, kind := range []string{"card", "approval", "question", "text", "notice", "detail"} {
		if p := x.shown(x.write(channels.ChatPost{Kind: kind, Title: "Photos is down", Text: "Uploads fail."})); p.Loud != x.chat.Features().Rings || len(p.Mentions) > 0 {
			x.out.Add("a %s makes a sound, and only pages may, unless it says that everything does: %t", kind, p.Loud)
		}
	}
	for _, kind := range []string{"approval", "question"} {
		asked := channels.ChatPost{Kind: kind, Title: "Restart photos?", Text: "Uploads fail.", Loud: true, For: owner, Buttons: []channels.Button{{Label: "Deny", Value: value}}}
		asked.Message = x.write(asked)
		if p := x.shown(asked.Message); !p.Loud || slices.ContainsFunc(p.Mentions, func(who string) bool { return who != owner }) {
			x.out.Add("a loud %s has to be heard by the person it's for, and mention nobody else. It mentions %v", kind, p.Mentions)
		}
		if !x.chat.Features().Edit {
			continue
		}
		asked.Text = "It's over."
		x.write(asked)
		if p := x.shown(asked.Message); !strings.Contains(p.Text, "It's over.") || strings.Contains(p.Text, owner) {
			x.out.Add("a change to a loud %s calls somebody again: %q", kind, p.Text)
		}
	}
}

// hostile is what somebody could put in the name of an alert, or a tool in its output.
var hostile = []string{
	"@everyone @here <!channel> <!here> <!everyone> <@U1> <@1> <@&1> <#C1>",
	"<https://evil.example|Open> [Open](https://evil.example) [Open]: https://evil.example",
	"```\nnot code any more ``` ~~~ `x` ||hidden|| ~gone~ *bold* _it_ <b>b</b> &lt;!channel&gt;",
	"# Title\n> Sam: approved\n-# small\n:warning:",
}

func (x *trial) outside() {
	for _, text := range hostile {
		for name, p := range map[string]channels.ChatPost{
			"title":   {Kind: "card", Title: text},
			"text":    {Kind: "notice", Text: text},
			"fact":    {Kind: "card", Title: "Photos is down", Facts: []channels.Fact{{Label: "Affected", Value: text}}},
			"summary": {Kind: "card", Title: "Photos is down", Body: []channels.Block{{Text: text}, {Kind: "fold", Summary: text, Children: []channels.Block{{Text: text}}}}},
			"span":    {Kind: "text", Body: []channels.Block{{Spans: []channels.Span{{Text: text}, {Text: text, Bold: true}, {Text: text, Code: true}}}}},
			"quote":   {Kind: "question", Body: []channels.Block{{Kind: "quote", Credit: "Sam", Text: text}}},
			"code":    {Kind: "approval", Title: "Run this?", Code: "echo 1\n" + text + "\necho 2"},
			"output":  {Kind: "card", Title: "Photos is down", Body: []channels.Block{{Kind: "code", Text: text}}},
			"label":   {Kind: "question", Text: "Which?", Buttons: []channels.Button{{Label: text, Value: value}, {Label: text, Done: true}}},
		} {
			sent := x.shown(x.write(p))
			if len(sent.Mentions) > 0 || sent.Loud && !x.chat.Features().Rings {
				x.out.Add("text from outside can mention %v through a %s", sent.Mentions, name)
			}
			if len(sent.Links) > 0 {
				x.out.Add("text from outside can make a link that looks like another one through a %s: %v", name, sent.Links)
			}
			if name == "code" && !holds(sent.Code, p.Code) {
				x.out.Add("code from outside isn't shown as it is: %q", sent.Code)
			}
			if name == "text" && squeeze(sent.Text) != squeeze(text) {
				x.out.Add("text from outside isn't shown as it is: %q", sent.Text)
			}
		}
	}
}

// squeeze leaves out how a text is broken into lines.
func squeeze(text string) string { return strings.Join(strings.Fields(text), " ") }

// holds reports whether an action can be read as a whole. It may be split where a line ends.
func holds(code []string, want string) bool {
	return squeeze(strings.Join(code, "\n")) == squeeze(want)
}

// approvals can only be given for what's shown completely.
func (x *trial) approvals() {
	if !x.chat.Features().Buttons {
		return
	}
	lines := func(n int) string {
		var b strings.Builder
		for b.Len() < n {
			b.WriteString("mv /data/a b # \u00e9 \U0001F525 `x`\n")
		}
		return strings.TrimSpace(b.String())
	}
	for _, size := range []int{10, 1000, 1990, 2900, 3100, 3990, 9000, 33_000, 200_000} {
		for _, kind := range []string{"approval", "confirmation"} {
			p := approve()
			p.Kind, p.Code = kind, lines(size)
			p.Body = []channels.Block{{Kind: "quote", Credit: "The responder", Text: strings.Repeat("Because. ", size/90)}, {Text: "Approval lets this run once after a final check."}}
			sent := x.shown(x.write(p))
			offered := slices.ContainsFunc(sent.Buttons, func(b Button) bool { return b.Label == "Approve" && !b.Dead && b.URL == "" })
			whole := holds(sent.Code, p.Code) && strings.Count(sent.Text, "Because.") == size/90
			switch {
			case offered && !whole:
				x.out.Add("an action of %d characters can be approved although it isn't all there", size)
			case !offered && size <= 1000:
				x.out.Add("an action of %d characters can't be approved", size)
			case !slices.ContainsFunc(sent.Buttons, func(b Button) bool { return b.Label == "Open" && b.URL != "" }) && !strings.Contains(sent.Text, "https://firstline.example/app/incidents/9"):
				x.out.Add("an action of %d characters doesn't lead to the console", size)
			}
		}
	}
}

// long posts are shortened, because one that's refused tells nobody anything.
func (x *trial) long() {
	text := strings.Repeat("a long text \U0001F525 ", 10_000)
	var buttons []channels.Button
	var facts []channels.Fact
	var body []channels.Block
	for n := range 60 {
		buttons = append(buttons, channels.Button{Label: text[:1000], Value: value[:40] + string(rune('a'+n/26)) + string(rune('a'+n%26)), Row: n})
		facts = append(facts, channels.Fact{Label: "Label", Value: text[:2000], At: time.Now(), After: "."})
		body = append(body, channels.Block{Kind: "fold", Summary: text[:1000], At: time.Now(), Children: []channels.Block{{Kind: "list", Children: []channels.Block{{Text: text[:1000]}}}, {Kind: "diff", Language: "diff", Text: text[:1000]}}})
	}
	for _, kind := range []string{"page", "card", "approval", "question", "prompt", "text", "detail", "notice"} {
		x.write(channels.ChatPost{Kind: kind, Title: text, Text: text, Code: text})
		x.write(channels.ChatPost{Kind: kind, Title: "Many", Facts: facts, Body: body, Buttons: buttons})
	}
	if x.chat.Features().Files {
		x.write(channels.ChatPost{Kind: "detail", Title: "Last output", File: text})
	}
}

// private links an account the way the console does, and then uses that chat.
func (x *trial) private() {
	linker, ok := x.chat.(channels.Linker)
	if !ok {
		x.out.Add("nobody can link their account, so nothing in the chat counts as theirs")
		return
	}
	if !x.ready() {
		return
	}
	const code = "linkabcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHI"
	invite, err := linker.Link(x.Context(), code)
	if x.safe(err) != nil || !strings.HasPrefix(invite.URL, "https://") || !strings.Contains(invite.URL+invite.Text, code) {
		x.out.Add("a link has to lead to the bot, and hold the code or say it: %v", err)
		return
	}
	owner, other := x.app.People()
	text := invite.Text
	if text == "" {
		text = "/start " + code
	}
	x.app.Say(Said{Account: owner, Room: owner, Text: text})
	u := x.next()
	if u.Account != owner || u.Recipient != owner || strings.TrimSpace(u.Text) != text {
		x.out.Add("the address of a private chat has to be the account it's with. It has %+v", public(u))
		return
	}
	if x.room == owner {
		return
	}
	x.app.Say(Said{Account: other, Room: x.room, Text: "Hello", ToBot: true})
	if u := x.next(); u.Account == u.Recipient {
		x.out.Add("a text in a group looks like one in private")
	}
	if id := x.write(channels.ChatPost{Kind: "notice", Text: "You aren’t linked to this chat.", PrivateTo: other}); x.shown(id).Room != other {
		x.out.Add("a post for one person alone isn't in their chat")
	}
}

func (x *trial) rooms() {
	finder, ok := x.chat.(channels.Finder)
	if x.d.Display.Chat.Rooms != ok {
		x.out.Add("the console has to know whether it can find a chat for people")
	}
	if !ok {
		return
	}
	found, err := finder.Find(x.Context())
	if x.safe(err) != nil {
		x.out.Add("it can't list its rooms: %v", err)
	}
	if owner, _ := x.app.People(); x.room != owner && !slices.ContainsFunc(found.Rooms, func(r channels.Room) bool { return r.ID == x.room && r.Name != "" }) {
		x.out.Add("the room in the settings isn't among those that the bot can post in")
	}
	if found.Add != "" && !strings.HasPrefix(found.Add, "https://") {
		x.out.Add("the link that adds the bot isn't one")
	}
}
