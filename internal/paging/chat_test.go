package paging

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

func TestChatConsent(t *testing.T) {
	each(t, func(f *fixture) {
		user := f.user("Owner", domain.RoleResponder)
		ch := f.channel(user, "telegram", `{"botToken":"123:bot","chatId":"12"}`)
		if ch.ChatOptions["topics"] != "true" || ch.ChatOptions["approve"] != "false" || ch.ChatOptions["everyIncident"] != "false" || ch.ChatOptions["botToken"] != "" {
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

// A group from before there was anything to link, or from the config files, is linked later. That
// doesn't need its token again.
func TestLinkingAGroupThatIsThereAlready(t *testing.T) {
	for _, managed := range []bool{false, true} {
		each(t, func(f *fixture) {
			owner := f.user("Owner", domain.RoleViewer)
			ch := f.channel(owner, "telegram", `{"botToken":"123:bot","chatId":"-12"}`)
			stored, err := f.db.Channel(f.ctx, ch.ID)
			must(f.t, err)
			stored.Managed = managed
			must(f.t, f.db.PutChannel(f.ctx, &stored))
			asked := ""
			f.route(func(w http.ResponseWriter, r *http.Request) {
				asked = r.URL.Path
				fmt.Fprint(w, `{"ok":true,"result":{"username":"firstline_example_bot"}}`)
			})
			unlinked := func(want bool) {
				f.t.Helper()
				list, err := f.s.Channels().ForUser(f.ctx, owner.ID)
				must(f.t, err)
				if len(list) != 1 || list[0].Unlinked != want || list[0].Summary != "chat -12" {
					f.t.Fatal(list)
				}
			}
			save := func(by domain.User, code, config string) error {
				next := ch
				next.LinkCode = code
				_, err := f.s.Channels().Update(f.ctx, domain.UserActor(by.ID), next, []byte(config))
				return err
			}
			press := func() string {
				f.t.Helper()
				link, err := f.s.Channels().LinkChat(f.ctx, owner.ID, core.ChatSetup{Kind: "telegram", ChannelID: ch.ID})
				must(f.t, err)
				code := link.Code
				if link.URL != "https://t.me/firstline_example_bot?start="+code || link.Text != "" || !LinkCode(code) {
					f.t.Fatal(link)
				}
				f.clk.Advance(9 * time.Minute)
				if ok, err := f.db.FinishLink(f.ctx, "telegram:"+id.Hash("123:bot"), id.Hash(code), "55"); err != nil || !ok {
					f.t.Fatal("the link was over too soon", err)
				}
				return code
			}
			unlinked(true)
			if _, err := f.s.Channels().LinkChat(f.ctx, f.u.ID, core.ChatSetup{Kind: "telegram", ChannelID: ch.ID}); !errors.Is(err, domain.ErrForbidden) {
				f.t.Fatal("somebody else used its token", err)
			}
			code := press()
			if asked != "/bot123:bot/getMe" {
				f.t.Fatal(asked)
			}
			if err := save(f.u, code, ""); !errors.Is(err, domain.ErrForbidden) {
				f.t.Fatal("somebody else linked it", err)
			}
			f.clk.Advance(50 * time.Minute) // the rest of the form can take a while
			must(f.t, save(owner, code, ""))
			unlinked(false)
			if managed {
				for _, config := range []string{"", `{"approve":"true"}`} {
					if err := save(owner, map[bool]string{true: "", false: code}[config == ""], config); !errors.Is(err, domain.ErrManaged) {
						f.t.Fatal("the files own the rest", err)
					}
				}
			}
			code = press()
			f.clk.Advance(time.Hour)
			if err := save(owner, code, ""); !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), "too old") {
				f.t.Fatal("it doesn't say what to do", err)
			}
		})
	}
}

func TestPageSaysThatItAsksForApproval(t *testing.T) {
	call := domain.ToolCall{Tool: "docker_restart", Class: domain.ClassOperate, Args: []byte(`{"container":"photos"}`)}
	change := domain.ToolCall{Tool: "propose_change", Args: []byte(`{"title":"More workers","repository":"photos","files":["a"]}`)}
	once := domain.ToolCall{Tool: "run_command", Class: domain.ClassDangerous, Reason: "It's full", Args: []byte(`{"command":"true","_oneTimeKeys":[{"variable":"TOKEN","secret":"mail-key"}]}`)}
	got := pageText([]domain.PageReason{{Kind: domain.ReasonRequested, Text: "Uploads fail."}, {Kind: domain.ReasonApproval, Text: approvalText(call, "web-1")}, {Kind: domain.ReasonApproval, Text: approvalText(change, "")}, {Kind: domain.ReasonApproval, Text: approvalText(once, "web-1")}})
	want := "A person is needed to help with this incident.\n• Uploads fail.\n• Waiting for approval: Restart photos on web-1\n• Waiting for an admin to approve More workers in photos. Files: a" +
		"\n• Waiting for approval: Run a script on web-1 with a secret for this one run\nOnly an admin can approve this.\nThe API client's claim, not checked: It's full"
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

// Somebody who's woken up shouldn't have to look for what waits for them.
func TestAPageLeadsToWhatWaitsForApproval(t *testing.T) {
	each(t, func(f *fixture) {
		f.email(f.u)
		room := "https://firstline.example/app/incidents/1"
		for _, tool := range []string{"docker_restart", "propose_change", ""} {
			place := ""
			if tool == "" { // a page about something else
				f.request(false)
			} else {
				c := domain.ToolCall{IncidentID: &f.i.ID, Tool: tool, Class: domain.ClassWrite, Args: []byte(`{"title":"More workers","repository":"photos","files":["a"]}`), Status: domain.CallPendingApproval}
				must(f.t, f.db.InsertToolCall(f.ctx, &c))
				_, err := f.s.Page(f.ctx, domain.AgentActor("run"), core.PageRequest{IncidentID: f.i.ID, Kind: domain.ReasonApproval, RefID: c.ID})
				must(f.t, err)
				place = map[string]string{"docker_restart": "#needs", "propose_change": "#change-" + c.ID}[tool]
			}
			f.tick()
			f.out.mu.Lock()
			said := f.out.mail[len(f.out.mail)-1].Text
			f.out.mu.Unlock()
			var links []string
			for word := range strings.FieldsSeq(said) {
				if strings.HasPrefix(word, room) {
					links = append(links, word)
				}
			}
			if len(links) != 1 || links[0] != room+place {
				f.t.Errorf("a page for %q leads to %v, want %q", tool, links, room+place)
			}
			f.ack(f.latest(), f.u)
			f.clk.Advance(time.Minute)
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
			if c.Merges() {
				notes := f.notes("")
				if !strings.HasPrefix(notes[len(notes)-1].Body, "Asked an admin to approve") {
					f.t.Error("the timeline still describes a pending request")
				}
			}
			if strings.Contains(p.Body, "correct horse") || strings.Contains(p.Body, secret) || !strings.Contains(p.Body, "[redacted]") {
				f.t.Error(p.Body)
			}
		}
	})
}
