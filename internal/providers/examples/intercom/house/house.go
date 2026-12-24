// Package house is the other side of the intercom in a test: the service, and the people in the
// house. A fake of a real app looks like this one.
package house

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/zackpollard/firstline/internal/paging/channels/channelstest"
)

// Key is the one that the example of the intercom has.
const Key = "private-value"

type button struct {
	Label, Value, URL string
	Asks, Done        bool
}

// message is in a thread that has the ID of the one it hangs from.
type message struct {
	Room, Thread, ID, Reply, Text, Code, Ring string
	Buttons                                   []button
}

type event struct {
	Type      string    `json:"type"`
	ID        string    `json:"id"`
	By        string    `json:"by"`
	Room      string    `json:"room"`
	Thread    string    `json:"thread"`
	Message   string    `json:"message"`
	Reply     string    `json:"reply"`
	Text      string    `json:"text"`
	Button    string    `json:"button"`
	Form      string    `json:"form"`
	Forwarded bool      `json:"forwarded"`
	ToBot     bool      `json:"toBot"`
	at        time.Time // when it was said
}

type House struct {
	mu       sync.Mutex
	next     int
	posts    []message
	threads  map[string]bool // false for one that was deleted
	told     map[string][]string
	said     []event
	presses  map[string]string // to who did
	last     event
	waiting  map[string]bool // for a confirmation
	late     int
	line     *websocket.Conn
	lines    int
	status   int
	requests int
}

var _ channelstest.App = (*House)(nil)

func New() *House {
	return &House{threads: map[string]bool{}, told: map[string][]string{}, presses: map[string]string{}, waiting: map[string]bool{}}
}

func (h *House) People() (owner, other string) { return "@sam", "@kim" }

func (h *House) id(kind string) string {
	h.next++
	return fmt.Sprintf("%s-%d", kind, h.next)
}

func (h *House) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Host == "line.intercom.invalid" {
		h.listen(w, r)
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.requests++
	if h.status != 0 {
		w.Header().Set("Retry-After", "45")
		w.WriteHeader(h.status)
		_, _ = fmt.Fprint(w, Key) // a service can repeat what it was given
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+Key && !strings.HasPrefix(r.URL.Path, "/speak/") {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var in struct {
		message
		Name, Press string
		Message     string
		Since       time.Time
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/speak/") {
		h.posts = append(h.posts, message{ID: h.id("post"), Room: "speaker", Text: in.Text, Ring: "everybody"})
		return
	}
	gone := func(what string) {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]string{"gone": what})
	}
	answer := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	at := slices.IndexFunc(h.posts, func(m message) bool { return m.ID == in.ID && in.ID != "" || m.ID == in.Message && in.Message != "" })
	switch strings.TrimPrefix(r.URL.Path, "/api/") {
	case "me":
		answer(map[string]string{"name": "firstline"})
	case "rooms":
		answer([]map[string]string{{"id": "hall", "name": "Hall"}, {"id": "attic", "name": "Attic"}})
	case "line":
		answer(map[string]string{"address": "wss://line.intercom.invalid/?ticket=" + Key})
	case "said":
		if in.Thread != "" && !h.threads[in.Thread] {
			gone("thread")
			return
		}
		found := []event{}
		for _, e := range h.said {
			if e.Room == in.Room && e.Thread == in.Thread && !e.at.Before(in.Since) {
				found = append(found, e)
			}
		}
		answer(found)
	case "tell":
		if by := h.presses[in.Press]; by != "" {
			h.told[by] = append(h.told[by], in.Text)
		}
	case "thread":
		if at < 0 {
			gone("message")
			return
		}
		id := in.Message
		if _, had := h.threads[id]; had || h.posts[at].Thread != "" { // a post has one thread, ever
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		h.threads[id] = true
		answer(map[string]string{"id": id})
	case "pin", "unpin":
		if at < 0 {
			gone("message")
		}
	case "post":
		switch {
		case in.ID != "" && at < 0:
			gone("message")
			return
		case in.ID == "" && in.Thread != "" && !h.threads[in.Thread]:
			gone("thread")
			return
		case len([]rune(in.Text+in.Code)) > 4000 || len(in.Buttons) > 25:
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		for _, b := range in.Buttons {
			if b.Label == "" || !b.Done && (b.Value == "") == (b.URL == "") {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
		}
		if at >= 0 {
			old := h.posts[at]
			in.Room, in.Thread, in.Reply, in.Ring = old.Room, old.Thread, old.Reply, old.Ring // an edit is silent
			h.posts[at] = in.message
		} else {
			in.ID = h.id("post")
			h.posts = append(h.posts, in.message)
		}
		answer(map[string]string{"id": in.ID})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// listen takes one line. Only one bot is there, so another line replaces nothing, which shows in
// Lines.
func (h *House) listen(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	refused := r.URL.Query().Get("ticket") != Key || h.status != 0
	h.mu.Unlock()
	if refused {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer func() { _ = conn.CloseNow() }()
	h.mu.Lock()
	h.line = conn
	h.lines++
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.lines--
		if h.line == conn {
			h.line = nil
		}
	}()
	ctx := context.WithoutCancel(r.Context())
	if wsjson.Write(ctx, conn, event{Type: "welcome"}) != nil {
		return
	}
	for {
		var m struct{ Got string }
		if wsjson.Read(ctx, conn, &m) != nil {
			return
		}
		h.mu.Lock()
		delete(h.waiting, m.Got)
		h.mu.Unlock()
	}
}

// send brings something to the bot, and waits three seconds for its confirmation. What nobody
// listens to is lost.
func (h *House) send(e event) {
	h.mu.Lock()
	h.last = e
	conn := h.line
	if conn != nil {
		h.waiting[e.ID] = true
	}
	h.mu.Unlock()
	if conn == nil {
		return
	}
	time.AfterFunc(3*time.Second, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.waiting[e.ID] {
			h.late++
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = wsjson.Write(ctx, conn, e)
}

func (h *House) Posts() []channelstest.Post {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []channelstest.Post
	for _, m := range h.posts {
		p := channelstest.Post{ID: m.ID, Room: m.Room, Thread: m.Thread, Reply: m.Reply, Text: m.Text, Loud: m.Ring != "" || strings.HasPrefix(m.Room, "@")}
		if m.Code != "" {
			p.Code = []string{m.Code}
		}
		if m.Ring != "" {
			p.Mentions = []string{m.Ring}
		}
		for _, b := range m.Buttons {
			p.Buttons = append(p.Buttons, channelstest.Button{Label: b.Label, URL: b.URL, Dead: b.Done})
		}
		out = append(out, p)
	}
	return out
}

func (h *House) Told(account string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.told[account])
}

func (h *House) Press(account, post, label, form string) bool {
	h.mu.Lock()
	for _, m := range h.posts {
		for _, b := range m.Buttons {
			if m.ID == post && b.Label == label && b.Value != "" && !b.Done && (b.Asks || form == "") {
				e := event{Type: "press", ID: h.id("event"), By: account, Room: m.Room, Thread: m.Thread, Message: m.ID, Button: b.Value, Form: form}
				h.presses[e.ID] = account
				h.mu.Unlock()
				h.send(e)
				return true
			}
		}
	}
	h.mu.Unlock()
	return false
}

func (h *House) Say(s channelstest.Said) {
	h.mu.Lock()
	e := event{Type: "text", ID: h.id("event"), By: s.Account, Room: s.Room, Thread: s.Thread, Reply: s.Reply, Message: h.id("said"), Text: s.Text, Forwarded: s.Forwarded, ToBot: s.ToBot, at: time.Now()}
	h.said = append(h.said, e)
	h.mu.Unlock()
	h.send(e)
}

func (h *House) Again() {
	h.mu.Lock()
	e := h.last
	h.mu.Unlock()
	h.send(e)
}

func (h *House) Unconfirmed() int { h.mu.Lock(); defer h.mu.Unlock(); return h.late }
func (h *House) Lines() int       { h.mu.Lock(); defer h.mu.Unlock(); return h.lines }
func (h *House) Requests() int    { h.mu.Lock(); defer h.mu.Unlock(); return h.requests }

func (h *House) Drop() {
	h.mu.Lock()
	conn := h.line
	h.mu.Unlock()
	if conn != nil {
		_ = conn.CloseNow()
	}
}

func (h *House) Renew() {
	h.mu.Lock()
	conn := h.line
	h.mu.Unlock()
	if conn == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = wsjson.Write(ctx, conn, event{Type: "moving"})
}

func (h *House) Fail(status int) { h.mu.Lock(); defer h.mu.Unlock(); h.status = status }

// Remove leaves the thread of a message.
func (h *House) Remove(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.posts = slices.DeleteFunc(h.posts, func(m message) bool { return m.ID == id })
}

func (h *House) RemoveThread(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.threads[id] = false
	h.posts = slices.DeleteFunc(h.posts, func(m message) bool { return m.Thread == id })
	return true
}
