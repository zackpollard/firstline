package telegram_test

import (
	"encoding/json"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
)

// TestNight plays two incidents through the real services and the real adapter. It checks that
// somebody who was woken up finds what they need in each message, and that each is within
// Telegram's rules. With CHAT_SAMPLES set to a folder it leaves them there to look at.
func TestNight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t, at(21, 9, 0))
		w.lastNight()
		w.writes(sam, "/status")
		w.keep("status", sam, "All is well")

		w.until(at(22, 3, 58))
		photos := w.open("Photos is down", "Photos", domain.SeverityCritical)
		w.pages(photos)
		w.acknowledges(photos)
		w.restarts(photos)
		w.repeats(photos)
		films := w.open("Films is down", "Films", domain.SeverityMajor)
		w.asksWithoutTopics(films)
		w.asksForMore(photos)
		w.asksAQuestion(photos)
		w.lookups()
		w.recoversBy(photos)
		w.takesOver(photos)
		w.ends(photos, films)
		w.morningAfter(photos)
	})
}

// One chat that hangs, or that has had enough, isn't a reason to leave the others without news. Nor
// may it hold up the loop for so long that the watchdog thinks it's stuck.
func TestASlowChatHoldsUpNobody(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t, at(22, 3, 58))
		photos := w.open("Photos is down", "Photos", domain.SeverityCritical)
		w.call(photos, "page_human", `{"reason":"Uploads fail.","urgent":true}`)
		w.pass()
		w.telegram.behave(func() { w.telegram.slow = alex })
		w.call(photos, "set_summary", `{"summary":"Uploads wait in the queue."}`)
		look := func(wait time.Duration) {
			start := time.Now()
			_, err := w.chat.Tick(t.Context())
			must(t, err)
			if took := time.Since(start); took > 3*time.Second {
				t.Fatal("it waited for a slow chat for ", took)
			}
			time.Sleep(wait)
		}
		look(2 * time.Second)
		w.telegram.find(t, sam, "Uploads wait in the queue.")
		// It answers again, but takes its time.
		w.telegram.behave(func() { w.telegram.after = 9 * time.Second })
		for n := range 5 {
			w.says(photos, fmt.Sprintf("This is step %d.", n))
		}
		look(8 * time.Second) // a second for each message
		w.telegram.find(t, sam, "This is step 4.")
		for range 5 {
			w.pass()
		}
		w.telegram.find(t, alex, "Uploads wait in the queue.")
		w.telegram.find(t, alex, "This is step 4.")
	})
}

// lastNight leaves an incident behind that's over.
func (w *world) lastNight() {
	o := w.open("Backups are late", "Backups", domain.SeverityMinor)
	w.until(at(21, 9, 40))
	w.recovers(o)
	w.resolve(o)
	run, err := w.db.LiveRun(w.t.Context(), o.id)
	must(w.t, err)
	must(w.t, w.db.EndRun(w.t.Context(), run, domain.RunDone, ""))
}

func (w *world) resolve(o ongoing) {
	w.t.Helper()
	_, err := w.incidents.SetStatus(w.t.Context(), domain.UserActor(w.users[sam].ID), o.id, core.StatusChange{To: domain.IncidentResolved, Reason: "It works again."})
	must(w.t, err)
}

func (w *world) pages(photos ongoing) {
	w.call(photos, "page_human", `{"reason":"Uploads have been failing since 03:58 and I can’t tell why yet. Existing photos are safe.","urgent":true}`)
	w.pass()
	w.keep("page", sam, "Photos is down", "Uploads have been failing", "Acknowledge")
	w.hosts.replies = []core.RunnerResult{{Output: "03:55:12 started\n03:55:14 connected to the queue\n03:58:01 error: the queue closed the connection\n03:58:01 no more jobs"}}
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.call(photos, "docker_logs", `{"runner":"web-1","container":"photos-worker","since":"15m"}`)
	}()
	synctest.Wait()
	_, err := w.chat.Tick(w.t.Context())
	must(w.t, err)
	w.chat.Wait()
	<-done
	w.keep("draft", sam, "Reading the log of photos-worker on web-1…")
	w.pass()
	w.keep("card", sam, "Photos is down", "Take over")
}

func (w *world) acknowledges(photos ongoing) {
	w.until(at(22, 4, 1))
	w.press(sam, "Acknowledge", "Photos is down")
	w.pass()
	w.keep("acknowledged", sam, "Acknowledged by Sam")
	w.call(photos, "set_summary", `{"summary":"Uploads wait in the queue and none finish. Photos that are already there are safe.\n\n**What I know**\n- The worker `+"`photos-worker`"+` stopped taking jobs at 03:58\n- The disk has 40% free"}`)
	w.says(photos, "The worker stopped taking jobs **right after the update at 03:55**. I'll ask to restart it.\n\nTo look yourself:\n```sh\ndocker logs --since 15m photos-worker\n```")
	w.pass()
	w.keep("message", sam, "right after the update")
	w.keep("card-summary", sam, "Take over", "Uploads wait in the queue", "Rest of the summary", "Recent steps")
}

const restart = `{"runner":"web-1","container":"photos-worker","reason":"The worker stopped taking jobs after the update. A restart makes it connect to the queue again."}`

// restarts asks for a restart that works and doesn't help.
func (w *world) restarts(photos ongoing) {
	w.call(photos, "docker_restart", restart)
	w.pass()
	if asked := w.keep("approval", sam, "Restart photos-worker on web-1?", "Why it asks", "Answer by", "Approve", "Deny"); asked.body["disable_notification"] != false {
		w.t.Error("Sam is there, and doesn't hear what's asked")
	}
	w.telegram.never(w.t, sam, "Waiting for approval")
	w.keep("approval-off", kim, "Restart photos-worker on web-1?", "channel settings")
	w.press(sam, "Approve", "Restart photos-worker")
	w.keep("confirm", sam, "Restart photos-worker on web-1? Confirm within a minute.", "Yes, run it")
	w.hosts.replies = []core.RunnerResult{{Output: "Restarted photos-worker. It's running and healthy."}}
	w.press(sam, "Yes, run it", "Restart photos-worker")
	w.pass()
	w.keep("succeeded", sam, "Succeeded · Restart photos-worker on web-1")
	w.until(at(22, 4, 6))
	w.hosts.replies = []core.RunnerResult{{Output: "04:05:40 no more jobs"}}
	w.call(photos, "docker_logs", `{"runner":"web-1","container":"photos-worker","since":"2m"}`)
	w.call(photos, "add_note", `{"title":"Uploads still wait after the restart","action_failed":true}`)
	w.pass()
	w.keep("didnt-help", sam, "Succeeded · Didn't help · Restart photos-worker on web-1")
}

// repeats has the responder try once more what just didn't help, which it may not do by itself.
func (w *world) repeats(photos ongoing) {
	args := `{"runner":"web-1","unit":"photos-queue.service","reason":"The queue refuses new connections."}`
	broken := core.RunnerResult{Output: "Job for photos-queue.service failed because the control process exited with error code.", IsError: true}
	w.hosts.replies = []core.RunnerResult{broken, broken}
	w.call(photos, "systemd_restart", args)
	w.call(photos, "add_note", `{"title":"The queue didn't come back","action_failed":true}`)
	w.call(photos, "systemd_restart", args)
	w.pass()
	w.keep("approval-repeat", sam, "Restart the service photos-queue.service on web-1?", "This just ran and didn't help", "Tried before", "didn't help (#2)", "Approve")
	w.press(sam, "Approve", "Restart the service photos-queue")
	w.press(sam, "Yes, run it", "Restart the service photos-queue")
	w.pass()
	w.keep("failed", sam, "Failed · Restart the service photos-queue", "exited with error code")
}

// recoversBy tries the first restart again, and that brings everything back.
func (w *world) recoversBy(photos ongoing) {
	w.until(at(22, 4, 24))
	w.call(photos, "docker_restart", restart)
	w.pass()
	w.keep("approval-again", sam, "Restart photos-worker on web-1?", "Tried before", "didn't help (#2)", "Approve")
	w.hosts.replies = []core.RunnerResult{{Output: "Restarted photos-worker. It's running and healthy."}}
	w.press(sam, "Approve", "Restart photos-worker")
	w.press(sam, "Yes, run it", "Restart photos-worker")
	w.pass()
	w.recovers(photos)
	w.pass()
	w.keep("helped", sam, "Succeeded · Helped · Restart photos-worker on web-1")
	w.call(photos, "set_summary", `{"summary":"Uploads work again, and none were lost. A second restart of `+"`photos-worker`"+` brought them back at 04:25.\n\n**What’s left**\n- The queue takes about 25 minutes to be ready after an update"}`)
	w.call(photos, "ask_human", `{"question":"Did somebody update the queue at about 03:55?","options":["Yes, I did","Not that I know of"]}`)
	w.pass()
	w.keep("question-quiet", sam, "Did somebody update the queue", "This can wait until you have time.", "Yes, I did", "Other answer")
}

func (w *world) asksWithoutTopics(films ongoing) {
	w.until(at(22, 4, 7))
	w.call(films, "page_human", `{"reason":"Films takes a minute to start playing.","urgent":true}`)
	w.pass()
	w.call(films, "docker_restart", `{"runner":"web-1","container":"films","reason":"It uses all of its memory."}`)
	w.pass()
	w.pass()
	w.keep("approval-without-topics", alex, "Restart films on web-1?", "Films is down", "Approve")
}

// asksForMore covers the other kinds of tool.
func (w *world) asksForMore(photos ongoing) {
	w.until(at(22, 4, 9))
	w.call(photos, "docker_stop", `{"runner":"web-1","container":"photos-import","reason":"The nightly import adds jobs faster than the worker clears them."}`)
	w.pass()
	w.keep("approval-stop", sam, "Stop photos-import on web-1?", "Approve")
	w.press(sam, "Deny", "Stop photos-import")
	w.keep("denied", sam, "Denied: stop photos-import on web-1.")
	w.call(photos, "script_tidy-logs", `{"runner":"web-1","reason":"Old logs take up 12 GB."}`)
	w.pass()
	w.keep("approval-script", sam, "Run the script tidy-logs on web-1?", "Approve")
	w.call(photos, "storage__grow_volume", `{"volume":"photos","gigabytes":50,"reason":"The queue is kept on this volume and it's nearly full."}`)
	w.pass()
	w.keep("approval-tool-server", sam, "Grow volume photos through storage?", "Approve")
	w.proposesAChange(photos)
}

// proposesAChange writes the rows itself, because a real change needs a Git host.
func (w *world) proposesAChange(photos ongoing) {
	w.t.Helper()
	ctx := w.t.Context()
	args, err := json.Marshal(map[string]any{"title": "Run two workers", "repository": "photos", "reason": "One worker can’t keep up with the nightly import.", "files": []string{"compose.yaml"}})
	must(w.t, err)
	c := domain.ToolCall{IncidentID: &photos.id, RunID: &photos.caller.RunID, Actor: photos.caller.Actor, Tool: "propose_change", Args: args, Class: domain.ClassWrite, Reason: "One worker can’t keep up with the nightly import.", Status: domain.CallPendingApproval, Decision: domain.EffectAsk, DecisionWhy: "Changes to files always need an admin."}
	must(w.t, w.db.InsertToolCall(ctx, &c))
	sealed, err := w.box.SealJSON(c.ID, domain.ChangePatch{Diff: "diff --git a/compose.yaml b/compose.yaml\n--- a/compose.yaml\n+++ b/compose.yaml\n@@ -12,3 +12,3 @@ services:\n   worker:\n     deploy:\n-      replicas: 1\n+      replicas: 2\n"})
	must(w.t, err)
	must(w.t, w.db.InsertRepositoryChange(ctx, photos.id, store.Change{RepositoryChange: domain.RepositoryChange{ID: c.ID, Title: "Run two workers", State: "waiting"}, PatchEnc: sealed}))
	_, err = w.chat.Tick(ctx) // and not the tools, which would look for that host
	must(w.t, err)
	w.chat.Wait()
	w.keep("approval-change", sam, "Run two workers", "replicas: 2", "Approve")
}

func (w *world) asksAQuestion(photos ongoing) {
	w.call(photos, "ask_human", `{"question":"Can uploads wait until the import is done, at about 05:30?","options":["Yes, they can wait","No, stop the import"]}`)
	w.pass()
	w.keep("question", sam, "Can uploads wait", "Yes, they can wait", "Other answer")
	w.press(sam, "Yes, they can wait", "Can uploads wait")
	w.pass()
	w.keep("answered", sam, "Can uploads wait", "Sam")
	w.call(photos, "ask_human", `{"question":"What should I do about the queue?","options":["Leave it, and look again in an hour when the import is done","Empty it and ask everybody to upload those photos again","Move it to the larger disk, which takes uploads down for ten minutes"]}`)
	w.pass()
	w.keep("question-long", sam, "What should I do about the queue?", "1. Leave it", "Other answer")
	w.press(sam, "Other answer", "What should I do about the queue?")
	w.keep("other-answer", sam, "Reply with your answer.")
}

// lookups are what somebody can ask the bot for.
func (w *world) lookups() {
	w.press(sam, "Timeline", "Photos is down")
	w.keep("timeline", sam, "Timeline")
	w.press(sam, "Last output", "Photos is down")
	w.keep("output", sam, "Last output\n", "Restart the service photos-queue.service on web-1", "exited with error code")
	for command, text := range map[string]string{"incidents": "open incidents", "status": "open incidents", "oncall": "On call", "responder": "Photos is down", "help": "/incidents"} {
		w.writes(sam, "/"+command)
		w.keep(map[bool]string{true: "status-open", false: command}[command == "status"], sam, text)
	}
}

func (w *world) takesOver(photos ongoing) {
	w.press(sam, "Take over", "Photos is down")
	w.keep("take-over", sam, "Take over #2 Photos is down?", "Yes, take over")
	w.press(sam, "Yes, take over", "Take over #2")
	if m := w.keep("taken-over", sam, "Sam took it over."); len(m.buttons()) != 0 {
		w.t.Error("a used button is still there")
	}
	w.pass()
	w.press(sam, "Resolve", "Photos is down", "Timeline")
	w.keep("resolve", sam, "Resolve #2 Photos is down?", "Yes, resolve it")
	time.Sleep(time.Minute)
	w.pass()
	if m := w.keep("resolve-late", sam, "Nobody confirmed this within a minute"); len(m.buttons()) != 0 {
		w.t.Error("a button that has expired is still there")
	}
}

func (w *world) ends(photos, films ongoing) {
	w.until(at(22, 4, 32))
	w.call(photos, "write_postmortem", `{"body":"The worker lost its connection to the queue in the update at 03:55, and didn't try again.\n\n## What helped\nRestarting it twice. The first time the queue wasn't ready yet.\n\n## Next\n- Have the worker connect again by itself\n- Update before midnight"}`)
	w.press(sam, "Resolve", "Photos is down", "Timeline")
	w.press(sam, "Yes, resolve it", "Resolve #2")
	w.pass()
	time.Sleep(time.Second)
	w.keep("resolved", sam, "Photos is down", "Resolved", "When you have time", "Did somebody update the queue", "Yes, I did")

	w.until(at(22, 4, 50))
	before := w.telegram.posted(sam)
	w.learns(photos, "update_my_runbook", `{"component":"photos","version":0,"body":"A restart of photos-worker right after an update came too early: the queue needed about 25 minutes.\nThe second restart brought uploads back within a minute."}`, "Is there a way to see when the queue is ready?")
	w.pass()
	w.keep("resolved-learned", sam, "Photos is down", "What it learned", "The second restart brought uploads back", "See what it learned", "2. Is there a way to see", "2: Answer")
	if n := w.telegram.posted(sam); n != before {
		w.t.Errorf("%d new messages in the night about what can wait", n-before)
	}
	w.recovers(films)
	w.resolve(films)
	w.learns(films, "remember", `{"title":"Films runs out of memory with two streams","body":"It used all of its 2 GB at 04:07.","kind":"cause","components":["films"]}`, "")
	w.pass()
	w.keep("resolved-without-topics", alex, "Films is down", "What it learned", "Films runs out of memory")
}

// morningAfter answers what could wait, from the card of an incident that's over.
func (w *world) morningAfter(photos ongoing) {
	w.until(at(22, 8, 40))
	w.press(sam, "1: Yes, I did", "Photos is down")
	w.press(sam, "2: Answer", "Photos is down", "Is there a way to see")
	w.keep("other-answer-quiet", sam, "Is there a way to see when the queue is ready?", "Reply with your answer.")
	w.answers(sam, "Reply with your answer.", "Yes, it writes “ready” to its log.")
	w.pass()
	w.keep("resolved-answered", sam, "Photos is down", "Answered\n", "Yes, I did", "it writes “ready” to its log", "What it learned")
	w.keep("question-quiet-answered", sam, "Did somebody update the queue", "Yes, I did", "Sam")
	list, err := w.db.IncidentQuestions(w.t.Context(), photos.id)
	must(w.t, err)
	for _, q := range list {
		if q.Quiet && (q.Status != domain.QuestionAnswered || q.AnsweredBy != w.users[sam].ID) {
			w.t.Error("not answered", q)
		}
	}
}
