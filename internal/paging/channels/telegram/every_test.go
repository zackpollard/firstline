package telegram_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

// first is when a chat was first sent a message with all of these texts.
func (f *fakeTelegram) first(chat string, texts ...string) (time.Time, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
next:
	for _, r := range f.sent {
		if r.chat != chat || r.method != "sendRichMessage" {
			continue
		}
		for _, s := range texts {
			if !strings.Contains(r.text, s) {
				continue next
			}
		}
		return r.at, true
	}
	return time.Time{}, false
}

// A group that shows every incident takes one message in three seconds. Whatever somebody has to
// decide still gets there in seconds, during an outage as well as when others change all the time.
// The same goes for the chats of those who don't show every incident.
func TestApprovalsGoBeforeWhatNeedsNobody(t *testing.T) {
	for name, c := range map[string]struct {
		others int
		step   time.Duration
	}{"many new ones": {10, 0}, "busy ones": {3, 8 * time.Second}} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { decided(t, c.others, c.step) })
		})
	}
}

func decided(t *testing.T, others int, step time.Duration) {
	const group = "-1005"
	w, ctx := newWorld(t, at(22, 3, 58)), t.Context()
	raw, err := json.Marshal(map[string]string{"botToken": "1:made-up", "chatId": group, "everyIncident": "true"})
	must(t, err)
	_, err = w.paging.Channels().Create(ctx, domain.UserActor(w.users[kim].ID), domain.Channel{UserID: w.users[kim].ID, Kind: "made-up", Name: "Group", Enabled: true}, raw)
	must(t, err)
	photos := w.open("Photos is down", "Photos", domain.SeverityMinor)
	w.pass()
	var silent []ongoing
	for n := range others {
		silent = append(silent, w.open(fmt.Sprintf("Service %d is down", n), fmt.Sprintf("Service%d", n), domain.SeverityMinor))
	}
	end := time.Now().Add(100 * time.Second)
	loop := func(tick func() (time.Time, error)) {
		for time.Now().Before(end) {
			next, err := tick()
			if err != nil {
				t.Error(err)
			}
			time.Sleep(max(10*time.Millisecond, min(time.Second, time.Until(next))))
		}
	}
	go loop(func() (time.Time, error) { return w.chat.Tick(ctx) })
	go loop(func() (time.Time, error) { w.connect(); return w.paging.Tick(ctx) })
	time.Sleep(20 * time.Second) // in the middle of the new ones, or once all of the busy ones are there
	for n, o := range silent {
		if step == 0 {
			break
		}
		go func() {
			time.Sleep(time.Duration(n) * step / time.Duration(len(silent)))
			for n := 0; time.Now().Before(end); n++ {
				w.call(o, "add_note", fmt.Sprintf(`{"title":"Step %d"}`, n))
				time.Sleep(step)
			}
		}()
	}
	asked := time.Now()
	w.call(photos, "docker_restart", restart)
	time.Sleep(time.Until(end.Add(time.Minute)))
	synctest.Wait()
	for _, want := range []struct {
		chat, text string
		limit      time.Duration
	}{{group, "A person is needed", 5 * time.Second}, {group, "Why it asks", 20 * time.Second}, {sam, "A person is needed", 3 * time.Second}, {sam, "Why it asks", 7 * time.Second}} {
		if sent, ok := w.telegram.first(want.chat, want.text); !ok || sent.Sub(asked) > want.limit {
			t.Errorf("%q came to %s after %s (%v)", want.text, want.chat, sent.Sub(asked), ok)
		}
	}
	if _, ok := w.telegram.first(group, "Service0 is down"); !ok {
		t.Error("the oldest of the others never got its card")
	}
	if n := w.telegram.busiest(group); n > 22 { // Telegram allows 20, and a page comes before its turn
		t.Errorf("%d messages and topics in a minute", n)
	}
}

// busiest is how many messages and new topics a chat got in any one minute.
func (f *fakeTelegram) busiest(chat string) (most int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var last []time.Time
	for _, r := range f.sent {
		if r.chat != chat || r.method != "sendRichMessage" && r.method != "createForumTopic" {
			continue
		}
		last = slices.DeleteFunc(append(last, r.at), func(at time.Time) bool { return r.at.Sub(at) >= time.Minute })
		most = max(most, len(last))
	}
	return most
}

// Somebody can have two accounts, and their channels can lead to the same private chat.
func TestTwoChannelsToOneChat(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t, at(22, 3, 58))
		u := domain.User{Name: "Kim again", Email: "kim-2@example.invalid", Role: domain.RoleAdmin}
		must(t, w.db.PutUser(t.Context(), &u))
		_, err := w.paging.Channels().Create(t.Context(), domain.UserActor(u.ID), domain.Channel{UserID: u.ID, Kind: "made-up", Name: "Phone", Enabled: true}, json.RawMessage(`{"botToken":"1:made-up","chatId":"`+kim+`","approve":"true"}`))
		must(t, err)
		must(t, w.db.PutEscalationPolicy(t.Context(), &domain.EscalationPolicy{Slug: "one", Name: "One", IsDefault: true, Repeat: 1, Steps: []domain.EscalationStep{{Targets: []domain.PageTarget{{Kind: "user", ID: u.ID}}, WaitMinutes: 15}}}))
		photos := w.open("Photos is down", "Photos", domain.SeverityCritical)
		w.call(photos, "docker_restart", restart)
		for range 4 {
			w.pass()
		}
		for _, text := range []string{"A person is needed", "Take over", "Why it asks"} {
			w.telegram.find(t, kim, text)
		}
	})
}

// A look that takes long isn't a reason for the next one.
func TestAChatIsLeftAloneWhenNothingIsNew(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const group = "-1005"
		w, ctx := newWorld(t, at(22, 3, 58)), t.Context()
		_, err := w.paging.Channels().Create(ctx, domain.UserActor(w.users[kim].ID), domain.Channel{UserID: w.users[kim].ID, Kind: "made-up", Name: "Group", Enabled: true}, json.RawMessage(`{"botToken":"1:made-up","chatId":"`+group+`","everyIncident":"true"}`))
		must(t, err)
		w.telegram.behave(func() { w.telegram.refused = group })
		for n := range 3 {
			w.open(fmt.Sprintf("Service %d is down", n), fmt.Sprintf("Service%d", n), domain.SeverityMinor)
		}
		ticks := 0
		for end := time.Now().Add(10 * time.Minute); time.Now().Before(end); ticks++ {
			next, err := w.chat.Tick(ctx)
			must(t, err)
			time.Sleep(time.Until(next))
		}
		w.chat.Wait()
		w.telegram.mu.Lock()
		defer w.telegram.mu.Unlock()
		tries := map[string]int{}
		for _, r := range w.telegram.sent {
			if r.chat == group {
				tries[r.method]++
			}
		}
		if ticks > 40 || tries["createForumTopic"] > 3*ticks {
			t.Fatal(ticks, "looks, and it was asked", tries)
		}
	})
}

// What's new while a chat is still busy doesn't wait for the next round.
func TestNewsForABusyChat(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t, at(22, 3, 58))
		photos := w.open("Photos is down", "Photos", domain.SeverityCritical)
		for range 3 {
			w.pass()
		}
		look := func() {
			_, err := w.chat.Tick(t.Context())
			must(t, err)
		}
		w.telegram.behave(func() { w.telegram.slow, w.telegram.after = kim, 5*time.Second })
		w.says(photos, "This is the first step.")
		look()
		time.Sleep(time.Second)
		w.says(photos, "This is the second step.")
		look()
		w.chat.Wait()
		w.telegram.find(t, kim, "This is the second step.")
	})
}

// Setting up the bot takes several requests, and none of the time for the posts.
func TestASlowBotIsStillSetUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t, at(22, 3, 58))
		w.open("Photos is down", "Photos", domain.SeverityCritical)
		w.paged()
		w.telegram.behave(func() { w.telegram.every = 3 * time.Second })
		w.runs(time.Minute)
		w.telegram.find(t, kim, "Photos is down", "Who has it")
	})
}

// One that's too slow for that doesn't spend all of its time on it.
func TestSettingUpCanWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t, at(22, 3, 58))
		w.telegram.behave(func() { w.telegram.every = 4 * time.Second })
		w.runs(10 * time.Minute)
		tries := 0
		for _, r := range w.telegram.sent {
			if r.method == "getMyName" {
				tries++
			}
		}
		if tries < 3*5 || tries > 3*10 { // three chats
			t.Fatal("it was tried", tries, "times")
		}
	})
}

// News that comes in during a look that fails once doesn't wait for the next round.
func TestNewsDuringAFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t, at(22, 3, 58))
		photos := w.open("Photos is down", "Photos", domain.SeverityCritical)
		for range 3 {
			w.pass()
		}
		w.telegram.behave(func() { w.telegram.stumble = "the first step" })
		for _, text := range []string{"This is the first step.", "This is the second step."} {
			w.says(photos, text)
			_, err := w.chat.Tick(t.Context())
			must(t, err)
			time.Sleep(time.Second)
		}
		w.chat.Wait()
		w.telegram.find(t, kim, "This is the second step.")
	})
}

// A chat that doesn't answer is shown on its channel's page, and isn't asked without a pause.
func TestAChatThatDoesNotAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t, at(22, 3, 58))
		w.open("Photos is down", "Photos", domain.SeverityCritical)
		w.paged()
		w.telegram.behave(func() { w.telegram.slow = kim })
		w.runs(10 * time.Minute)
		if n := w.telegram.silence; n < 20 || n > 40 { // one to set it up and one for the card
			t.Error("it was asked", n, "times")
		}
		list, err := w.db.Channels(t.Context(), w.users[kim].ID)
		must(t, err)
		if len(list) != 1 || list[0].LastError != "The chat app could not be reached." {
			t.Errorf("the channel doesn't say so: %+v", list)
		}
	})
}

// paged waits until the first pages are out.
func (w *world) paged() {
	w.t.Helper()
	_, err := w.paging.Tick(w.t.Context())
	must(w.t, err)
	synctest.Wait()
}

// loud counts the messages to a chat that make a sound.
func (f *fakeTelegram) loud(chat string) (n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.sent {
		if r.chat == chat && strings.HasPrefix(r.method, "send") && !strings.HasSuffix(r.method, "Draft") && r.body["disable_notification"] != true {
			n++
		}
	}
	return n
}

// The responder fixes something, and asks about it before the last check has noticed.
func TestAFixThatWorksMakesNoSound(t *testing.T) {
	for name, back := range map[string]bool{"it works": true, "it doesn't": false} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld(t, at(22, 3, 58))
				o := w.open("The proxy is down", "Proxy", domain.SeverityMinor)
				now := time.Now()
				must(t, w.db.InsertToolCall(t.Context(), &domain.ToolCall{IncidentID: &o.id, Tool: "docker_restart", Class: domain.ClassOperate, Args: []byte("{}"), Actor: o.caller.Actor, StartedAt: &now, FinishedAt: &now, Status: domain.CallSucceeded, Ran: domain.RanYes}))
				out := w.call(o, "ask_human", `{"question":"I restarted it. Was this a test?"}`)
				if !strings.Contains(out.Output, "up to two minutes") {
					t.Error(out.Output)
				}
				w.pass()
				if back {
					w.recovers(o)
				}
				if n := w.telegram.loud(sam); n != 0 {
					t.Fatal(n, "sounds right after the fix")
				}
				for range 5 {
					w.pass()
				}
				want := 1
				if back {
					want = 0
				}
				if n := w.telegram.loud(sam); n != want {
					t.Fatalf("%d sounds, want %d", n, want)
				}
			})
		})
	}
}
