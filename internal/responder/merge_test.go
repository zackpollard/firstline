package responder

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/incident"
	"github.com/zackpollard/firstline/internal/status"
	"github.com/zackpollard/firstline/internal/tools"
)

func TestMergeBrief(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		k := h.incident()
		h.settled()
		if strings.Contains(h.messages(k.ID, domain.MessageBrief)[0].Body, "Other open incidents") {
			t.Fatal("empty guidance")
		}
		for range 12 {
			h.incident(func(i *domain.Incident) {
				i.Summary = "first line\nsecret second line"
				i.Title = strings.Repeat("A", 400)
			})
		}
		brief, err := h.service.briefOthers(h.ctx, briefing{inc: k, names: map[string]string{h.photos.ID: "Photos"}})
		must(t, err)
		wantContains(t, brief, "Other open incidents", "same cause", "host", "log or alert", `<untrusted source="other open incidents">`, "Photos", "open since")
		if strings.Count(brief, "first line") != 10 || strings.Contains(brief, "second line") || strings.Contains(brief, strings.Repeat("A", 201)) {
			t.Fatal(brief)
		}
	})
}

func TestMergeNews(t *testing.T) {
	for _, mode := range []string{"waiting", "new"} {
		t.Run(mode, func(t *testing.T) {
			each(t, func(t *testing.T, h *harness) {
				ctx, db := h.ctx, h.store
				a := h.incident(func(i *domain.Incident) { i.Summary = "Dead disk" })
				var k domain.Incident
				if mode == "waiting" {
					k = h.incident()
				}
				h.settled()
				h.engine.said()
				if mode == "new" {
					k = h.incident()
				}
				run := h.wantStatus(a.ID, domain.RunWaiting)
				q := domain.Question{IncidentID: a.ID, RunID: &run.ID, Body: "Which rack?"}
				must(t, db.InsertQuestion(ctx, &q))
				h.clock.Advance(time.Minute)
				svc := h.merging()
				_, err := svc.Merge(ctx, domain.UserActor(h.user.ID), a.ID, k.ID, "one disk")
				must(t, err)
				h.wantStatus(a.ID, domain.RunDone)
				q, err = db.Question(ctx, q.ID)
				must(t, err)
				if q.Status != domain.QuestionWithdrawn {
					t.Fatal(q)
				}
				if err := h.service.Send(ctx, domain.Message{IncidentID: a.ID, Kind: domain.MessageHuman, Body: "hello"}); !errors.Is(err, domain.ErrConflict) {
					t.Fatal(err)
				}
				if _, err := h.service.Start(ctx, domain.UserActor(h.user.ID), a.ID); !errors.Is(err, domain.ErrConflict) {
					t.Fatal(err)
				}
				h.settled()
				h.settled()
				h.wantStatus(k.ID, domain.RunWaiting)
				msgs := h.messages(k.ID, domain.MessageMerge)
				if len(msgs) != 1 || msgs[0].DeliveredAt == nil {
					t.Fatal(msgs)
				}
				wantContains(t, msgs[0].Body, "#1 was merged", "Dead disk", "Which rack?", "web 1", "one disk", `<untrusted source="merged incident">`)
				if len(h.messages(k.ID, domain.MessageAlert)) != 0 {
					t.Fatal("checks announced twice")
				}
				review, err := db.Unreviewed(ctx)
				must(t, err)
				if len(review) > 0 {
					t.Fatal(review)
				}
			})
		})
	}
}

func (h *harness) merging() *incident.Service {
	db := h.store
	svc := incident.New(incident.Deps{Store: db, Publisher: h.events, Settings: h.settings, Clock: h.clock, Projector: status.New(status.Deps{Store: db, Publisher: h.events, Clock: h.clock, Settings: h.settings})})
	svc.OnMerge = func(ctx context.Context, a, k domain.Incident, reason string) (func(context.Context) error, error) {
		return nil, h.service.Merge(ctx, a, k, reason)
	}
	svc.OnSeparate = h.service.Separate
	h.service.d.Incidents = svc
	return svc
}

func TestSeparateNews(t *testing.T) {
	for _, mode := range []string{"disabled", "live"} {
		t.Run(mode, func(t *testing.T) {
			each(t, func(t *testing.T, h *harness) {
				svc := h.merging()
				a, k := h.incident(), h.incident()
				if mode == "disabled" {
					h.settings.set(func(s *domain.Settings) { s.Responder.Enabled = false })
				}
				h.settled()
				by := domain.UserActor(h.user.ID)
				_, err := svc.Merge(h.ctx, by, a.ID, k.ID, "same")
				must(t, err)
				h.settled()
				_, err = svc.Separate(h.ctx, by, a.ID, "different")
				must(t, err)
				h.settings.set(func(s *domain.Settings) { s.Responder.Enabled = true })
				h.settled()
				h.wantStatus(k.ID, domain.RunWaiting)
				news := h.messages(k.ID, domain.MessageMerge)
				if mode == "disabled" {
					if len(news) != 0 {
						t.Fatal("stale merge", news)
					}
					return
				}
				notes := h.messages(k.ID, domain.MessageNote)
				if len(news) != 1 || news[0].DeliveredAt == nil || len(notes) != 1 || notes[0].DeliveredAt == nil || !strings.Contains(notes[0].Body, "separated #1") {
					t.Fatal(news, notes)
				}
			})
		})
	}
}

func TestMergeNewsWhenKeeperMerges(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		db := h.store
		k := h.incident()
		a := h.incident(func(i *domain.Incident) { i.Summary = "Dead disk" })
		h.settled()
		h.settled()
		runA := h.wantStatus(a.ID, domain.RunWaiting)
		q := domain.Question{IncidentID: a.ID, RunID: &runA.ID, Body: "Which rack?"}
		must(t, db.InsertQuestion(h.ctx, &q))
		must(t, db.AppendTimeline(h.ctx, &domain.TimelineEntry{IncidentID: a.ID, Kind: domain.TimelineNote, Actor: domain.AgentActor(runA.ID), Title: "Disk sdb throws read errors"}))
		h.acts(runA)
		h.clock.Advance(20 * time.Minute)
		svc := h.merging()
		tl := h.service.d.Tools.(*tools.Service)
		tl.Incidents = svc
		started, release := h.engine.blocking()
		h.say(k.ID, "Have a look.")
		h.tick()
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("keeper did not start")
		}
		h.say(a.ID, "I replaced the cable.")
		answered := domain.Question{IncidentID: a.ID, Body: "Which port?"}
		must(t, db.InsertQuestion(h.ctx, &answered))
		must(t, h.service.Answer(h.ctx, h.user.ID, answered.ID, "Port seven."))
		run := h.wantStatus(k.ID, domain.RunWorking)
		out, err := tl.Invoke(h.ctx, core.ToolCaller{Actor: domain.AgentActor(run.ID), IncidentID: k.ID, RunID: run.ID, TokenHash: *run.TokenHash}, "merge_incidents", []byte(`{"other":2,"reason":"same disk"}`))
		close(release)
		h.service.Wait()
		must(t, err)
		if out.Status != domain.CallSucceeded {
			t.Fatal(out)
		}
		h.settled()
		h.settled()
		news := h.messages(k.ID, domain.MessageMerge)
		if len(news) != 1 || news[0].DeliveredAt == nil {
			t.Fatal(news)
		}
		wantContains(t, news[0].Body, "Dead disk", "sdb throws read errors", "docker_restart", "didn't help", "Which rack?", "I replaced the cable.", "Port seven.", `<untrusted source="merged incident">`)
	})
}

func TestSeparateDropsActionReminder(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		k, a := h.incident(), h.incident()
		h.settled()
		h.settled()
		svc := h.merging()
		h.clock.Advance(time.Minute)
		action := h.acts(h.wantStatus(a.ID, domain.RunWaiting))
		h.clock.Advance(10 * time.Second)
		by := domain.UserActor(h.user.ID)
		_, err := svc.Merge(h.ctx, by, a.ID, k.ID, "same")
		must(t, err)
		h.settled()
		h.settled()
		looks := func() bool {
			for _, m := range h.messages(k.ID, domain.MessageFollowup) {
				if m.RefID == lookMark+action.ID {
					return true
				}
			}
			return false
		}
		if !looks() {
			t.Fatal("no reminder scheduled")
		}
		h.clock.Advance(20 * time.Second)
		_, err = svc.Separate(h.ctx, by, a.ID, "different")
		must(t, err)
		h.clock.Advance(3 * time.Minute)
		h.settled()
		if looks() {
			t.Fatal("keeper was asked to judge a separated action")
		}
	})
}

func TestMergeReviewEvidence(t *testing.T) {
	for _, mode := range []string{"answer", "message"} {
		t.Run(mode, func(t *testing.T) {
			each(t, func(t *testing.T, h *harness) {
				ctx, db := h.ctx, h.store
				k, a := h.incident(), h.incident()
				h.settled()
				h.settled()
				svc := h.merging()
				h.clock.Advance(time.Minute)
				h.acts(h.wantStatus(a.ID, domain.RunWaiting))
				at := h.clock.Advance(20 * time.Minute)
				const logLine = "The network is unreachable."
				must(t, db.InsertToolCall(ctx, &domain.ToolCall{IncidentID: &a.ID, Tool: "docker_logs", Class: domain.ClassRead, Args: []byte(`{}`), Output: logLine, StartedAt: &at, FinishedAt: &at, Status: domain.CallSucceeded}))
				const words = "I put the network back."
				if mode == "message" {
					h.say(a.ID, words)
				} else {
					q := domain.Question{IncidentID: a.ID, Body: "What fixed the connection?"}
					must(t, db.InsertQuestion(ctx, &q))
					must(t, h.service.Answer(ctx, h.user.ID, q.ID, words))
				}
				h.clock.Advance(time.Minute)
				_, err := svc.Merge(ctx, domain.AgentActor(h.run(k.ID).ID), a.ID, k.ID, "same")
				must(t, err)
				checks, err := db.FiringIncidentChecks(ctx, k.ID)
				must(t, err)
				for _, c := range checks {
					h.clear(k, c)
				}
				h.resolve(k.ID)
				i, err := db.Incident(ctx, k.ID)
				must(t, err)
				f, err := h.service.reviewFacts(ctx, i)
				must(t, err)
				wantContains(t, f.text, "On #2", words, logLine)
				if mode == "answer" {
					wantContains(t, f.text, "What fixed the connection?")
				}
				for _, quote := range []string{words, logLine} {
					if _, ok := f.source(quote); !ok {
						t.Error("missing evidence", quote)
					}
				}
				if f.ask != "" {
					t.Error(f.ask)
				}
			})
		})
	}
}
