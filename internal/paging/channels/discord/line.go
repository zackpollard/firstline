package discord

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

// intents are what the bot asks to hear: messages in servers, messages in private, and what they
// say. Presses, forms and commands come without one. Discord calls the last one privileged, and
// leaves the text out of what people write in a thread without it.
const intents = 1<<9 | 1<<12 | 1<<15

// readsMessages are the flags of an application that may ask for the text of messages: the one for
// a bot in many servers, and mayRead, which its owner can turn on. That's one of those in canSwitchOn.
const (
	readsMessages = 1<<18 | mayRead
	mayRead       = 1 << 19
	canSwitchOn   = 1<<13 | 1<<15 | mayRead
)

const mustRead channels.ChatProblem = "Message Content Intent is off for the Discord app, so the bot can’t read what you write. Turn it on under Bot in the app’s settings, and save it there."

const (
	deadline = 3 * time.Second // for confirming a press
	margin   = time.Second     // to get there
	// spare is how many of its 1000 logins a day a bot has to have left. Discord takes the token away
	// from one that uses up all of them.
	spare = 10
	// resuming is how long going on with the old session may take, so there's time for a new one.
	resuming = 10 * time.Second
	// parted ends a connection, but not its session. 1000 would end both.
	parted = 4000
	// patience is how long it's tried to find out where a text was written, and lookups is how many
	// threads are asked about at once.
	patience = 10 * time.Minute
	lookups  = 5
)

// session is what the next line needs to go on where the last one ended.
type session struct {
	mu          sync.Mutex
	id, address string
	began       time.Time
	last        int64  // the number of the last event that was handed over
	me          string // the bot's own account, without the @
	threads     map[string]place
}

// place is where a thread is, or an ordinary channel, which is its own parent. Ours is a thread under
// something the bot said, and card is that if somebody else started it.
type place struct {
	parent, card string
	ours         bool
}

func (s *session) forget() { s.begin("", "", "", 0, time.Time{}) }

func (s *session) begin(id, address, me string, last int64, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.id, s.address, s.last, s.me, s.began = id, address, last, cmp.Or(me, s.me), at
}

// covers reports whether Discord has brought all that happened since then, on this line or on those
// of the same session before it.
func (s *session) covers(since time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.began.IsZero() && !since.Before(s.began)
}

func (s *session) saw(event int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.last = max(s.last, event)
}

func (s *session) self() string { s.mu.Lock(); defer s.mu.Unlock(); return s.me }

// event is anything that comes in on a line.
type event struct {
	Op   int             `json:"op"`
	Data json.RawMessage `json:"d"`
	Seq  int64           `json:"s"`
	Type string          `json:"t"`
	at   time.Time
	// again means that Discord sent it before, or tried to, and brings what this line missed.
	again bool
	// ready is a press that Discord still waits for, and placed the thread that is at where, or
	// nowhere if nobody could find out. Neither comes from Discord.
	ready  *channels.Incoming
	placed string
	where  place
}

// These say what an event or a message to Discord is.
const (
	dispatch  = 0
	heartbeat = 1
	identify  = 2
	resume    = 6
	reconnect = 7
	invalid   = 9
	hello     = 10
	heard     = 11
)

type line struct {
	bot
	socket *channels.Socket
	stop   context.CancelFunc
	in     chan struct{} // closed once Discord has let the bot in
	done   chan struct{} // closed when the line has ended
	why    error         // once it's done
	events chan event
	// beside is what Discord has to be asked before something can be handed over, for as long as the
	// line is alive. Whatever comes in after it doesn't wait.
	beside sync.WaitGroup
	alive  context.Context //nolint:containedctx // It ends what the line has started.
	turns  chan struct{}
	// Only Read uses these: the texts by the thread they're in, while it isn't known where that is, and
	// the number of the last event it got.
	waiting map[string][]event
	last    int64
}

// Connect goes on with the last session if there is one, because Discord then sends what came in
// between, and only counts new ones. That session is given up once Discord says so, or when it can be
// reached and this still doesn't work.
func (b bot) Connect(ctx context.Context) (channels.Connection, error) {
	s := b.session
	s.mu.Lock()
	id, address, last := s.id, s.address, s.last
	s.mu.Unlock()
	if id != "" {
		try, cancel := context.WithTimeout(ctx, resuming)
		l, err := b.dial(try, address, object{"op": resume, "d": object{"token": b.token, "session_id": id, "seq": last}})
		cancel()
		if err == nil {
			return l, nil
		}
	}
	address, err := b.mayLogIn(ctx)
	if err != nil {
		return nil, err
	}
	s.forget()
	l, err := b.dial(ctx, address, object{"op": identify, "d": object{
		"token": b.token, "intents": intents,
		"properties": object{"os": runtime.GOOS, "browser": "firstline", "device": "firstline"},
	}})
	if err != nil {
		return nil, err
	}
	return l, nil
}

type application struct {
	ID    string
	Flags int64
	Bot   struct{ ID string }
}

func (a application) account() string { return cmp.Or(a.Bot.ID, a.ID) }

func (b bot) application(ctx context.Context) (a application, err error) {
	if err = b.ask(ctx, "", "GET", "/applications/@me", nil, &a); err == nil && a.ID == "" {
		err = channels.ErrInvalidReply
	}
	return a, err
}

// mayLogIn finds out whether a login can work before it's counted, and where to go for it.
func (b bot) mayLogIn(ctx context.Context) (string, error) {
	var gateway struct {
		URL   string
		Limit struct {
			Remaining *int
			Reset     int64 `json:"reset_after"` // milliseconds
		} `json:"session_start_limit"`
	}
	if err := b.ask(ctx, "", "GET", "/gateway/bot", nil, &gateway); err != nil {
		return "", err
	}
	if gateway.URL == "" || gateway.Limit.Remaining == nil {
		return "", channels.ErrInvalidReply
	}
	if *gateway.Limit.Remaining < spare {
		return "", channels.RateLimit(max(time.Minute, time.Duration(gateway.Limit.Reset)*time.Millisecond))
	}
	app, err := b.application(ctx)
	if err == nil && app.Flags&readsMessages == 0 {
		err = mustRead
	}
	return gateway.URL, err
}

// dial opens a line and returns once Discord has let the bot in.
func (b bot) dial(ctx context.Context, address string, login object) (*line, error) {
	socket, err := channels.Dial(ctx, b, strings.TrimSuffix(address, "/")+"/?v=10&encoding=json")
	if err != nil {
		return nil, err
	}
	alive, stop := context.WithCancel(context.WithoutCancel(ctx))
	l := &line{bot: b, socket: socket, stop: stop, alive: alive, in: make(chan struct{}), done: make(chan struct{}), events: make(chan event, 1024), turns: make(chan struct{}, lookups), waiting: map[string][]event{}}
	raw, err := socket.Next(ctx)
	var first event
	var every struct {
		Interval int64 `json:"heartbeat_interval"`
	}
	if err == nil && (json.Unmarshal(raw, &first) != nil || first.Op != hello || json.Unmarshal(first.Data, &every) != nil || every.Interval <= 0) {
		err = channels.ErrInvalidReply
	}
	if err != nil {
		stop()
		socket.Close(parted)
		return nil, err
	}
	go l.listen(alive, time.Duration(every.Interval)*time.Millisecond)
	if err = socket.Send(ctx, login); err == nil {
		select {
		case <-l.in:
			return l, nil
		case <-l.done:
			err = l.why
		case <-ctx.Done():
			err = channels.Unreachable(ctx.Err())
		}
	}
	l.Close()
	return nil, err
}

// listen is all that reads the line. It keeps it alive, also while nobody waits for what comes in.
func (l *line) listen(ctx context.Context, every time.Duration) {
	defer close(l.done)
	defer l.stop()
	var last *int64
	answered := true
	next := time.Now().Add(rand.N(every)) //nolint:gosec // Not all bots at once after Discord had a problem.
	beat := func() bool {
		if !answered { // the line is dead, although nobody says so
			return false
		}
		answered, next = false, time.Now().Add(every)
		send, cancel := context.WithTimeout(ctx, every)
		defer cancel()
		return l.socket.Send(send, object{"op": heartbeat, "d": last}) == nil
	}
	again := true
	in := sync.OnceFunc(func() { close(l.in); again = false })
	l.why = channels.ErrClosed
	for {
		if !time.Now().Before(next) && !beat() {
			return
		}
		wait, cancel := context.WithDeadline(ctx, next)
		raw, err := l.socket.Next(wait)
		cancel()
		if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
			continue
		}
		if err != nil {
			l.why = ended(err)
			return
		}
		e := event{at: l.Now()}
		if json.Unmarshal(raw, &e) != nil {
			continue
		}
		switch e.Op {
		case heartbeat:
			answered = true // Discord wants one now, whatever became of the last
			if !beat() {
				return
			}
		case heard:
			answered = true
		case reconnect:
			return
		case invalid:
			if string(e.Data) != "true" {
				l.session.forget()
			}
			return
		case dispatch:
			last, e.again = &e.Seq, again
			switch e.Type {
			case "READY":
				var ready struct {
					ID      string `json:"session_id"`
					Address string `json:"resume_gateway_url"`
					User    struct{ ID string }
				}
				if json.Unmarshal(e.Data, &ready) != nil || ready.ID == "" || ready.User.ID == "" {
					l.why = channels.ErrInvalidReply
					return
				}
				l.session.begin(ready.ID, ready.Address, ready.User.ID, e.Seq, l.Now())
				in()
			case "RESUMED":
				in()
			}
			select {
			case l.events <- e:
			case <-ctx.Done():
				return
			}
		}
	}
}

// ended is why Discord hung up. Most of the time the next line can just go on.
func ended(err error) error {
	switch channels.CloseCode(err) {
	case 4004:
		return channels.Because(channels.StatusError(401), badToken)
	case 4011:
		return channels.ChatProblem("The Discord app is in too many servers. Make one of its own for Firstline.")
	case 4014:
		return mustRead
	}
	return channels.ErrClosed
}

func (l *line) Close() {
	l.stop()
	l.socket.Close(parted)
	<-l.done
	l.beside.Wait()
}

func (l *line) next(ctx context.Context) (event, error) {
	select {
	case e := <-l.events:
		return e, nil
	case <-ctx.Done():
		return event{}, ctx.Err()
	case <-l.done:
	}
	select { // what came before the end still counts
	case e := <-l.events:
		return e, nil
	default:
		return event{}, channels.ErrClosed
	}
}

func (l *line) Read(ctx context.Context, _ int64) ([]channels.Incoming, error) {
	wait, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	for {
		e, err := l.next(wait)
		if err != nil {
			if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
				return nil, nil
			}
			return nil, err
		}
		list := l.incoming(e)
		l.saw(e.Seq)
		if len(list) > 0 {
			return list, nil
		}
	}
}

// saw moves the place from which the next line goes on. A text that still waits holds that back, so
// it would come again there.
func (l *line) saw(event int64) {
	l.last = max(l.last, event)
	last := l.last
	for _, list := range l.waiting {
		for _, e := range list {
			last = min(last, e.Seq-1)
		}
	}
	l.session.saw(last)
}

// hand brings something back to Read once Discord was asked about it.
func (l *line) hand(e event) {
	select {
	case l.events <- e:
	case <-l.alive.Done():
	}
}

func (l *line) incoming(e event) (list []channels.Incoming) {
	one := func(u channels.Incoming) []channels.Incoming {
		if u.Event == "" {
			return nil
		}
		return []channels.Incoming{u}
	}
	text := func(raw json.RawMessage, at place) []channels.Incoming {
		var m said
		if json.Unmarshal(raw, &m) != nil || !m.byAPerson() {
			return nil
		}
		return one(l.read(m, at.room(m), at))
	}
	switch {
	case e.ready != nil:
		return one(*e.ready)
	case e.placed != "":
		for _, waited := range l.waiting[e.placed] {
			list = append(list, text(waited.Data, e.where)...)
		}
		delete(l.waiting, e.placed)
	case e.Type == "MESSAGE_CREATE":
		var m said
		if json.Unmarshal(e.Data, &m) != nil || !m.byAPerson() {
			return nil
		}
		before, waits := l.waiting[m.Channel]
		at, known := l.whereabouts(m)
		if known && !waits {
			return text(e.Data, at)
		}
		l.waiting[m.Channel] = append(before, e)
		if !waits {
			l.beside.Go(func() { l.find(m.Channel) })
		}
	case e.Type == "INTERACTION_CREATE":
		var i interaction
		if json.Unmarshal(e.Data, &i) != nil {
			return nil
		}
		u := l.press(i, e.at)
		if u.Event == "" || !e.again && e.at.Before(u.AnswerBy) {
			return one(u)
		}
		// Whoever pressed may have been told already that it failed, and may have pressed something else
		// since. So it only counts if Discord still takes the confirmation.
		l.beside.Go(func() {
			ctx, cancel := context.WithTimeout(l.alive, deadline)
			defer cancel()
			if err := l.Received(ctx, u); err == nil || code(err) == confirmedBefore {
				u.AnswerBy = time.Time{}
				l.hand(event{ready: &u})
			}
		})
	}
	return list
}

type user struct {
	ID       string
	Username string
	Name     string `json:"global_name"`
	Bot      bool
}

// said is a message that somebody wrote.
type said struct {
	ID        string
	Channel   string `json:"channel_id"`
	Guild     string `json:"guild_id"`
	ChannelIs *int   `json:"channel_type"`
	Type      int
	Author    user
	Webhook   string `json:"webhook_id"`
	Content   string
	Mentions  []user
	Files     []struct{} `json:"attachments"`
	Stickers  []struct{} `json:"sticker_items"`
	Reference struct {
		Type    int
		Message string `json:"message_id"`
	} `json:"message_reference"`
	Answered   struct{ Author user } `json:"referenced_message"`
	Components []component
}

// These are types of messages, of what they refer to, and of channels.
const (
	ordinary     = 0
	anAnswer     = 19
	passedOn     = 1
	textChannel  = 0
	privateChat  = 1
	announcement = 5 // people in other servers can follow one of those
)

// byAPerson leaves out what bots wrote, this one above all, and what Discord says itself.
func (m said) byAPerson() bool {
	return !m.Author.Bot && m.Author.ID != "" && m.Webhook == "" && (m.Type == ordinary || m.Type == anAnswer)
}

func isThread(channel int) bool { return channel >= 10 && channel <= 12 }

// whereabouts is where a message was written, if that's known without asking.
func (l *line) whereabouts(m said) (place, bool) {
	switch {
	case m.Guild == "":
		return place{ours: true}, true
	case m.ChannelIs != nil && !isThread(*m.ChannelIs):
		return place{parent: m.Channel}, true
	}
	l.session.mu.Lock()
	defer l.session.mu.Unlock()
	at, known := l.session.threads[m.Channel]
	return at, known
}

// room is the address of the chat that a message from there belongs to.
func (p place) room(m said) string {
	if m.Guild == "" {
		return "@" + m.Author.ID
	}
	return p.parent
}

// find asks where a thread is, until it knows or it's no use any more. Its texts wait for that, and
// nothing else does.
func (l *line) find(thread string) {
	began := time.Now()
	for next := time.Second; ; next = min(2*next, time.Minute) {
		l.turns <- struct{}{}
		at, err := l.locate(l.alive, thread)
		<-l.turns
		next = max(next, channels.RetryAfter(err, l.Now()))
		if err != nil && time.Since(began)+next > patience {
			l.Log(integration.Unreachable) // so nobody can tell whether those texts were for the bot
			err = nil
		}
		if err == nil {
			l.hand(event{placed: thread, where: at})
			return
		}
		select {
		case <-l.alive.Done():
			return
		case <-time.After(next):
		}
	}
}

// read is what a person wrote as something for Firstline, or nothing if it isn't. In a server that's
// only what's in a thread under something the bot said, in answer to it, or with a mention. The others
// are nobody's business here. It has to be the same when it's looked up later.
func (l *line) read(m said, room string, at place) channels.Incoming {
	me := l.session.self()
	u := channels.Incoming{
		Update: channels.Update{MessageID: m.ID, Recipient: room, Text: m.Content}, Event: m.ID, Account: "@" + m.Author.ID,
		Attachment: len(m.Files)+len(m.Stickers) > 0,
		Forwarded:  m.Reference.Type == passedOn,
		ToBot:      m.Answered.Author.ID == me,
	}
	if at.parent != "" && at.parent != m.Channel {
		u.Thread, u.Reply = m.Channel, at.card
	}
	if m.Type == anAnswer {
		u.Reply = m.Reference.Message
	}
	for _, who := range m.Mentions {
		name := "@" + cmp.Or(who.Name, who.Username)
		if who.ID == me {
			name, u.ToBot = "", true
		}
		u.Text = strings.NewReplacer("<@"+who.ID+">", name, "<@!"+who.ID+">", name).Replace(u.Text)
	}
	if !at.ours && !u.ToBot || room == "" {
		return channels.Incoming{}
	}
	return u
}

// locate finds out where a thread is. It has no place if the bot can't see it.
func (l *line) locate(ctx context.Context, thread string) (at place, err error) {
	var c struct {
		Type   int
		Parent string `json:"parent_id"`
		Owner  string `json:"owner_id"`
	}
	s := l.session
	about := "thread " + thread // a limit on one of them says nothing about the rest
	err = l.ask(ctx, about, "GET", "/channels/"+thread, nil, &c)
	switch {
	case channels.Refused(err): // it's gone, or hidden from the bot
	case err != nil:
		return place{}, err
	case !isThread(c.Type):
		at.parent = thread
	default:
		at.parent, at.ours = c.Parent, c.Owner == s.self()
	}
	if at.parent != "" && at.parent != thread && !at.ours {
		var start said // people can open a thread under a card too
		if err := l.ask(ctx, about, "GET", "/channels/"+at.parent+"/messages/"+thread, nil, &start); err == nil && start.Author.ID == s.self() {
			at.ours, at.card = true, thread
		} else if err != nil && !channels.Refused(err) {
			return place{}, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.threads == nil || len(s.threads) >= 1000 {
		s.threads = map[string]place{}
	}
	s.threads[thread] = at
	return at, nil
}

// interaction is a press, a form that was sent, or a command.
type interaction struct {
	ID      string
	App     string `json:"application_id"`
	Token   string
	Type    int
	Guild   string `json:"guild_id"`
	Where   *int   `json:"context"`
	Channel struct {
		ID     string
		Type   int
		Parent string `json:"parent_id"`
	}
	Member  struct{ User user }
	User    user
	Message said
	Data    struct {
		Name       string
		ID         string `json:"custom_id"`
		Components []component
	}
}

const (
	aCommand   = 2 // a type of interaction
	withTheBot = 1 // where one can come from
)

func (l *line) press(i interaction, at time.Time) channels.Incoming {
	h := handle{ID: i.ID, App: i.App, Token: i.Token, Command: i.Type == aCommand}
	who := cmp.Or(i.Member.User.ID, i.User.ID)
	if pressed := when(i.ID); pressed.Before(at) { // our clock can be behind Discord's
		at = pressed
	}
	u := channels.Incoming{Event: i.ID, Account: "@" + who, AnswerBy: at.Add(deadline - margin), Handle: h.pack()}
	switch {
	case who == "" || i.Token == "":
		return channels.Incoming{}
	case i.Guild == "" && i.Channel.Type == privateChat && (i.Where == nil || *i.Where == withTheBot):
		u.Recipient = u.Account
	case i.Guild == "": // a private chat of other people
		return channels.Incoming{}
	case isThread(i.Channel.Type):
		u.Recipient, u.Thread = i.Channel.Parent, i.Channel.ID
	default:
		u.Recipient = i.Channel.ID
	}
	if i.Type == aCommand {
		u.Command = i.Data.Name
		return u
	}
	u.CallbackID, u.MessageID = i.ID, i.Message.ID
	if u.Thread == u.MessageID { // a card also shows on top of its thread
		u.Thread = ""
	}
	if i.Message.Author.ID != l.session.self() {
		return channels.Incoming{}
	}
	if value, ok := strings.CutPrefix(i.Data.ID, presses); ok {
		u.Token = value
		return u
	}
	if value, ok := strings.CutPrefix(i.Data.ID, asks); ok {
		l.beside.Go(func() {
			ctx, cancel := context.WithTimeout(l.alive, deadline)
			defer cancel()
			_ = l.reply(ctx, h, answerForm, form(value, labelOf(i.Message.Components, i.Data.ID))) // if that fails, Discord tells them
		})
		return channels.Incoming{}
	}
	value, ok := strings.CutPrefix(i.Data.ID, entered)
	if !ok {
		return channels.Incoming{}
	}
	u.Token = value
	for _, c := range i.Data.Components {
		if c.Component != nil {
			u.Form = c.Component.Value
		}
	}
	return u
}

// labelOf is what a button of a message says.
func labelOf(list []component, id string) string {
	for _, c := range list {
		if c.ID == id {
			return c.Label
		}
		if label := labelOf(c.Components, id); label != "" {
			return label
		}
	}
	return ""
}

// form asks for a text, and says the same as the button that opens it.
func form(value, label string) object {
	const paragraph, longest, longestLabel = 2, 4000, 45
	field := component{Type: textInput, ID: "text", Style: paragraph, MaxLength: longest}
	return object{"custom_id": entered + value, "title": "Firstline", "components": []component{{
		Type: aLabel, Label: cmp.Or(channels.Clip(label, longestLabel), "In your own words"), Component: &field,
	}}}
}

// Received tells Discord that a press got here, which doesn't show anywhere, or that the answer to
// a command is on its way.
func (l *line) Received(ctx context.Context, u channels.Incoming) error {
	if h := unpack(u); h.Command {
		return l.reply(ctx, h, answerLater, object{"flags": forOnePerson})
	}
	return l.reply(ctx, unpack(u), answerSilent, nil)
}

const discordsFirstDay = 1420070400000

// after is the ID that a message from that time would have.
func after(at time.Time) string {
	return strconv.FormatInt(max(0, at.UnixMilli()-discordsFirstDay)<<22, 10)
}

// when is the time that's in an ID.
func when(id string) time.Time {
	n, _ := strconv.ParseInt(id, 10, 64)
	return time.UnixMilli(n>>22 + discordsFirstDay)
}

// Missed looks up what people wrote while nobody listened. Presses are lost, and whoever pressed was
// told so.
func (l *line) Missed(ctx context.Context, where channels.Place, since time.Time) (found []channels.Incoming, err error) {
	if l.session.covers(since) {
		return nil, nil
	}
	const most, pages = 100, 5
	_, private := strings.CutPrefix(where.Room, "@")
	at := place{ours: private}
	if where.Thread != "" {
		at = place{parent: where.Room, ours: true}
	}
	from := after(since)
	for range pages {
		var list []said
		err := l.at(ctx, where.Room, where.Thread, func(channel string) error {
			return l.ask(ctx, "messages of "+channel, "GET", "/channels/"+channel+"/messages?limit="+strconv.Itoa(most)+"&after="+from, nil, &list)
		})
		if err != nil {
			return found, explain(err, where.Thread)
		}
		for n := range list { // the newest comes first
			m := list[len(list)-1-n]
			if u := l.read(m, where.Room, at); m.byAPerson() && u.Event != "" {
				found = append(found, u)
			}
			from = m.ID
		}
		if len(list) < most {
			break
		}
	}
	return found, nil
}
