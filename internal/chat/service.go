// Package chat reconciles incident rooms with the conversations that follow them.
package chat

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/paging"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
)

type Service struct {
	DB           *store.Store
	Bus          core.Subscriber
	Paging       *paging.Service
	Tools        core.Tools
	Conversation core.Conversation
	Incidents    core.Incidents
	Box          *secretbox.Box
	URL          *url.URL
	Clock        clock.Clock
	Log          *slog.Logger
	Ready        func(context.Context) bool

	configured sync.Map // channel ID to the settings its bot was set up with
	drafts     sync.Map // channel ID to the draft on show
	approvals  sync.Map // channel ID to the lock on its approvals
	setUpLater sync.Map // the same settings, to when that's worth another try
	failing    sync.Map // what was tried with a channel's settings, to when it began to fail
	served     sync.Map // a chat's key to the incident that needs nobody and had the last turn
	mu         sync.Mutex
	news       map[string]bool // the chats that are looked at now, and whether something is new since then
	working    sync.WaitGroup
	replies    sync.WaitGroup
}

// room is a chat that gets one person's pages. Address is empty while it's only being linked.
type room struct {
	domain.Channel
	app channels.Chat
	// rev is the bot and the chat. Whatever was posted under another one isn't touched.
	rev, address string
	// account is whose private chat it is, and member the owner's account wherever the chat is.
	account, name, member string
	// with are the rooms of the others who get their pages in the same group. An incident has one
	// topic and one card there, and each of them has their own pages.
	with []room
}

func (r room) all() []room { return append([]room{r}, r.with...) }

// shares reports whether two rooms are the same group.
func (r room) shares(other room) bool {
	return r.address != "" && r.account == "" && other.account == "" && r.rev == other.rev
}

// introduce tells the rooms of each group about each other.
func introduce(rooms []room) {
	alone := slices.Clone(rooms)
	for n, r := range alone {
		for m, other := range alone {
			if m != n && r.shares(other) {
				rooms[n].with = append(rooms[n].with, other)
			}
		}
	}
}

// chats puts the rooms of each group together.
func chats(rooms []room) [][]room {
	var out [][]room
	for _, r := range rooms {
		if r.address == "" {
			continue
		}
		if n := slices.IndexFunc(out, func(chat []room) bool { return r.shares(chat[0]) }); n >= 0 {
			out[n] = append(out[n], r)
		} else {
			out = append(out, []room{r})
		}
	}
	return out
}

func (s *Service) Name() string { return "chat" }
func (s *Service) Wakes() []string {
	return append(s.Paging.Wakes(), core.EventMessage, core.EventTimelineAppended)
}

// rooms returns the chats in use, by the bot they share.
func (s *Service) rooms(ctx context.Context) (map[string][]room, error) {
	list, err := s.DB.ChatChannels(ctx)
	if err != nil {
		return nil, err
	}
	links, err := s.DB.PendingLinks(ctx)
	if err != nil {
		return nil, err
	}
	bots := map[string][]room{}
	for _, c := range list {
		r, ok := s.open(ctx, c)
		if !ok {
			continue
		}
		r.address, r.account = r.app.Address()
		r.member = r.account
		if r.account == "" {
			if r.member, err = s.DB.ChatMember(ctx, c.ID, r.rev); err != nil {
				return nil, err
			}
		}
		bots[r.bot()] = append(bots[r.bot()], r)
	}
	for _, l := range links {
		c := domain.Channel{ID: l.Digest, UserID: l.User, Kind: domain.ChannelKind(l.Kind), ConfigEnc: l.Config, Enabled: true}
		if r, ok := s.open(ctx, c); ok {
			bots[r.bot()] = append(bots[r.bot()], r)
		}
	}
	for _, rooms := range bots {
		introduce(rooms)
	}
	return bots, nil
}

func (s *Service) open(ctx context.Context, c domain.Channel) (room, bool) {
	e, ok := channels.Providers.Lookup(string(c.Kind))
	if !ok || !e.Has("chat") {
		return room{}, false
	}
	app, err := s.Paging.ChatClient(ctx, c, false)
	if err != nil {
		return room{}, false
	}
	return room{Channel: c, app: app, rev: paging.ChatDestination(app), name: e.Name}, true
}

func (r room) bot() string { return string(r.Kind) + ":" + id.Hash(r.app.Account()) }

func (s *Service) Tick(ctx context.Context) (time.Time, error) {
	select { // several changes at once make one edit
	case <-ctx.Done():
		return time.Time{}, ctx.Err()
	case <-time.After(time.Second):
	}
	bots, err := s.rooms(ctx)
	if err != nil {
		return time.Time{}, err
	}
	if err := s.DB.EndChatFollows(ctx); err != nil {
		return time.Time{}, err
	}
	for _, rooms := range bots {
		for _, chat := range chats(rooms) {
			s.look(ctx, chat)
		}
	}
	return s.Clock.Now().Add(18 * time.Second), nil
}

// Wait returns once no chat is being brought up to date. Call it when Tick won't run again.
func (s *Service) Wait() { s.working.Wait() }

// key tells the chats apart that are brought up to date by themselves: a group, however many people
// share it, and each channel to a private chat.
func (r room) key() string {
	if r.account == "" {
		return r.rev
	}
	return r.rev + r.ID
}

// look brings a chat up to date beside the others, so a slow one holds up nobody. If that's going on
// already, it isn't over before it has seen what's new now.
func (s *Service) look(ctx context.Context, chat []room) {
	key := chat[0].key()
	if !s.begin(key) {
		return
	}
	s.working.Go(func() {
		for {
			more, failed := false, false
			if chat != nil {
				s.guard(func() { more, failed = s.refresh(ctx, chat) })
			}
			if failed || ctx.Err() != nil {
				s.free(key) // what's new can wait for the next Tick too
				return
			}
			if s.over(key, more) {
				return
			}
			select { // several changes at once make one edit
			case <-ctx.Done():
			case <-time.After(time.Second):
			}
			chat = nil
			s.guard(func() { chat = s.chat(ctx, key) }) // its settings can be new, or it's gone
		}
	})
}

// begin reports whether a chat is free. Otherwise the look that's going on is told that there's news.
func (s *Service) begin(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.news == nil {
		s.news = map[string]bool{}
	}
	_, busy := s.news[key]
	s.news[key] = busy
	return !busy
}

// over frees the chat, unless there's more to do or there was news since the look began.
func (s *Service) over(key string, more bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !more && !s.news[key] {
		delete(s.news, key)
		return true
	}
	s.news[key] = false
	return false
}

func (s *Service) free(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.news, key)
}

// chat is one that's in use now, or nil.
func (s *Service) chat(ctx context.Context, key string) []room {
	bots, err := s.rooms(ctx)
	if err != nil {
		return nil // the next Tick comes soon
	}
	for _, rooms := range bots {
		for _, chat := range chats(rooms) {
			if chat[0].key() == key {
				return chat
			}
		}
	}
	return nil
}

// guard keeps one bad row from taking the process down. The loop does that for Tick itself,
// but not for the goroutines it starts.
func (s *Service) guard(job func()) {
	defer func() {
		if r := recover(); r != nil {
			s.Log.Error("A chat worker panicked", "error", fmt.Sprint(r), "stack", string(debug.Stack()))
		}
	}()
	job()
}

// patience is how long one chat may go on with the settings it began with. A slow one goes on from
// there in its next look. Setting up its bot has as long, and takes nothing from the posts.
const patience = 15 * time.Second

// refresh brings one chat up to date. It reports whether there's more to do at once, or that the
// chat can't be brought up to date now.
func (s *Service) refresh(ctx context.Context, rooms []room) (more, failed bool) {
	s.setUpAll(ctx, rooms)
	chat, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	more, err := s.syncRooms(chat, rooms)
	if err != nil && chat.Err() != nil {
		return more, !more // that's our own limit, and nothing the app did wrong
	}
	for _, r := range rooms {
		if err != nil {
			s.fails(ctx, r, "refresh", err)
			continue
		}
		s.works(ctx, r, "refresh")
		if report, ok := r.app.(channels.FormatReporter); ok && report.FormatProblem() != "" && r.LastError == "" {
			s.problem(ctx, r, report.FormatProblem())
		}
	}
	_, answered := errors.AsType[channels.StatusError](err)
	return more, err != nil && !answered // one that answers can soon be asked again
}

func (s *Service) setUpAll(ctx context.Context, rooms []room) {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	for _, r := range rooms {
		s.setUp(ctx, r)
	}
}

// setUp gives the bot its commands and its description, once for each change of the settings.
// What can pass by itself is tried again after a minute. The room works without all this.
func (s *Service) setUp(ctx context.Context, r room) {
	setup, ok := r.app.(channels.Configurer)
	if !ok || s.URL == nil {
		return
	}
	user, err := s.DB.User(ctx, r.UserID)
	if err != nil {
		return
	}
	version := id.Hash(r.ConfigEnc) + string(user.Role)
	if before, _ := s.configured.Load(r.ID); before == version {
		return
	}
	if again, ok := s.setUpLater.Load(r.ID + version); ok && s.Clock.Now().Before(again.(time.Time)) {
		return
	}
	err = setup.Configure(ctx, s.URL.JoinPath("app").String(), user.Role.Can(domain.RoleViewer))
	if _, lasts := advice(err); err != nil && !lasts {
		s.setUpLater.Store(r.ID+version, s.Clock.Now().Add(time.Minute)) // a slow one has more time for its posts
		return
	}
	s.setUpLater.Delete(r.ID + version)
	if err != nil {
		s.problem(ctx, r, err)
	}
	s.configured.Store(r.ID, version)
}

// errChanged ends work on a room whose channel isn't what it was when the work began.
var errChanged = errors.New("the channel was switched off or changed")

// current looks the channel up again before each change to its chat, because its owner can switch it
// off, or give it another chat, while there's still more to say.
func (s *Service) current(ctx context.Context, r room) error {
	if r.address == "" {
		return nil
	}
	list, err := s.DB.ChatChannels(ctx)
	if err == nil && !slices.ContainsFunc(list, func(c domain.Channel) bool { return c.ID == r.ID && c.ConfigEnc == r.ConfigEnc }) {
		return errChanged
	}
	return err
}

func (s *Service) write(ctx context.Context, r room, p post) (string, error) {
	if err := s.current(ctx, r); err != nil {
		return "", err
	}
	if p.Kind != "draft" {
		s.drafts.Delete(r.ID) // a message takes the draft away
	}
	return r.app.Write(ctx, p)
}

// These are about something that can pass by itself.
const (
	unreachable = "The chat app could not be reached."
	limited     = "The chat app asked Firstline to wait."
	contested   = "Another program is reading this bot. Use a separate bot."
)

// advice says what's wrong in a chat, and whether it stays so until somebody does something.
func advice(err error) (why string, lasts bool) {
	if problem, ok := errors.AsType[channels.ChatProblem](err); ok {
		return problem.Error(), true
	}
	switch {
	case errors.Is(err, channels.StatusError(401)):
		return "The bot token is no longer valid.", true
	case errors.Is(err, channels.StatusError(403)):
		return "The bot was blocked or removed. Check its permissions.", true
	case errors.Is(err, channels.StatusError(400)):
		return "The chat app refused a message. Check that the bot may send and pin messages and manage topics.", true
	case errors.Is(err, channels.StatusError(409)):
		return contested, false
	case errors.Is(err, channels.StatusError(429)):
		return limited, false
	}
	return unreachable, false
}

// problem shows on the channel's page what somebody has to do.
func (s *Service) problem(ctx context.Context, r room, err error) {
	why, lasts := advice(err)
	if !lasts || r.address == "" {
		return
	}
	for _, r := range r.all() { // it's the same bot and the same group
		if why != r.LastError {
			_ = s.DB.NoteProblem(ctx, r.Channel, why)
		}
	}
}

// fails is for what's tried again and again. If it can pass by itself, the channel's page only
// shows it once it has gone on for a minute.
func (s *Service) fails(ctx context.Context, r room, what string, err error) {
	why, lasts := advice(err)
	if lasts || r.address == "" {
		s.problem(ctx, r, err)
		return
	}
	key, since, now := what+r.ID+r.ConfigEnc, time.Time{}, s.Clock.Now()
	if v, ok := s.failing.Load(key); ok {
		since = v.(time.Time)
	}
	switch {
	case since.IsZero():
		s.failing.Store(key, now)
	case now.Sub(since) >= time.Minute:
		_ = s.DB.NoteTrouble(ctx, r.Channel, why)
	}
}

// works takes back what fails has shown, also before a restart.
func (s *Service) works(ctx context.Context, r room, what string) {
	key := what + r.ID + r.ConfigEnc
	if v, ok := s.failing.Load(key); r.address == "" || ok && v.(time.Time).IsZero() {
		return
	}
	if err := s.DB.EndTrouble(ctx, r.Channel, unreachable, limited, contested); err == nil {
		s.failing.Store(key, time.Time{})
	}
}
