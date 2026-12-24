package chat

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/bus"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/vault"
)

var errGone = errors.Join(channels.StatusError(400), channels.ErrNoThread)

func TestDeletedTopic(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, first, app := fixture(t, db, clk, true)
		ctx := t.Context()
		check(t, s.syncRoom(ctx, r))
		other := page(t, db, clk, r, "Films is down")
		check(t, s.syncRoom(ctx, r))
		// The newest incident is refreshed first, and its topic is the one that's gone.
		topics, err := db.ChatTopics(ctx, r.ID, r.rev)
		check(t, err)
		topic := topics[other.ID]
		app.hook = func(p post) error {
			if p.Thread == topic {
				return errGone
			}
			return nil
		}
		app.posts = nil
		first.Summary, other.Summary = "Uploads wait.", "Films wait."
		check(t, db.UpdateIncident(ctx, &first))
		check(t, db.UpdateIncident(ctx, &other))
		for range 3 {
			_ = s.syncRoom(ctx, r)
		}
		text := ""
		for _, p := range app.sent() {
			text += p.Plain()
		}
		if topic == "" || !strings.Contains(text, "Uploads wait.") {
			t.Fatal("another incident was held up: " + text)
		}
		if !strings.Contains(text, "Films wait.") {
			t.Fatal("the incident lost its card: " + text)
		}
	})
}

// page opens another incident and sends its page to the room.
func page(t *testing.T, db *store.Store, clk *clock.Fake, r room, title string) domain.Incident {
	t.Helper()
	ctx, now := t.Context(), clk.Now()
	i := domain.Incident{Title: title, Status: domain.IncidentInvestigating, Severity: domain.SeverityMajor}
	check(t, db.CreateIncident(ctx, &i))
	p := domain.Page{ID: id.New("page"), IncidentID: i.ID, Status: domain.PageActive, CreatedAt: now, UpdatedAt: now}
	check(t, db.SavePage(ctx, domain.Page{}, p))
	key := id.New("dlv")
	d := domain.PageDelivery{ID: key, AckHash: id.Hash(key), UserID: r.UserID, PageID: p.ID, ChannelID: &r.ID, ChannelKind: r.Kind, CreatedAt: now}
	check(t, db.QueuePageDelivery(ctx, d))
	_, err := db.ClaimPageDelivery(ctx, d, now)
	check(t, err)
	d.Status, d.SentAt, d.Attempts = domain.DeliverySent, &now, 1
	check(t, db.RecordPageDelivery(ctx, d))
	check(t, db.RouteChat(ctx, d.ID, r.ID, r.rev))
	return i
}

func TestRefusedPostDoesNotStopTheRest(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		for _, body := range []string{"Refused.", "Uploads work again."} {
			check(t, db.InsertMessage(t.Context(), &domain.Message{IncidentID: i.ID, Direction: domain.FromAgent, Kind: domain.MessageText, Body: body}))
		}
		app.hook = func(p post) error {
			if strings.Contains(p.Plain(), "Refused.") {
				return channels.StatusError(400)
			}
			return nil
		}
		check(t, s.syncRoom(t.Context(), r))
		if !strings.Contains(app.last().Plain(), "Uploads work again.") {
			t.Fatal(app.last())
		}
		ch, err := db.Channel(t.Context(), r.ID)
		check(t, err)
		if ch.LastError == "" {
			t.Fatal("nobody is told that a message was refused")
		}
	})
}

func TestSlowReplyDoesNotHoldUpTheNextPress(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, _, app := fixture(t, db, clk, true)
		check(t, s.syncRoom(t.Context(), r))
		slow := make(chan struct{})
		app.hook = func(post) error { <-slow; return nil }
		defer func() { close(slow); s.replies.Wait() }()
		done := make(chan error, 1)
		go func() {
			err := s.consume(t.Context(), "bot", []room{r}, channels.Incoming{Update: channels.Update{ID: 1, Recipient: "12", Text: "/incidents"}, Account: "12"})
			if err == nil {
				err = s.consume(t.Context(), "bot", []room{r}, press(2, 2, "b_"+strings.Repeat("x", 43), "12"))
			}
			done <- err
		}()
		select {
		case err := <-done:
			check(t, err)
		case <-time.After(3 * time.Second):
			t.Fatal("the reader waits for the slow reply")
		}
	})
}

// pager gives the service real paging, with nobody at the other end.
func pager(t *testing.T, s *Service, db *store.Store, clk *clock.Fake) {
	t.Helper()
	box, err := secretbox.New(strings.Repeat("k", 32))
	check(t, err)
	v, talk := vault.New(db, box, nil), desk{}
	address, err := url.Parse("https://firstline.example")
	check(t, err)
	s.Box = box
	s.Paging = paging.New(paging.Deps{ChatReader: true, Store: db, Publisher: bus.New(db, slog.Default()), Incidents: talk, Conversation: talk, Settings: v, Secrets: v, Box: box, Clock: clk, PublicURL: address, ResponderReady: s.Ready})
}

type desk struct {
	core.Incidents
	core.Conversation
}

func (desk) Note(context.Context, domain.Actor, string, core.TimelineNote) (*domain.TimelineEntry, error) {
	return &domain.TimelineEntry{}, nil
}
func (desk) Send(context.Context, domain.Message) error { return nil }

// A press can be faster than the record of the page, which may also never come when the answer
// to the request is lost. A page from before there were rooms has a record and no route.
func TestAcknowledgeBeforeThePageIsRecorded(t *testing.T) {
	for name, state := range map[string]string{"on its way": `status='sending',sent_at=NULL,provider_ref=''`, "from before": `status='sent'`} {
		t.Run(name, func(t *testing.T) {
			storetest.EachExec(t, func(t *testing.T, db *store.Store, clk *clock.Fake, exec storetest.Exec) {
				s, r, _, app := fixture(t, db, clk, true)
				pager(t, s, db, clk)
				token := s.Paging.PageButton("delivery")
				exec(`DELETE FROM chat_routes`)
				exec(`UPDATE page_deliveries SET ` + state)
				take(t, s, []room{r}, press(1, 77, token, "12"))
				page, err := db.PageState(t.Context(), "page")
				check(t, err)
				if page.Status != domain.PageAcked || app.said() != "Acknowledged by On call" {
					t.Fatal("the press was lost", page.Status, app.said())
				}
				exec(`UPDATE page_deliveries SET status='acked',sent_at=?,provider_ref='77'`, clk.Now().UnixMilli())
				check(t, s.syncRoom(t.Context(), r))
				if !slices.ContainsFunc(app.sent(), func(p post) bool {
					return p.Message == "77" && p.Buttons[0].Label == "Acknowledged by On call" && p.Buttons[0].Done
				}) {
					t.Fatal("the page still has its button", app.sent())
				}
			})
		})
	}
}

func TestFailedConfirmationBringsBackTheApproval(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		restart(t, db, i)
		check(t, s.syncRoom(t.Context(), r))
		preview := app.last()
		app.hook = func(post) error { return errors.New("no connection") }
		take(t, s, []room{r}, press(1, 4, pressed(preview, "Approve"), "12"))
		app.hook = nil
		check(t, s.syncRoom(t.Context(), r))
		if p := app.last(); p.Message != "4" || pressed(p, "Approve") == "" || pressed(p, "Approve") == pressed(preview, "Approve") {
			t.Fatal("the approval has no button that works", p)
		}
	})
}

// A shutdown while something is on its way isn't the same as a lost connection: it arrives, so it
// has to be remembered.
func TestAShutdownWhileSending(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		restart(t, db, i)
		for range 5 { // the topic, the card, its pin and the approval, each with its own shutdown
			ctx, stop := context.WithCancel(t.Context())
			app.after = func(post) { stop() }
			_ = s.syncRoom(ctx, r)
			stop()
		}
		app.after = nil
		check(t, s.syncRoom(t.Context(), r))
		kinds := map[string]int{}
		for _, p := range app.sent() {
			kinds[p.Kind]++
		}
		if len(kinds) != 4 || len(app.sent()) != 4 {
			t.Fatal("something was sent twice", kinds)
		}
	})
}

// A short outage passes by itself, so nobody has to repair their channel.
func TestAShortOutageIsNotShown(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		more := func() { // to say
			t.Helper()
			check(t, db.InsertMessage(t.Context(), &domain.Message{IncidentID: i.ID, Direction: domain.FromAgent, Kind: domain.MessageText, Body: "Still looking."}))
		}
		look := func(want string) {
			t.Helper()
			ch, err := db.Channel(t.Context(), r.ID)
			check(t, err)
			r.Channel = ch
			s.refresh(t.Context(), []room{r})
			if ch, err = db.Channel(t.Context(), r.ID); err != nil || ch.LastError != want {
				t.Fatalf("the channel says %q, want %q: %v", ch.LastError, want, err)
			}
		}
		// The second is the app's own time that ran out, and not ours for one look.
		for problem, shown := range map[error]string{errors.New("no connection"): unreachable, context.DeadlineExceeded: unreachable, channels.RateLimit(time.Minute): limited} {
			more()
			app.hook = func(post) error { return problem }
			look("")
			clk.Advance(59 * time.Second)
			look("")
			clk.Advance(time.Second)
			look(shown)
			app.hook = nil
			look("")
		}
		// What was shown before a restart is over too, and what somebody has to do stays.
		check(t, db.NoteProblem(t.Context(), r.Channel, unreachable))
		s = &Service{DB: db, Clock: clk, Log: s.Log, Ready: s.Ready}
		look("")
		more()
		app.hook = func(post) error { return channels.StatusError(401) }
		look("The bot token is no longer valid.")
		app.hook = nil
		look("The bot token is no longer valid.")
	})
}

func TestDrafts(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		ctx := t.Context()
		check(t, db.CreateRun(ctx, &domain.Run{IncidentID: i.ID, Status: domain.RunWorking}))
		check(t, db.InsertMessage(ctx, &domain.Message{IncidentID: i.ID, Direction: domain.FromAgent, Kind: domain.MessageText, Body: "Uploads work again."}))
		drafts := func(n int) {
			t.Helper()
			check(t, s.syncRoom(ctx, r))
			got := 0
			for _, p := range app.sent() {
				if p.Kind != "draft" {
					continue
				}
				got++
				if strings.Contains(p.Plain(), "Uploads work again.") {
					t.Fatal("a finished message was shown as a draft first")
				}
			}
			if got != n {
				t.Fatalf("got %d drafts and want %d", got, n)
			}
		}
		drafts(1)
		drafts(1) // it's still there, and says the same
		clk.Advance(18 * time.Second)
		drafts(2) // or it would be gone after 30 seconds
		check(t, db.InsertMessage(ctx, &domain.Message{IncidentID: i.ID, Direction: domain.FromAgent, Kind: domain.MessageText, Body: "One more check."}))
		drafts(3) // which the message took away
		app.hook = func(p post) error {
			if p.Kind == "draft" {
				return channels.StatusError(400)
			}
			return nil
		}
		clk.Advance(18 * time.Second)
		drafts(3)
		if ch, err := db.Channel(ctx, r.ID); err != nil || ch.LastError != "" {
			t.Fatal("a draft isn't worth a warning", ch.LastError, err)
		}
	})
}

// A draft names its incident where there are no topics, and an alert can put anything in a name.
func TestADraftIsMasked(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		r.app = &flatRecorder{recorder: app}
		i.Title = "Login failed with password=planted-secret"
		check(t, db.UpdateIncident(t.Context(), &i))
		check(t, db.CreateRun(t.Context(), &domain.Run{IncidentID: i.ID, Status: domain.RunWorking}))
		check(t, s.syncRoom(t.Context(), r))
		if p := app.last(); p.Kind != "draft" || p.Thinking != "#1 Login failed with password=[redacted]: Checking the incident…" {
			t.Fatal(p)
		}
	})
}

// kite is a chat app that only counts how often it's read.
type kite struct {
	recorder
	reads *atomic.Int32
}

func (*kite) Account() string                                        { return "kite" }
func (*kite) Address() (string, string)                              { return "1", "1" }
func (*kite) Received(context.Context, channels.Incoming) error      { return nil }
func (*kite) Close()                                                 {}
func (k *kite) Connect(context.Context) (channels.Connection, error) { return k, nil }
func (*kite) Missed(context.Context, channels.Place, time.Time) ([]channels.Incoming, error) {
	return nil, nil
}
func (*kite) Send(context.Context, channels.Message) (channels.Result, error) {
	return channels.Result{}, nil
}
func (k *kite) Read(ctx context.Context, _ int64) ([]channels.Incoming, error) {
	k.reads.Add(1)
	<-ctx.Done()
	return nil, ctx.Err()
}

var kites atomic.Int32

func init() {
	channels.Register(channels.Definition{
		Info:    integration.Info{Kind: "kite", Name: "Kite", Description: "A chat for tests.", Docs: "docs/integrations.md", Fields: []integration.Field{integration.Required("room", "Room", "text")}, Capabilities: []integration.Capability{{Name: "chat"}}},
		Example: `{"room":"1"}`,
		Build:   func(channels.Setup, map[string]string) channels.Channel { return &kite{reads: &kites} },
	})
}

type bell struct {
	once       sync.Once
	subscribed chan struct{}
	events     chan domain.Event
}

func (b *bell) Subscribe(types ...string) (<-chan domain.Event, func()) {
	if len(types) == 1 && types[0] == core.EventSettingsChanged {
		b.once.Do(func() { close(b.subscribed) })
	}
	return b.events, func() {}
}

func TestReadersSleepUntilSomethingChanges(t *testing.T) {
	db, clk := storetest.New(t)
	s, r, _, _ := fixture(t, db, clk, true)
	pager(t, s, db, clk)
	ring := &bell{subscribed: make(chan struct{}), events: make(chan domain.Event)}
	s.Bus = ring
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); s.Readers(ctx) }()
	defer func() { stop(); <-done }()
	select {
	case <-ring.subscribed:
	case <-time.After(5 * time.Second):
		t.Fatal("it doesn't listen for changes")
	}
	time.Sleep(200 * time.Millisecond) // the first look
	ch := domain.Channel{ID: "chn_kite", UserID: r.UserID, Kind: "kite", Name: "Kite", Enabled: true, ConfigEnc: s.Box.Seal("channel/chn_kite", `{"room":"1"}`)}
	check(t, db.PutChannel(ctx, &ch))
	time.Sleep(1500 * time.Millisecond)
	if n := kites.Load(); n != 0 {
		t.Fatal("it looked again though nothing was announced")
	}
	ring.events <- domain.Event{}
	for range 100 {
		if kites.Load() == 1 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("a new channel isn't read")
}
