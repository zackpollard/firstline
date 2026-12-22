// Package chat reconciles incident rooms with the conversations that received a page.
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
	var wg sync.WaitGroup
	for _, rooms := range bots {
		for _, r := range rooms {
			if r.address != "" {
				wg.Go(func() { s.guard(func() { s.refresh(ctx, r) }) })
			}
		}
	}
	wg.Wait()
	return s.Clock.Now().Add(18 * time.Second), nil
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

func (s *Service) refresh(ctx context.Context, r room) {
	if err := s.setUp(ctx, r); err != nil {
		s.problem(ctx, r, err)
		return
	}
	if err := s.syncRoom(ctx, r); err != nil {
		s.problem(ctx, r, err)
	} else if report, ok := r.app.(channels.FormatReporter); ok && report.FormatProblem() != "" && r.LastError == "" {
		s.problem(ctx, r, report.FormatProblem())
	}
}

// setUp gives the bot its commands and its description, once for each change of the settings.
// The room works without them, so only having to wait is an error here.
func (s *Service) setUp(ctx context.Context, r room) error {
	setup, ok := r.app.(channels.Configurer)
	if !ok || s.URL == nil {
		return nil
	}
	user, err := s.DB.User(ctx, r.UserID)
	if err != nil {
		return err
	}
	version := id.Hash(r.ConfigEnc) + string(user.Role)
	if before, _ := s.configured.Load(r.ID); before == version {
		return nil
	}
	err = setup.Configure(ctx, s.URL.JoinPath("app").String(), user.Role.Can(domain.RoleViewer))
	if errors.Is(err, channels.StatusError(429)) {
		return err
	}
	if err != nil {
		s.problem(ctx, r, err)
	}
	s.configured.Store(r.ID, version)
	return nil
}

// errChanged ends work on a room whose channel isn't what it was when the work began.
var errChanged = errors.New("the channel was switched off or changed")

// write sends a post. The channel is looked up again each time, because its owner can switch
// it off, or give it another chat, while there's still more to say.
func (s *Service) write(ctx context.Context, r room, p post) (int64, error) {
	if r.address != "" {
		list, err := s.DB.ChatChannels(ctx)
		if err != nil {
			return 0, err
		}
		if !slices.ContainsFunc(list, func(c domain.Channel) bool { return c.ID == r.ID && c.ConfigEnc == r.ConfigEnc }) {
			return 0, errChanged
		}
	}
	if p.Kind != "draft" {
		s.drafts.Delete(r.ID) // a message takes the draft away
	}
	return r.app.Write(ctx, p)
}

// problem shows on the channel's page what went wrong and what to do about it.
func (s *Service) problem(ctx context.Context, r room, err error) {
	if errors.Is(err, errChanged) {
		return
	}
	why := "The chat app could not be reached."
	switch {
	case errors.Is(err, channels.StatusError(401)):
		why = "The bot token is no longer valid."
	case errors.Is(err, channels.StatusError(409)):
		why = "Another program is reading this bot. Use a separate bot."
	case errors.Is(err, channels.StatusError(403)):
		why = "The bot was blocked or removed. Check its permissions."
	case errors.Is(err, channels.StatusError(400)):
		why = "Check the topic and the bot’s permission to manage topics and pin messages."
	case errors.Is(err, channels.StatusError(429)):
		why = "The chat app asked Firstline to wait."
	}
	if problem, ok := errors.AsType[channels.ChatProblem](err); ok {
		why = problem.Error()
	}
	if r.address != "" && why != r.LastError {
		_ = s.DB.NoteChannelResult(ctx, r.ID, why, nil)
	}
}
