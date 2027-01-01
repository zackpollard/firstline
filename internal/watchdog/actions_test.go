package watchdog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// bot is a Telegram that people can press buttons in.
type bot struct {
	*rig
	pages     []botPage
	answers   []string
	updates   []string
	confirmed int // how many of them it has forgotten
	fails     int // how many messages it refuses from now on
}

type botPage struct {
	Text    string
	Buttons map[string]string
}

const person = 5

func newBot(t *testing.T, chat, user, script string) *bot {
	b := &bot{rig: newRig(t)}
	b.cfg.Channels = []channel{{Kind: "telegram", Token: "bot", ChatID: chat, User: user}}
	b.cfg.Actions = []action{{Name: "Move visitors", Description: "They go straight home.", Command: []string{"sh", "-c", script}}}
	must(t, b.cfg.validate())
	b.answer = b.telegram
	b.report = func() (int, string) { return 0, "" }
	return b
}

func (b *bot) telegram(req *http.Request) (*http.Response, error) {
	var body struct {
		Text   string
		Offset int
		Markup struct {
			Rows [][]struct{ Text, Callback_data string } `json:"inline_keyboard"` //nolint:revive,staticcheck // as Telegram spells it
		} `json:"reply_markup"`
	}
	must(b.t, json.NewDecoder(req.Body).Decode(&body))
	switch filepath.Base(req.URL.Path) {
	case "sendMessage":
		if b.fails > 0 {
			b.fails--
			return nil, errors.New("no connection")
		}
		page := botPage{body.Text, map[string]string{}}
		for _, row := range body.Markup.Rows {
			if len(row[0].Callback_data) > 64 {
				b.t.Errorf("Telegram takes 64 bytes, not %d", len(row[0].Callback_data))
			}
			page.Buttons[row[0].Text] = row[0].Callback_data
		}
		b.pages = append(b.pages, page)
	case "answerCallbackQuery":
		b.answers = append(b.answers, body.Text)
	case "getUpdates":
		// It repeats what hasn't been confirmed, and nothing else.
		b.confirmed = min(max(b.confirmed, body.Offset-1), len(b.updates))
		return reply(`{"ok":true,"result":[` + strings.Join(b.updates[b.confirmed:], ",") + `]}`), nil
	}
	return reply(`{"ok":true}`), nil
}

// press has somebody press a button of a message, and returns the messages that led to.
func (b *bot) press(from int, page botPage, name string) []botPage {
	b.t.Helper()
	data, ok := page.Buttons[name]
	if !ok {
		b.t.Fatalf("no button %q under %q", name, page)
	}
	b.updates = append(b.updates, fmt.Sprintf(`{"update_id":%d,"callback_query":{"id":"q","data":%q,"from":{"id":%d},"message":{"chat":{"id":%s}}}}`, len(b.updates)+1, data, from, b.cfg.Channels[0].ChatID))
	n := len(b.pages)
	b.presses()
	return b.pages[n:]
}

func (b *bot) presses() {
	w := open(b.cfg, b.clk, nil)
	w.client.Transport = b
	w.presses(b.t.Context(), true)
}

func (b *bot) last() botPage { return b.pages[len(b.pages)-1] }

// counter is a script that adds a line to a file, and what reads how many there are.
func counter(t *testing.T) (string, func() int) {
	path := filepath.Join(t.TempDir(), "ran")
	return "echo ran >> " + path, func() int {
		b, _ := os.ReadFile(path)
		return strings.Count(string(b), "\n")
	}
}

func TestActionRunsAfterAQuestion(t *testing.T) {
	script, runs := counter(t)
	b := newBot(t, "5", "", script+"; echo first; echo visitors go home")
	b.watch(4 * time.Minute)
	page := b.last()
	if len(b.pages) != 1 || len(page.Buttons) != 2 || page.Buttons["Acknowledge"] == "" {
		t.Fatalf("%q", b.pages)
	}
	question := b.press(person, page, "Move visitors")
	if runs() != 0 || len(question) != 1 || question[0].Text != "Run “Move visitors”?\nThey go straight home." {
		t.Fatalf("%d %q", runs(), question)
	}
	done := b.press(person, question[0], "Yes, run it")
	if runs() != 1 || len(done) != 1 || done[0].Text != "Done: “Move visitors”.\nvisitors go home" || len(done[0].Buttons) != 0 {
		t.Fatalf("%d %q", runs(), done)
	}
	// The same button again, and Telegram repeating itself.
	if again := b.press(person, question[0], "Yes, run it"); runs() != 1 || len(again) != 0 {
		t.Fatalf("%d %q", runs(), again)
	}
	b.watch(10 * time.Minute)
	if runs() != 1 {
		t.Fatal("ran again by itself")
	}
	if again := b.press(person, b.last(), "Move visitors"); !strings.Contains(again[0].Text, "It already ran at ") {
		t.Fatalf("%q", again)
	}
	b.says(fine)
	b.poll()
	if text := b.last().Text; !strings.Contains(text, "back to normal") || !strings.Contains(text, "“Move visitors” ran at ") || len(b.last().Buttons) != 0 {
		t.Fatalf("%q", text)
	}
	want := []string{"See the next message.", "Running it now.", "This button is out of date. Use the newest message.", "See the next message."}
	if strings.Join(b.answers, "|") != strings.Join(want, "|") {
		t.Fatalf("%q", b.answers)
	}
}

func TestActionStaysAfterAcknowledging(t *testing.T) {
	script, runs := counter(t)
	b := newBot(t, "5", "", script)
	b.watch(4 * time.Minute)
	page := b.last()
	b.press(person, page, "Acknowledge")
	b.press(person, page, "Acknowledge")
	b.watch(time.Hour)
	if len(b.pages) != 1 {
		t.Fatalf("acknowledged, but paged: %q", b.pages)
	}
	b.press(person, b.press(person, page, "Move visitors")[0], "Yes, run it")
	if runs() != 1 {
		t.Fatal("whoever acknowledges first can't act any more")
	}
	b.watch(time.Hour)
	if len(b.pages) != 3 {
		t.Fatalf("acknowledged, but paged: %q", b.pages)
	}
}

func TestOnlyPeopleOnTheListCanAct(t *testing.T) {
	script, runs := counter(t)
	b := newBot(t, "-12", "7, 5", script)
	b.watch(4 * time.Minute)
	if got := b.press(6, b.last(), "Move visitors"); len(got) != 0 || !strings.Contains(b.answers[0], "can't use this button") {
		t.Fatalf("%q %q", got, b.answers)
	}
	question := b.press(7, b.last(), "Move visitors")[0]
	if got := b.press(6, question, "Yes, run it"); len(got) != 0 || runs() != 0 {
		t.Fatalf("somebody else in the group said yes: %q", got)
	}
	if b.press(5, question, "Yes, run it"); runs() != 1 {
		t.Fatal("the question isn't only for whoever asked")
	}
	// Anybody in the group can still acknowledge.
	b.press(6, b.pages[0], "Acknowledge")
	if b.answers[len(b.answers)-1] != "Acknowledged" {
		t.Fatalf("%q", b.answers)
	}
}

func TestQuestionThatIsAnsweredNoOrLate(t *testing.T) {
	script, runs := counter(t)
	b := newBot(t, "5", "", script)
	b.watch(4 * time.Minute)
	page := b.last()
	question := b.press(person, page, "Move visitors")[0]
	b.press(person, question, "No")
	b.press(person, question, "Yes, run it")
	question = b.press(person, page, "Move visitors")[0]
	newer := b.press(person, page, "Move visitors")[0]
	b.press(person, question, "Yes, run it")
	b.clk.Advance(answerWithin + time.Second)
	b.press(person, newer, "Yes, run it")
	if runs() != 0 {
		t.Fatal("ran without an answer to the open question")
	}
}

func TestOldPageCantActInALaterOutage(t *testing.T) {
	script, runs := counter(t)
	b := newBot(t, "5", "", script)
	b.watch(4 * time.Minute)
	page := b.last()
	question := b.press(person, page, "Move visitors")[0]
	b.says(fine)
	b.watch(time.Minute)
	b.report = func() (int, string) { return 0, "" }
	b.watch(4 * time.Minute)
	if got := append(b.press(person, page, "Move visitors"), b.press(person, question, "Yes, run it")...); len(got) != 0 || runs() != 0 {
		t.Fatalf("%q", got)
	}
}

func TestActionsAreForWhenFirstlineIsGone(t *testing.T) {
	b := newBot(t, "5", "", "true")
	b.says(`{"ok":false,"leader":{"held":true},"loops":{},"paging":"failing"}`)
	b.watch(6 * time.Minute)
	if len(b.pages) == 0 || len(b.last().Buttons) != 1 {
		t.Fatalf("%q", b.pages)
	}
}

func TestActionThatFails(t *testing.T) {
	for script, want := range map[string]string{
		"echo no connection >&2; exit 3": "“Move visitors” failed: exit status 3.\nno connection",
		"echo started; sleep 60":         "“Move visitors” took longer than 200ms and was stopped. Check what it did before you run it again.\nstarted",
	} {
		b := newBot(t, "5", "", script)
		b.cfg.Actions[0].Timeout = 200 * time.Millisecond
		b.watch(4 * time.Minute)
		got := b.press(person, b.press(person, b.last(), "Move visitors")[0], "Yes, run it")
		if len(got) != 1 || got[0].Text != want || got[0].Buttons["Move visitors"] == "" {
			t.Fatalf("%q", got)
		}
		if again := b.press(person, got[0], "Move visitors"); len(again) != 1 || again[0].Buttons["Yes, run it"] == "" {
			t.Fatalf("can't try again: %q", again)
		}
	}
}

func TestOutcomeArrivesInTheEnd(t *testing.T) {
	script, runs := counter(t)
	b := newBot(t, "5", "", script)
	b.watch(4 * time.Minute)
	question := b.press(person, b.last(), "Move visitors")[0]
	b.fails = 2
	if got := b.press(person, question, "Yes, run it"); len(got) != 0 {
		t.Fatalf("%q", got)
	}
	for range 3 {
		b.clk.Advance(b.cfg.Interval)
		b.presses()
	}
	if runs() != 1 || b.last().Text != "Done: “Move visitors”." || len(b.pages) != 3 {
		t.Fatalf("%d %q", runs(), b.pages)
	}
}

func TestOutcomeArrivesAfterTheOutage(t *testing.T) {
	b := newBot(t, "5", "", "echo no such name; false")
	b.watch(4 * time.Minute)
	question := b.press(person, b.last(), "Move visitors")[0]
	b.fails = 2 // the outcome twice, and then there's a connection again
	b.press(person, question, "Yes, run it")
	b.clk.Advance(b.cfg.Interval)
	b.says(fine)
	n := len(b.pages)
	b.watch(10 * time.Minute)
	if got := b.pages[n:]; len(got) != 2 || !strings.Contains(got[0].Text, "back to normal") || got[1].Text != "“Move visitors” failed: exit status 1.\nno such name" || len(got[1].Buttons) != 0 {
		t.Fatalf("%q", got)
	}
	// And it isn't sent for ever.
	b.report = func() (int, string) { return 0, "" }
	b.watch(4 * time.Minute)
	question = b.press(person, b.last(), "Move visitors")[0]
	b.fails = 1 << 30
	b.press(person, question, "Yes, run it")
	b.watch(2 * time.Hour)
	b.fails, n = 0, len(b.pages)
	b.presses()
	if len(b.pages) != n {
		t.Fatalf("%q", b.pages[n:])
	}
}

// Nobody reads presses once it's over, so a late outcome has no button.
func TestLateOutcomeHasNoButton(t *testing.T) {
	b := newBot(t, "5", "", "false")
	b.watch(4 * time.Minute)
	question := b.press(person, b.last(), "Move visitors")[0]
	b.fails = 1
	b.press(person, question, "Yes, run it")
	b.clk.Advance(b.cfg.Interval)
	b.says(fine)
	n := len(b.pages)
	b.poll()
	if got := b.pages[n:]; len(got) != 2 || !strings.Contains(got[0].Text, "failed") || len(got[0].Buttons) != 0 {
		t.Fatalf("%q", got)
	}
}

// The page may have arrived although the watchdog died before it heard so.
func TestButtonsWorkAfterACrashWhileSending(t *testing.T) {
	script, runs := counter(t)
	b := newBot(t, "5", "", script)
	var saved []byte
	b.answer = func(req *http.Request) (*http.Response, error) {
		if saved == nil {
			saved, _ = os.ReadFile(b.cfg.State)
		}
		return b.telegram(req)
	}
	b.watch(4 * time.Minute)
	must(t, os.WriteFile(b.cfg.State, saved, 0600))
	if b.press(person, b.press(person, b.last(), "Move visitors")[0], "Yes, run it"); runs() != 1 {
		t.Fatalf("%q", b.answers)
	}
}

// Pushover repeats by itself, so it has to hear of an acknowledgement in Telegram at once.
func TestAcknowledgingBetweenPollsStopsPushover(t *testing.T) {
	b := newBot(t, "5", "", "true")
	b.cfg.Channels = append(b.cfg.Channels, channel{Kind: "pushover", Token: "token", User: "user"})
	cancelled := 0
	b.answer = func(req *http.Request) (*http.Response, error) {
		switch filepath.Base(req.URL.Path) {
		case "messages.json":
			return reply(`{"status":1,"receipt":"r"}`), nil
		case "cancel.json":
			cancelled++
			return reply(`{"status":1}`), nil
		case "r.json":
			return reply(`{"status":1}`), nil
		}
		return b.telegram(req)
	}
	b.watch(4 * time.Minute)
	if b.press(person, b.last(), "Acknowledge"); cancelled != 1 {
		t.Fatal(cancelled)
	}
}

// Nobody gets a newer page after acknowledging, so the buttons have to outlive a correction.
func TestSettingsCorrectedDuringAnOutage(t *testing.T) {
	script, runs := counter(t)
	b := newBot(t, "-12", "7", "false")
	b.watch(4 * time.Minute)
	page := b.last()
	b.press(7, page, "Acknowledge")
	b.press(7, b.press(7, page, "Move visitors")[0], "Yes, run it")
	b.press(8, page, "Move visitors")
	b.cfg.Channels[0].User = "7, 8"
	b.cfg.Actions[0].Command = []string{"sh", "-c", script}
	if b.press(8, b.press(8, page, "Move visitors")[0], "Yes, run it"); runs() != 1 {
		t.Fatalf("%q %q", b.answers, b.pages)
	}
}

func TestActionsStayWhenTheProblemChanges(t *testing.T) {
	script, runs := counter(t)
	b := newBot(t, "5", "", script)
	b.watch(4 * time.Minute)
	b.press(person, b.last(), "Acknowledge")
	b.says(`{"ok":false,"leader":{"held":false},"paging":"ok"}`)
	b.watch(4 * time.Minute)
	if len(b.pages) != 2 || !strings.Contains(b.last().Text, "no active leader") {
		t.Fatalf("%q", b.pages)
	}
	if b.press(person, b.press(person, b.last(), "Move visitors")[0], "Yes, run it"); runs() != 1 {
		t.Fatalf("%q", b.answers)
	}
}

func TestDownAgainBeforeAnybodyHeardItWasBack(t *testing.T) {
	script, _ := counter(t)
	b := newBot(t, "5", "", script)
	b.watch(4 * time.Minute)
	b.press(person, b.press(person, b.last(), "Move visitors")[0], "Yes, run it")
	b.fails = 1
	b.says(fine)
	b.poll()
	b.clk.Advance(b.cfg.Interval)
	b.report = func() (int, string) { return 0, "" }
	b.watch(4 * time.Minute)
	b.says(fine)
	b.poll()
	if text := b.last().Text; !strings.Contains(text, "back to normal") || !strings.Contains(text, "“Move visitors” ran at ") {
		t.Fatalf("%q", text)
	}
}

// A short blip isn't a new outage, and what's still to be said has to survive it.
func TestBlipBeforeAnybodyHeardItWasBack(t *testing.T) {
	b := newBot(t, "5", "", "true")
	b.watch(4 * time.Minute)
	b.press(person, b.press(person, b.last(), "Move visitors")[0], "Yes, run it")
	n := len(b.pages)
	b.fails = 1
	for _, report := range []func() (int, string){func() (int, string) { return 200, fine }, func() (int, string) { return 0, "" }} {
		b.report = report
		b.poll()
		b.clk.Advance(b.cfg.Interval)
	}
	b.says(fine)
	b.watch(time.Hour)
	if got := b.pages[n:]; len(got) != 1 || !strings.Contains(got[0].Text, "back to normal") || !strings.Contains(got[0].Text, "ran at ") {
		t.Fatalf("%q", got)
	}
	// The next problem counts from its own beginning, and pages again.
	b.report = func() (int, string) { return 0, "" }
	b.watch(2 * time.Minute)
	if len(b.pages) != n+1 {
		t.Fatalf("paged too early: %q", b.pages[n+1:])
	}
	if b.watch(2 * time.Minute); len(b.pages) != n+2 {
		t.Fatalf("%q", b.pages[n+1:])
	}
}

func TestQuestionAboutAnActionThatIsGone(t *testing.T) {
	b := newBot(t, "5", "", "true")
	b.watch(4 * time.Minute)
	question := b.press(person, b.last(), "Move visitors")[0]
	b.cfg.Actions[0].Name = "Move everybody"
	b.press(person, question, "Yes, run it")
	if said := b.answers[len(b.answers)-1]; !strings.Contains(said, "out of date") {
		t.Fatal(said)
	}
}

// The disk is full, and the watchdog dies while the command runs.
func TestOneYesNeverRunsTwice(t *testing.T) {
	script, runs := counter(t)
	b := newBot(t, "5", "", script)
	b.watch(4 * time.Minute)
	question := b.press(person, b.last(), "Move visitors")[0]
	saved, err := os.ReadFile(b.cfg.State)
	must(t, err)
	b.press(person, question, "Yes, run it")
	must(t, os.WriteFile(b.cfg.State, saved, 0600))
	b.presses()
	if runs() != 1 {
		t.Fatal(runs())
	}
}

func TestStoppedWhileAnActionRuns(t *testing.T) {
	b := newBot(t, "5", "", "sleep 60")
	b.watch(4 * time.Minute)
	question := b.press(person, b.last(), "Move visitors")[0]
	b.updates = append(b.updates, fmt.Sprintf(`{"update_id":2,"callback_query":{"id":"q","data":%q,"from":{"id":5},"message":{"chat":{"id":5}}}}`, question.Buttons["Yes, run it"]))
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	w := open(b.cfg, b.clk, nil)
	w.client.Transport = b
	w.presses(ctx, true)
	n := len(b.pages)
	b.presses()
	b.presses()
	if len(b.pages) != n+1 || !strings.Contains(b.last().Text, "stopped while “Move visitors” was running") {
		t.Fatalf("%q", b.pages[n:])
	}
}

func TestActionsDontGetTheWatchdogsSecrets(t *testing.T) {
	t.Setenv("FIRSTLINE_WATCH_TOKEN", "private")
	t.Setenv("OTHER", "kept")
	said, err := execute(t.Context(), action{Command: []string{"sh", "-c", `echo "<$FIRSTLINE_WATCH_TOKEN$OTHER>"`}, Timeout: time.Minute})
	if err != nil || said != "<kept>" {
		t.Fatal(said, err)
	}
	said, err = execute(t.Context(), action{Command: []string{"sh", "-c", `i=0; while [ $i -lt 3000 ]; do echo "line $i"; i=$((i+1)); done; printf '\n \n'`}, Timeout: time.Minute})
	if err != nil || said != "line 2999" {
		t.Fatal(said, err)
	}
}

func TestActionExample(t *testing.T) {
	doc, err := os.ReadFile("README.md")
	must(t, err)
	_, example, ok := strings.Cut(string(doc), "```yaml\nactions:\n")
	if !ok {
		t.Fatal("missing YAML example")
	}
	example, _, _ = strings.Cut(example, "```")
	path := filepath.Join(t.TempDir(), "watchdog.yaml")
	must(t, os.WriteFile(path, []byte("core: https://firstline.example.org\ntoken: a\nchannels: [{kind: telegram, token: '1:a', chatId: '5'}]\nactions:\n"+example), 0600))
	cfg, err := load([]string{"--config", path}, func(string) (string, bool) { return "", false })
	must(t, err)
	if len(cfg.Actions) != 1 || cfg.Actions[0].Description == "" || cfg.Actions[0].Timeout != time.Minute {
		t.Fatal(cfg.Actions)
	}
}

func TestActionSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "actions.yaml")
	vars := map[string]string{
		"FIRSTLINE_WATCHDOG_CORE": "https://firstline.example.org", "FIRSTLINE_WATCHDOG_TOKEN": "test", "FIRSTLINE_WATCHDOG_ACTIONS": path,
		"FIRSTLINE_WATCHDOG_TELEGRAM_TOKEN": "1:d", "FIRSTLINE_WATCHDOG_TELEGRAM_CHAT_ID": "2",
	}
	try := func(file string) (settings, error) {
		must(t, os.WriteFile(path, []byte(file), 0600))
		return load(nil, func(key string) (string, bool) { v, ok := vars[key]; return v, ok })
	}
	const good = "- {name: Move visitors, command: [sh, -c, 'true']}\n"
	cfg, err := try(good + "- {name: Other, description: Text, command: [sh], timeout: 5m}\n")
	must(t, err)
	if len(cfg.Actions) != 2 || cfg.Actions[0].Timeout != time.Minute || cfg.Actions[1].Timeout != 5*time.Minute {
		t.Fatal(cfg.Actions)
	}
	// It still has to page without an action that can't start.
	cfg, err = try(good + "- {name: Other, command: [nowhere]}\n")
	if err != nil || len(cfg.Actions) != 1 || len(cfg.skipped) != 1 || !strings.Contains(cfg.skipped[0].Error(), `can't start "nowhere"`) {
		t.Fatal(cfg.Actions, cfg.skipped, err)
	}
	for file, want := range map[string]string{
		good + good:                               "two actions",
		strings.Repeat(good, 6):                   "five",
		"- {command: [sh]}":                       "a name",
		"- {name: A}":                             "a command",
		"- {name: A, command: sh}":                "line 1",
		"- {name: A, run: [sh]}":                  "line 1",
		"- {name: A, command: [sh], timeout: 6m}": "timeout",
		"- {name: " + strings.Repeat("a", 41) + ", command: [sh]}":                    "40",
		"- {name: A, timeout: -1s, command: [sh]}":                                    "timeout",
		"- {name: A, timeout: soon, command: [sh]}":                                   "",
		"- {name: \"A\\nB\", command: [sh]}":                                          "a name",
		"- {name: A, command: [sh], description: '" + strings.Repeat("a", 501) + "'}": "500",
	} {
		if _, err := try(file); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", file, err)
		}
	}
	vars["FIRSTLINE_WATCHDOG_TELEGRAM_CHAT_ID"] = "-2"
	if _, err := try(good); err == nil || !strings.Contains(err.Error(), "channel 1 (telegram) needs user") {
		t.Error("anybody in the group could run it:", err)
	}
	vars["FIRSTLINE_WATCHDOG_TELEGRAM_USER"] = "3, 4"
	if _, err := try(good); err != nil {
		t.Error(err)
	}
	vars["FIRSTLINE_WATCHDOG_TELEGRAM_USER"] = "3, @name"
	if _, err := try(good); err == nil {
		t.Error("a name isn't an ID")
	}
	delete(vars, "FIRSTLINE_WATCHDOG_TELEGRAM_TOKEN")
	vars["FIRSTLINE_WATCHDOG_WEBHOOK"] = "https://example.org/pages"
	if _, err := try(good); err == nil || !strings.Contains(err.Error(), "telegram") {
		t.Error("nobody could ever run it:", err)
	}
}
