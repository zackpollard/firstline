package discord_test

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/paging/channels/channelstest"
)

const (
	token   = "private-value"
	appID   = "400000000000000001"
	botID   = "400000000000000002" // differs from the app's in old ones
	server  = "300000000000000001"
	room    = "100000000000000001"
	other   = "100000000000000002" // the bot can see this one, and not write in it
	voice   = "100000000000000003"
	sam     = "200000000000000001"
	kim     = "200000000000000002"
	epoch   = 1420070400000
	reading = 1 << 19 // the flag of an app that may read messages
)

const (
	addReactions   = 1 << 6
	viewChannel    = 1 << 10
	sendMessages   = 1 << 11
	attachFiles    = 1 << 15
	readHistory    = 1 << 16
	publicThreads  = 1 << 35
	sendInThreads  = 1 << 38
	allThatIsAsked = addReactions | viewChannel | sendMessages | attachFiles | readHistory | publicThreads | sendInThreads
)

type dict = map[string]any

type part struct {
	Type       int
	Content    string
	Components []part
	Items      []struct {
		Label, Description string
		Expanded           bool
		Components         []part
	}
	Accent    int `json:"accent_color"`
	Style     int
	Label     string
	ID        string `json:"custom_id"`
	URL       string
	Disabled  bool
	File      *struct{ URL string }
	Component *part
	Max       int `json:"max_length"`
}

type form struct {
	Content    string
	Components []part
	Flags      int
	Mentions   *struct {
		Parse   []string
		Users   []string
		Replied bool `json:"replied_user"` // false if it isn't there
	} `json:"allowed_mentions"`
	Reference *struct {
		Message string `json:"message_id"`
		Must    *bool  `json:"fail_if_not_exists"`
	} `json:"message_reference"`
}

type message struct {
	form
	id, channel, author string
	kind                int
	forwarded, file     bool
	loud                bool
	at                  time.Time
}

type branch struct {
	parent, owner             string
	archived, locked, deleted bool
}

type press struct {
	token, by, message, enters string
	kind                       int
	answered                   int // the type of the first answer, or 0
	forOne, over               bool
}

type session struct {
	id      string
	seq     int64
	log     []dict
	line    *wire
	intents int
}

type wire struct {
	conn *websocket.Conn
	out  chan any
	beat time.Time
}

// service is Discord in a test, the way its documentation describes it, with one server and the
// people in it.
type service struct {
	mu       sync.Mutex
	next     int64
	flags    int  // of the app
	alone    bool // the bot isn't in the server
	may      uint64
	names    map[string]string
	commands []string
	messages []*message
	threads  map[string]*branch
	private  map[string]string // the channel of somebody's private chat to them
	told     map[string][]string
	pressed  map[string]*press
	last     func()
	late     int
	sessions []*session
	logins   int // left today
	lastly   time.Time
	resumed  int
	lines    int
	deaf     bool // it doesn't answer heartbeats
	silent   bool // it says hello and nothing more
	hangUp   int  // the code that it answers a login with
	fixed    bool // the flags of the app can't be changed
	status   int
	requests int
	asked    []string
	refuse   func(form) bool
	refused  int
	oldEdits int    // the status for those it had enough of
	limited  string // the start of a request that it answers with limit
	limit    int
	wrong    []string
	window   string // what the last one asked for
}

var _ channelstest.App = (*service)(nil)

func newService() *service {
	return &service{
		flags: reading, may: allThatIsAsked, logins: 1000, names: map[string]string{sam: "Sam", kim: "Kim", botID: "Firstline"},
		threads: map[string]*branch{}, private: map[string]string{}, told: map[string][]string{}, pressed: map[string]*press{},
	}
}

func (s *service) People() (string, string) { return "@" + sam, "@" + kim }

// id is made of the time, like Discord's.
func (s *service) id() string {
	s.next++
	return strconv.FormatInt(max(1, time.Now().UnixMilli()-epoch)<<22+s.next, 10)
}

// wrongly notes what no answer would show, but nobody should do.
func (s *service) wrongly(format string, args ...any) {
	s.wrong = append(s.wrong, fmt.Sprintf(format, args...))
}

type no struct {
	status, code int
}

var (
	unauthorized   = no{401, 0}
	noChannel      = no{404, 10003}
	noMessage      = no{404, 10008}
	noWebhook      = no{404, 10015}
	noInteraction  = no{404, 10062}
	noAccess       = no{403, 50001}
	noPermission   = no{403, 50013}
	badForm        = no{400, 50035}
	wrongKind      = no{400, 50024}
	isArchived     = no{400, 50083}
	hasThread      = no{400, 160004}
	isLocked       = no{400, 160005}
	acknowledged   = no{400, 40060}
	noSharedServer = no{400, 50278}
	noHistory      = no{400, 160002}
	tooFast        = no{429, 0}
	fine           = no{}
)

var userAgent = regexp.MustCompile(`^DiscordBot \(https://\S+, \S+\)$`)

func (s *service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.Host, "gateway") {
		s.gateway(w, r)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests++
	path := strings.TrimPrefix(r.URL.Path, "/api/v10")
	s.asked = append(s.asked, r.Method+" "+path)
	say := func(status int, body any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if status != http.StatusNoContent {
			_ = json.NewEncoder(w).Encode(body)
		}
	}
	reject := func(n no) {
		if n == badForm {
			s.refused++
		}
		say(n.status, dict{"code": n.code, "message": "No, with " + token, "errors": dict{}})
	}
	status := s.status
	if s.limit != 0 && strings.HasPrefix(r.Method+" "+path, s.limited) {
		status = s.limit
	}
	if status != 0 {
		switch status {
		case 429:
			w.Header().Set("Retry-After", "45")
			say(429, dict{"message": "You are being rate limited.", "retry_after": 44.65, "global": false})
		case 403:
			reject(noAccess)
		default:
			reject(no{status, 0})
		}
		return
	}
	open := strings.HasPrefix(path, "/interactions/") || strings.HasPrefix(path, "/webhooks/")
	if r.Host != "discord.com" || !userAgent.MatchString(r.Header.Get("User-Agent")) {
		say(403, "error code: 1010")
		return
	}
	if !open && r.Header.Get("Authorization") != "Bot "+token {
		reject(unauthorized)
		return
	}
	if open && r.Header.Get("Authorization") != "" {
		s.wrongly("the token was sent to %s, which doesn't need it", path)
	}
	raw, file, ok := body(r)
	if !ok {
		reject(badForm)
		return
	}
	answer, n := s.route(r.Method, strings.Split(strings.Trim(path, "/"), "/"), r.URL.Query(), raw, file)
	switch {
	case n != fine:
		reject(n)
	case answer == nil:
		say(http.StatusNoContent, nil)
	default:
		say(http.StatusOK, answer)
	}
}

// body is the JSON of a request, and the name of a file that came with it.
func body(r *http.Request) ([]byte, string, bool) {
	kind := r.Header.Get("Content-Type")
	if strings.HasPrefix(kind, "multipart/form-data") {
		if r.ParseMultipartForm(1<<20) != nil || len(r.MultipartForm.File["files[0]"]) != 1 {
			return nil, "", false
		}
		return []byte(r.FormValue("payload_json")), r.MultipartForm.File["files[0]"][0].Filename, true
	}
	raw, _ := io.ReadAll(r.Body)
	return raw, "", len(raw) == 0 || kind == "application/json"
}

func read[T any](raw []byte) (v T, ok bool) { return v, json.Unmarshal(raw, &v) == nil }

// route takes a request apart. No answer means that it worked and there's nothing to say.
func (s *service) route(method string, path []string, query url.Values, raw []byte, file string) (any, no) {
	is := func(want string) bool {
		parts := strings.Split(want, "/")
		for i, p := range parts {
			if len(parts) != len(path) || p != "*" && p != path[i] {
				return false
			}
		}
		return true
	}
	switch method {
	case "GET":
		switch {
		case is("gateway/bot"):
			return dict{"url": "wss://gateway.discord.gg", "shards": 1, "session_start_limit": dict{"total": 1000, "remaining": s.logins, "reset_after": 14400000, "max_concurrency": 1}}, fine
		case is("applications/@me"):
			return s.app(), fine
		case is("users/@me/guilds"):
			if s.alone {
				return []dict{}, fine
			}
			return []dict{{"id": server, "name": "Home", "permissions": strconv.FormatUint(s.may, 10)}}, fine
		case is("guilds/" + server + "/channels"):
			return []dict{
				{"id": voice, "name": "Talk", "type": 2, "position": 0, "permission_overwrites": []dict{}},
				{"id": other, "name": "general", "type": 0, "position": 2, "permission_overwrites": []dict{{"id": "500000000000000001", "type": 0, "allow": "0", "deny": strconv.Itoa(sendMessages)}}},
				{"id": room, "name": "incidents", "type": 0, "position": 1, "permission_overwrites": []dict{{"id": server, "type": 0, "allow": "0", "deny": strconv.Itoa(sendMessages)}, {"id": botID, "type": 1, "allow": strconv.Itoa(sendMessages), "deny": "0"}}},
			}, fine
		case is("guilds/" + server + "/members/" + botID):
			return dict{"user": dict{"id": botID}, "roles": []string{"500000000000000001"}}, fine
		case is("channels/*"):
			return s.channel(path[1])
		case is("channels/*/permissions/member/" + botID):
			return dict{"permissions": strconv.FormatUint(s.allowed(path[1]), 10)}, fine
		case is("channels/*/messages"):
			return s.said(path[1], query)
		case is("channels/*/messages/*"):
			m, n := s.message(path[1], path[3])
			if n != fine {
				return nil, n
			}
			return s.payload(m, false), fine
		}
	case "POST":
		switch {
		case is("users/@me/channels"):
			in, ok := read[struct {
				ID string `json:"recipient_id"`
			}](raw)
			if !ok || s.names[in.ID] == "" {
				return nil, badForm
			}
			return dict{"id": s.direct(in.ID), "type": 1}, fine
		case is("channels/*/messages"):
			return s.post(path[1], raw, file)
		case is("channels/*/messages/*/threads"):
			return s.branch(path[1], path[3], raw)
		case is("interactions/*/*/callback"):
			return nil, s.answer(path[1], path[2], raw)
		case is("webhooks/" + appID + "/*"):
			return s.follow(path[2], raw)
		}
	case "PATCH":
		switch {
		case is("applications/@me"):
			in, ok := read[struct{ Flags int }](raw)
			if s.fixed || !ok || in.Flags&^(1<<13|1<<15|1<<19) != 0 {
				return nil, badForm
			}
			s.flags = in.Flags
			return s.app(), fine
		case is("channels/*/messages/*"):
			return s.edit(path[1], path[3], raw)
		case is("channels/*"):
			return s.change(path[1], raw)
		case is("webhooks/" + appID + "/*/messages/@original"):
			return s.original(path[2], raw)
		}
	case "PUT":
		switch {
		case is("applications/" + appID + "/commands"):
			return s.learn(raw)
		case is("channels/*/messages/*/reactions/👍/@me"):
			if _, n := s.message(path[1], path[3]); n != fine {
				return nil, n
			}
			if s.allowed(path[1])&(addReactions|readHistory) != addReactions|readHistory {
				return nil, noPermission
			}
			return nil, fine
		}
	}
	s.wrongly("nothing is documented for %s %s", method, strings.Join(path, "/"))
	return nil, no{404, 0}
}

func (s *service) app() dict {
	return dict{"id": appID, "name": "Firstline", "flags": s.flags, "bot": dict{"id": botID, "username": "firstline", "bot": true}}
}

func (s *service) learn(raw []byte) (any, no) {
	list, ok := read[[]struct {
		Name, Description string
		Contexts          []int
	}](raw)
	if !ok || len(list) > 100 {
		return nil, badForm
	}
	s.commands = nil
	for _, c := range list {
		if !regexp.MustCompile(`^[-_a-z0-9]{1,32}$`).MatchString(c.Name) || c.Description == "" || len(c.Description) > 100 || slices.Contains(s.commands, c.Name) {
			return nil, badForm
		}
		if c.Contexts == nil || slices.Contains(c.Contexts, 2) { // all of them if it doesn't say
			s.wrongly("/%s shows up in other people's private chats, where nothing answers", c.Name)
		}
		s.commands = append(s.commands, c.Name)
	}
	return list, fine
}

func (s *service) direct(account string) string {
	for channel, who := range s.private {
		if who == account {
			return channel
		}
	}
	id := "7" + account[1:]
	s.private[id] = account
	return id
}

// allowed is what the bot may do in a channel. A thread goes by its parent.
func (s *service) allowed(channel string) uint64 {
	if s.private[channel] != "" {
		return allThatIsAsked &^ publicThreads
	}
	if t := s.threads[channel]; t != nil {
		channel = t.parent
	}
	if s.may&(1<<3) != 0 {
		return allThatIsAsked | 1<<3
	}
	if channel == other {
		return s.may &^ sendMessages
	}
	return s.may
}

func (s *service) channel(id string) (any, no) {
	t := s.threads[id]
	switch {
	case t != nil && t.deleted, t == nil && id != room && id != other && id != voice && s.private[id] == "":
		return nil, noChannel
	case s.allowed(id)&viewChannel == 0:
		return nil, noAccess
	case t != nil:
		return dict{"id": id, "type": 11, "guild_id": server, "parent_id": t.parent, "owner_id": t.owner, "thread_metadata": dict{"archived": t.archived, "locked": t.locked}}, fine
	case s.private[id] != "":
		return dict{"id": id, "type": 1}, fine
	}
	return dict{"id": id, "type": map[bool]int{true: 2}[id == voice], "guild_id": server}, fine
}

func (s *service) message(channel, id string) (*message, no) {
	if _, n := s.channel(channel); n != fine {
		return nil, n
	}
	if s.allowed(channel)&readHistory == 0 {
		return nil, noAccess
	}
	for _, m := range s.messages {
		if m.id == id && m.channel == channel {
			return m, fine
		}
	}
	return nil, noMessage
}

func number(id string) int64 { n, _ := strconv.ParseInt(id, 10, 64); return n }

func (s *service) said(channel string, query url.Values) (any, no) {
	if _, n := s.channel(channel); n != fine {
		return nil, n
	}
	most := int(number(cmp.Or(query.Get("limit"), "50")))
	if most < 1 || most > 100 {
		return nil, badForm
	}
	list := []dict{}
	if s.allowed(channel)&readHistory == 0 {
		return list, fine
	}
	for _, m := range s.messages {
		if m.channel == channel && number(m.id) > number(query.Get("after")) && len(list) < most {
			list = append(list, s.payload(m, false))
		}
	}
	slices.Reverse(list)
	return list, fine
}

// check says whether Discord would take a message.
func check(f form, file string, was *message) no {
	const embeds, forOne, silent, ofParts = 1 << 2, 1 << 6, 1 << 12, 1 << 15
	may := embeds | silent | ofParts | forOne
	if was != nil {
		may = embeds | ofParts
	}
	if f.Flags&^may != 0 || channels.Characters(f.Content) > 2000 {
		return badForm
	}
	parts := f.Flags&ofParts != 0
	if was != nil && was.Flags&ofParts != 0 {
		parts = true
	}
	if parts && f.Content != "" || f.Content == "" && len(f.Components) == 0 {
		return badForm
	}
	count, text, ids, attached := 0, 0, map[string]bool{}, ""
	var walk func(list []part, in int) bool
	walk = func(list []part, in int) bool {
		for _, p := range list {
			count++
			text += channels.Characters(p.Content)
			ok := false
			switch p.Type {
			case 1:
				ok = in != 1 && len(p.Components) > 0 && len(p.Components) <= 5 && walk(p.Components, 1)
			case 2:
				label := channels.Characters(p.Label)
				ok = in == 1 && label > 0 && label <= 80
				if p.Style == 5 {
					// The documentation doesn't say which addresses it takes. One without a dot is a risk.
					u, err := url.Parse(p.URL)
					ok = ok && p.ID == "" && err == nil && strings.HasPrefix(u.Scheme, "http") && strings.Contains(u.Host, ".") && len(p.URL) <= 512
				} else {
					ok = ok && p.Style >= 1 && p.Style <= 4 && p.URL == "" && p.ID != "" && len(p.ID) <= 100 && !ids[p.ID]
					ids[p.ID] = true
				}
			case 10:
				ok = parts && in != 1 && strings.TrimSpace(p.Content) != ""
			case 13:
				ok = parts && in != 1 && p.File != nil && attached == ""
				if ok {
					attached = p.File.URL
				}
			case 17:
				ok = parts && in == 0 && len(p.Components) > 0 && p.Accent >= 0 && p.Accent <= 0xffffff && walk(p.Components, 17)
			case 24:
				ok = parts && (in == 0 || in == 17) && len(p.Items) > 0 && len(p.Items) <= 10
				for _, i := range p.Items {
					label := channels.Characters(i.Label)
					ok = ok && label > 0 && label <= 100 && len(i.Components) > 0 && walk(i.Components, 24)
				}
			}
			if !ok {
				return false
			}
		}
		return true
	}
	if !walk(f.Components, 0) || !parts && len(f.Components) > 5 || parts && (count > 40 || text > 4000) {
		return badForm
	}
	if attached != "" && attached != "attachment://"+file || parts && file != "" && attached == "" {
		return badForm // it wouldn't show the file otherwise
	}
	if m := f.Mentions; m != nil && len(m.Users) > 0 && slices.Contains(m.Parse, "users") {
		return badForm
	}
	return fine
}

func (s *service) form(raw []byte, file string, was *message) (form, no) {
	f, ok := read[form](raw)
	if !ok || s.refuse != nil && s.refuse(f) {
		return f, badForm
	}
	if f.Mentions == nil || len(f.Mentions.Parse) > 0 || f.Mentions.Replied {
		s.wrongly("a message could mention anybody: %s", raw)
	}
	return f, check(f, file, was)
}

func (s *service) post(channel string, raw []byte, file string) (any, no) {
	if _, n := s.channel(channel); n != fine {
		return nil, n
	}
	may, t := s.allowed(channel), s.threads[channel]
	switch {
	case may&viewChannel == 0:
		return nil, noAccess
	case t == nil && may&sendMessages == 0, t != nil && may&sendInThreads == 0, file != "" && may&attachFiles == 0:
		return nil, noPermission
	case s.private[channel] != "" && s.alone:
		return nil, noSharedServer
	case t != nil && t.locked:
		return nil, isLocked
	}
	lately := 0
	for _, m := range s.messages {
		if m.channel == channel && m.author == botID && time.Since(m.at) < 5*time.Second {
			lately++
		}
	}
	if lately >= 5 { // the documentation has no number for it, and this is what people see
		return nil, tooFast
	}
	f, n := s.form(raw, file, nil)
	if n != fine {
		return nil, n
	}
	if f.Flags&(1<<6) != 0 {
		return nil, badForm
	}
	if f.Reference != nil {
		if may&readHistory == 0 {
			return nil, noHistory
		}
		if _, n := s.message(channel, f.Reference.Message); n != fine {
			if f.Reference.Must == nil || *f.Reference.Must {
				return nil, badForm
			}
			f.Reference = nil
		}
	}
	m := &message{form: f, id: s.id(), channel: channel, author: botID, at: time.Now(), file: file != ""}
	if f.Reference != nil {
		m.kind = 19
	}
	_, pinged := s.calls(m)
	m.loud = f.Flags&(1<<12) == 0 && (s.private[channel] != "" || pinged)
	if t != nil {
		t.archived = false
	}
	s.messages = append(s.messages, m)
	s.tell("MESSAGE_CREATE", s.payload(m, true))
	return dict{"id": m.id, "channel_id": channel}, fine
}

// calls are the accounts that a message shows a mention of, and whether anybody hears it.
func (s *service) calls(m *message) (who []string, pinged bool) {
	var text strings.Builder
	var walk func([]part)
	walk = func(list []part) {
		for _, p := range list {
			text.WriteString(p.Content + "\n")
			walk(p.Components)
			for _, i := range p.Items {
				walk(i.Components)
			}
		}
	}
	text.WriteString(m.Content + "\n")
	walk(m.Components)
	who = show(text.String()).mentions
	for _, id := range who {
		pinged = pinged || m.Mentions == nil || slices.Contains(m.Mentions.Users, strings.TrimPrefix(id, "@")) || slices.Contains(m.Mentions.Parse, "users")
		pinged = pinged || id == "everybody" && slices.Contains(m.Mentions.Parse, "everyone")
	}
	return who, pinged
}

func (s *service) edit(channel, id string, raw []byte) (any, no) {
	m, n := s.message(channel, id)
	if n != fine {
		return nil, n
	}
	if t := s.threads[channel]; t != nil && (t.archived || t.locked) {
		return nil, map[bool]no{true: isLocked, false: isArchived}[t.locked]
	}
	if m.author != botID {
		return nil, noPermission
	}
	if s.oldEdits != 0 && time.Since(m.at) > time.Hour {
		return nil, no{s.oldEdits, 30046}
	}
	f, n := s.form(raw, "", m)
	if n != fine {
		return nil, n
	}
	f.Flags |= m.Flags
	f.Reference, m.form = m.Reference, f
	return dict{"id": m.id}, fine
}

func (s *service) branch(channel, id string, raw []byte) (any, no) {
	in, ok := read[struct {
		Name  string
		Quiet int `json:"auto_archive_duration"`
	}](raw)
	_, n := s.message(channel, id)
	switch {
	case n != fine:
		return nil, n
	case !ok || in.Name == "" || channels.Characters(in.Name) > 100 || !slices.Contains([]int{60, 1440, 4320, 10080}, in.Quiet):
		return nil, badForm
	case s.private[channel] != "" || s.threads[channel] != nil:
		return nil, wrongKind
	case s.allowed(channel)&publicThreads == 0:
		return nil, noPermission
	case s.threads[id] != nil: // a message can only have one, ever
		return nil, hasThread
	}
	s.threads[id] = &branch{parent: channel, owner: botID}
	start := &message{id: s.id(), channel: id, author: botID, kind: 21, at: time.Now()}
	s.tell("MESSAGE_CREATE", s.payload(start, true))
	return dict{"id": id, "type": 11, "parent_id": channel, "owner_id": botID}, fine
}

func (s *service) change(id string, raw []byte) (any, no) {
	in, ok := read[struct{ Archived *bool }](raw)
	t := s.threads[id]
	switch {
	case t == nil || t.deleted:
		return nil, noChannel
	case !ok || in.Archived == nil:
		return nil, badForm
	case s.allowed(id)&sendInThreads == 0 || t.locked:
		return nil, noPermission
	}
	t.archived = *in.Archived
	return s.channel(id)
}

// payload is a message the way Discord sends it, with what's only there when it's new. An app that
// may not read messages gets no text, unless the message is for it.
func (s *service) payload(m *message, isNew bool) dict {
	person := func(id string) dict {
		return dict{"id": id, "username": strings.ToLower(s.names[id]), "global_name": s.names[id], "bot": id == botID}
	}
	text, toBot, mentions := m.Content, s.private[m.channel] != "" || m.author == botID, []dict{}
	for id := range s.names {
		if strings.Contains(m.Content, "<@"+id+">") {
			mentions = append(mentions, person(id))
			toBot = toBot || id == botID
		}
	}
	out := dict{"id": m.id, "channel_id": m.channel, "author": person(m.author), "type": m.kind, "components": m.Components, "flags": m.Flags, "attachments": []dict{}, "timestamp": m.at}
	if m.Reference != nil {
		reference := dict{"type": map[bool]int{true: 1}[m.forwarded], "message_id": m.Reference.Message, "channel_id": m.channel}
		out["message_reference"] = reference
		for _, old := range s.messages {
			if old.id == m.Reference.Message && !m.forwarded {
				out["referenced_message"] = dict{"id": old.id, "author": person(old.author)}
				toBot = toBot || old.author == botID
				if old.author == botID && m.author != botID { // the usual setting
					mentions = append(mentions, person(botID))
				}
			}
		}
	}
	if m.forwarded {
		out["message_snapshots"] = []dict{{"message": dict{"content": "Something else"}}}
	}
	if s.flags&reading == 0 && !toBot {
		text = ""
	}
	out["content"], out["mentions"] = text, mentions
	if isNew && s.private[m.channel] == "" {
		out["guild_id"], out["channel_type"] = server, map[bool]int{true: 11}[s.threads[m.channel] != nil]
	}
	return out
}

func (s *service) Say(said channelstest.Said) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := &message{id: s.id(), channel: said.Room, author: strings.TrimPrefix(said.Account, "@"), at: time.Now()}
	if who, private := strings.CutPrefix(said.Room, "@"); private {
		m.channel = s.direct(who)
	}
	if said.Thread != "" {
		m.channel = said.Thread
		if t := s.threads[said.Thread]; t != nil {
			t.archived = false
		}
	}
	m.Content = said.Text
	if said.ToBot {
		m.Content = "<@" + botID + "> " + said.Text
	}
	refer := func(id string) {
		m.Reference = &struct {
			Message string `json:"message_id"`
			Must    *bool  `json:"fail_if_not_exists"`
		}{Message: id}
	}
	if said.Reply != "" {
		m.kind = 19
		refer(said.Reply)
	}
	if said.Forwarded {
		m.Content, m.forwarded, m.Flags = "", true, 1<<14
		refer("600000000000000001")
	}
	s.messages = append(s.messages, m)
	s.last = func() { s.tell("MESSAGE_CREATE", s.payload(m, true)) }
	s.last()
}

func (s *service) Again() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.last()
}

// button finds one that can be pressed.
func (s *service) button(id, label string) (*message, part) {
	for _, m := range s.messages {
		if m.id != id || m.author != botID {
			continue
		}
		var found part
		var walk func([]part)
		walk = func(list []part) {
			for _, p := range list {
				if p.Type == 2 && p.Label == label && p.ID != "" && !p.Disabled {
					found = p
				}
				walk(p.Components)
			}
		}
		walk(m.Components)
		return m, found
	}
	return nil, part{}
}

func (s *service) Press(account, id, label, enters string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, b := s.button(id, label)
	if b.ID == "" {
		return false
	}
	s.interact(strings.TrimPrefix(account, "@"), m, 3, enters, dict{"component_type": 2, "custom_id": b.ID})
	return true
}

// interact brings the bot a press, a form or a command. It has three seconds for the first answer.
func (s *service) interact(by string, m *message, kind int, enters string, data dict) *press {
	id := s.id()
	p := &press{token: "secret-" + id, by: by, message: m.id, enters: enters, kind: kind}
	s.pressed[id] = p
	event := dict{"id": id, "application_id": appID, "type": kind, "token": p.token, "data": data, "version": 1}
	if m.author != "" {
		event["message"] = s.payload(m, false)
	}
	who := dict{"id": by, "username": s.names[by]}
	if s.private[m.channel] != "" {
		event["user"], event["channel"], event["context"] = who, dict{"id": m.channel, "type": 1}, 1
	} else {
		event["member"], event["guild_id"], event["context"] = dict{"user": who}, server, 0
		event["channel"] = dict{"id": m.channel, "type": 0}
		if t := s.threads[m.channel]; t != nil {
			event["channel"] = dict{"id": m.channel, "type": 11, "parent_id": t.parent}
		}
	}
	s.last = func() { s.tell("INTERACTION_CREATE", event) }
	s.last()
	heard := s.lines > 0
	time.AfterFunc(3*time.Second, func() { // also if nobody listens
		s.mu.Lock()
		defer s.mu.Unlock()
		if p.over = p.answered == 0; p.over && heard {
			s.late++
		}
	})
	return p
}

// ask is a command that somebody uses.
func (s *service) ask(account, channel, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if who, private := strings.CutPrefix(channel, "@"); private {
		channel = s.direct(who)
	}
	s.interact(strings.TrimPrefix(account, "@"), &message{channel: channel}, 2, "", dict{"name": name, "type": 1})
}

func (s *service) answer(id, secret string, raw []byte) no {
	p := s.pressed[id]
	in, ok := read[struct {
		Type int
		Data json.RawMessage
	}](raw)
	switch {
	case !ok:
		return badForm
	case p == nil || p.token != secret || p.over:
		return noInteraction
	case p.answered != 0:
		return acknowledged
	}
	switch in.Type {
	case 4:
		f, n := s.form(in.Data, "", nil)
		if n != fine {
			return n
		}
		s.whisper(p, f)
	case 5:
		data, ok := read[struct{ Flags int }](in.Data)
		if !ok || data.Flags&^(1<<6) != 0 {
			return badForm
		}
		p.forOne = data.Flags != 0
	case 6:
		if p.kind == 2 {
			return badForm
		}
	case 9:
		window, ok := read[struct {
			ID         string `json:"custom_id"`
			Title      string
			Components []part
		}](in.Data)
		if !ok || p.kind != 3 || window.ID == "" || len(window.ID) > 100 || window.Title == "" || channels.Characters(window.Title) > 45 || len(window.Components) != 1 {
			return badForm
		}
		c := window.Components[0]
		if c.Type != 18 || c.Label == "" || channels.Characters(c.Label) > 45 || c.Component == nil || c.Component.Type != 4 || c.Component.ID == "" || c.Component.Style != 2 || c.Component.Max > 4000 {
			return badForm
		}
		s.window = window.Title + ": " + c.Label
		if p.enters != "" {
			m, n := s.found(p.message)
			if n == fine {
				s.interact(p.by, m, 5, "", dict{"custom_id": window.ID, "components": []dict{{"type": 18, "id": 1, "component": dict{"type": 4, "id": 2, "custom_id": c.Component.ID, "value": p.enters}}}})
			}
		}
	default:
		return badForm
	}
	p.answered = in.Type
	return fine
}

func (s *service) found(id string) (*message, no) {
	for _, m := range s.messages {
		if m.id == id {
			return m, fine
		}
	}
	return nil, noMessage
}

// whisper shows an answer to whoever pressed, or to everybody if it doesn't say that it's for them.
func (s *service) whisper(p *press, f form) {
	if f.Flags&(1<<6) == 0 && !p.forOne {
		s.messages = append(s.messages, &message{form: f, id: s.id(), channel: room, author: botID, at: time.Now()})
		return
	}
	s.told["@"+p.by] = append(s.told["@"+p.by], s.shown(&message{form: f}).Text)
}

func (s *service) waiting(secret string) *press {
	for _, p := range s.pressed {
		if p.token == secret && p.answered != 0 {
			return p
		}
	}
	return nil
}

func (s *service) follow(secret string, raw []byte) (any, no) {
	p := s.waiting(secret)
	if p == nil {
		return nil, noWebhook
	}
	f, n := s.form(raw, "", nil)
	if n == fine {
		s.whisper(p, f)
	}
	return dict{"id": s.id()}, n
}

func (s *service) original(secret string, raw []byte) (any, no) {
	p := s.waiting(secret)
	if p == nil || p.answered != 5 && p.answered != 4 {
		return nil, noWebhook
	}
	f, n := s.form(raw, "", &message{})
	if n == fine {
		s.whisper(p, f)
	}
	return dict{"id": s.id()}, n
}

func (s *service) shown(m *message) channelstest.Post {
	p := channelstest.Post{ID: m.id, Room: m.channel, Loud: m.loud}
	if m.Reference != nil {
		p.Reply = m.Reference.Message
	}
	if who := s.private[m.channel]; who != "" {
		p.Room = "@" + who
	}
	if t := s.threads[m.channel]; t != nil {
		p.Room, p.Thread = t.parent, m.channel
	}
	var text []string
	say := func(markdown string) {
		v := show(markdown)
		text = append(text, v.text)
		p.Code, p.Links = append(p.Code, v.code...), append(p.Links, v.links...)
		if m.Flags&(1<<2) == 0 && m.Flags&(1<<15) == 0 {
			p.Links = append(p.Links, v.previews...)
		}
	}
	say(m.Content)
	var walk func([]part)
	walk = func(list []part) {
		for _, c := range list {
			if c.Type == 10 {
				say(c.Content)
			}
			if c.Type == 2 {
				p.Buttons = append(p.Buttons, channelstest.Button{Label: c.Label, URL: c.URL, Dead: c.Disabled})
			}
			walk(c.Components)
			for _, i := range c.Items {
				text = append(text, i.Label)
				walk(i.Components)
			}
		}
	}
	walk(m.Components)
	p.Text = strings.Join(text, "\n")
	p.Mentions, _ = s.calls(m)
	return p
}

func (s *service) Posts() []channelstest.Post {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []channelstest.Post
	for _, m := range s.messages {
		if m.author == botID {
			out = append(out, s.shown(m))
		}
	}
	return out
}

func (s *service) Told(account string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.told[account])
}

func (s *service) Unconfirmed() int { s.mu.Lock(); defer s.mu.Unlock(); return s.late }
func (s *service) Lines() int       { s.mu.Lock(); defer s.mu.Unlock(); return s.lines }
func (s *service) Requests() int    { s.mu.Lock(); defer s.mu.Unlock(); return s.requests }
func (s *service) Fail(status int)  { s.mu.Lock(); defer s.mu.Unlock(); s.status = status }

// refuseWith is Fail for some requests: those that start like this. 0 ends it.
func (s *service) refuseWith(request string, status int) {
	s.with(func() { s.limited, s.limit = request, status })
}

// Remove leaves the thread that started from a message.
func (s *service) Remove(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages = slices.DeleteFunc(s.messages, func(m *message) bool { return m.id == id })
}

func (s *service) RemoveThread(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.threads[id]
	if t == nil {
		return false
	}
	t.deleted = true
	s.messages = slices.DeleteFunc(s.messages, func(m *message) bool { return m.channel == id })
	return true
}

// with changes how things are while the service runs.
func (s *service) with(change func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change()
}

// tell brings an event to each session, or keeps it for one that may still go on.
func (s *service) tell(kind string, data any) {
	raw, _ := json.Marshal(data)
	for _, v := range s.sessions {
		if d, ok := data.(dict); ok && kind == "MESSAGE_CREATE" {
			if d["guild_id"] != nil && v.intents&(1<<9) == 0 || d["guild_id"] == nil && v.intents&(1<<12) == 0 {
				continue
			}
		}
		v.seq++
		e := dict{"op": 0, "t": kind, "s": v.seq, "d": json.RawMessage(raw)}
		v.log = append(v.log, e)
		if v.line != nil {
			v.line.out <- e
		}
	}
}

func (s *service) current() *websocket.Conn {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range s.sessions {
		if v.line != nil {
			return v.line.conn
		}
	}
	return nil
}

func (s *service) Drop() {
	if conn := s.current(); conn != nil {
		_ = conn.CloseNow()
	}
}

func (s *service) Renew() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range s.sessions {
		if line := v.line; line != nil {
			line.out <- dict{"op": 7, "d": nil}
			time.AfterFunc(5*time.Second, func() { _ = line.conn.CloseNow() })
		}
	}
}

const beats = 41250 * time.Millisecond

// gateway is one line. It hangs up on whoever forgets the heartbeats.
func (s *service) gateway(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	down := s.status != 0
	s.mu.Unlock()
	if down || r.URL.Query().Get("v") != "10" || r.URL.Query().Get("encoding") != "json" {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	conn.SetReadLimit(4096)
	ctx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
	line := &wire{conn: conn, out: make(chan any, 4096), beat: time.Now()}
	var writing sync.WaitGroup
	defer writing.Wait()
	defer cancel()
	defer func() { _ = conn.CloseNow() }()
	writing.Go(func() {
		tick := time.NewTicker(beats / 2)
		defer tick.Stop()
		for {
			select {
			case v := <-line.out:
				if code, ok := v.(websocket.StatusCode); ok {
					_ = conn.Close(code, "No, with "+token)
					return
				}
				raw, _ := json.Marshal(v)
				_ = conn.Write(ctx, websocket.MessageText, raw)
			case <-tick.C:
				s.mu.Lock()
				forgot := time.Since(line.beat) > beats*3/2
				s.mu.Unlock()
				if forgot {
					_ = conn.Close(4009, "")
					return
				}
			case <-ctx.Done():
				return
			}
		}
	})
	line.out <- dict{"op": 10, "d": dict{"heartbeat_interval": beats.Milliseconds()}}
	s.with(func() { s.lines++ })
	defer s.with(func() {
		s.lines--
		for _, v := range s.sessions {
			if v.line == line {
				v.line = nil
			}
		}
	})
	for {
		_, raw, err := conn.Read(ctx)
		if err != nil {
			if code := websocket.CloseStatus(err); code == 1000 || code == 1001 {
				s.with(func() { s.sessions = slices.DeleteFunc(s.sessions, func(v *session) bool { return v.line == line }) })
			}
			return
		}
		s.with(func() { s.hear(line, raw) })
	}
}

func (s *service) hear(line *wire, raw []byte) {
	in, ok := read[struct {
		Op int
		D  json.RawMessage
	}](raw)
	if !ok {
		line.out <- websocket.StatusCode(4002)
		return
	}
	switch in.Op {
	case 1:
		if line.beat = time.Now(); !s.deaf {
			line.out <- dict{"op": 11}
		}
	case 2:
		s.login(line, in.D)
	case 6:
		s.resume(line, in.D)
	default:
		line.out <- websocket.StatusCode(4001)
	}
}

func (s *service) login(line *wire, raw []byte) {
	in, ok := read[struct {
		Token      string
		Intents    int
		Properties map[string]string
	}](raw)
	s.logins--
	early := time.Since(s.lastly) < 5*time.Second
	s.lastly = time.Now()
	switch {
	case s.silent:
	case s.hangUp != 0:
		line.out <- websocket.StatusCode(s.hangUp)
	case s.logins < 0:
		s.wrongly("the bot logged in too often, so its token is gone")
		line.out <- websocket.StatusCode(4004)
	case !ok || in.Token != token:
		line.out <- websocket.StatusCode(4004)
	case in.Intents&(1<<15) != 0 && s.flags&reading == 0:
		line.out <- websocket.StatusCode(4014)
	case early:
		line.out <- dict{"op": 9, "d": false}
	default:
		v := &session{id: "session-" + s.id(), seq: 1, line: line, intents: in.Intents}
		s.sessions = append(s.sessions, v)
		line.out <- dict{"op": 0, "t": "READY", "s": 1, "d": dict{
			"v": 10, "session_id": v.id, "resume_gateway_url": "wss://gateway-us-east1-b.discord.gg",
			"user": dict{"id": botID, "bot": true}, "guilds": []dict{{"id": server, "unavailable": true}}, "application": dict{"id": appID, "flags": s.flags},
		}}
	}
}

func (s *service) resume(line *wire, raw []byte) {
	in, ok := read[struct {
		Token string
		ID    string `json:"session_id"`
		Seq   int64
	}](raw)
	n := slices.IndexFunc(s.sessions, func(v *session) bool { return v.id == in.ID })
	if !ok || in.Token != token || n < 0 {
		line.out <- dict{"op": 9, "d": false}
		return
	}
	v := s.sessions[n]
	v.line = line
	s.resumed++
	for _, e := range v.log {
		if e["s"].(int64) > in.Seq {
			line.out <- e
		}
	}
	v.seq++
	line.out <- dict{"op": 0, "t": "RESUMED", "s": v.seq, "d": dict{}}
}

// faults collects what a service noted in every test that used one.
func faults(t *testing.T) func() channelstest.App {
	var mu sync.Mutex
	var all []*service
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		seen := map[string]bool{}
		for _, s := range all {
			for _, w := range s.wrong {
				seen[w] = true
			}
		}
		for w := range maps.Keys(seen) {
			t.Error(w)
		}
	})
	return func() channelstest.App {
		s := newService()
		mu.Lock()
		defer mu.Unlock()
		all = append(all, s)
		return s
	}
}
