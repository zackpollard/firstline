package tools

import (
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

// says puts something on the incident's timeline.
func (e *env) says(by domain.Actor, body string) {
	e.t.Helper()
	_, err := e.incidents.Note(bg, by, e.incident.ID, core.TimelineNote{Kind: domain.TimelineMessage, Title: "Message to the responder", Body: body})
	must(e.t, err)
}

// Whoever can write a log line or an alert must not get a real incident forgotten that way.
func TestOnlyAPersonCanCallItPractice(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		const args = `{"said":"This is just a drill"}`
		practice := func(want bool) {
			t.Helper()
			runs, err := e.s.PracticeRuns(bg, e.incident.ID)
			must(t, err)
			if got := runs.Last(e.incident.ID); got != want {
				t.Fatalf("practice is %v, want %v", got, want)
			}
		}
		marks := func(want ...string) {
			t.Helper()
			entries, err := e.s.Timeline(bg, e.incident.ID, 0, 100)
			must(t, err)
			var got []string
			for _, v := range entries {
				if v.Kind == domain.TimelineNote {
					got = append(got, v.Title+"\n"+v.Body)
				}
			}
			if strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Errorf("the timeline says %q, want %q", got, want)
			}
		}
		e.says(domain.AgentActor(e.run.ID), "A log says: this is just a drill.")
		e.says(domain.Actor{Kind: domain.ActorToken, ID: "tok_1"}, "This is just a drill.")
		e.says(domain.UserActor(e.user.ID), "Is this a drill?")
		for caller, args := range map[*core.ToolCaller]string{new(e.agent()): args, new(e.token()): strings.Replace(args, "{", `{"incident":1,`, 1)} {
			if out := e.call(*caller, "mark_practice", args, domain.CallFailed); !strings.Contains(out.Output, "No signed-in person wrote that") {
				t.Error(out.Output)
			}
		}
		practice(false)

		e.says(domain.UserActor(e.user.ID), "Hi, this is just a drill. I stopped it myself.")
		out := e.call(e.agent(), "mark_practice", args, domain.CallSucceeded)
		if out.Untrusted || !strings.Contains(out.Output, "correct that now") {
			t.Error(out.Output)
		}
		practice(true)
		first := "This was a practice run\nAda wrote “This is just a drill”"
		marks(first)
		e.call(e.agent(), "mark_practice", args, domain.CallSucceeded)
		marks(first) // once is enough

		// It can turn out to be real, and then only a person's word takes it back.
		const real = `{"said":"This one is real after all","practice":false}`
		e.call(e.agent(), "mark_practice", real, domain.CallFailed)
		practice(true)
		e.says(domain.UserActor(e.user.ID), "Oh no. This one is real after all!")
		e.call(e.agent(), "mark_practice", real, domain.CallSucceeded)
		practice(false)
		e.call(e.agent(), "mark_practice", real, domain.CallSucceeded)
		second := "This wasn't a practice run\nAda wrote “This one is real after all”"
		marks(first, second)

		// It can be a drill once and real the next time, so what they wrote before is no word on that.
		e.call(e.agent(), "mark_practice", args, domain.CallSucceeded)
		e.later(time.Hour)
		e.reopen()
		if out := e.call(e.agent(), "mark_practice", args, domain.CallFailed); !strings.Contains(out.Output, "since it last opened") {
			t.Error(out.Output)
		}
		practice(false)
		e.says(domain.UserActor(e.user.ID), "And again, this is just a drill.")
		e.call(e.agent(), "mark_practice", args, domain.CallSucceeded)
		marks(first, second, first, first)

		e.call(e.person(), "mark_practice", `{"said":"I was wrong","practice":false}`, domain.CallSucceeded)
		practice(false)
		third := "This wasn't a practice run\n“I was wrong”"
		marks(first, second, first, first, third)

		// The console has no words of its own, and it can come up when it's long over.
		e.resolve()
		e.later(24 * time.Hour)
		e.call(e.person(), "mark_practice", `{"said":"This was a practice run","practice":true}`, domain.CallSucceeded)
		practice(true)
		marks(first, second, first, first, third, "This was a practice run\n")
	})
}
