package chat

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// recorder is a made-up chat app that keeps what it was given. Hook runs before a post is
// taken, and can refuse it. After runs once it's there.
type recorder struct {
	channels.Chat
	full    bool
	every   bool
	before  string // a command's name
	hook    func(post) error
	after   func(post)
	mu      sync.Mutex
	posts   []post
	answers []string
}

func (a *recorder) Features() channels.Features {
	return channels.Features{Edit: a.full, Buttons: a.full, Threads: a.full, Drafts: a.full, Files: a.full, Reactions: a.full, Pins: a.full, Queue: true, Command: a.before}
}
func (a *recorder) Preferences() channels.Preferences {
	return channels.Preferences{Topics: a.full, Approvals: a.full, EveryIncident: a.every}
}
func (a *recorder) Write(_ context.Context, p post) (string, error) {
	if a.hook != nil {
		if err := a.hook(p); err != nil {
			return "", err
		}
	}
	if a.after != nil {
		defer a.after(p)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.posts = append(a.posts, p)
	if p.Message != "" {
		return p.Message, nil
	}
	return strconv.Itoa(len(a.posts)), nil
}

func (a *recorder) Tell(_ context.Context, _ channels.Incoming, answer channels.Answer) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.answers = append(a.answers, answer.Text)
	return nil
}

func (a *recorder) sent() []post {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.posts)
}

func (a *recorder) last() post {
	posts := a.sent()
	return posts[len(posts)-1]
}

func (a *recorder) said() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return strings.Join(a.answers, "\n")
}

// syncRoom is one look at a chat.
func (s *Service) syncRoom(ctx context.Context, rooms ...room) error {
	_, err := s.syncRooms(ctx, rooms)
	return err
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func fixture(t *testing.T, db *store.Store, clk *clock.Fake, full bool) (*Service, room, domain.Incident, *recorder) {
	ctx := t.Context()
	app := &recorder{full: full}
	u := domain.User{Name: "On call", Email: "oncall@example.invalid", Role: domain.RoleAdmin}
	check(t, db.PutUser(ctx, &u))
	ch := domain.Channel{UserID: u.ID, Kind: "example", Name: "Phone", Enabled: true, ConfigEnc: "config"}
	check(t, db.PutChannel(ctx, &ch))
	inc := domain.Incident{Title: "Photos is down", Status: domain.IncidentInvestigating, Severity: domain.SeverityMajor}
	check(t, db.CreateIncident(ctx, &inc))
	now := clk.Now()
	p := domain.Page{ID: "page", IncidentID: inc.ID, Status: domain.PageActive, CreatedAt: now, UpdatedAt: now}
	check(t, db.SavePage(ctx, domain.Page{}, p))
	d := domain.PageDelivery{ID: "delivery", UserID: u.ID, PageID: p.ID, ChannelID: &ch.ID, ChannelKind: ch.Kind, CreatedAt: now}
	check(t, db.QueuePageDelivery(ctx, d))
	ok, err := db.ClaimPageDelivery(ctx, d, now)
	check(t, err)
	if !ok {
		t.Fatal("delivery not claimed")
	}
	d.Status, d.SentAt, d.Attempts = domain.DeliverySent, &now, 1
	check(t, db.RecordPageDelivery(ctx, d))
	check(t, db.RouteChat(ctx, d.ID, ch.ID, id.Hash(ch.ConfigEnc)))
	s := &Service{DB: db, Clock: clk, Log: slog.Default(), Ready: func(context.Context) bool { return true }}
	t.Cleanup(s.replies.Wait) // they use the database, which closes next
	return s, room{ch, app, id.Hash(ch.ConfigEnc), "12", "12", "Example", "12", nil}, inc, app
}
func TestRoom(t *testing.T) {
	for _, full := range []bool{true, false} {
		t.Run(strconv.FormatBool(full), func(t *testing.T) {
			storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
				s, r, i, a := fixture(t, db, clk, full)
				ctx := t.Context()
				check(t, s.syncRoom(ctx, r))
				first := len(a.posts)
				if full && first != 3 || !full && first != 1 {
					t.Fatalf("unexpected first posts: %#v", a.posts)
				}
				for n := range 500 {
					clk.Advance(120 * time.Millisecond)
					i.Summary = strconv.Itoa(n)
					check(t, db.UpdateIncident(ctx, &i))
					if n%50 == 49 {
						check(t, s.syncRoom(ctx, r))
					}
				}
				check(t, s.syncRoom(ctx, r))
				if len(a.posts) != first+10 {
					t.Fatalf("got %d posts", len(a.posts))
				}
				last := a.posts[len(a.posts)-1]
				if !strings.Contains(last.Plain(), "499") || full != (last.Message != "") || full != (len(last.Buttons) > 0) {
					t.Fatal(last)
				}
			})
		})
	}
}
func TestPressBindings(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, _ := fixture(t, db, clk, true)
		ctx := t.Context()
		v := store.ChatPost{Channel: r.ID, Incident: i.ID, Revision: r.rev, Message: "5", Item: "card"}
		check(t, db.SaveChatPost(ctx, v, "12", map[string]string{"hash": "take", "later": "allow"}, time.Minute))
		for _, bad := range []struct {
			rev, account, key string
			message           string
		}{{"other", "12", "hash", "5"}, {r.rev, "13", "hash", "5"}, {r.rev, "12", "forged", "5"}, {r.rev, "12", "hash", "6"}} {
			if _, _, err := db.TakeChatAction(ctx, r.ID, bad.rev, bad.account, bad.key, bad.message); !errors.Is(err, domain.ErrNotFound) {
				t.Fatal(err)
			}
		}
		var won atomic.Int32
		var wg sync.WaitGroup
		for range 2 {
			wg.Go(func() {
				err := s.DB.Tx(ctx, func(ctx context.Context) error {
					_, _, err := db.TakeChatAction(ctx, r.ID, r.rev, "12", "hash", "5")
					return err
				})
				if err == nil {
					won.Add(1)
				} else if !errors.Is(err, domain.ErrNotFound) {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if won.Load() != 1 {
			t.Fatal(won.Load())
		}
		clk.Advance(time.Minute)
		if _, _, err := db.TakeChatAction(ctx, r.ID, r.rev, "12", "later", "5"); !errors.Is(err, domain.ErrNotFound) {
			t.Fatal(err)
		}
	})
}

type conversation struct {
	core.Conversation
	count int
}

func (c *conversation) Send(context.Context, domain.Message) error { c.count++; return nil }
func TestCursorAndIdentity(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, _, _ := fixture(t, db, clk, true)
		ctx := t.Context()
		check(t, s.syncRoom(ctx, r))
		c := &conversation{}
		s.Conversation = c
		u := channels.Incoming{Update: channels.Update{ID: 1, Recipient: "12", Text: "Check the queue"}, Account: "99", Reply: "2"}
		consume := func() { take(t, s, []room{r}, u) }
		consume()
		u.Account = "12"
		consume()
		if c.count != 0 {
			t.Fatal("foreign sender or replay accepted")
		}
		u.ID++
		consume()
		consume()
		if c.count != 1 {
			t.Fatal(c.count)
		}
		user, err := db.User(ctx, r.UserID)
		check(t, err)
		user.Disabled = true
		check(t, db.PutUser(ctx, &user))
		u.ID++
		consume()
		if c.count != 1 {
			t.Fatal("disabled user accepted")
		}
	})
}
func TestMaskedAction(t *testing.T) {
	if safeDiff("diff --git a/file b/file\n password=planted-secret\n+ok") {
		t.Fatal("secret context shown")
	}
	db, clk := storetest.New(t)
	s, r, _, _ := fixture(t, db, clk, true)
	for _, args := range []string{`{"password":"planted-secret"}`, `{"data":"` + strings.Repeat("x", 3600) + `"}`} {
		p, _, err := s.approval(t.Context(), r, domain.ToolCall{Tool: "storage__grow", Args: []byte(args), Status: domain.CallPendingApproval})
		check(t, err)
		if len(p.Buttons) != 1 || p.Buttons[0].Label != "Deny" || p.Code != "" || strings.Contains(p.Text, "planted-secret") {
			t.Fatal(p)
		}
	}
}

type decisions struct {
	core.Tools
	db    *store.Store
	count int
}

func (d *decisions) Decide(ctx context.Context, user, key string, in core.ApprovalDecision) (*domain.ToolCall, error) {
	if in.Grant != nil || !in.Approve {
		return nil, domain.ErrForbidden
	}
	d.count++
	return nil, d.db.ApproveToolCall(ctx, key, user)
}

func TestApprovalRoundTrip(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, a := fixture(t, db, clk, true)
		ctx := t.Context()
		tool := &decisions{db: db}
		call := domain.ToolCall{Tool: "docker_restart", IncidentID: &i.ID, Args: []byte(`{"container":"photos"}`), Status: domain.CallPendingApproval, Decision: domain.EffectAsk}
		check(t, db.InsertToolCall(ctx, &call))
		check(t, s.syncRoom(ctx, r))
		check(t, s.syncRoom(ctx, r))
		if len(a.posts) != 4 || len(a.posts[3].Buttons) != 2 {
			t.Fatal(a.posts)
		}
		n := int64(0)
		click := func(index int, account string) {
			n++
			// Each delivery uses a fresh reader, as after a leadership change.
			reader := Service{DB: db, Tools: tool, Clock: clk, Log: slog.Default()}
			u := channels.Incoming{Update: channels.Update{ID: n, MessageID: strconv.Itoa(index + 1), Recipient: "12", Token: a.posts[index].Buttons[0].Value, CallbackID: "click"}, Account: account}
			if a.posts[index].Message != "" {
				u.MessageID = a.posts[index].Message
			}
			take(t, &reader, []room{r}, u)
		}
		click(3, "13")
		if len(a.posts) != 4 {
			t.Fatal("foreign approval")
		}
		click(3, "12")
		if len(a.posts) != 5 || a.posts[4].Message != "4" || a.posts[4].Buttons[0].Label != "Yes, run it" || a.posts[4].Code != a.posts[3].Code || tool.count != 0 {
			t.Fatal("confirmation must repeat the action")
		}
		click(4, "12")
		click(4, "12")
		after, err := db.ToolCall(ctx, call.ID)
		check(t, err)
		if tool.count != 1 || after.DecidedVia != "Example" || after.DecidedBy != r.UserID {
			t.Fatal(tool.count, after)
		}
	})
}

func TestLink(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		_, r, _, _ := fixture(t, db, clk, true)
		ctx := t.Context()
		l := store.ChatLink{Digest: id.Hash("link"), User: r.UserID, Bot: "one", Config: "sealed"}
		check(t, db.StartLink(ctx, l))
		if ok, err := db.FinishLink(ctx, "other", l.Digest, "12"); ok || err != nil {
			t.Fatal(ok, err)
		}
		if ok, err := db.FinishLink(ctx, "one", l.Digest, "12"); !ok || err != nil {
			t.Fatal(ok, err)
		}
		if ok, err := db.FinishLink(ctx, "one", l.Digest, "13"); ok || err != nil {
			t.Fatal(ok, err)
		}
		if _, err := db.LinkedAccount(ctx, "other", l.Digest); !errors.Is(err, domain.ErrNotFound) {
			t.Fatal(err)
		}
		if account, err := db.LinkedAccount(ctx, r.UserID, l.Digest); account != "12" || err != nil {
			t.Fatal(account, err)
		}
		check(t, db.LinkGroup(ctx, r.Channel, r.rev, l.Bot, l.Digest))
		if got, err := db.ChatMember(ctx, r.ID, r.rev); got != "12" || err != nil {
			t.Fatal(got, err)
		}
		if got, err := db.ChatMember(ctx, r.ID, "other"); got != "" || err != nil {
			t.Fatal(got, err)
		}
		if err := db.LinkGroup(ctx, r.Channel, r.rev, l.Bot, l.Digest); !errors.Is(err, domain.ErrNotFound) {
			t.Fatal(err)
		}
		l.Digest = id.Hash("late")
		check(t, db.StartLink(ctx, l))
		clk.Advance(10 * time.Minute)
		if ok, err := db.FinishLink(ctx, "one", l.Digest, "12"); ok || err != nil {
			t.Fatal(ok, err)
		}
	})
}

func TestDiffContextNeverLeavesTheRoom(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		ctx := t.Context()
		box, err := secretbox.New(strings.Repeat("a", 32))
		check(t, err)
		s.Box = box
		c := domain.ToolCall{IncidentID: &i.ID, Tool: "propose_change", Status: domain.CallPendingApproval, Decision: domain.EffectAsk, Args: []byte(`{"title":"Tune workers","repository":"photos","files":["config"]}`)}
		check(t, db.InsertToolCall(ctx, &c))
		patch := domain.ChangePatch{Diff: "diff --git a/config b/config\n@@ -1,2 +1,2 @@\n DB_PASSWORD=planted-value\n-workers: 1\n+workers: 2"}
		sealed, err := box.SealJSON(c.ID, patch)
		check(t, err)
		check(t, db.InsertRepositoryChange(ctx, i.ID, store.Change{RepositoryChange: domain.RepositoryChange{ID: c.ID, State: "waiting"}, PatchEnc: sealed}))
		for range 3 {
			check(t, s.syncRoom(ctx, r))
		}
		raw, err := json.Marshal(app.posts)
		check(t, err)
		if strings.Contains(string(raw), "planted-value") {
			t.Fatal("diff context leaked")
		}
		last := app.posts[len(app.posts)-1]
		if last.Kind != "approval" || last.Code != "" || len(last.Buttons) != 1 || last.Buttons[0].Label != "Deny" {
			t.Fatal(last)
		}
	})
}

type transactionalConversation struct {
	core.Conversation
	db   *store.Store
	fail bool
}

func (c transactionalConversation) Send(ctx context.Context, m domain.Message) error {
	m.Direction = domain.ToAgent
	if err := c.db.InsertMessage(ctx, &m); err != nil {
		return err
	}
	if c.fail {
		return errors.New("interrupted before commit")
	}
	return nil
}
func TestTwoReadersAfterInterruptedUpdate(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, _ := fixture(t, db, clk, false)
		ctx := t.Context()
		check(t, s.syncRoom(ctx, r))
		update := channels.Incoming{Update: channels.Update{ID: 41, Recipient: "12", Text: "Check the queue"}, Account: "12", Reply: "1"}
		s.Conversation = transactionalConversation{db: db, fail: true}
		if err := s.consume(ctx, "shared", []room{r}, update); err == nil {
			t.Fatal("expected an interrupted transaction")
		}
		if _, ok, err := db.Cursor(ctx, "shared"); err != nil || ok {
			t.Fatal("cursor advanced", err)
		}
		var wg sync.WaitGroup
		for range 2 {
			wg.Go(func() {
				replica := Service{DB: db, Clock: clk, Ready: s.Ready, Conversation: transactionalConversation{db: db}}
				if err := replica.consume(ctx, "shared", []room{r}, update); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		list, err := db.Messages(ctx, i.ID, 0, 10)
		check(t, err)
		if len(list) != 1 || list[0].AuthorID != r.UserID || list[0].Body != update.Text {
			t.Fatal(list)
		}
		if cursor, ok, err := db.Cursor(ctx, "shared"); err != nil || !ok || cursor.Seq != 42 {
			t.Fatal(cursor, err)
		}
	})
}

func TestFormattedReply(t *testing.T) {
	p := formatted("# Check\n**Ready** with `status` [details](https://example.invalid)\n- first\n- second\n```sh\nstatus photos\n```")
	if len(p.Body) != 4 || p.Body[0].Kind != "heading" || p.Body[2].Kind != "list" || len(p.Body[2].Children) != 2 || p.Body[3].Language != "sh" || len(p.Buttons) != 1 || p.Buttons[0].Copy != "status photos" || !strings.Contains(p.Plain(), "details (https://example.invalid)") {
		t.Fatal(p)
	}
}

func TestConfirmExpiresAcrossReaders(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, a := fixture(t, db, clk, true)
		ctx := t.Context()
		call := domain.ToolCall{Tool: "docker_restart", IncidentID: &i.ID, Args: []byte(`{"container":"photos"}`), Status: domain.CallPendingApproval, Decision: domain.EffectAsk}
		check(t, db.InsertToolCall(ctx, &call))
		check(t, s.syncRoom(ctx, r))
		click := func(seq int64, b button) {
			take(t, s, []room{r}, press(seq, 4, b.Value, "12"))
		}
		click(1, a.posts[3].Buttons[0])
		confirm := a.posts[4]
		if confirm.Message != "4" || confirm.Buttons[1].Label != "Back" {
			t.Fatal(confirm)
		}
		restarted := Service{DB: db, Clock: clk, Ready: s.Ready, Log: s.Log}
		clk.Advance(59 * time.Second)
		check(t, restarted.syncRoom(ctx, r))
		if len(a.posts) != 5 {
			t.Fatal("confirmation reset too soon")
		}
		clk.Advance(time.Second)
		check(t, restarted.syncRoom(ctx, r))
		if len(a.posts) != 6 || a.posts[5].Message != "4" || a.posts[5].Buttons[0].Label != "Approve" {
			t.Fatal("confirmation did not reset")
		}
		click(2, confirm.Buttons[0])
		click(3, a.posts[5].Buttons[0])
		click(4, a.posts[6].Buttons[1])
		if a.posts[7].Message != "4" || a.posts[7].Buttons[0].Label != "Approve" {
			t.Fatal("back did not restore the preview")
		}
	})
}

type richRecorder struct {
	recorder
	enabled bool
}

func (a *richRecorder) Features() channels.Features {
	return channels.Features{Longest: 32768, Buttons: true, Edit: true, Pins: true, Queue: true}
}
func (a *richRecorder) Preferences() channels.Preferences {
	return channels.Preferences{Topics: true, Approvals: a.enabled}
}
func TestLongActionAndSwitch(t *testing.T) {
	app := &richRecorder{}
	db, clk := storetest.New(t)
	s, r, _, _ := fixture(t, db, clk, true)
	r.app = app
	c := domain.ToolCall{Tool: "docker_restart", Args: []byte(`{"container":"photos","note":"` + strings.Repeat("x", 12000) + `"}`), Class: domain.ClassOperate, Reason: "Clear the queue.", Status: domain.CallPendingApproval}
	preview, _, err := s.approval(t.Context(), r, c)
	check(t, err)
	if preview.Code != c.ApprovalAction("") || len(preview.Buttons) != 0 || !strings.Contains(preview.Plain(), "channel settings") {
		t.Fatal("missing switch guidance or action")
	}
	app.enabled = true
	preview, _, err = s.approval(t.Context(), r, c)
	check(t, err)
	if preview.Title != "Restart photos?" || len(preview.Buttons) != 2 || preview.Code != c.ApprovalAction("") || preview.Body[0].Kind != "quote" {
		t.Fatal("incomplete preview")
	}
	c.Args = []byte(`{"note":"` + strings.Repeat("x", 32768) + `"}`)
	preview, _, err = s.approval(t.Context(), r, c)
	check(t, err)
	if preview.Code != "" || len(preview.Buttons) != 1 || preview.Buttons[0].Label != "Deny" {
		t.Fatal("oversized action can run")
	}
}
