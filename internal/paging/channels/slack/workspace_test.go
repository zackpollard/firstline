package slack_test

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/zackpollard/firstline/internal/paging/channels/channelstest"
	"github.com/zackpollard/firstline/internal/paging/channels/slack"
)

type object = map[string]any

const (
	sam, kim = "U0SAM00001", "U0KIM00001"
	self     = "U0BOT00001"
	appToken = "xapp-1-A0FIRSTLINE-1-private-value"
	botToken = "xoxb-private-value"

	incidents, secret, elsewhere, old = "C0INCIDENTS", "C0SECRET001", "C0ELSEWHERE", "C0ARCHIVED1"
)

// room is a channel, or a private chat with the bot.
type room struct {
	ID, Name          string
	Private, Archived bool
	Members           []string // the bot has to be one of them
	With              string   // whose private chat it is
}

type message struct {
	TS, Thread, User, Text, Subtype string
	Room                            *room
	Blocks                          []object
	Preview, Forwarded, Loud        bool
	Names                           bool // Slack makes mentions of names in the text
	Reactions                       []string
}

// workspace is Slack as its documentation describes it: the Web API, Socket Mode, and people. It's
// strict where Slack is, because a refused message tells nobody anything.
type workspace struct {
	mu       sync.Mutex
	last     int64 // the newest ID, in microseconds
	next     int
	rooms    []*room
	posts    []*message
	told     map[string][]string
	line     *websocket.Conn
	lines    int
	tickets  map[string]bool
	waiting  map[string]bool      // envelopes that nobody confirmed
	triggers map[string]trigger   // forms that can still be opened
	replies  map[string]*response // addresses for the answer to a command
	again    func()
	late     int
	status   int
	requests int
	called   []string

	app struct { // what its manifest says
		Settings struct {
			Socket        bool `json:"socket_mode_enabled"`
			Subscriptions struct {
				Events []string `json:"bot_events"`
			} `json:"event_subscriptions"`
			Interactivity struct {
				On bool `json:"is_enabled"`
			}
		}
		Features struct {
			Home struct {
				On       bool `json:"messages_tab_enabled"`
				ReadOnly bool `json:"messages_tab_read_only_enabled"`
			} `json:"app_home"`
			Commands []struct {
				Command string
				Hint    string `json:"usage_hint"`
			} `json:"slash_commands"`
		}
		OAuth struct{ Scopes struct{ Bot []string } } `json:"oauth_config"`
	}

	// stubborn brings an event that nobody confirmed again: at once, after a minute and after five.
	stubborn bool
	// window is how long a message can be changed, if there's a limit.
	window time.Duration
	// refuse gives the error for a request, if there should be one.
	refuse func(method string, in object) string
	// strict refuses a post under a message that's gone. Slack's documentation doesn't say what
	// happens then. Otherwise the post ends up in the channel.
	strict bool
	// ahead is how far its clock is ahead of ours.
	ahead time.Duration
}

type trigger struct {
	by, form string
	at       time.Time
}
type response struct {
	to   string
	uses int
}

var _ channelstest.App = (*workspace)(nil)

// manifest is the one that people are told to copy.
func manifest() string {
	for _, step := range slack.Definition().Display.Ways[0].Steps {
		if step.Code != nil && step.Code.Label == "App manifest" {
			return step.Code.Text
		}
	}
	return ""
}

func newWorkspace() *workspace {
	s := &workspace{told: map[string][]string{}, tickets: map[string]bool{}, waiting: map[string]bool{}, triggers: map[string]trigger{}, replies: map[string]*response{}}
	if err := json.Unmarshal([]byte(manifest()), &s.app); err != nil {
		panic(err)
	}
	s.rooms = []*room{
		{ID: incidents, Name: "incidents", Members: []string{sam, kim, self}},
		{ID: secret, Name: "secret", Private: true, Members: []string{sam, self}},
		{ID: elsewhere, Name: "elsewhere", Members: []string{sam, kim}},
		{ID: old, Name: "old", Archived: true, Members: []string{sam, self}},
		{ID: "D0SAM00001", With: sam, Members: []string{sam, self}},
		{ID: "D0KIM00001", With: kim, Members: []string{kim, self}},
	}
	return s
}

func (s *workspace) People() (owner, other string) { return sam, kim }

func (s *workspace) id(kind string) string {
	s.next++
	return fmt.Sprintf("%s%d", kind, s.next)
}

// stamp is an ID for a message, which is also when it was sent.
func (s *workspace) stamp() string {
	s.last = max(s.last+1, time.Now().Add(s.ahead).UnixMicro())
	return fmt.Sprintf("%d.%06d", s.last/1e6, s.last%1e6)
}

// private is somebody's chat with the bot. It has the same ID for ever.
func (s *workspace) private(user string) *room {
	n := slices.IndexFunc(s.rooms, func(r *room) bool { return r.With != "" && r.With == user })
	if n < 0 {
		return nil
	}
	return s.rooms[n]
}

func (s *workspace) room(id string) *room {
	if n := slices.IndexFunc(s.rooms, func(r *room) bool { return r.ID == id }); n >= 0 {
		return s.rooms[n]
	}
	return nil
}

func (s *workspace) find(r *room, ts string) *message {
	for _, m := range s.posts {
		if m.Room == r && m.TS == ts {
			return m
		}
	}
	return nil
}

func (s *workspace) thread(r *room, ts string) (in []*message) {
	for _, m := range s.posts {
		if m.Room == r && m.Thread == ts {
			in = append(in, m)
		}
	}
	return in
}

func (s *workspace) may(scope string) bool { return slices.Contains(s.app.OAuth.Scopes.Bot, scope) }

func (r *room) kind() string {
	switch {
	case r.With != "":
		return "im"
	case r.Private:
		return "groups"
	}
	return "channels"
}

// formOnly are the methods that ignore JSON.
var formOnly = []string{"conversations.replies", "users.conversations"}

func (s *workspace) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Host {
	case "wss-primary.slack.com":
		s.listen(w, r)
		return
	case "hooks.slack.com":
		s.respond(w, r)
		return
	case "slack.com":
	default:
		panic("nothing of Slack is at " + r.Host)
	}
	method := strings.TrimPrefix(r.URL.Path, "/api/")
	in := object{}
	raw, _ := io.ReadAll(r.Body)
	if kind := r.Header.Get("Content-Type"); strings.HasPrefix(kind, "application/json") {
		if !slices.Contains(formOnly, method) {
			_ = json.Unmarshal(raw, &in)
		}
	} else {
		form, _ := url.ParseQuery(string(raw))
		for k := range form {
			in[k] = form.Get(k)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests++
	s.called = append(s.called, method)
	w.Header().Set("Date", time.Now().Add(s.ahead).UTC().Format(http.TimeFormat))
	answer := func(v object) { _ = json.NewEncoder(w).Encode(v) }
	refuse := func(why string) { answer(object{"ok": false, "error": why, "token": r.Header.Get("Authorization")}) }
	bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	switch {
	case s.status == http.StatusUnauthorized:
		refuse("invalid_auth")
	case s.status == http.StatusForbidden:
		refuse("missing_scope")
	case s.status != 0:
		w.Header().Set("Retry-After", "45")
		w.WriteHeader(s.status)
		refuse("ratelimited")
	case !strings.Contains(bearer, "private-value"):
		refuse("invalid_auth")
	case (method == "apps.connections.open") != strings.HasPrefix(bearer, "xapp-"):
		refuse("not_allowed_token_type")
	default:
		if s.refuse != nil {
			if why := s.refuse(method, in); why != "" {
				refuse(why)
				return
			}
		}
		out, why := s.api(method, in)
		if why != "" {
			refuse(why)
			return
		}
		out["ok"] = true
		answer(out)
	}
}

func text(v any) string { t, _ := v.(string); return t }

func (s *workspace) api(method string, in object) (out object, refused string) {
	switch method {
	case "auth.test":
		return object{"url": "https://example.slack.com/", "team": "Example", "user": "firstline", "team_id": "T0EXAMPLE1", "user_id": self, "bot_id": "B0BOT00001"}, ""
	case "apps.connections.open":
		if !s.app.Settings.Socket {
			return nil, "access_denied"
		}
		ticket := s.id("ticket-" + "private-value-")
		s.tickets[ticket] = true
		return object{"url": "wss://wss-primary.slack.com/link/?ticket=" + ticket}, ""
	case "users.conversations":
		return s.list(in)
	case "views.open":
		return s.form(in)
	case "conversations.open":
		if !s.may("im:write") {
			return nil, "missing_scope"
		}
		r := s.private(text(in["users"]))
		if r == nil {
			return nil, "user_not_found"
		}
		return object{"channel": object{"id": r.ID}}, ""
	}
	r := s.room(text(in["channel"]))
	switch {
	case r == nil && in["channel"] == nil:
		return nil, "missing_argument"
	case r == nil:
		return nil, "channel_not_found"
	case !slices.Contains(r.Members, self):
		return nil, "not_in_channel"
	}
	switch method {
	case "conversations.history", "conversations.replies":
		if !s.may(r.kind() + ":history") {
			return nil, "missing_scope"
		}
		return s.read(method, r, in)
	case "reactions.add":
		m := s.find(r, text(in["timestamp"]))
		switch {
		case !s.may("reactions:write"):
			return nil, "missing_scope"
		case m == nil:
			return nil, "message_not_found"
		case slices.Contains(m.Reactions, text(in["name"])):
			return nil, "already_reacted"
		}
		m.Reactions = append(m.Reactions, text(in["name"]))
		return object{}, ""
	case "chat.postMessage", "chat.update", "chat.postEphemeral":
		if !s.may("chat:write") {
			return nil, "missing_scope"
		}
		return s.write(method, r, in)
	}
	return nil, "unknown_method"
}

// list has one channel on each page, because a page may have fewer than one asks for.
func (s *workspace) list(in object) (object, string) {
	var found []object
	for _, kind := range strings.Split(text(in["types"]), ",") {
		scope := map[string]string{"public_channel": "channels:read", "private_channel": "groups:read"}[kind]
		if !s.may(scope) {
			return nil, "missing_scope"
		}
		for _, r := range s.rooms {
			if r.With == "" && r.Private == (kind == "private_channel") && slices.Contains(r.Members, self) && (!r.Archived || in["exclude_archived"] != "true") {
				found = append(found, object{"id": r.ID, "name": r.Name})
			}
		}
	}
	at, _ := strconv.Atoi(text(in["cursor"]))
	out := object{"channels": found[at : at+1], "response_metadata": object{"next_cursor": ""}}
	if at+1 < len(found) {
		out["response_metadata"] = object{"next_cursor": strconv.Itoa(at + 1)}
	}
	return out, ""
}

// record is a message the way events and lists have it.
func (s *workspace) record(m *message) object {
	o := object{"type": "message", "ts": m.TS, "user": m.User, "text": m.Text}
	if m.Subtype != "" {
		o["subtype"] = m.Subtype
	}
	if m.User == self {
		o["bot_id"], o["blocks"] = "B0BOT00001", m.Blocks
	}
	if m.Forwarded {
		o["attachments"] = []object{{"is_share": true, "is_msg_unfurl": true, "text": "docker restart photos", "from_url": "https://example.slack.com/archives/C0ELSEWHERE/p1"}}
	}
	if m.Subtype == "file_share" {
		o["files"] = []object{{"id": "F1", "name": "disk.png"}}
	}
	if m.Thread != "" {
		o["thread_ts"] = m.Thread
		if parent := s.find(m.Room, m.Thread); parent != nil {
			o["parent_user_id"] = parent.User
		}
	} else if in := s.thread(m.Room, m.TS); len(in) > 0 {
		o["thread_ts"], o["reply_count"], o["latest_reply"] = m.TS, len(in), in[len(in)-1].TS
	}
	return o
}

// read has three messages on each page. History starts with the newest, and a thread with the oldest.
func (s *workspace) read(method string, r *room, in object) (object, string) {
	var found []object
	after := func(m *message) bool { return m.TS > cmp.Or(text(in["oldest"]), "0") }
	if method == "conversations.replies" {
		parent := s.find(r, text(in["ts"]))
		if parent == nil {
			return nil, "thread_not_found"
		}
		found = append(found, s.record(parent))
		for _, m := range s.thread(r, parent.TS) {
			if after(m) {
				found = append(found, s.record(m))
			}
		}
	} else {
		for _, m := range slices.Backward(s.posts) {
			if m.Room == r && m.Thread == "" && after(m) {
				found = append(found, s.record(m))
			}
		}
	}
	at, _ := strconv.Atoi(text(in["cursor"]))
	end := min(at+3, len(found))
	out := object{"messages": found[at:end], "has_more": end < len(found)}
	if end < len(found) {
		out["response_metadata"] = object{"next_cursor": strconv.Itoa(end)}
	}
	return out, ""
}

func (s *workspace) write(method string, r *room, in object) (object, string) {
	raw, _ := json.Marshal(in["blocks"])
	var blocks []object
	_ = json.Unmarshal(raw, &blocks)
	if why := wrong(blocks); why != "" {
		return nil, why
	}
	if in["text"] == nil && len(blocks) == 0 {
		return nil, "no_text"
	}
	if r.Archived {
		return nil, "is_archived"
	}
	m := &message{Room: r, User: self, Text: text(in["text"]), Blocks: blocks, Preview: in["unfurl_links"] != false || in["unfurl_media"] != false}
	m.Names = method == "chat.update" && in["parse"] != "none" || in["parse"] == "full" || in["link_names"] == true
	seen := s.look(m)
	thread := text(in["thread_ts"])
	switch method {
	case "chat.postEphemeral":
		user := text(in["user"])
		if !slices.Contains(r.Members, user) {
			return nil, "user_not_in_channel"
		}
		if thread != "" && len(s.thread(r, thread)) == 0 { // it's only shown in a thread that's there
			return object{"message_ts": s.stamp()}, ""
		}
		s.told[user] = append(s.told[user], seen.Text)
		return object{"message_ts": s.stamp()}, ""
	case "chat.update":
		was := s.find(r, text(in["ts"]))
		switch {
		case was == nil || was.Subtype == "tombstone":
			return nil, "message_not_found"
		case was.User != self:
			return nil, "cant_update_message"
		case len(m.Text) > 4000:
			return nil, "msg_too_long"
		case s.window > 0 && time.Since(sent(was.TS)) > s.window:
			return nil, "edit_window_closed"
		case rich(was.Blocks) && !rich(blocks):
			return nil, "block_mismatch"
		}
		was.Text, was.Blocks, was.Names = m.Text, blocks, m.Names // nobody hears that
		s.brings("message_changed", was, r)
		return object{"channel": r.ID, "ts": was.TS}, ""
	}
	if parent := s.find(r, thread); parent != nil {
		if parent.Thread != "" {
			return nil, "cannot_reply_to_message" // a reply can't have replies
		}
		m.Thread = thread
	} else if thread != "" && s.strict {
		return nil, "thread_not_found"
	}
	m.TS = s.stamp()
	m.Loud = r.With != "" || len(seen.Mentions) > 0
	s.posts = append(s.posts, m)
	s.brings("", m, r)
	return object{"channel": r.ID, "ts": m.TS, "message": s.record(m)}, ""
}

func sent(ts string) time.Time {
	seconds, _ := strconv.ParseFloat(ts, 64)
	return time.Unix(int64(seconds), 0)
}

// brings tells the bot about its own messages too, like Slack does.
func (s *workspace) brings(subtype string, m *message, r *room) {
	e := s.record(m)
	if subtype != "" {
		e = object{"type": "message", "subtype": subtype, "message": e, "ts": s.stamp(), "hidden": true}
	}
	s.event(e, r, false)
}

// event brings a message to the bot, if its manifest asks for those.
func (s *workspace) event(e object, r *room, counts bool) {
	kind := r.kind()
	if !slices.Contains(s.app.Settings.Subscriptions.Events, "message."+kind) || !s.may(kind+":history") {
		return
	}
	e["channel"], e["channel_type"] = r.ID, map[string]string{"im": "im", "groups": "group", "channels": "channel"}[kind]
	s.deliver("events_api", object{"type": "event_callback", "event_id": s.id("Ev"), "event": e}, counts)
}

// deliver brings something in an envelope that has to be confirmed within three seconds.
func (s *workspace) deliver(kind string, payload object, counts bool) {
	var sent []string
	once := func() {
		conn := s.line
		if conn == nil {
			return
		}
		id := s.id("envelope-")
		sent = append(sent, id)
		s.waiting[id] = true
		if counts {
			time.AfterFunc(3*time.Second, func() {
				s.mu.Lock()
				defer s.mu.Unlock()
				if s.waiting[id] {
					s.late++
				}
			})
		}
		raw, _ := json.Marshal(object{"envelope_id": id, "type": kind, "payload": payload, "accepts_response_payload": false})
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			_ = conn.Write(ctx, websocket.MessageText, raw)
		}()
	}
	if counts {
		s.again = once
	}
	once()
	if !s.stubborn || kind != "events_api" {
		return
	}
	heard := func() bool { return slices.ContainsFunc(sent, func(id string) bool { return !s.waiting[id] }) }
	for _, wait := range []time.Duration{3 * time.Second, time.Minute, 5 * time.Minute} {
		time.AfterFunc(wait, func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if !heard() {
				once()
			}
		})
	}
}

// listen takes a line with a ticket, which works once.
func (s *workspace) listen(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	ticket := r.URL.Query().Get("ticket")
	good := s.tickets[ticket] && s.status == 0
	delete(s.tickets, ticket)
	s.mu.Unlock()
	if !good {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer func() { _ = conn.CloseNow() }()
	ctx := context.WithoutCancel(r.Context())
	s.mu.Lock() // so nothing comes before the greeting
	err = wsjson.Write(ctx, conn, object{"type": "hello", "num_connections": 1, "connection_info": object{"app_id": "A0FIRSTLINE"}})
	s.line = conn
	s.lines++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.lines--
		if s.line == conn {
			s.line = nil
		}
	}()
	if err != nil {
		return
	}
	for {
		var m struct {
			ID string `json:"envelope_id"`
		}
		if wsjson.Read(ctx, conn, &m) != nil {
			return
		}
		s.mu.Lock()
		delete(s.waiting, m.ID)
		s.mu.Unlock()
	}
}

// respond takes the answer to a command, five times at most.
func (s *workspace) respond(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests++
	var in struct {
		Type   string `json:"response_type"`
		Text   string
		Blocks []object
	}
	to := s.replies[r.URL.Path]
	if json.NewDecoder(r.Body).Decode(&in) != nil || to == nil || to.uses == 5 || wrong(in.Blocks) != "" || in.Type != "ephemeral" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	to.uses++
	s.told[to.to] = append(s.told[to.to], s.look(&message{Text: in.Text, Blocks: in.Blocks}).Text)
	_, _ = io.WriteString(w, "ok")
}

// form opens a window. The person who pressed then takes a moment to write.
func (s *workspace) form(in object) (object, string) {
	t, ok := s.triggers[text(in["trigger_id"])]
	if !ok {
		return nil, "invalid_trigger_id"
	}
	delete(s.triggers, text(in["trigger_id"]))
	if time.Since(t.at) > 3*time.Second {
		return nil, "expired_trigger_id"
	}
	raw, _ := json.Marshal(in["view"])
	var view struct {
		Type                 string
		Title, Submit, Close struct{ Type, Text string }
		Metadata             string `json:"private_metadata"`
		Blocks               []struct {
			Type    string
			ID      string `json:"block_id"`
			Label   struct{ Type, Text string }
			Element struct {
				Type      string
				ID        string `json:"action_id"`
				Multiline bool
				Max       int `json:"max_length"`
			}
		}
	}
	if json.Unmarshal(raw, &view) != nil || view.Type != "modal" || view.Title.Text == "" || view.Submit.Text == "" || len(view.Blocks) != 1 {
		return nil, "invalid_arguments"
	}
	for _, t := range []string{view.Title.Text, view.Submit.Text, view.Close.Text} {
		if len(t) > 24 {
			return nil, "invalid_arguments"
		}
	}
	b := view.Blocks[0]
	if b.Type != "input" || b.Label.Type != "plain_text" || b.Label.Text == "" || b.Element.Type != "plain_text_input" || b.Element.Max > 3000 || len(view.Metadata) > 3000 {
		return nil, "invalid_arguments"
	}
	id := s.id("V")
	if t.form != "" {
		time.AfterFunc(time.Second, func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.deliver("interactive", object{"type": "view_submission", "user": object{"id": t.by}, "view": object{
				"id": id, "type": "modal", "private_metadata": view.Metadata,
				"state": object{"values": object{b.ID: object{b.Element.ID: object{"type": "plain_text_input", "value": t.form}}}},
			}}, true)
		})
	}
	return object{"view": object{"id": id}}, ""
}

func (s *workspace) Posts() []channelstest.Post {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []channelstest.Post
	for _, m := range s.posts {
		if m.User == self && m.Subtype != "tombstone" {
			p := s.look(m)
			p.ID, p.Thread, p.Loud = m.TS, m.Thread, m.Loud
			p.Room = cmp.Or(m.Room.With, m.Room.ID)
			out = append(out, p)
		}
	}
	return out
}

func (s *workspace) Told(account string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.told[account])
}

// Press sends the ID and the value of the button, and a trigger that can open a form.
func (s *workspace) Press(account, post, label, form string) bool {
	return s.press(account, post, form, func(b element) bool { return b.Text.Text == label && b.URL == "" })
}

func (s *workspace) press(account, post, form string, which func(element) bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.posts {
		if m.TS != post || m.Subtype == "tombstone" || !s.app.Settings.Interactivity.On || !slices.Contains(m.Room.Members, account) {
			continue
		}
		for _, b := range pressable(m.Blocks) {
			if !which(b) {
				continue
			}
			t := s.id("trigger-")
			s.triggers[t] = trigger{account, form, time.Now()}
			s.deliver("interactive", object{
				"type": "block_actions", "trigger_id": t, "user": object{"id": account},
				"container":    object{"type": "message", "message_ts": m.TS, "channel_id": m.Room.ID, "is_ephemeral": false},
				"channel":      object{"id": m.Room.ID},
				"message":      s.record(m),
				"response_url": "https://hooks.slack.com/actions/T0EXAMPLE1/" + t,
				"actions":      []object{{"type": "button", "action_id": b.Action, "value": b.Value, "text": object{"type": "plain_text", "text": b.Text.Text}, "action_ts": s.stamp()}},
			}, true)
			return true
		}
	}
	return false
}

var addresses = regexp.MustCompile(`https?://[^\s<>]+`)

// Say sends a text the way the message field does. An answer to a message is always in its thread.
func (s *workspace) Say(v channelstest.Said) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := cmp.Or(s.room(v.Room), s.private(v.Room))
	m := &message{TS: s.stamp(), Room: r, User: v.Account, Thread: cmp.Or(v.Thread, v.Reply), Forwarded: v.Forwarded}
	if !v.Forwarded {
		m.Text = addresses.ReplaceAllString(strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(v.Text), "<$0>")
	}
	if v.ToBot {
		m.Text = "<@" + self + "> " + m.Text
	}
	if r.With != "" && (!s.app.Features.Home.On || s.app.Features.Home.ReadOnly) {
		return // the bot has no field to write in
	}
	s.posts = append(s.posts, m)
	s.event(s.record(m), r, true)
}

// Command sends one, which works anywhere except in a thread.
func (s *workspace) Command(account, room, words string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.app.Features.Commands) == 0 || !s.may("commands") {
		return
	}
	t := s.id("trigger-")
	path := "/commands/T0EXAMPLE1/" + t
	s.replies[path] = &response{to: account}
	s.deliver("slash_commands", object{"command": s.app.Features.Commands[0].Command, "text": words, "user_id": account, "channel_id": room, "trigger_id": t, "response_url": "https://hooks.slack.com" + path}, true)
}

func (s *workspace) Again() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.again != nil {
		s.again()
	}
}

func (s *workspace) Unconfirmed() int { s.mu.Lock(); defer s.mu.Unlock(); return s.late }
func (s *workspace) Lines() int       { s.mu.Lock(); defer s.mu.Unlock(); return s.lines }
func (s *workspace) Requests() int    { s.mu.Lock(); defer s.mu.Unlock(); return s.requests }

func (s *workspace) Drop() {
	s.mu.Lock()
	conn := s.line
	s.mu.Unlock()
	if conn != nil {
		_ = conn.CloseNow()
	}
}

func (s *workspace) Renew() { s.hangUp("refresh_requested") }

// hangUp says so first, and then takes ten seconds.
func (s *workspace) hangUp(reason string) {
	s.mu.Lock()
	conn := s.line
	s.mu.Unlock()
	if conn == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = wsjson.Write(ctx, conn, object{"type": "disconnect", "reason": reason, "debug_info": object{"host": "wss-111.slack.com"}})
	time.AfterFunc(10*time.Second, func() { _ = conn.CloseNow() })
}

func (s *workspace) Fail(status int) { s.mu.Lock(); defer s.mu.Unlock(); s.status = status }

// Remove leaves a placeholder if the message has replies, and they stay.
func (s *workspace) Remove(ts string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for n, m := range s.posts {
		if m.TS != ts {
			continue
		}
		if len(s.thread(m.Room, ts)) > 0 {
			m.Subtype, m.User, m.Text, m.Blocks = "tombstone", "USLACKBOT", "This message was deleted.", nil
			return
		}
		s.posts = slices.Delete(s.posts, n, n+1)
		return
	}
}

// RemoveThread isn't possible in Slack.
func (s *workspace) RemoveThread(string) bool { return false }
