package chat

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/runnerproto"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// deciding stores what somebody decided, as the real service does once it has checked the call.
type deciding struct {
	core.Tools
	db *store.Store
}

func (d deciding) Decide(ctx context.Context, user, call string, in core.ApprovalDecision) (*domain.ToolCall, error) {
	if in.Grant != nil {
		return nil, domain.ErrForbidden
	}
	if in.Approve {
		return nil, d.db.ApproveToolCall(ctx, call, user)
	}
	return nil, d.db.RejectToolCall(ctx, call, user)
}

func host(t *testing.T, db *store.Store, name string) string {
	t.Helper()
	runner := domain.Runner{Name: name, PublicKey: name}
	check(t, db.CreateRunner(t.Context(), &runner))
	return runner.ID
}

// proposed is a call that waits for a person, with the arguments as they're stored.
func proposed(t *testing.T, db *store.Store, i domain.Incident, tool, runner string, args map[string]any) domain.ToolCall {
	t.Helper()
	raw, err := json.Marshal(args)
	check(t, err)
	c := domain.ToolCall{Tool: tool, IncidentID: &i.ID, Args: raw, Class: domain.ClassDangerous, RunnerID: &runner, Actor: domain.AgentActor("run"), Reason: "It may be stuck.", Status: domain.CallPendingApproval, Decision: domain.EffectAsk}
	check(t, db.InsertToolCall(t.Context(), &c))
	return c
}

func script(command string, more ...map[string]any) map[string]any {
	args := map[string]any{"command": command, "expected": "The app starts.", "seconds": 5, "uid": "1000"}
	for _, m := range more {
		for k, v := range m {
			args[k] = v
		}
	}
	return args
}

// One press shows the script again, the second one runs that script and no other.
func TestApprovingAScript(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		s.Tools = deciding{db: db}
		atlas, birch := host(t, db, "atlas"), host(t, db, "birch")
		const command = "cd /srv/photos\nrm -f app.lock\n./start --now\necho \"started\u202e\""
		c := proposed(t, db, i, "run_command", atlas, script(command))
		other := proposed(t, db, i, "run_command", birch, script(command))
		check(t, s.syncRoom(t.Context(), r))
		asked, message := post{}, 0
		for n, p := range app.sent() {
			if p.Title == "Run a script on atlas?" {
				asked, message = p, n+1
			}
		}
		const shown = `run_command on atlas (dangerous)
As the runner in /
User: 1000
Time limit: 5 seconds
Run once with /bin/sh -c
│ cd /srv/photos
│ rm -f app.lock
│ ./start --now
│ echo "started\u202e"
Characters you can't see, shown by their code: \u202e on line 4
Expected: The app starts.`
		if asked.Code != shown || labels(asked) != "Approve, Deny" {
			t.Fatal(labels(asked), asked.Plain())
		}
		take(t, s, []room{r}, press(1, message, pressed(asked, "Approve"), "12"))
		sure := app.last()
		if sure.Message != strconv.Itoa(message) || sure.Code != shown || labels(sure) != "Yes, run it, Back" {
			t.Fatal(labels(sure), sure.Plain())
		}
		is := func(id string, status domain.ToolCallStatus) domain.ToolCall {
			t.Helper()
			now, err := db.ToolCall(t.Context(), id)
			if err != nil || now.Status != status {
				t.Fatal(now.Status, app.said(), err)
			}
			return now
		}
		is(c.ID, domain.CallPendingApproval)
		take(t, s, []room{r}, press(2, message, pressed(sure, "Yes, run it"), "12"))
		if now := is(c.ID, domain.CallApproved); now.DecidedBy != r.UserID || now.DecidedVia != "Example" || now.ApprovalAction("atlas") != shown {
			t.Fatal(now)
		}
		is(other.ID, domain.CallPendingApproval)
	})
}

func TestAScriptThatIsTooLongForTheChat(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		s.Tools = deciding{db: db}
		c := proposed(t, db, i, "run_command", host(t, db, "atlas"), script(strings.Repeat("echo ok\n", 400)+"rm -rf /srv/photos"))
		check(t, s.syncRoom(t.Context(), r))
		p := app.last()
		if labels(p) != "Deny" || p.Code != "" || !strings.Contains(p.Text, "Review it in the console.") {
			t.Fatal(labels(p), p.Plain())
		}
		take(t, s, []room{r}, press(1, len(app.sent()), pressed(p, "Deny"), "12"))
		if now, err := db.ToolCall(t.Context(), c.ID); err != nil || now.Status != domain.CallRejected {
			t.Fatal(now.Status, app.said(), err)
		}
	})
}

// The name of a stored secret isn't one, and the message says where it goes.
// The press on Back and the one that confirms can cross each other.
func TestCancellingAnApproval(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		s.Tools = deciding{db: db}
		c := proposed(t, db, i, "run_command", host(t, db, "atlas"), script("date"))
		check(t, s.syncRoom(t.Context(), r))
		message := len(app.sent())
		asked := app.last()
		take(t, s, []room{r}, press(1, message, pressed(asked, "Approve"), "12"))
		sure := app.last()
		out, err := s.carryOut(t.Context(), "bot", []room{r}, press(2, message, pressed(sure, "Back"), "12"))
		if err != nil || out.answer != "Approval cancelled. No action was taken." {
			t.Fatal(out.answer, err)
		}
		take(t, s, []room{r}, press(3, message, pressed(sure, "Yes, run it"), "12"))
		if now, err := db.ToolCall(t.Context(), c.ID); err != nil || now.Status != domain.CallPendingApproval {
			t.Fatal("it was approved after it was cancelled", now.Status, err)
		}
	})
}

func TestApprovingWithAStoredSecret(t *testing.T) {
	const version = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	key := map[string]any{"secrets": "TOKEN=metrics-key", "_secretVersion": version}
	request := func(header, library string) map[string]any {
		return map[string]any{"_request": "POST https://photos.example.org/scan\nHeader " + header + "\nSend secret photos-key to photos.example.org.\nReturn status and duration.", "_version": version, "library": library}
	}
	db, clk := storetest.New(t)
	s, r, i, _ := fixture(t, db, clk, true)
	atlas := host(t, db, "atlas")
	for name, tc := range map[string]struct {
		tool, shows string
		args        map[string]any
	}{
		"on a host":                    {"run_command", "Secret metrics-key as TOKEN on atlas\nThe command can print or send the secret", script("/usr/local/bin/requeue", key)},
		"in a container":               {"run_command", "Secret metrics-key as TOKEN on photos on atlas\n", script("/app/requeue", key, map[string]any{"container": "photos", "containerId": strings.Repeat("a", 64), "image": "sha256:" + strings.Repeat("b", 64), "user": "root"})},
		"bearer":                       {"request_scan", "Header Authorization: Bearer [secret photos-key]\n", request("Authorization: Bearer [secret photos-key]", "films")},
		"another header":               {"request_scan", "Header X-Api-Key: [secret photos-key]\n", request("X-Api-Key: [secret photos-key]", "films")},
		"a password in the script":     {"run_command", "", script("mysql --password=planted-secret", key)},
		"a variable after bearer":      {"run_command", "", script(`curl -H "Authorization: Bearer $TOKEN" https://photos.example.org/scan`, key)},
		"a password in what to expect": {"run_command", "", script("/app/requeue", key, map[string]any{"expected": "password=planted-secret"})},
		"a token as a name":            {"run_command", "", script("/app/requeue", map[string]any{"secrets": "TOKEN=ghp_planted0secret0planted0", "_secretVersion": version})},
		"a password in the header":     {"request_scan", "", request("Authorization: Bearer planted-secret", "films")},
		"a token made to look stored":  {"request_scan", "", request("X-Api-Key: [secret photos-key]", "[secret ghp_planted0secret0planted0]")},
		"a password behind the name":   {"request_scan", "", request("Authorization: Bearer [secret photos-key]planted-secret", "films")},
		"an argument masked before":    {"request_scan", "", request("X-Api-Key: [secret photos-key]", "password=[redacted]")},
	} {
		t.Run(name, func(t *testing.T) {
			p, _, err := s.approval(t.Context(), r, proposed(t, db, i, tc.tool, atlas, tc.args))
			check(t, err)
			if strings.Contains(p.Plain(), "planted") {
				t.Fatal(p.Plain())
			}
			want := "Approve, Deny"
			if tc.shows == "" {
				want = "Deny"
			}
			if labels(p) != want || !strings.Contains(p.Code, tc.shows) || (p.Code == "") != (tc.shows == "") {
				t.Error(labels(p), p.Plain())
			}
		})
	}
}

// oneTime is a script with two secrets that nobody allowed on its host.
func oneTime(command string) map[string]any {
	return script(command, map[string]any{
		"secrets": "SECRET=mail-key", "keys": []map[string]string{{"variable": "TOKEN", "store": "vault", "key": "Apps/Queue, main/api_key=x"}}, "_secretVersion": strings.Repeat("c", 64),
		"_oneTimeKeys": []domain.OneTimeKey{{Variable: "SECRET", Secret: "mail-key"}, {Variable: "TOKEN", Store: "vault", Key: "Apps/Queue, main/api_key=x"}},
	})
}

func TestApprovingAKeyForOneRun(t *testing.T) {
	const (
		title = "Run a script on atlas with a secret for this one run?"
		only  = "Only an admin can approve this."
	)
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		s.Tools = deciding{db: db}
		r = group(t, db, r)
		rooms := []room{r, second(t, db, r)} // the second one is an admin too, until they aren't
		becomes(t, db, rooms[1], domain.RoleResponder)
		introduce(rooms)
		c := proposed(t, db, i, "run_command", host(t, db, "atlas"), oneTime("true"))
		check(t, s.syncRoom(t.Context(), rooms...))
		asked := app.last()
		if asked.Title != title || labels(asked) != "Approve, Deny" || !strings.Contains(asked.Code, "SECRET on atlas is the secret mail-key\nTOKEN on atlas is the key \"Apps/Queue, main/api_key=x\" from the store vault\nOnly an admin can approve that") {
			t.Fatal(labels(asked), asked.Plain())
		}
		message := len(app.sent())
		is := func(want domain.ToolCallStatus) {
			t.Helper()
			if now, err := db.ToolCall(t.Context(), c.ID); err != nil || now.Status != want {
				t.Fatal(now.Status, app.said(), err)
			}
		}
		take(t, s, rooms, press(1, message, pressed(asked, "Approve"), "13"))
		if !strings.Contains(app.said(), only) || len(app.sent()) != message {
			t.Fatal("someone who isn't an admin was asked to confirm it", app.said(), app.last().Plain())
		}
		take(t, s, rooms, press(2, message, pressed(asked, "Approve"), "12"))
		sure := pressed(app.last(), "Yes, run it")
		becomes(t, db, r, domain.RoleResponder)
		becomes(t, db, rooms[1], domain.RoleAdmin)
		take(t, s, rooms, press(3, message, sure, "12"))
		is(domain.CallPendingApproval)
		if !strings.Contains(app.said(), only) {
			t.Error("someone who isn't an admin any more isn't told", app.said())
		}
		becomes(t, db, r, domain.RoleAdmin)
		take(t, s, rooms, press(4, message, sure, "12"))
		is(domain.CallApproved)
	})
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		s.Tools = deciding{db: db}
		becomes(t, db, r, domain.RoleResponder)
		c := proposed(t, db, i, "run_command", host(t, db, "atlas"), oneTime("true"))
		check(t, s.syncRoom(t.Context(), r))
		asked := app.last()
		if labels(asked) != "Deny" || !strings.Contains(asked.Plain(), only) || !strings.Contains(asked.Code, "mail-key") {
			t.Fatal(labels(asked), asked.Plain())
		}
		take(t, s, []room{r}, press(1, len(app.sent()), pressed(asked, "Deny"), "12"))
		if now, err := db.ToolCall(t.Context(), c.ID); err != nil || now.Status != domain.CallRejected {
			t.Fatal(now.Status, app.said(), err)
		}
		if p := app.last(); p.Kind != "prompt" || !strings.Contains(p.Text, "It can’t ask for a denied key again in this incident, even if your reason says so.") {
			t.Error("whoever writes how to do it right isn't told that this doesn't let it ask again", p.Plain())
		}
	})
}

// Whoever approved it has to know if it ran before they do it again. A script can print a lot
// after what Firstline says about it.
func TestHowACommandEnded(t *testing.T) {
	const (
		still  = runnerproto.MayStillRun + ". The runner tried to stop it, because its time was up."
		killed = "Killed the command, because its time was up. What it did before that stays, so check before repeating it."
	)
	chatty := strings.Repeat("\nwaiting for the lock", 40)
	for name, tc := range map[string]struct {
		status        domain.ToolCallStatus
		ran           domain.ToolRan
		output        string
		title, reason string
	}{
		"still running": {domain.CallFailed, domain.RanUnknown, still + chatty, "May have run · Unclear · ", "Its result was lost, so nobody knows how it ended"},
		"lost":          {domain.CallFailed, domain.RanUnknown, "Firstline lost track of this call.", "May have run · Unclear · ", "Its result was lost, so nobody knows how it ended"},
		"never started": {domain.CallFailed, domain.RanNo, runnerproto.NotRun("the container or image changed since approval"), "Didn't run · ", ""},
		"killed":        {domain.CallFailed, domain.RanYes, killed + chatty, "Failed · Unclear · ", "No active checks"},
		"dropped":       {domain.CallCancelled, domain.RanNo, "This wasn't run, because the incident is resolved.", "Approved, but not run · ", ""},
		"fine":          {domain.CallSucceeded, domain.RanYes, "Exit code 0 after 2ms" + chatty, "Succeeded · Unclear · ", "No active checks"},
	} {
		t.Run(name, func(t *testing.T) {
			storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
				s, r, i, app := fixture(t, db, clk, true)
				c := proposed(t, db, i, "run_command", host(t, db, "atlas"), script("./start --now"))
				check(t, s.syncRoom(t.Context(), r))
				check(t, db.ApproveToolCall(t.Context(), c.ID, r.UserID))
				check(t, db.StartToolCall(t.Context(), c.ID, clk.Now(), clk.Now().Add(time.Minute)))
				check(t, db.FinishToolCall(t.Context(), c.ID, tc.status, tc.ran, tc.output, tc.status != domain.CallSucceeded))
				check(t, s.syncRoom(t.Context(), r))
				p := app.last()
				if p.Title != tc.title+"Run a script on atlas" || p.State.Description != tc.reason || p.Body[len(p.Body)-1].Kind != "quote" {
					t.Error(p.Plain())
				}
				first, _, long := strings.Cut(tc.output, "\n")
				visible := ""
				for _, b := range p.Body {
					if b.Kind == "" {
						visible += b.Text
					} else if b.Kind == "fold" && b.Open {
						visible += b.Children[0].Text
					}
				}
				if want := tc.status != domain.CallSucceeded; strings.HasPrefix(visible, first) != want || long && strings.Contains(visible, "waiting") {
					t.Errorf("%q can be seen", visible)
				}
			})
		})
	}
}

// "Running a script may have run" sounds as if it still does.
func TestStepsSayWhetherItRan(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, _, i, _ := fixture(t, db, clk, true)
		c := proposed(t, db, i, "run_command", host(t, db, "atlas"), script("./start --now"))
		for ended, want := range map[string]string{
			"may have run": " Run a script on atlas: may have run",
			"wasn't run":   " Run a script on atlas: not run",
			"failed":       " Running a script on atlas failed",
			"finished":     " Running a script on atlas finished",
		} {
			e := domain.TimelineEntry{IncidentID: i.ID, Kind: domain.TimelineTool, Actor: c.Actor, Title: "run_command on atlas " + ended, Data: []byte(`{"toolCallId":"` + c.ID + `"}`)}
			if got := s.steps(t.Context(), []domain.TimelineEntry{e}, []domain.ToolCall{c})[0].Spans[0].Text; got != want {
				t.Errorf("got %q, want %q", got, want)
			}
		}
	})
}

func TestTakingOverStopsACommand(t *testing.T) {
	const stops = "An approved command hasn’t ended yet. This stops it, even halfway."
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		s.Incidents = &owners{}
		c := proposed(t, db, i, "run_command", host(t, db, "atlas"), script("./start --now"))
		check(t, s.syncRoom(t.Context(), r))
		n := int64(0)
		warns := func(want bool) {
			t.Helper()
			for _, label := range []string{"Take over", "Resolve"} {
				check(t, s.syncRoom(t.Context(), r)) // a button works once
				var card post
				for _, p := range app.sent() {
					if p.Kind == "card" {
						card = p
					}
				}
				n++
				take(t, s, []room{r}, press(n, 2, pressed(card, label), "12"))
				p := app.last()
				if p.Kind != "confirmation" || strings.HasSuffix(p.Text, stops) != want {
					t.Error(label, n, p)
				}
				if label == "Take over" && !strings.Contains(p.Text, "It can’t run its own scripts or connect networks until you hand it back.") {
					t.Error("it asks before those, or so it says: ", p.Text)
				}
			}
		}
		warns(false)
		check(t, db.ApproveToolCall(t.Context(), c.ID, r.UserID))
		warns(true)
		check(t, db.StartToolCall(t.Context(), c.ID, clk.Now(), clk.Now().Add(time.Minute)))
		warns(true)
		check(t, db.FinishToolCall(t.Context(), c.ID, domain.CallSucceeded, domain.RanYes, "ok", false))
		warns(false)
	})
}
