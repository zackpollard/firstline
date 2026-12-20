package watchdog

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
)

// rig runs the watchdog against a scripted core and records what it sends. Every
// poll starts from the state file, like a restart.
type rig struct {
	t      *testing.T
	cfg    settings
	clk    *clock.Fake
	report func() (int, string)
	sent   []string
	answer func(*http.Request) (*http.Response, error)
	keep   *watch
}

const fine = `{"ok":true,"leader":{"held":true},"loops":{},"paging":"ok"}`

func newRig(t *testing.T) *rig {
	cfg := defaults()
	cfg.Core, cfg.Token = "https://core.example.org", "token"
	cfg.State = filepath.Join(t.TempDir(), "state")
	cfg.Channels = []channel{{Kind: "ntfy", URL: "https://ntfy.example.org/topic"}}
	return &rig{t: t, cfg: cfg, clk: clock.NewFake(time.Unix(400000, 0))}
}

func (r *rig) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Path == "/watch" {
		status, body := r.report()
		if status == 0 {
			return nil, io.ErrUnexpectedEOF
		}
		resp := reply(body)
		resp.StatusCode = status
		resp.Header = http.Header{"Date": {r.clk.Now().UTC().Format(http.TimeFormat)}}
		return resp, nil
	}
	if r.answer != nil {
		return r.answer(req)
	}
	body, _ := io.ReadAll(req.Body)
	r.sent = append(r.sent, string(body))
	return reply("{}"), nil
}

// watch polls every interval for a while.
func (r *rig) watch(d time.Duration) {
	r.t.Helper()
	for end := r.clk.Now().Add(d); r.clk.Now().Before(end); r.clk.Advance(r.cfg.Interval) {
		r.poll()
	}
}

func (r *rig) poll() {
	r.t.Helper()
	w := r.keep
	if w == nil {
		w = open(r.cfg, r.clk, nil)
		w.client.Transport = r
	}
	w.tick(r.t.Context())
}

func (r *rig) says(reports ...string) {
	n := 0
	r.report = func() (int, string) { n++; return 200, reports[(n-1)%len(reports)] }
}

func TestAlternatingProblemsStillPage(t *testing.T) {
	r := newRig(t)
	n := 0
	// A core in a crash loop: refused connections, then a few seconds without a leader.
	r.report = func() (int, string) {
		if n++; n%2 == 0 {
			return 0, ""
		}
		return 200, `{"ok":false,"leader":{"held":false},"paging":"ok"}`
	}
	r.watch(time.Hour)
	if len(r.sent) < 10 {
		t.Fatalf("down for an hour and sent only %q", r.sent)
	}
}

func TestLoopFailingBehindALoadBalancer(t *testing.T) {
	r := newRig(t)
	// Only the leader knows about the loops. The other replica answers every second poll.
	r.says(`{"ok":false,"leader":{"held":true},"loops":{"paging":{"failures":9,"lastError":"x"}},"paging":"ok"}`, `{"ok":true,"leader":{"held":true},"loops":null,"paging":"ok"}`)
	r.watch(10 * time.Minute)
	if len(r.sent) == 0 || !strings.Contains(strings.Join(r.sent, ""), "paging") || strings.Contains(strings.Join(r.sent, ""), "normal") {
		t.Fatalf("%q", r.sent)
	}
	r.sent = nil
	// The failing leader goes away, and only other replicas answer from then on.
	r.says(`{"ok":true,"leader":{"held":true},"loops":null,"paging":"ok"}`)
	r.watch(10 * time.Minute)
	if len(r.sent) == 0 || !strings.Contains(r.sent[len(r.sent)-1], "normal") {
		t.Fatalf("paged forever about a loop nobody reports any more: %q", r.sent)
	}
}

func TestStuckLoop(t *testing.T) {
	r := newRig(t)
	started := r.clk.Now()
	// It never returns, so it neither fails nor succeeds.
	r.report = func() (int, string) {
		return 200, fmt.Sprintf(`{"ok":true,"leader":{"held":true},"loops":{"paging":{"lastOk":%q,"failures":0}},"paging":"ok"}`, started.UTC().Format(time.RFC3339))
	}
	r.watch(10 * time.Minute)
	if len(r.sent) == 0 || !strings.Contains(r.sent[0], "paging") {
		t.Fatalf("%q", r.sent)
	}
}

func TestOneFailedRunAfterALongPauseIsNotAnOutage(t *testing.T) {
	r := newRig(t)
	// A replica that led hours ago leads again, and its first run fails.
	old := r.clk.Now().Add(-5 * time.Hour).UTC().Format(time.RFC3339)
	r.says(fmt.Sprintf(`{"ok":true,"leader":{"held":true},"loops":{"publish":{"lastOk":%q,"failures":1,"lastError":"x"}},"paging":"ok"}`, old))
	r.poll()
	r.says(fine)
	r.watch(time.Hour)
	if len(r.sent) != 0 {
		t.Fatalf("%q", r.sent)
	}
}

func TestDeadPagingIsntHiddenByALesserProblem(t *testing.T) {
	r := newRig(t)
	r.says(`{"ok":false,"leader":{"held":true},"loops":{"publish":{"failures":9,"lastError":"x"}},"paging":"failing"}`)
	r.watch(6 * time.Minute)
	r.sent = nil
	r.watch(6 * time.Minute)
	if len(r.sent) == 0 || !strings.Contains(r.sent[0], "deliver pages") {
		t.Fatalf("%q", r.sent)
	}
}

func TestAcknowledgingOneProblemDoesntSilenceTheNext(t *testing.T) {
	r := newRig(t)
	r.cfg.Channels = []channel{{Kind: "pushover", Token: "token", User: "user"}}
	pages, acked := 0, false
	r.answer = func(req *http.Request) (*http.Response, error) {
		switch {
		case strings.HasSuffix(req.URL.Path, "/messages.json"):
			pages++
			return reply(fmt.Sprintf(`{"status":1,"receipt":"r%d"}`, pages)), nil
		case strings.HasSuffix(req.URL.Path, "/cancel.json"):
			return reply(`{"status":1}`), nil
		case acked:
			acked = false
			return reply(`{"status":1,"acknowledged":1}`), nil
		}
		return reply(`{"status":1}`), nil
	}
	r.says(`{"ok":false,"leader":{"held":true},"loops":{"publish":{"failures":9,"lastError":"x"}},"paging":"ok"}`)
	r.watch(5 * time.Minute)
	acked = true
	r.watch(time.Hour)
	if pages != 1 {
		t.Fatal("acknowledged, but paged", pages)
	}
	r.report = func() (int, string) { return 0, "" }
	r.watch(5 * time.Minute)
	if pages != 2 {
		t.Fatal("someone acknowledged a small problem, so nobody heard the core die")
	}
	acked = true
	r.watch(time.Hour)
	if pages != 2 {
		t.Fatal("acknowledged, but paged", pages)
	}
}

func TestAcknowledgingAnOldPageDoesntCoverWhatItNeverSaid(t *testing.T) {
	r := newRig(t)
	r.cfg.Channels = []channel{{Kind: "pushover", Token: "token", User: "user"}}
	var pages []string
	acked := false
	r.answer = func(req *http.Request) (*http.Response, error) {
		if strings.HasSuffix(req.URL.Path, "/messages.json") {
			pages = append(pages, req.FormValue("message"))
			return reply(`{"status":1,"receipt":"abc"}`), nil
		}
		if acked {
			acked = false
			return reply(`{"status":1,"acknowledged":1}`), nil
		}
		return reply(`{"status":1}`), nil
	}
	const loops = `"loops":{"publish":{"failures":9,"lastError":"x"}}`
	r.says(`{"ok":false,"leader":{"held":true},` + loops + `,"paging":"ok"}`)
	r.watch(5 * time.Minute)
	// Pushover is still repeating that when paging fails too.
	r.says(`{"ok":false,"leader":{"held":true},` + loops + `,"paging":"failing"}`)
	r.watch(10 * time.Minute)
	acked = true
	r.watch(time.Minute)
	if len(pages) != 2 || strings.Contains(pages[0], "deliver pages") || !strings.Contains(pages[1], "deliver pages") {
		t.Fatalf("%q", pages)
	}
}

func TestOldTelegramButtonDoesntCoverANewerProblem(t *testing.T) {
	r := newRig(t)
	r.cfg.Channels = []channel{{Kind: "telegram", Token: "bot", ChatID: "5"}}
	var buttons, pages []string
	pressed := -1
	r.answer = func(req *http.Request) (*http.Response, error) {
		if strings.HasSuffix(req.URL.Path, "/sendMessage") {
			var body struct {
				Text   string
				Markup struct {
					Rows [][]struct {
						Data string `json:"callback_data"`
					} `json:"inline_keyboard"`
				} `json:"reply_markup"`
			}
			must(t, json.NewDecoder(req.Body).Decode(&body))
			pages, buttons = append(pages, body.Text), append(buttons, body.Markup.Rows[0][0].Data)
		}
		if strings.HasSuffix(req.URL.Path, "/getUpdates") && pressed >= 0 {
			data := buttons[pressed]
			pressed = -1
			return reply(fmt.Sprintf(`{"ok":true,"result":[{"update_id":1,"callback_query":{"id":"q","data":%q,"message":{"chat":{"id":5}}}}]}`, data)), nil
		}
		return reply(`{"ok":true}`), nil
	}
	const loops = `"loops":{"publish":{"failures":9,"lastError":"x"}}`
	r.says(`{"ok":false,"leader":{"held":true},` + loops + `,"paging":"ok"}`)
	r.watch(4 * time.Minute)
	r.says(`{"ok":false,"leader":{"held":true},` + loops + `,"paging":"failing"}`)
	r.watch(10 * time.Minute)
	if !strings.Contains(pages[len(pages)-1], "deliver pages") {
		t.Fatalf("%q", pages)
	}
	pressed = 0
	n := len(pages)
	r.watch(10 * time.Minute)
	if len(pages) == n {
		t.Fatal("the button under an old page silenced a problem it never named")
	}
	pressed = len(pages) - 1
	n = len(pages)
	r.watch(time.Hour)
	if len(pages) != n {
		t.Fatalf("acknowledged, but paged: %q", pages[n:])
	}
}

func TestAcknowledgedProblemThatComesBackPagesAgain(t *testing.T) {
	r := newRig(t)
	r.cfg.Channels = []channel{{Kind: "pushover", Token: "token", User: "user"}}
	pages, acked := 0, false
	r.answer = func(req *http.Request) (*http.Response, error) {
		if strings.HasSuffix(req.URL.Path, "/messages.json") {
			pages++
			return reply(`{"status":1,"receipt":"abc"}`), nil
		}
		if acked {
			acked = false
			return reply(`{"status":1,"acknowledged":1}`), nil
		}
		return reply(`{"status":1}`), nil
	}
	const loops = `"loops":{"publish":{"failures":9,"lastError":"x"}}`
	both, one := `{"ok":false,"leader":{"held":true},`+loops+`,"paging":"failing"}`, `{"ok":false,"leader":{"held":true},`+loops+`,"paging":"ok"}`
	r.says(both)
	// The first page names only the loop, because paging gets longer to recover.
	for range 2 {
		r.watch(6 * time.Minute)
		acked = true
	}
	r.watch(10 * time.Minute)
	n := pages
	// Whoever answered got paging going again and left the other for later.
	r.says(one)
	r.watch(time.Hour)
	if pages != n {
		t.Fatal("paged about what's acknowledged", pages)
	}
	r.says(both)
	r.watch(10 * time.Minute)
	if pages == n {
		t.Fatal("paging broke a second time and nobody heard")
	}
}

func TestOldPagesAreCancelledEvenAfterTheNextOutage(t *testing.T) {
	r := newRig(t)
	r.cfg.Channels = []channel{{Kind: "pushover", Token: "token", User: "user"}}
	pages, broken := 0, true
	cancelled := map[string]bool{}
	r.answer = func(req *http.Request) (*http.Response, error) {
		switch {
		case strings.HasSuffix(req.URL.Path, "/messages.json"):
			if req.FormValue("priority") != "2" {
				return reply(`{"status":1}`), nil
			}
			pages++
			return reply(fmt.Sprintf(`{"status":1,"receipt":"r%d"}`, pages)), nil
		case strings.HasSuffix(req.URL.Path, "/cancel.json"):
			if broken {
				return nil, errors.New("timeout")
			}
			cancelled[strings.Split(req.URL.Path, "/")[3]] = true
		}
		return reply(`{"status":1}`), nil
	}
	down := func() (int, string) { return 0, "" }
	r.report = down
	r.watch(4 * time.Minute)
	r.says(fine)
	r.watch(time.Minute)
	r.report = down
	r.watch(4 * time.Minute)
	broken = false
	r.says(fine)
	r.watch(time.Minute)
	if pages != 2 || !cancelled["r1"] || !cancelled["r2"] {
		t.Fatal("Pushover goes on paging about an outage that's over", pages, cancelled)
	}
}

func TestFullDiskDoesntSilenceIt(t *testing.T) {
	r := newRig(t)
	blocked := filepath.Join(t.TempDir(), "file")
	must(t, os.WriteFile(blocked, nil, 0600))
	r.report = func() (int, string) { return 0, "" }
	w := open(r.cfg, r.clk, nil)
	w.cfg.State = filepath.Join(blocked, "state")
	w.client.Transport = r
	r.keep = w
	r.watch(9 * time.Minute)
	if len(r.sent) != 2 {
		t.Fatalf("want a page and one repeat, got %q", r.sent)
	}
}

func TestDamagedStateDoesntSilenceIt(t *testing.T) {
	r := newRig(t)
	must(t, os.WriteFile(r.cfg.State, []byte(`{"since":`), 0600))
	r.report = func() (int, string) { return 0, "" }
	r.watch(4 * time.Minute)
	if len(r.sent) != 1 {
		t.Fatalf("%q", r.sent)
	}
}

func TestExpiredReceiptPagesAgain(t *testing.T) {
	r := newRig(t)
	r.cfg.Channels = []channel{{Kind: "pushover", Token: "token", User: "user"}}
	pages := 0
	r.answer = func(req *http.Request) (*http.Response, error) {
		if strings.HasSuffix(req.URL.Path, "/messages.json") {
			pages++
			return reply(`{"status":1,"receipt":"abc"}`), nil
		}
		resp := reply(`{"status":0}`) // Pushover has forgotten the receipt
		resp.StatusCode = 404
		return resp, nil
	}
	r.report = func() (int, string) { return 0, "" }
	r.watch(12 * time.Hour)
	if pages < 3 {
		t.Fatal("Pushover gives up after 3 hours, and so did the watchdog:", pages)
	}
	r.says(fine)
	r.watch(time.Hour)
	if _, err := os.Stat(r.cfg.State); err != nil {
		t.Fatal(err)
	}
	w := open(r.cfg, r.clk, nil)
	if w.state.Outage != "" {
		t.Fatal("still trying to cancel a receipt that's gone")
	}
}

// The provider delivers, then fails to say so in time.
func TestSlowProviderDoesntPageEveryPoll(t *testing.T) {
	r := newRig(t)
	sends := 0
	r.answer = func(*http.Request) (*http.Response, error) { sends++; return nil, errors.New("timeout") }
	r.report = func() (int, string) { return 0, "" }
	r.watch(63 * time.Minute)
	if sends < 12 || sends > 17 {
		t.Fatal("an hour of outage paged", sends, "times")
	}
	sends = 0
	r.says(fine)
	r.watch(24 * time.Hour)
	if sends == 0 || sends > 10 {
		t.Fatal("said it was over", sends, "times")
	}
}

func TestClockSetBack(t *testing.T) {
	r := newRig(t)
	r.report = func() (int, string) { return 0, "" }
	r.watch(4 * time.Minute)
	r.clk.Set(r.clk.Now().Add(-1000 * time.Hour))
	r.sent = nil
	r.watch(20 * time.Minute)
	if len(r.sent) < 3 {
		t.Fatalf("%q", r.sent)
	}
}

func TestProblemsAreNamedCorrectly(t *testing.T) {
	for _, tc := range []struct {
		status       int
		report, want string
	}{
		{401, "unauthorized", "token"},
		{200, `{"ok":false,"leader":{"held":true},"loops":{},"paging":"ok"}`, "healthy"},
	} {
		r := newRig(t)
		r.report = func() (int, string) { return tc.status, tc.report }
		r.watch(4 * time.Minute)
		if len(r.sent) == 0 || strings.Contains(r.sent[0], "not responding") || !strings.Contains(r.sent[0], tc.want) {
			t.Errorf("%q", r.sent)
		}
	}
}

func TestSettingsErrorsSayWhere(t *testing.T) {
	path := filepath.Join(t.TempDir(), "watch.yaml")
	none := func(string) (string, bool) { return "", false }
	for text, want := range map[string]string{
		"core: https://f.example.org\ntoken: secret\nrepeat: often\n":                                                                                     "duration",
		"core: https://f.example.org\ntoken: secret\nrepaet: 5m\n":                                                                                        "line 3",
		"core: https://f.example.org\ntoken: secret\nchannels:\n  - {kind: webhook, url: 'https://a.example.org'}\n  - {kind: telegram, token: secret}\n": "channel 2 (telegram)",
		"token: secret\n": "core",
	} {
		must(t, os.WriteFile(path, []byte(text), 0600))
		if _, err := load([]string{"--config", path}, none); err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "secret") {
			t.Errorf("want %q in %v", want, err)
		}
	}
}
