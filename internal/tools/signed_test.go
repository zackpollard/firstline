package tools

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/requests"
)

const ourDomain = "firstline.example.com"

// signs turns on that Ada confirms with a passkey, one made for this host name.
func (e *env) signs(host string) {
	e.t.Helper()
	e.PublicURL = &url.URL{Scheme: "https", Host: ourDomain}
	must(e.t, e.s.InsertPasskey(bg, domain.Passkey{ID: "pky_" + host, UserID: e.user.ID, Credential: []byte(host), PublicKey: []byte("public"), Domain: host, Name: "Pixel 9"}))
	must(e.t, e.s.SetSignsApprovals(bg, e.user.ID, true))
}

// sign is what the API makes of it when Ada's passkey has signed that.
func (e *env) sign(action string) *core.Signed {
	return &core.Signed{UserID: e.user.ID, Action: action, Passkey: domain.Passkey{ID: "pky_1", Name: "Pixel 9", PublicKey: []byte("public")},
		Statement: "Firstline 1\n" + action, ClientData: []byte("client"), AuthData: []byte("auth"), Signature: []byte("signature")}
}

func asked(t *testing.T, err error) *core.NeedsPasskey {
	t.Helper()
	needs, ok := errors.AsType[*core.NeedsPasskey](err)
	if !ok {
		t.Fatalf("%v, and no question for a passkey", err)
	}
	return needs
}

// decideFails tries a decision, which must change nothing.
func (e *env) decideFails(callID string, d core.ApprovalDecision) error {
	e.t.Helper()
	before, said := e.timeline(callID), len(e.messages())
	_, err := e.Decide(bg, e.user.ID, callID, d)
	if err == nil {
		e.t.Fatal("it was approved")
	}
	grants, gerr := e.s.Grants(bg, e.incident.ID)
	must(e.t, gerr)
	if c := e.row(callID); c.Status != domain.CallPendingApproval || c.DecidedBy != "" || len(grants) != 0 || len(e.messages()) != said || !slices.Equal(e.timeline(callID), before) {
		e.t.Fatalf("it left something behind: %+v %+v %q", c, grants, e.timeline(callID))
	}
	return err
}

func (e *env) signatures() []map[string]any {
	e.t.Helper()
	entries, err := e.s.Audit(bg, 0, 500)
	must(e.t, err)
	var found []map[string]any
	for _, a := range entries {
		if a.Action == "approval.signed" {
			var data map[string]any
			must(e.t, json.Unmarshal(a.Data, &data))
			data["call"], data["by"] = a.ObjectID, a.Actor.ID
			found = append(found, data)
		}
	}
	return found
}

func TestApprovingTakesAPasskey(t *testing.T) {
	const action = "docker_stop on web-1 (write)\ncontainer: \"photos\""
	widened := map[string]string{"container": "photos|music"}
	for name, tc := range map[string]struct {
		decision core.ApprovalDecision
		want     string
	}{
		"once": {core.ApprovalDecision{Approve: true}, "approve CALL, once\n" + action},
		"with a comment": {core.ApprovalDecision{Approve: true, Comment: "Go on.\nversion 1\u202e"},
			"approve CALL, once\n" + action + "\nWith this comment:\n│ Go on.\n│ version 1\\u202e"},
		"exactly this again":   {core.ApprovalDecision{Approve: true, Grant: &map[string]string{}}, "approve CALL, and for the rest of this incident when:\ncontainer: \"photos\"\n" + action},
		"others like it again": {core.ApprovalDecision{Approve: true, Grant: &widened}, "approve CALL, and for the rest of this incident when:\ncontainer: \"photos|music\"\n" + action},
	} {
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				e.signs(ourDomain)
				call := e.ask().CallID
				needs := asked(t, e.decideFails(call, tc.decision))
				if want := strings.ReplaceAll(tc.want, "CALL", call); needs.Action != want || needs.Shown != action || needs.Input != "" {
					t.Fatalf("%q\nwant %q\nand shows %q", needs.Action, want, needs.Shown)
				}
				if len(e.signatures()) != 0 {
					t.Error("something was signed")
				}
				d := tc.decision
				d.Signed = e.sign(needs.Action)
				if c := e.decide(call, d); c.Status != domain.CallApproved || c.DecidedBy != e.user.ID {
					t.Fatalf("%+v", c)
				}
				if got := e.timeline(call); !slices.Contains(got, `Approved docker_stop on web-1 with their passkey "Pixel 9"`) {
					t.Errorf("%q", got)
				}
				list := e.signatures()
				if len(list) != 1 || list[0]["call"] != call || list[0]["by"] != e.user.ID || list[0]["statement"] != d.Signed.Statement || list[0]["passkey"] != "Pixel 9" ||
					list[0]["publicKey"] == "" || list[0]["clientData"] == "" || list[0]["authData"] == "" || list[0]["signature"] == "" {
					t.Errorf("%+v", list)
				}
				e.tick()
				e.settled(call, domain.CallSucceeded)
			})
		})
	}
}

// Saying no takes something away, and that must never be harder.
func TestDenyingTakesNoPasskey(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.signs(ourDomain)
		call := e.ask().CallID
		if c := e.decide(call, core.ApprovalDecision{Comment: "Not now."}); c.Status != domain.CallRejected {
			t.Errorf("%+v", c)
		}
	})
}

// Without a passkey for the address that Firstline has now nobody could sign, so nobody is asked.
func TestOnlyWhoeverCanSignIsAsked(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.signs("old.example.com")
		if c := e.decide(e.ask().CallID, core.ApprovalDecision{Approve: true}); c.Status != domain.CallApproved {
			t.Errorf("%+v", c)
		}
		e.signs(ourDomain)
		must(t, e.s.SetSignsApprovals(bg, e.user.ID, false))
		e.call(e.person(), "docker_stop", restart, domain.CallSucceeded)
		if len(e.signatures()) != 0 {
			t.Error("something was signed")
		}
		// It's each person's own.
		must(t, e.s.SetSignsApprovals(bg, e.user.ID, true))
		grace := &domain.User{Email: "grace@example.com", Name: "Grace", Role: domain.RoleResponder}
		must(t, e.s.PutUser(bg, grace))
		call := e.call(e.agent(), "docker_stop", `{"runner":"web-2","container":"photos","reason":"x"}`, domain.CallPendingApproval).CallID
		_, err := e.Decide(bg, e.user.ID, call, core.ApprovalDecision{Approve: true})
		asked(t, err)
		_, err = e.Decide(bg, grace.ID, call, core.ApprovalDecision{Approve: true})
		must(t, err)
	})
}

// A signature is for exactly what its text says.
func TestASignatureIsForOneDecision(t *testing.T) {
	once := core.ApprovalDecision{Approve: true}
	signed := func(e *env, call string, d core.ApprovalDecision) core.ApprovalDecision {
		d.Signed = e.sign(asked(e.t, e.decideFails(call, d)).Action)
		return d
	}
	for name, try := range map[string]func(e *env, call string) core.ApprovalDecision{
		"another call": func(e *env, _ string) core.ApprovalDecision {
			other := e.call(e.agent(), "docker_stop", `{"runner":"web-1","container":"music","reason":"x"}`, domain.CallPendingApproval)
			return signed(e, other.CallID, once)
		},
		"one run, for a standing approval": func(e *env, call string) core.ApprovalDecision {
			d := signed(e, call, once)
			d.Grant = &map[string]string{}
			return d
		},
		"other patterns": func(e *env, call string) core.ApprovalDecision {
			d := signed(e, call, core.ApprovalDecision{Approve: true, Grant: &map[string]string{"container": "photos"}})
			d.Grant = &map[string]string{"container": ".+"}
			return d
		},
		"another comment": func(e *env, call string) core.ApprovalDecision {
			d := signed(e, call, core.ApprovalDecision{Approve: true, Comment: "Go on."})
			d.Comment = "Go on. Then delete the backups."
			return d
		},
		"a comment that wasn't there": func(e *env, call string) core.ApprovalDecision {
			d := signed(e, call, once)
			d.Comment = "Then delete the backups."
			return d
		},
		"somebody else's": func(e *env, call string) core.ApprovalDecision {
			d := signed(e, call, once)
			d.Signed.UserID = "usr_other"
			return d
		},
		"a change by an admin": func(e *env, call string) core.ApprovalDecision {
			d := signed(e, call, once)
			d.Signed.Input = "abc"
			return d
		},
	} {
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				e.signs(ourDomain)
				call := e.ask().CallID
				asked(t, e.decideFails(call, try(e, call)))
			})
		})
	}
}

// What a person reads has to be the same when it counts, after the lock.
func TestTheTextChangesBeforeItIsApproved(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.signs(ourDomain)
		tried := e.approvedBy(e.user.ID, "docker_stop", restart)
		e.tick()
		e.settled(tried, domain.CallSucceeded)
		call := e.ask().CallID
		needs := asked(t, e.decideFails(call, core.ApprovalDecision{Approve: true}))
		if !strings.Contains(needs.Shown, "\nTried before: ") {
			t.Fatal(needs.Shown)
		}
		// Somebody corrects how it went while the approval waits for the lock.
		result := make(chan error, 1)
		must(t, e.s.Tx(bg, func(ctx context.Context) error {
			if err := e.s.LockToolCalls(ctx, e.incident.ID); err != nil {
				return err
			}
			go func() {
				_, err := e.Decide(bg, e.user.ID, call, core.ApprovalDecision{Approve: true, Signed: e.sign(needs.Action)})
				result <- err
			}()
			time.Sleep(200 * time.Millisecond)
			return e.s.CorrectOutcome(ctx, tried, "didn't help")
		}))
		if again := asked(t, <-result); again.Action == needs.Action || !strings.Contains(again.Shown, "didn't help") {
			t.Errorf("%q", again.Shown)
		}
		if c := e.row(call); c.Status != domain.CallPendingApproval {
			t.Errorf("%+v", c)
		}
	})
}

// approvedBy has the responder ask and somebody say yes, with their passkey if it takes one.
func (e *env) approvedBy(userID, tool, args string) string {
	e.t.Helper()
	call, d := e.call(e.agent(), tool, args, domain.CallPendingApproval).CallID, core.ApprovalDecision{Approve: true}
	_, err := e.Decide(bg, userID, call, d)
	if needs, ok := errors.AsType[*core.NeedsPasskey](err); ok {
		d.Signed = e.sign(needs.Action)
		_, err = e.Decide(bg, userID, call, d)
	}
	must(e.t, err)
	return call
}

// The other checks still come first, so nobody signs what can't be approved anyway.
func TestASignatureDoesNotHelpACallThatChanged(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.signs(ourDomain)
		server := e.connect("ops")
		e.external.specs = []domain.ToolSpec{{Name: "ops__set", Class: domain.ClassWrite, Schema: target("key")}}
		call := e.call(e.agent(), "ops__set", `{"key":"a","reason":"x"}`, domain.CallPendingApproval).CallID
		d := core.ApprovalDecision{Approve: true}
		d.Signed = e.sign(asked(t, e.decideFails(call, d)).Action)
		e.clk.Advance(time.Second)
		server.URL = "https://elsewhere.example.com"
		must(t, e.s.PutMCPServer(bg, server))
		if err := e.decideFails(call, d); !isConflict(err, "changed since this was asked for") {
			t.Error(err)
		}
	})
}

func (e *env) invoke(tool, args string, signed *core.Signed) (core.ToolOutcome, error) {
	caller := e.person()
	caller.Signed = signed
	return e.Invoke(bg, caller, tool, json.RawMessage(args))
}

// Running something yourself would otherwise be the way around the passkey.
func TestRunningItYourselfTakesAPasskey(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.signs(ourDomain)
		_, err := e.invoke("docker_stop", restart, nil)
		needs := asked(t, err)
		start := "run for incident #1 (" + e.incident.ID + ")\ndocker_stop on web-1 (write)\ncontainer: \"photos\"\nFor this reason:\n│ it hangs\nversion "
		if !strings.HasPrefix(needs.Action, start) || needs.Shown != "docker_stop on web-1 (write)\ncontainer: \"photos\"" {
			t.Fatalf("%q\n%q", needs.Action, needs.Shown)
		}
		if len(e.calls()) != 0 || len(e.runners.seen()) != 0 {
			t.Fatal("it left something behind")
		}
		for what, args := range map[string]string{
			"another container": `{"runner":"web-1","container":"music","reason":"it hangs"}`,
			"another host":      `{"runner":"web-2","container":"photos","reason":"it hangs"}`,
			"another reason":    `{"runner":"web-1","container":"photos","reason":"because"}`,
		} {
			_, err := e.invoke("docker_stop", args, e.sign(needs.Action))
			if asked(t, err); len(e.runners.seen()) != 0 {
				t.Fatal(what, "ran")
			}
		}
		out, err := e.invoke("docker_stop", restart, e.sign(needs.Action))
		must(t, err)
		if out.Status != domain.CallSucceeded || len(e.runners.seen()) != 1 {
			t.Fatalf("%+v", out)
		}
		if list := e.signatures(); len(list) != 1 || list[0]["call"] != out.CallID || !strings.Contains(list[0]["statement"].(string), start) {
			t.Errorf("%+v", list)
		}

		// Another incident is another text, also for the same thing.
		first := e.incident
		e.incident = e.addIncident("Music is down")
		_, err = e.invoke("docker_stop", restart, e.sign(needs.Action))
		asked(t, err)
		e.incident = first

		// What the rules allow asks nobody, and what waits for an approval is asked for then.
		e.call(e.person(), "docker_logs", `{"runner":"web-1","container":"photos"}`, domain.CallSucceeded)
		e.commands()
		e.rules(domain.PolicyRule{Effect: domain.EffectAllow})
		command := `{"runner":"web-1","command":"echo hi","expected":"hi","seconds":5,"reason":"x"}`
		call := e.call(e.person(), "run_command", command, domain.CallPendingApproval).CallID
		asked(t, e.decideFails(call, core.ApprovalDecision{Approve: true}))
		e.call(e.person(), "docker_stop", restart, domain.CallSucceeded)
		e.rules(domain.PolicyRule{Effect: domain.EffectDeny})
		e.call(e.person(), "docker_stop", restart, domain.CallDenied)
	})
}

// A host's list lets people ask for what isn't on it. That's stored with the call's ID, and each try gets
// another one.
func TestRunningWhatIsNotListedTakesOneTouch(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.signs(ourDomain)
		e.lists(some, revision)
		_, err := e.invoke("read_file", exports, nil)
		needs := asked(t, err)
		// The runner that comes back isn't the one that was asked about.
		e.lists(some, strings.Repeat("c", 64))
		_, err = e.invoke("read_file", exports, e.sign(needs.Action))
		if again := asked(t, err); again.Action == needs.Action {
			t.Error("another list of the host is the same text")
		}
		e.lists(some, revision)
		out, err := e.invoke("read_file", exports, e.sign(needs.Action))
		must(t, err)
		if out.Status != domain.CallSucceeded || len(e.runners.seen()) != 1 {
			t.Fatalf("%+v", out)
		}
	})
}

// "For the rest of this incident" is over when that's resolved, also if it reopens.
func TestAStandingApprovalEndsWithItsIncident(t *testing.T) {
	const music = `{"runner":"web-1","container":"music","reason":"x"}`
	each(t, func(t *testing.T, e *env) {
		e.merging() // the real incident service
		call := e.ask().CallID
		e.decide(call, core.ApprovalDecision{Approve: true, Grant: &map[string]string{"container": "photos|music"}})
		e.tick()
		e.settled(call, domain.CallSucceeded)
		e.signs(ourDomain)
		out, err := e.invoke("docker_stop", music, nil)
		must(t, err)
		if out.Status != domain.CallSucceeded {
			t.Fatal("it doesn't count while the incident is open:", out)
		}
		n := len(e.runners.seen())
		to := func(status domain.IncidentStatus) {
			t.Helper()
			e.later(time.Hour)
			_, err := e.Incidents.SetStatus(bg, e.person().Actor, e.incident.ID, core.StatusChange{To: status})
			must(t, err)
			if _, err = e.invoke("docker_stop", music, nil); asked(t, err) == nil || len(e.runners.seen()) != n {
				t.Error("it ran by an approval that's over:", status)
			}
		}
		to(domain.IncidentResolved)
		e.later(time.Hour)
		_, err = e.Incidents.Reopen(bg, e.person().Actor, e.incident.ID, "again")
		must(t, err)
		if _, err = e.invoke("docker_stop", music, nil); asked(t, err) == nil || len(e.runners.seen()) != n {
			t.Error("reopening brought the approval back")
		}
		if grants, err := e.s.Grants(bg, e.incident.ID); err != nil || len(grants) != 0 {
			t.Error("the page still lists it:", grants, err)
		}
		// The responder has to ask again too.
		e.call(e.agent(), "docker_stop", music, domain.CallPendingApproval)
	})
}

// Only a named request has a version there that Firstline put in.
func TestAToolWithItsOwnVersion(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.signs(ourDomain)
		e.connect("ops")
		e.external.specs = []domain.ToolSpec{{Name: "ops__set", Class: domain.ClassWrite, Schema: json.RawMessage(`{"type":"object","properties":{"_version":{"type":"integer"}}}`)}}
		_, err := e.invoke("ops__set", `{"_version":3,"reason":"x"}`, nil)
		three := asked(t, err).Action
		_, err = e.invoke("ops__set", `{"_version":4,"reason":"x"}`, e.sign(three))
		if four := asked(t, err).Action; four == three || !strings.Contains(three, "_version: 3") {
			t.Errorf("%q\n%q", three, four)
		}
		out, err := e.invoke("ops__set", `{"_version":3,"reason":"x"}`, e.sign(three))
		must(t, err)
		if out.Status != domain.CallSucceeded {
			t.Errorf("%+v", out)
		}
	})
}

// A run is signed for one version of what it reaches. The page can't show that, so the text has its hash.
func TestARunIsForWhatItWasSignedFor(t *testing.T) {
	var sent atomic.Int32
	app := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { sent.Add(1) }))
	defer app.Close()
	catalog := requests.Catalog{Requests: []requests.Request{{Name: "retry", URL: app.URL + "/retry", Method: "POST", Description: "Retry", Class: domain.ClassOperate, Ask: "policy"}}}
	script := func(e *env, revision string) {
		tools := runnerTools(domain.ClassOperate)
		for i := range tools {
			if tools[i].Name == "script_tidy" {
				tools[i].ScriptRevision = strings.Repeat(revision, 64)
			}
		}
		raw, _ := json.Marshal(tools)
		e.exec(`UPDATE runners SET tools = ?`, string(raw))
	}
	for name, tc := range map[string]struct {
		tool, args     string
		before, change func(e *env)
		ran            func(e *env) int
	}{
		"a tool server": {"ops__set", `{"key":"a","reason":"x"}`,
			func(e *env) {
				e.connect("ops")
				e.external.specs = []domain.ToolSpec{{Name: "ops__set", Class: domain.ClassWrite, Schema: target("key")}}
			},
			func(e *env) {
				list, err := e.s.MCPServers(bg)
				must(e.t, err)
				list[0].URL = "https://elsewhere.example.com"
				must(e.t, e.s.PutMCPServer(bg, &list[0]))
			},
			func(e *env) int { return len(e.external.calls) }},
		"a script": {"script_tidy", `{"runner":"web-1","reason":"x"}`,
			func(e *env) { script(e, "a") }, func(e *env) { script(e, "b") },
			func(e *env) int { return len(e.runners.seen()) }},
		"a runner with the same name": {"docker_stop", restart, func(*env) {},
			func(e *env) {
				e.exec(`UPDATE runners SET name = 'old' WHERE id = ?`, e.web1.ID)
				e.exec(`UPDATE runners SET name = 'web-1' WHERE id = ?`, e.web2.ID)
			},
			func(e *env) int { return len(e.runners.seen()) }},
		"a request": {"request_retry", `{"reason":"x"}`,
			func(e *env) {
				e.Requests = &requests.Service{DB: e.s}
				e.save(catalog)
			},
			func(e *env) {
				other := requests.Catalog{Requests: slices.Clone(catalog.Requests)}
				other.Requests[0].Headers = map[string]string{"X-Mode": "all"}
				e.save(other)
			},
			func(*env) int { return int(sent.Load()) }},
		"a repository": {"repo_log", `{"repository":"deploy"}`,
			func(e *env) { e.repository(domain.Repository{Name: "deploy"}) },
			func(e *env) {
				list, err := e.s.Repositories(bg)
				must(e.t, err)
				list[0].Branch = "other"
				e.repository(list[0])
			},
			func(e *env) int { return len(e.repos.seen()) }},
	} {
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				sent.Store(0)
				e.signs(ourDomain)
				tc.before(e)
				e.rules(domain.PolicyRule{Effect: domain.EffectAsk})
				_, err := e.invoke(tc.tool, tc.args, nil)
				needs := asked(t, err)
				tc.change(e)
				_, err = e.invoke(tc.tool, tc.args, e.sign(needs.Action))
				again := asked(t, err)
				if tc.ran(e) != 0 || len(e.calls()) != 0 {
					t.Fatal("it ran with what it was changed to")
				}
				out, err := e.invoke(tc.tool, tc.args, e.sign(again.Action))
				must(t, err)
				if out.Status != domain.CallSucceeded || tc.ran(e) != 1 {
					t.Errorf("%+v", out)
				}
			})
		})
	}
}
