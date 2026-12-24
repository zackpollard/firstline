package store_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// script is what's stored with a run_command call, with some of it changed or, when nil, left out.
func script(command string, change ...map[string]any) string {
	args := map[string]any{"command": command, "expected": "It answers.", "seconds": 20, "uid": "1000"}
	for _, c := range change {
		maps.Copy(args, c)
	}
	maps.DeleteFunc(args, func(_ string, v any) bool { return v == nil })
	raw, _ := json.Marshal(args)
	return string(raw)
}

func inside(container string) map[string]any {
	return map[string]any{"container": container, "containerId": strings.Repeat("a", 64), "image": "sha256:" + strings.Repeat("b", 64), "user": "1000:1000"}
}

// ran is a command, or a call of another class than call would give it, on a runner.
func ran(class domain.ToolClass, runner *string) func(*domain.ToolCall) {
	return func(c *domain.ToolCall) { c.Class, c.RunnerID = class, runner }
}

func lost(c *domain.ToolCall) { c.Status, c.Ran = domain.CallFailed, domain.RanUnknown }

func (o *outages) attempts(inc domain.Incident) []store.Attempt {
	o.Helper()
	list, err := o.s.Attempts(o.Context(), inc)
	o.must(err)
	return list
}

func TestWhatCameOfACommand(t *testing.T) {
	const network = `{"container":"photos-app","network":"edge","containerId":"aa","image":"sha256:bb","expected":"It answers."}`
	for name, tool := range map[string]struct {
		name, args string
		class      domain.ToolClass
	}{
		"on a host":      {"run_command", script("rm -f /srv/app.lock"), domain.ClassDangerous},
		"in a container": {"run_command", script("rm -f /tmp/app.lock", inside("photos-app")), domain.ClassDangerous},
		"a network":      {"docker_network_connect", network, domain.ClassWrite},
	} {
		t.Run(name, func(t *testing.T) {
			storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
				o := newOutages(t, s, clk)
				atlas := o.runner("atlas")
				app := o.component("photos", atlas)
				try := func(change ...func(*domain.ToolCall)) (domain.Incident, domain.Check, domain.ToolCall) {
					inc, checks := o.start(app)
					return inc, checks[0], o.call(inc, tool.name, tool.args, append([]func(*domain.ToolCall){ran(tool.class, atlas)}, change...)...)
				}
				failed := func(inc domain.Incident, c domain.ToolCall) bool {
					t.Helper()
					v, err := s.JustFailed(t.Context(), inc, c)
					o.must(err)
					return v
				}

				inc, k, c := try()
				clk.Advance(time.Minute)
				o.want(inc, c, "unclear", "No recovery")
				o.recover(inc, k)
				o.want(inc, c, "helped", "recovered")
				if failed(inc, c) {
					t.Error("it says that what helped has just failed")
				}

				inc, _, c = try()
				clk.Advance(10 * time.Minute)
				o.want(inc, c, "didn't help", "ten minutes")
				if !failed(inc, c) {
					t.Error("it doesn't say that this has just failed")
				}

				// A script can do its work and then exit with an error, as a restart can.
				exits := func(c *domain.ToolCall) { c.Status, c.Ran, c.IsError = domain.CallFailed, domain.RanYes, true }
				inc, k, c = try(exits)
				clk.Advance(time.Minute)
				o.recover(inc, k)
				o.want(inc, c, "unclear", "returned an error")
				inc, _, c = try(exits)
				clk.Advance(10 * time.Minute)
				o.want(inc, c, "didn't help", "ten minutes")

				inc, _, c = try()
				o.call(inc, "add_note", `{"action_failed":true,"title":"Still broken"}`)
				o.want(inc, c, "didn't help", "didn't work")

				// Nobody knows whether it ran, whatever happened after it.
				inc, k, c = try(lost)
				o.call(inc, "add_note", `{"action_failed":true,"title":"Still broken"}`)
				o.want(inc, c, "unclear", "result was lost")
				clk.Advance(20 * time.Minute)
				o.want(inc, c, "unclear", "result was lost")
				o.recover(inc, k)
				o.want(inc, c, "unclear", "result was lost")
				if failed(inc, c) {
					t.Error("it calls a lost command a failure")
				}
				o.must(s.CorrectOutcome(t.Context(), c.ID, "helped"))
				o.want(inc, c, "helped", "Corrected by a person")

				// What never ran was never tried.
				inc, _, _ = try(func(c *domain.ToolCall) { c.Status, c.Ran = domain.CallCancelled, domain.RanNo })
				o.call(inc, tool.name, tool.args, ran(tool.class, atlas), func(c *domain.ToolCall) {
					c.Status, c.Ran, c.IsError = domain.CallFailed, domain.RanNo, true
				})
				o.call(inc, tool.name, tool.args, ran(tool.class, atlas), func(c *domain.ToolCall) {
					c.Status, c.StartedAt, c.FinishedAt = domain.CallRejected, nil, nil
				})
				if list := o.attempts(inc); len(list) != 0 {
					t.Errorf("%+v", list)
				}
			})
		})
	}
}

func TestTheSameCommandAgain(t *testing.T) {
	const command = "rm -f /srv/app.lock\nsystemctl --user start app"
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		o := newOutages(t, s, clk)
		atlas, birch := o.runner("atlas"), o.runner("birch")
		app := o.component("photos", atlas)
		key := map[string]any{"secrets": "TOKEN=metrics-key", "_secretVersion": strings.Repeat("c", 64)}
		for name, tc := range map[string]struct {
			tool, was, now string
			on             *string
			same           bool
		}{
			"the same":                       {was: script(command), now: script(command), same: true},
			"space around it":                {was: script(command), now: script("\n  " + command + " \t\r\n"), same: true},
			"other line endings":             {was: script(command), now: script(strings.ReplaceAll(command, "\n", "\r\n")), same: true},
			"other words for the result":     {was: script(command), now: script(command, map[string]any{"expected": "Started.", "seconds": 60}), same: true},
			"space inside":                   {was: script(command), now: script(strings.Replace(command, "-f ", "-f  ", 1))},
			"space at the end of a line":     {was: script(command), now: script(strings.Replace(command, "\n", " \n", 1))},
			"other letters":                  {was: script(command), now: script(strings.ToUpper(command))},
			"one more line":                  {was: script(command), now: script(command + "\ntrue")},
			"another host":                   {was: script(command), now: script(command), on: birch},
			"the host and a container":       {was: script(command), now: script(command, inside("photos-app"))},
			"another container":              {was: script(command, inside("photos-app")), now: script(command, inside("photos-worker"))},
			"the container after an update":  {was: script(command, inside("photos-app")), now: script(command, inside("photos-app"), map[string]any{"containerId": strings.Repeat("d", 64), "image": "sha256:" + strings.Repeat("e", 64), "user": "0:0"}), same: true},
			"a secret that was replaced":     {was: script(command, key), now: script(command, key, map[string]any{"_secretVersion": strings.Repeat("f", 64)}), same: true},
			"the same network":               {tool: "docker_network_connect", was: `{"container":"photos-app","network":"edge","containerId":"aa","image":"i","expected":"x"}`, now: `{"container":"photos-app","network":"edge","containerId":"bb","image":"j","expected":"y"}`, same: true},
			"another network":                {tool: "docker_network_connect", was: `{"container":"photos-app","network":"edge","containerId":"aa","image":"i","expected":"x"}`, now: `{"container":"photos-app","network":"back","containerId":"aa","image":"i","expected":"x"}`},
			"another container on a network": {tool: "docker_network_connect", was: `{"container":"photos-app","network":"edge","containerId":"aa","image":"i","expected":"x"}`, now: `{"container":"photos-worker","network":"edge","containerId":"aa","image":"i","expected":"x"}`},
		} {
			tool, class := "run_command", domain.ClassDangerous
			if tc.tool != "" {
				tool, class = tc.tool, domain.ClassWrite
			}
			inc, _ := o.start(app)
			o.call(inc, tool, tc.was, ran(class, atlas))
			clk.Advance(10 * time.Minute)
			next := domain.ToolCall{Tool: tool, Class: class, Args: []byte(tc.now), RunnerID: atlas}
			if tc.on != nil {
				next.RunnerID = tc.on
			}
			failed, err := s.JustFailed(t.Context(), inc, next)
			o.must(err)
			inc.Status = domain.IncidentResolved
			o.must(s.UpdateIncident(t.Context(), &inc))
			later, _ := o.start(app)
			next.IncidentID = &later.ID
			tried, err := s.Tried(t.Context(), next)
			o.must(err)
			if known := slices.ContainsFunc(tried, func(a store.Attempt) bool { return a.Number == inc.Number }); failed != tc.same || known != tc.same {
				t.Errorf("%s: just failed: %v, in the approval: %v, want %v", name, failed, known, tc.same)
			}
			later.Status = domain.IncidentResolved
			o.must(s.UpdateIncident(t.Context(), &later))
		}
	})
}

func TestTheWordsForACommand(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		o := newOutages(t, s, clk)
		atlas := o.runner("atlas")
		app := o.component("photos", atlas)
		key := map[string]any{"secrets": "TOKEN=metrics-key", "_secretVersion": strings.Repeat("c", 64)}
		long := strings.Repeat("printf 'é\\n' >> /srv/app.log\n", 40)
		for name, tc := range map[string]struct{ tool, args, want string }{
			"a host":       {"run_command", script("rm -f /srv/app.lock\r\necho done\n"), `run_command on atlas: "rm -f /srv/app.lock\necho done"`},
			"a container":  {"run_command", script("rm -f /tmp/app.lock", inside("photos-app")), `run_command inside photos-app on atlas: "rm -f /tmp/app.lock"`},
			"a secret":     {"run_command", script(`curl -H "X-Key: $TOKEN" http://photos/`, key), `run_command on atlas (with the secret metrics-key): "curl -H \"X-Key: $TOKEN\" http://photos/"`},
			"two secrets":  {"run_command", script("true", map[string]any{"secrets": "A=metrics-key, B=mail-key"}), `run_command on atlas (with the secrets metrics-key, mail-key): "true"`},
			"a store key":  {"run_command", script("true", map[string]any{"secrets": "A=metrics-key", "_oneTimeKeys": []domain.OneTimeKey{{Variable: "A", Secret: "metrics-key"}, {Variable: "B", Store: "vault", Key: "Queue, main"}}}), `run_command on atlas (with the secrets metrics-key, "Queue, main" from the store vault): "true"`},
			"a network":    {"docker_network_connect", `{"container":"photos-app","network":"edge","containerId":"aa","image":"i","expected":"x"}`, "docker_network_connect on atlas: photos-app to the network edge"},
			"a credential": {"run_command", script("export DB_PASSWORD=wrenches-and-lemons\ncurl https://ada:wrenches-and-lemons@photos.example.com/"), ""},
			"hidden signs": {"run_command", script("echo \u202ebye"), `run_command on atlas: "echo \u202ebye"`},
			"a long one":   {"run_command", script(long), ""},
		} {
			inc, _ := o.start(app)
			o.call(inc, tc.tool, tc.args, ran(domain.ClassDangerous, atlas))
			list := o.attempts(inc)
			if len(list) != 1 {
				t.Fatalf("%s: %+v", name, list)
			}
			got := list[0].Text()
			if tc.want != "" && got != tc.want {
				t.Errorf("%s:\ngot  %s\nwant %s", name, got, tc.want)
			}
			if strings.ContainsAny(got, "\r\n") || strings.Contains(got, "wrenches") || strings.Contains(got, "cccc") || strings.Contains(got, "expected") || !utf8.ValidString(got) {
				t.Errorf("%s: %s", name, got)
			}
			if name == "a credential" && (!strings.Contains(got, "DB_PASSWORD") || strings.Contains(list[0].Script, "wrenches")) {
				t.Errorf("too much or too little is hidden: %s, %s", got, list[0].Script)
			}
			if name == "a host" && (list[0].Action != "run_command on atlas" || list[0].Script != "rm -f /srv/app.lock\necho done") {
				t.Errorf("%q, %q", list[0].Action, list[0].Script)
			}
			if name == "a long one" && list[0].Script != strings.TrimSpace(long) {
				t.Errorf("the script isn't whole: %s", list[0].Script)
			}
			if name == "a long one" && (utf8.RuneCountInString(got) > 500 || utf8.RuneCountInString(got) < 450 || !strings.HasPrefix(got, `run_command on atlas: "printf 'é\\n'`) || !strings.HasSuffix(got, `…" (shortened)`)) {
				t.Errorf("%d characters: %s", utf8.RuneCountInString(got), got)
			}
			inc.Status = domain.IncidentResolved
			o.must(s.UpdateIncident(t.Context(), &inc))
		}
	})
}

// The next brief has to say what not to repeat. An approval has the whole script already.
func TestCommandsInTheBriefAndInAnApproval(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		o := newOutages(t, s, clk)
		atlas := o.runner("atlas")
		app := o.component("photos", atlas)
		inc, _ := o.start(app)
		var last domain.ToolCall
		for n := range 12 {
			last = o.call(inc, "run_command", script(fmt.Sprintf("echo %d >> /srv/app.log\n%s", n, strings.Repeat("sleep 1\n", 100))), ran(domain.ClassDangerous, atlas))
			clk.Advance(10 * time.Minute)
		}
		inc.Status = domain.IncidentResolved
		o.must(s.UpdateIncident(t.Context(), &inc))
		next, _ := o.start(app)
		brief, err := s.PreviousAttempts(t.Context(), next)
		o.must(err)
		lines := strings.Split(brief, "\n")
		if len(lines) != 8 || !strings.Contains(brief, `run_command on atlas: "echo 11 >> /srv/app.log\nsleep 1`) {
			t.Errorf("%d lines: %s", len(lines), brief)
		}
		for _, line := range lines {
			if utf8.RuneCountInString(line) > 560 || !strings.Contains(line, `…" (shortened): didn't help on `) {
				t.Error(line)
			}
		}
		last.IncidentID = &next.ID
		tried, err := s.Tried(t.Context(), last)
		o.must(err)
		if got, want := store.TriedBefore(tried), fmt.Sprintf("Tried before: %s, didn't help (#%d)", last.StartedAt.UTC().Format("2 Jan 2006 15:04 UTC"), inc.Number); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})
}

// A named request with class read only looks. One that acts passes through a runner, which says
// nothing about where the app is.
func TestRequestsThroughARunner(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		o := newOutages(t, s, clk)
		atlas, birch := o.runner("atlas"), o.runner("birch")
		app := o.component("photos", birch)
		inc, checks := o.start(app)
		o.call(inc, "request_queue_size", `{"queue":"mail"}`, ran(domain.ClassRead, atlas))
		if list := o.attempts(inc); len(list) != 0 {
			t.Errorf("a question is listed as something tried: %+v", list)
		}
		retry := o.call(inc, "request_retry", `{"queue":"mail"}`, ran(domain.ClassOperate, atlas))
		clk.Advance(10 * time.Minute)
		o.want(inc, retry, "didn't help", "ten minutes")

		// An admin can have it sent from elsewhere. It's still the same request.
		again := domain.ToolCall{Tool: "request_retry", Args: []byte(`{"queue":"mail"}`)}
		if failed, err := s.JustFailed(t.Context(), inc, again); err != nil || !failed {
			t.Errorf("just failed: %v, %v", failed, err)
		}
		retry = o.call(inc, "request_retry", `{"queue":"images"}`, ran(domain.ClassOperate, atlas))
		clk.Advance(time.Minute)
		o.recover(inc, checks[0])
		o.want(inc, retry, "helped", "recovered")
	})
}

// Everything that counts, waits or corrects by class takes the new actions along.
func TestCommandsCountAsActions(t *testing.T) {
	for tool, class := range map[string]domain.ToolClass{"run_command": domain.ClassDangerous, "docker_network_connect": domain.ClassWrite, "request_retry": domain.ClassOperate, "request_queue_size": domain.ClassRead} {
		acts := class != domain.ClassRead
		t.Run(tool, func(t *testing.T) {
			storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
				o := newOutages(t, s, clk)
				inc, _ := o.start(o.app)
				run := domain.Run{IncidentID: inc.ID, Engine: "claude-code", Status: domain.RunWaiting}
				o.must(s.CreateRun(t.Context(), &run))
				by := func(status domain.ToolCallStatus) func(*domain.ToolCall) {
					return func(c *domain.ToolCall) {
						c.Class, c.RunID, c.Status = class, &run.ID, status
						if status == domain.CallRunning {
							c.FinishedAt = nil
						}
					}
				}
				done := o.call(inc, tool, `{}`, by(domain.CallSucceeded))
				o.call(inc, tool, `{}`, by(domain.CallFailed), lost)
				running := o.call(inc, tool, `{}`, by(domain.CallRunning))
				count := func(n int, err error) int { o.must(err); return n }
				want := map[bool][3]int{true: {2, 3, 3}, false: {0, 0, 0}}[acts]
				progress, err := s.RunProgress(t.Context(), run)
				o.must(err)
				if got := [3]int{count(s.CountRunActions(t.Context(), run.ID)), count(s.ReservedRunActions(t.Context(), run.ID)), int(progress)}; got != want {
					t.Errorf("counted %v, want %v", got, want)
				}
				if tried, err := s.RunTriedAction(t.Context(), run.ID); err != nil || tried != acts {
					t.Errorf("tried something: %v, %v", tried, err)
				}
				if err := s.CorrectOutcome(t.Context(), done.ID, "helped"); (err == nil) != acts {
					t.Errorf("correcting it: %v", err)
				}

				// The review of an incident waits for an action that's still running.
				inc.Status, inc.Postmortem = domain.IncidentResolved, "Written."
				o.must(s.UpdateIncident(t.Context(), &inc))
				waiting, err := s.Unreviewed(t.Context())
				o.must(err)
				if len(waiting) != 0 {
					t.Errorf("to review: %v", waiting)
				}
				o.must(s.FinishToolCall(t.Context(), running.ID, domain.CallSucceeded, domain.RanYes, "", false))
				if waiting, err = s.Unreviewed(t.Context()); err != nil || (len(waiting) == 1) != acts {
					t.Errorf("to review: %v, %v", waiting, err)
				}
			})
		})
	}
}
