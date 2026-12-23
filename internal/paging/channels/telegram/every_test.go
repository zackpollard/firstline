package telegram_test

import (
	"encoding/json"
	"fmt"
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
func TestApprovalsGoBeforeWhatNeedsNobody(t *testing.T) {
	for name, c := range map[string]struct {
		others int
		step   time.Duration
	}{"many new ones": {60, 0}, "busy ones": {3, 8 * time.Second}} {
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
	_, err = w.paging.Channels().Create(ctx, domain.UserActor(w.users[sam].ID), domain.Channel{UserID: w.users[sam].ID, Kind: "made-up", Name: "Group", Enabled: true}, raw)
	must(t, err)
	photos := w.open("Photos is down", "Photos", domain.SeverityMinor)
	w.pass()
	var silent []ongoing
	for n := range others {
		silent = append(silent, w.open(fmt.Sprintf("Service %d is down", n), fmt.Sprintf("Service%d", n), domain.SeverityMinor))
	}
	end := time.Now().Add(3 * time.Minute)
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
	if step > 0 {
		time.Sleep(time.Minute) // all the cards are there first
		for n, o := range silent {
			go func() {
				time.Sleep(time.Duration(n) * step / time.Duration(len(silent)))
				for n := 0; time.Now().Before(end); n++ {
					w.call(o, "add_note", fmt.Sprintf(`{"title":"Step %d"}`, n))
					time.Sleep(step)
				}
			}()
		}
	}
	asked := time.Now()
	w.call(photos, "docker_restart", restart)
	time.Sleep(time.Until(end.Add(time.Minute)))
	synctest.Wait()
	for text, limit := range map[string]time.Duration{"A person is needed": 5 * time.Second, "Why it asks": 20 * time.Second} {
		if sent, ok := w.telegram.first(group, text); !ok || sent.Sub(asked) > limit {
			t.Errorf("%q came after %s (%v)", text, sent.Sub(asked), ok)
		}
	}
	if _, ok := w.telegram.first(group, "Service0 is down"); !ok {
		t.Error("the oldest of the others never got its card")
	}
}
