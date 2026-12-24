package chat

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// Editing old pages can take minutes, and nobody waits for it. So whatever is new goes first, about
// every incident.
func TestOldPagesComeLast(t *testing.T) {
	storetest.EachExec(t, func(t *testing.T, db *store.Store, clk *clock.Fake, exec storetest.Exec) {
		s, r, i, app := fixture(t, db, clk, true)
		pager(t, s, db, clk)
		exec(`UPDATE page_deliveries SET provider_ref='70'`)
		newer := domain.Incident{Title: "Notes is down", Status: domain.IncidentInvestigating, Severity: domain.SeverityMajor}
		check(t, db.CreateIncident(t.Context(), &newer))
		for n := range 9 {
			clk.Advance(time.Minute)
			now := clk.Now()
			p := domain.Page{ID: "page" + strconv.Itoa(n), IncidentID: newer.ID, Status: domain.PageActive, CreatedAt: now, UpdatedAt: now}
			exec(`UPDATE pages SET status='exhausted'`) // the one before
			check(t, db.SavePage(t.Context(), domain.Page{}, p))
			d := domain.PageDelivery{ID: p.ID, AckHash: p.ID, UserID: r.UserID, PageID: p.ID, ChannelID: &r.ID, ChannelKind: r.Kind, CreatedAt: now}
			check(t, db.QueuePageDelivery(t.Context(), d))
			_, err := db.ClaimPageDelivery(t.Context(), d, now)
			check(t, err)
			d.Status, d.SentAt, d.Attempts, d.ProviderRef = domain.DeliverySent, &now, 1, strconv.Itoa(71+n)
			check(t, db.RecordPageDelivery(t.Context(), d))
			check(t, db.RouteChat(t.Context(), d.ID, r.ID, r.rev))
		}
		restart(t, db, i)
		edits := func() (list []string) {
			for _, p := range app.sent() {
				if p.Kind == "ack" {
					list = append(list, p.Message)
				}
			}
			return list
		}
		for range 2 { // two cards, their topics and what goes with them
			if more, err := s.syncRooms(t.Context(), []room{r}); err != nil || !more {
				t.Fatal("there's more to do, and nobody says so", err)
			}
		}
		posts := app.sent()
		approval := slices.IndexFunc(posts, func(p post) bool { return p.Kind == "approval" })
		if first := slices.IndexFunc(posts, func(p post) bool { return p.Kind == "ack" }); approval < 0 || first >= 0 && first < approval {
			t.Fatal("the approval waits for old pages")
		}
		for more := true; more; {
			var err error
			more, err = s.syncRooms(t.Context(), []room{r})
			check(t, err)
		}
		if got := edits(); !slices.Equal(got, []string{"79", "78", "77", "76", "75", "74", "73", "72", "71", "70"}) {
			t.Fatal("the newest should go first", got)
		}
		newer.Status = domain.IncidentIdentified
		check(t, db.UpdateIncident(t.Context(), &newer))
		check(t, s.syncRoom(t.Context(), r))
		if n := len(edits()); n != 10 {
			t.Fatal("a page doesn't show how far the incident is, so it needn't be edited", n)
		}
	})
}

// What a page asked for is over once the incident is, or once somebody else did it.
func TestAPageThatIsOver(t *testing.T) {
	storetest.EachExec(t, func(t *testing.T, db *store.Store, clk *clock.Fake, exec storetest.Exec) {
		s, r, i, app := fixture(t, db, clk, true)
		exec(`UPDATE page_deliveries SET provider_ref='70'`)
		exec(`UPDATE pages SET title='Photos is down',body='A person is needed to help with this incident.'`)
		page := func() string {
			t.Helper()
			check(t, s.syncRoom(t.Context(), r))
			for _, p := range slices.Backward(app.sent()) {
				if p.Kind == "ack" {
					return p.Plain()
				}
			}
			return ""
		}
		exec(`UPDATE pages SET status='cancelled'`) // like when somebody has decided on another one
		if text := page(); !strings.Contains(text, "This no longer waits for you.") || strings.Contains(text, "A person is needed") {
			t.Error(text)
		}
		over(t, db, clk, &i)
		if text := page(); !strings.Contains(text, "Resolved at 20 Dec 12:00 UTC.") || strings.Contains(text, "waits") {
			t.Error(text)
		}
	})
}

// Each step of an incident would be a new message in an app that can't edit, so only what really
// changes is said again.
func TestAnAppThatCannotEdit(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, false)
		check(t, db.CreateRun(t.Context(), &domain.Run{IncidentID: i.ID, Status: domain.RunWorking}))
		c := restart(t, db, i)
		expect := func(what string, n int) {
			t.Helper()
			check(t, s.syncRoom(t.Context(), r))
			if got := len(app.sent()); got != n {
				t.Fatalf("%s: %d messages, want %d", what, got, n)
			}
		}
		expect("the card and the approval", 2)
		if text := app.last().Plain(); !strings.Contains(text, "Open it in the console to decide.") || strings.Contains(text, "channel settings") || strings.Contains(text, "Approval lets this run") {
			t.Fatal("it can't be approved here", text)
		}
		for n := range 5 {
			look := domain.ToolCall{Tool: "docker_logs", IncidentID: &i.ID, Args: []byte(`{"container":"photos` + strconv.Itoa(n) + `"}`), Class: domain.ClassRead, Status: domain.CallRunning}
			check(t, db.InsertToolCall(t.Context(), &look))
			check(t, db.AppendTimeline(t.Context(), &domain.TimelineEntry{IncidentID: i.ID, Kind: domain.TimelineTool, Title: "Read the log"}))
			expect("a look at a log", 2)
		}
		check(t, db.ApproveToolCall(t.Context(), c.ID, r.UserID))
		expect("approved", 2)
		check(t, db.StartToolCall(t.Context(), c.ID, clk.Now(), clk.Now().Add(time.Minute)))
		expect("running", 2)
		check(t, db.FinishToolCall(t.Context(), c.ID, domain.CallFailed, domain.RanYes, "No such container.", true))
		expect("what came of it", 3)
		i.Summary = "Uploads wait."
		check(t, db.UpdateIncident(t.Context(), &i))
		expect("a new summary", 4)
	})
}

// A card that's pinned again after the incident was reopened, and not every time it changes.
func TestTheCardIsPinnedWhileItIsOpen(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		pins := func(want ...string) {
			t.Helper()
			check(t, s.syncRoom(t.Context(), r))
			var got []string
			for _, p := range app.sent() {
				if strings.HasSuffix(p.Kind, "pin") {
					got = append(got, p.Kind+" "+p.Message)
				}
			}
			if !slices.Equal(got, want) {
				t.Fatalf("got %v, want %v", got, want)
			}
		}
		pins("pin 2")
		i.Summary = "Uploads wait."
		check(t, db.UpdateIncident(t.Context(), &i))
		pins("pin 2")
		over(t, db, clk, &i)
		pins("pin 2", "unpin 2")
		i.Status, i.ResolvedAt = domain.IncidentInvestigating, nil
		check(t, db.UpdateIncident(t.Context(), &i))
		pins("pin 2", "unpin 2", "pin 2")
		pins("pin 2", "unpin 2", "pin 2")
	})
}

// A card that says how long the whole incident took, not only the time since it came back.
func TestTheCardCountsFromTheStart(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		clk.Advance(20 * time.Minute)
		over(t, db, clk, &i)
		clk.Advance(5 * time.Minute)
		i.Status, i.ResolvedAt, i.ActiveSince = domain.IncidentInvestigating, nil, clk.Now()
		check(t, db.UpdateIncident(t.Context(), &i))
		clk.Advance(15 * time.Minute)
		over(t, db, clk, &i)
		check(t, s.syncRoom(t.Context(), r))
		took := "Resolved after 40 minutes"
		if !slices.ContainsFunc(app.sent(), func(p post) bool { return p.Kind == "card" && p.State.Description == took }) {
			t.Fatalf("no card says %q: %+v", took, app.sent())
		}
	})
}

// setup is an app that has to be set up, which fails a few times.
type setup struct {
	*recorder
	fails []error
	tries int
}

func (a *setup) Configure(context.Context, string, bool) error {
	a.tries++
	if len(a.fails) == 0 {
		return nil
	}
	err := a.fails[0]
	a.fails = a.fails[1:]
	return err
}

func TestSetupIsTriedAgain(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, _, app := fixture(t, db, clk, true)
		s.URL = &url.URL{Scheme: "https", Host: "firstline.example"}
		bot := &setup{recorder: app, fails: []error{channels.StatusError(502), channels.RateLimit(time.Hour)}}
		r.app = bot
		for want, name := range []string{"at first", "after an outage", "after a limit", "once it worked"} {
			if s.refresh(t.Context(), []room{r}); bot.tries != min(want+1, 3) {
				t.Fatal(name, bot.tries)
			}
			if want == 0 && len(app.sent()) == 0 {
				t.Fatal("the room had to wait for the setup")
			}
			clk.Advance(59 * time.Second)
			if s.refresh(t.Context(), []room{r}); bot.tries != min(want+1, 3) {
				t.Fatal(name, "it had no minute to itself")
			}
			clk.Advance(time.Second)
		}
		// Somebody has to do something about this one, so it isn't asked for again and again.
		bot.fails, bot.tries = []error{channels.ChatProblem("Allow the bot to pin messages in this group.")}, 0
		check(t, db.SwitchChat(t.Context(), r.ID, r.ConfigEnc, "changed"))
		r.ConfigEnc = "changed"
		for range 3 {
			s.refresh(t.Context(), []room{r})
		}
		if ch, err := db.Channel(t.Context(), r.ID); err != nil || bot.tries != 1 || ch.LastError != "Allow the bot to pin messages in this group." {
			t.Fatal(bot.tries, ch.LastError, err)
		}
	})
}

// An app can limit how often an old message changes. What's asked meanwhile is posted anyway, and so
// are incidents that need nobody. The old ones are tried again, and the channel's page says so if it
// goes on.
func TestAnEditThatHasToWaitHoldsUpNothing(t *testing.T) {
	storetest.EachExec(t, func(t *testing.T, db *store.Store, clk *clock.Fake, exec storetest.Exec) {
		s, r, i, app := fixture(t, db, clk, true)
		app.every = true
		exec(`UPDATE page_deliveries SET provider_ref='70'`)
		check(t, s.syncRoom(t.Context(), r))
		tried := map[string]int{}
		app.hook = func(p post) error {
			if p.Message != "" && (p.Kind == "card" || p.Kind == "ack") {
				tried[p.Kind]++
				return channels.RateLimit(time.Minute)
			}
			return nil
		}
		i.Summary = "The disk is full."
		check(t, db.UpdateIncident(t.Context(), &i))
		exec(`UPDATE pages SET status='cancelled'`)
		call := domain.ToolCall{Tool: "docker_restart", IncidentID: &i.ID, Args: []byte(`{"container":"photos"}`), Status: domain.CallPendingApproval, Decision: domain.EffectAsk}
		check(t, db.InsertToolCall(t.Context(), &call))
		clk.Advance(time.Second)
		quiet := unpaged(t, db, "Uploads are slow")
		if err := s.syncRoom(t.Context(), r); !errors.Is(err, channels.StatusError(429)) {
			t.Errorf("what has to wait is %v", err)
		}
		posted := func(kind string, last string) bool {
			return slices.ContainsFunc(app.sent(), func(p post) bool { return p.Kind == kind && strings.Contains(p.Plain(), last) })
		}
		if tried["card"] == 0 || tried["ack"] == 0 {
			t.Fatal("neither an old card nor an old page had to change", tried)
		}
		if !posted("approval", "Restart photos") {
			t.Error("an approval waits for an old card")
		}
		if sent, _, _ := cards(app, titleOf(quiet)); sent != 1 {
			t.Error("a new incident waits for an old page")
		}
		app.hook = nil
		check(t, s.syncRoom(t.Context(), r))
		if !posted("card", "The disk is full.") || !posted("ack", "This no longer waits for you.") {
			t.Error("later they still aren't up to date", app.sent())
		}
	})
}

// under is an app that starts a thread from its card, like Slack and Discord.
type under struct{ *recorder }

func (a under) Features() channels.Features {
	f := a.recorder.Features()
	f.Under = true
	return f
}

// An app can limit new threads by themselves too. What's asked is posted anyway, and says which
// incident it's about. The thread starts later.
func TestAThreadThatHasToWaitHoldsUpNothing(t *testing.T) {
	for _, fromCard := range []bool{true, false} {
		storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
			s, r, _, app := fixture(t, db, clk, true)
			app.every = true
			if fromCard {
				r.app = under{app}
			}
			check(t, s.syncRoom(t.Context(), r))
			clk.Advance(time.Second)
			films, quiet := unpaged(t, db, "Films is down"), unpaged(t, db, "Uploads are slow")
			call := domain.ToolCall{Tool: "docker_restart", IncidentID: &films.ID, Args: []byte(`{"container":"films"}`), Status: domain.CallPendingApproval, Decision: domain.EffectAsk}
			check(t, db.InsertToolCall(t.Context(), &call))
			check(t, db.InsertQuestion(t.Context(), &domain.Question{IncidentID: films.ID, Body: "Did you change anything?", Options: []string{"Yes", "No"}}))
			check(t, db.InsertMessage(t.Context(), &domain.Message{IncidentID: films.ID, Direction: domain.FromAgent, Kind: domain.MessageText, Body: "I’m looking at it."}))
			app.hook = func(p post) error {
				if p.Kind == "topic" {
					return channels.RateLimit(time.Minute)
				}
				return nil
			}
			find := func(kind, text string) (post, bool) {
				posts := app.sent()
				n := slices.IndexFunc(posts, func(p post) bool { return p.Kind == kind && strings.Contains(p.Plain(), text) })
				if n < 0 {
					return post{}, false
				}
				return posts[n], true
			}
			if err := s.syncRoom(t.Context(), r); !errors.Is(err, channels.StatusError(429)) {
				t.Errorf("what has to wait is %v", err)
			}
			for kind, text := range map[string]string{"approval": "Restart films", "question": "Did you change anything?"} {
				if p, ok := find(kind, text); !ok || p.Thread != "" || !strings.Contains(p.Plain(), titleOf(films)) {
					t.Errorf("without a thread, the %s is %v: %+v", kind, ok, p)
				}
			}
			if _, ok := find("text", "looking at it"); ok != fromCard {
				t.Errorf("without a card nobody can tell what this is about, and it was posted: %v", ok)
			}
			if sent, _, _ := cards(app, titleOf(quiet)); sent > 0 != fromCard {
				t.Errorf("there are %d cards of the other one", sent)
			}
			app.hook = nil
			check(t, s.syncRoom(t.Context(), r))
			for _, i := range []domain.Incident{films, quiet} {
				if _, ok := find("topic", titleOf(i)); !ok {
					t.Errorf("later %s still has no thread", titleOf(i))
				}
				if sent, _, _ := cards(app, titleOf(i)); sent != 1 {
					t.Errorf("%s has %d cards", titleOf(i), sent)
				}
			}
			if _, ok := find("text", "looking at it"); !ok {
				t.Error("what it said is lost")
			}
			if n := len(slices.DeleteFunc(app.sent(), func(p post) bool { return p.Kind != "approval" || p.Message != "" })); n != 1 {
				t.Errorf("it asked %d times", n)
			}
		})
	}
}
