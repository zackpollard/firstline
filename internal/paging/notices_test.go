package paging

import (
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

func (f *fixture) notices() time.Time {
	f.t.Helper()
	next, err := f.s.Notices().Tick(f.ctx)
	must(f.t, err)
	return next
}

func (f *fixture) saved(ch domain.Channel) domain.Channel {
	f.t.Helper()
	ch, err := f.db.Channel(f.ctx, ch.ID)
	must(f.t, err)
	return ch
}

func TestTheNightTestComesInTwoHours(t *testing.T) {
	each(t, func(f *fixture) {
		f.u.Timezone = "Europe/Berlin"
		must(t, f.db.PutUser(f.ctx, &f.u))
		f.clk.Set(instant(t, "2026-01-10T22:30:00Z"))
		got := f.levels()
		push, bell := f.channel(f.u, "pushover", `{"token":"app","user":"key"}`), f.email(f.u)
		planned, err := f.s.Channels().PlanNightTest(f.ctx, push.ID)
		must(t, err)
		_, err = f.s.Channels().PlanNightTest(f.ctx, bell.ID)
		must(t, err)
		due := f.clk.Now().Add(2 * time.Hour)
		if !planned.NightTestAt.Equal(due) || planned.ConfigEnc != "" {
			t.Error("planned for", planned.NightTestAt)
		}
		if next := f.notices(); !next.Equal(due) || got() != "" || f.out.count() != 0 {
			t.Error("the next look is at", next)
		}
		// Saving the channel meanwhile doesn't call it off.
		push = f.saved(push)
		push.Name, push.NightTestAt = "Bedside", nil
		must(t, f.db.PutChannel(f.ctx, &push))
		f.clk.Set(due)
		f.notices()
		if levels := got(); levels != "pushover 2 for 120" {
			t.Error("it has to be as loud as an urgent page:", levels)
		}
		if f.out.count() != 1 || !strings.Contains(f.out.mail[0].Text, "Sent at 01:30,") {
			t.Errorf("%+v", f.out.mail)
		}
		if after := f.saved(push); after.NightTestAt != nil || after.TestedAt == nil || !after.TestedAt.Equal(due) {
			t.Errorf("%+v", after)
		}
		f.clk.Advance(3 * time.Hour)
		if next := f.notices(); !next.IsZero() || got() != "" || f.out.count() != 1 {
			t.Error("it came again")
		}
	})
}

// Something else may be wrong for a moment at night. The test would say that the phone slept through it.
func TestTheNightTestIsTriedAgain(t *testing.T) {
	for _, c := range []struct {
		name         string
		status, want int
	}{{"for five minutes", http.StatusBadGateway, 21}, {"but not after a no", http.StatusUnauthorized, 1}} {
		t.Run(c.name, func(t *testing.T) {
			each(t, func(f *fixture) {
				tries := 0
				f.route(func(w http.ResponseWriter, _ *http.Request) { tries++; w.WriteHeader(c.status) })
				ch := f.channel(f.u, "ntfy", `{"topic":"pages"}`)
				_, err := f.s.Channels().PlanNightTest(f.ctx, ch.ID)
				must(t, err)
				f.clk.Advance(2 * time.Hour)
				for next := f.notices(); !next.IsZero(); next = f.notices() {
					if f.saved(ch).NightTestAt == nil {
						break
					}
					if tries > 50 || next.Before(f.clk.Now()) {
						t.Fatal("it never gives up")
					}
					f.clk.Set(next)
				}
				if tries != c.want {
					t.Error(tries, "tries")
				}
				if after := f.saved(ch); after.NightTestAt != nil || after.LastError == "" {
					t.Errorf("%+v", after)
				}
			})
		})
	}
}

// Whoever asks for the next one while the last is on its way gets both.
func TestTheNextNightTestStays(t *testing.T) {
	each(t, func(f *fixture) {
		var ch domain.Channel
		f.route(func(http.ResponseWriter, *http.Request) {
			_, err := f.s.Channels().PlanNightTest(f.ctx, ch.ID)
			must(t, err)
		})
		ch = f.channel(f.u, "ntfy", `{"topic":"pages"}`)
		_, err := f.s.Channels().PlanNightTest(f.ctx, ch.ID)
		must(t, err)
		f.clk.Advance(2 * time.Hour)
		f.notices()
		if at := f.saved(ch).NightTestAt; at == nil || !at.Equal(f.clk.Now().Add(2*time.Hour)) {
			t.Error("planned for", at)
		}
	})
}

func TestANightTestCanBeCalledOff(t *testing.T) {
	each(t, func(f *fixture) {
		ch, off := f.email(f.u), f.email(f.u)
		_, err := f.s.Channels().PlanNightTest(f.ctx, ch.ID)
		must(t, err)
		must(t, f.s.Channels().CancelNightTest(f.ctx, ch.ID))
		_, err = f.s.Channels().PlanNightTest(f.ctx, off.ID)
		must(t, err)
		off = f.saved(off)
		off.Enabled = false
		must(t, f.db.PutChannel(f.ctx, &off))
		f.clk.Advance(2 * time.Hour)
		f.notices()
		if f.out.count() != 0 || f.saved(off).NightTestAt != nil {
			t.Errorf("%+v", f.out.mail)
		}
		if _, err := f.s.Channels().PlanNightTest(f.ctx, off.ID); err == nil {
			t.Error("a channel that's off can't send one")
		}
	})
}

const (
	onPhone   = "Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/141.0.0.0 Mobile Safari/537.36"
	onTablet  = "Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/141.0.0.0 Safari/537.36"
	onDesktop = "Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0"
)

// signIn adds a session that started some days ago and was used last some days ago.
func (f *fixture) signIn(u domain.User, agent string, days, unused int) domain.Session {
	f.t.Helper()
	now := f.clk.Now()
	v := domain.Session{ID: id.New("ses"), UserID: u.ID, UserAgent: agent, CreatedAt: now.AddDate(0, 0, -days), LastSeenAt: now.AddDate(0, 0, -unused)}
	v.TokenHash, v.ExpiresAt = v.ID, v.LastSeenAt.AddDate(0, 0, 30)
	if hard := v.CreatedAt.AddDate(0, 0, 90); hard.Before(v.ExpiresAt) {
		v.ExpiresAt = hard
	}
	must(f.t, f.db.InsertSession(f.ctx, v))
	return v
}

func (f *fixture) told() (texts []string) {
	f.out.mu.Lock()
	defer f.out.mu.Unlock()
	for _, m := range f.out.mail {
		texts = append(texts, m.Subject+"\n"+m.Text)
	}
	f.out.mail = nil
	return texts
}

func TestAPhoneHearsBeforeItsSignInEnds(t *testing.T) {
	each(t, func(f *fixture) {
		f.clk.Set(instant(t, "2026-01-10T12:00:00Z"))
		f.email(f.u)
		f.signIn(f.u, onPhone, 83, 0)
		f.signIn(f.u, onDesktop, 85, 0)
		f.notices()
		got := f.told()
		if len(got) != 1 || !strings.Contains(got[0], "an Android device ends on Saturday 17 January. Sign in again") || !strings.Contains(got[0], "https://firstline.example") {
			t.Fatalf("%q", got)
		}
		for day := 1; day <= 8; day++ { // once more two days before, and never after
			f.clk.Advance(24 * time.Hour)
			f.notices()
			if got := f.told(); len(got) != 0 != (day == 5) {
				t.Errorf("on day %d: %q", day, got)
			}
		}
	})
}

func TestAForgottenSignInCanBeKept(t *testing.T) {
	each(t, func(f *fixture) {
		f.clk.Set(instant(t, "2026-01-10T12:00:00Z"))
		f.email(f.u)
		v := f.signIn(f.u, onPhone, 40, 23)
		f.notices()
		if got := f.told(); len(got) != 1 || !strings.Contains(got[0], "signed out there on Saturday 17 January. Open it once") {
			t.Fatalf("%q", got)
		}
		// It's opened, and forgotten for another three weeks.
		f.clk.Advance(24 * time.Hour)
		v, err := f.db.SessionByHash(f.ctx, v.TokenHash)
		must(t, err)
		must(t, f.db.TouchSession(f.ctx, v, f.clk.Now(), f.clk.Now().AddDate(0, 0, 30)))
		for day := range 23 {
			f.notices()
			if got := f.told(); len(got) != 0 {
				t.Errorf("day %d: %q", day, got)
			}
			f.clk.Advance(24 * time.Hour)
		}
		f.notices()
		if got := f.told(); len(got) != 1 {
			t.Errorf("%q", got)
		}
	})
}

func TestTheWordAboutASignInWaitsForTheDay(t *testing.T) {
	each(t, func(f *fixture) {
		f.clk.Set(instant(t, "2026-01-10T23:00:00Z"))
		late := f.user("Late", domain.RoleViewer)
		late.Hours = []domain.HoursWindow{{Days: []int{0, 1, 2, 3, 4, 5, 6}, Start: "22:00", End: "02:00"}}
		must(t, f.db.PutUser(f.ctx, &late))
		for _, u := range []domain.User{f.u, late} {
			f.email(u)
			f.signIn(u, onPhone, 85, 0)
		}
		to := func() (who []string) {
			f.notices()
			for _, m := range f.out.mail {
				who = append(who, m.To)
			}
			f.told()
			return who
		}
		if got := to(); !slices.Equal(got, []string{"late@example.org"}) {
			t.Error("at night:", got)
		}
		f.clk.Advance(9 * time.Hour)
		if got := to(); len(got) != 0 {
			t.Error("at eight:", got)
		}
		f.clk.Advance(time.Hour)
		if got := to(); !slices.Equal(got, []string{"ada@example.org"}) {
			t.Error("at nine:", got)
		}
	})
}

func TestNobodyHearsAboutASignInTheyReplaced(t *testing.T) {
	newer := strings.ReplaceAll(onPhone, "141", "144")
	for _, c := range []struct {
		name  string
		other string
		want  int
	}{{"in the same browser", newer, 0}, {"but on another device it's another one", onTablet, 1}} {
		t.Run(c.name, func(t *testing.T) {
			each(t, func(f *fixture) {
				f.clk.Set(instant(t, "2026-01-10T12:00:00Z"))
				f.email(f.u)
				f.signIn(f.u, onPhone, 85, 1)
				f.signIn(f.u, c.other, 0, 0)
				f.notices()
				if got := f.told(); len(got) != c.want {
					t.Errorf("%q", got)
				}
			})
		})
	}
}

// It isn't a page, so it's quiet, and it doesn't go where only pages belong.
func TestWhereTheWordAboutASignInGoes(t *testing.T) {
	each(t, func(f *fixture) {
		f.clk.Set(instant(t, "2026-01-10T12:00:00Z"))
		var mu sync.Mutex
		var got []string
		f.route(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			got = append(got, r.Host+r.URL.Path+" "+r.Header.Get("Priority"))
		})
		f.channel(f.u, "ntfy", `{"topic":"pages"}`)
		f.channel(f.u, "twilio_voice", `{"accountSid":"AC00000000000000000000000000000000","authToken":"secret","from":"+15550001111","to":"+15550002222"}`)
		f.channel(f.u, "telegram", `{"botToken":"1:a","chatId":"-100123"}`)
		f.channel(f.u, "slack", `{"url":"https://hooks.slack.example/services/x"}`) // it leads to some channel
		f.channel(f.u, "discord", `{"url":"https://discord.example/api/webhooks/x"}`)
		for name, change := range map[string]func(*domain.Channel){"urgent": func(ch *domain.Channel) { ch.UrgentOnly = true }, "off": func(ch *domain.Channel) { ch.Enabled = false }} {
			ch := f.saved(f.channel(f.u, "ntfy", `{"topic":"`+name+`"}`))
			change(&ch)
			must(t, f.db.PutChannel(f.ctx, &ch))
		}
		got = nil
		f.signIn(f.u, onPhone, 85, 0)
		f.notices()
		if !slices.Equal(got, []string{"ntfy.sh/pages 3"}) {
			t.Errorf("%q", got)
		}
	})
}

// Our own app and the page on somebody's phone get these too, and say that they arrived.
func TestWhatAPairedPhoneHearsBesidesPages(t *testing.T) {
	each(t, func(f *fixture) {
		f.clk.Set(instant(t, "2026-01-10T12:00:00Z"))
		p := f.phone()
		ch := p.pair(f.u)
		_, err := f.s.Channels().PlanNightTest(f.ctx, ch.ID)
		must(t, err)
		f.clk.Advance(2 * time.Hour)
		f.notices()
		night := p.last()
		if night["title"] != "Firstline night test" || night["loud"] != true || night["final"] != true || night["ackUrl"] != nil {
			t.Error(night)
		}
		p.says(night["arrivedUrl"], 204)
		if d, err := f.db.Device(f.ctx, ch.ID); err != nil || d.ArrivedAt == nil || !d.ArrivedAt.Equal(f.clk.Now()) {
			t.Error("nobody can see that the night test arrived", d, err)
		}
		f.signIn(f.u, onPhone, 85, 0)
		f.notices()
		if word := p.last(); word["title"] != "Sign in to Firstline again soon" || word["loud"] != false || word["urgent"] != false || word["final"] != true {
			t.Error(word)
		}
	})
}

func TestTheWordAboutASignInIsTriedAgain(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.clk.Set(instant(t, "2026-01-10T12:00:00Z"))
		f.signIn(f.u, onPhone, 83, 0)
		f.notices() // nobody can be reached yet, and that doesn't count as told
		f.email(f.u)
		f.out.fail = true
		tries := func() int { list, err := f.db.Channels(f.ctx, f.u.ID); must(t, err); return len(list[0].LastError) }
		f.notices()
		if tries() == 0 {
			t.Fatal("it wasn't tried")
		}
		f.told()
		f.out.fail = false
		f.notices()
		if got := f.told(); len(got) != 0 {
			t.Error("tried again right away", got)
		}
		f.clk.Advance(time.Hour)
		f.notices()
		if got := f.told(); len(got) != 1 {
			t.Error("an hour later:", got)
		}
		f.clk.Advance(time.Hour)
		f.notices()
		if got := f.told(); len(got) != 0 {
			t.Error("told twice", got)
		}
	})
}

// What changed about somebody's account goes where the word about a sign-in goes, at any hour, and is
// tried for a day.
func TestTheWordAboutAnAccount(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.clk.Set(instant(t, "2026-01-10T02:00:00Z"))
		changed := func(id string) {
			must(t, f.db.InsertAccountNotice(f.ctx, domain.AccountNotice{ID: id, UserID: f.u.ID, Title: "A passkey was added to your account", Body: "“Laptop” can sign in as you now.", CreatedAt: f.clk.Now()}))
		}
		changed("a") // there's no way to reach them yet, so nobody ever hears this one
		f.notices()
		f.email(f.u)
		f.notices()
		if got := f.told(); len(got) != 0 {
			t.Error("old news:", got)
		}

		changed("b")
		changed("b")
		f.notices()
		f.notices()
		if f.out.count() != 1 || !strings.Contains(f.out.mail[0].Text, "“Laptop” can sign in as you now.") || !strings.Contains(f.out.mail[0].Text, "/app/me#passkeys") {
			t.Fatalf("%+v", f.out.mail)
		}

		f.out.fail = true
		changed("c")
		if next := f.notices(); !next.Equal(f.clk.Now().Add(accountRetry)) {
			t.Error("the next try is at", next)
		}
		f.clk.Advance(accountRetry)
		f.told()
		f.out.fail = false
		f.notices()
		f.notices()
		if got := f.told(); len(got) != 1 {
			t.Error("the next try:", got)
		}
		f.out.fail = true
		changed("d")
		f.clk.Advance(accountTries)
		if next := f.notices(); !next.IsZero() {
			t.Error("a day later it's tried again at", next)
		}
	})
}
