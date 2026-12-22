package paging

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

func TestChatConsent(t *testing.T) {
	each(t, func(f *fixture) {
		user := f.user("Owner", domain.RoleResponder)
		ch := f.channel(user, "telegram", `{"botToken":"123:bot","chatId":"12"}`)
		if ch.ChatOptions["topics"] != "true" || ch.ChatOptions["approve"] != "false" || ch.ChatOptions["botToken"] != "" {
			f.t.Fatal(ch)
		}
		patch := []byte(`{"approve":"true"}`)
		for _, by := range []domain.Actor{domain.UserActor(f.u.ID), {Kind: domain.ActorToken, ID: user.ID}} {
			if _, err := f.s.Channels().Update(f.ctx, by, ch, patch); !errors.Is(err, domain.ErrForbidden) {
				f.t.Fatal(err)
			}
		}
		saved, err := f.s.Channels().Update(f.ctx, domain.UserActor(user.ID), ch, patch)
		must(f.t, err)
		if saved.ChatOptions["approve"] != "true" {
			f.t.Fatal(saved)
		}
	})
}

func TestPageSaysThatItAsksForApproval(t *testing.T) {
	call := domain.ToolCall{Tool: "docker_restart", Class: domain.ClassOperate, Args: []byte(`{"container":"photos"}`)}
	change := domain.ToolCall{Tool: "propose_change", Args: []byte(`{"title":"More workers","repository":"photos","files":["a"]}`)}
	got := pageText([]domain.PageReason{{Kind: domain.ReasonRequested, Text: "Uploads fail."}, {Kind: domain.ReasonApproval, Text: approvalText(call, "web-1")}, {Kind: domain.ReasonApproval, Text: approvalText(change, "")}})
	want := "A person is needed to help with this incident.\n• Uploads fail.\n• Waiting for approval: Restart photos on web-1\n• Waiting for an admin to approve More workers in photos. Files: a"
	if got != want {
		t.Fatal(got)
	}
}

// A call has no room for the reasons, so it says the one that waits for a yes.
func TestACallSaysWhatWaitsForApproval(t *testing.T) {
	each(t, func(f *fixture) {
		runner := domain.Runner{Name: "web-1", PublicKey: "key"}
		must(f.t, f.db.CreateRunner(f.ctx, &runner))
		f.channel(f.u, "twilio_voice", `{"accountSid":"ACtest","authToken":"secret","from":"+12025550001","to":"+12025550002"}`)
		said := ""
		f.route(func(w http.ResponseWriter, r *http.Request) {
			said = r.PostFormValue("Twiml")
			fmt.Fprint(w, `{"sid":"sid"}`)
		})
		var calls []domain.ToolCall
		for _, name := range []string{"photos-worker", "photos-import"} {
			c := domain.ToolCall{IncidentID: &f.i.ID, RunnerID: &runner.ID, Tool: "docker_restart", Class: domain.ClassOperate, Args: []byte(`{"container":"` + name + `"}`), Status: domain.CallPendingApproval}
			must(f.t, f.db.InsertToolCall(f.ctx, &c))
			_, err := f.s.Page(f.ctx, domain.AgentActor("run"), core.PageRequest{IncidentID: f.i.ID, Kind: domain.ReasonApproval, RefID: c.ID})
			must(f.t, err)
			calls = append(calls, c)
		}
		must(f.t, f.db.RejectToolCall(f.ctx, calls[1].ID, f.u.ID))
		f.tick()
		if want := "Photos is down. Waiting for approval: Restart photos-worker on web-1. "; !strings.Contains(said, "<Say>"+want+want[:len(want)-1]+"</Say>") {
			f.t.Fatal(said)
		}
	})
}

// The exact arguments stay in the approval, and what looks like a secret stays there too.
func TestAPageAboutAnApprovalHasNoSecret(t *testing.T) {
	each(t, func(f *fixture) {
		secret := "ghp_" + strings.Repeat("s3cret", 6)
		for _, c := range []domain.ToolCall{
			{Tool: "accounts__set_password", Args: []byte(`{"password":"correct horse"}`), Reason: "The old one was " + secret},
			{Tool: "propose_change", Args: []byte(`{"title":"Use ` + secret + `","repository":"photos","files":["a"]}`)},
		} {
			c.IncidentID, c.Class, c.Status = &f.i.ID, domain.ClassWrite, domain.CallPendingApproval
			must(f.t, f.db.InsertToolCall(f.ctx, &c))
			p, err := f.s.Page(f.ctx, domain.AgentActor("run"), core.PageRequest{IncidentID: f.i.ID, Kind: domain.ReasonApproval, RefID: c.ID})
			must(f.t, err)
			if strings.Contains(p.Body, "correct horse") || strings.Contains(p.Body, secret) || !strings.Contains(p.Body, "[redacted]") {
				f.t.Error(p.Body)
			}
		}
	})
}
