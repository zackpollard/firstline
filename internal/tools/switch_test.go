package tools

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

func (e *env) flip(off bool) {
	e.t.Helper()
	must(e.t, e.s.SwitchResponder(bg, off))
}

// Off has to wait for a decision that's being made, or make it fail. Otherwise a standing
// approval could appear once everything was thought to have stopped.
func TestSwitchingOffWhileSomebodyApproves(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		out := e.ask()
		off := make(chan error, 1)
		var once sync.Once
		e.settings.read = func() {
			once.Do(func() {
				go func() { off <- e.s.SwitchResponder(bg, true) }()
				select {
				case err := <-off:
					off <- err
					t.Error("switched off in the middle of an approval")
				case <-time.After(300 * time.Millisecond):
				}
			})
		}
		e.decide(out.CallID, core.ApprovalDecision{Approve: true})
		must(t, <-off)
		e.tick()
		e.settled(out.CallID, domain.CallCancelled)
		if got := e.runners.seen(); len(got) != 0 {
			t.Fatalf("it ran: %v", got)
		}
	})
}

func TestWhatWaitedStaysStoppedWhenSwitchedOnAgain(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		out := e.ask()
		e.endRun(domain.RunHandedOver) // a limit ended it, and the request still waits
		e.flip(true)
		e.flip(false)
		e.flip(true) // and this doesn't forget the first time
		e.flip(false)
		if _, err := e.Decide(bg, e.user.ID, out.CallID, core.ApprovalDecision{Approve: true}); !isConflict(err, "switched off") {
			t.Fatal(err)
		}
		e.tick()
		e.settled(out.CallID, domain.CallCancelled)
	})
}

func TestRecordedCallsDontStartOnceSwitchedOff(t *testing.T) {
	for tool, args := range map[string]string{
		"set_summary":    `{"summary":"The disk is full."}`,
		"docker_logs":    `{"runner":"web-1","container":"photos"}`,
		"grafana__query": `{}`,
		"repo_log":       `{"repository":"deploy"}`,
	} {
		t.Run(tool, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				e.connect("grafana")
				e.external.specs = []domain.ToolSpec{{Name: "grafana__query", Class: domain.ClassRead}}
				e.repository(domain.Repository{Name: "deploy"})
				for _, back := range []bool{false, true} {
					caller := e.agent()
					p, err := e.prepare(bg, caller, tool, json.RawMessage(args))
					must(t, err)
					call, _, err := e.record(bg, caller, p)
					must(t, err)
					if call.Status != domain.CallRunning {
						t.Fatal(call.Status, call.DecisionWhy)
					}
					e.flip(true)
					if back {
						e.flip(false)
					}
					done, _, err := e.Service.run(bg, call, p.tool)
					must(t, err)
					if done.Status != domain.CallCancelled || done.Ran != domain.RanNo || !strings.Contains(done.Output, "switched off") {
						t.Errorf("on again %v: %s %s %q", back, done.Status, done.Ran, done.Output)
					}
					e.flip(false)
					e.exec(`DELETE FROM settings WHERE key = 'responder_command'`) // for the next one
				}
				if e.current().Summary != "" || len(e.runners.seen())+len(e.external.calls)+len(e.repos.seen()) != 0 {
					t.Error("it did something all the same")
				}
			})
		})
	}
}

// Connecting to a tool server can take minutes, and the action only goes out after it.
func TestSwitchedOffWhileAToolServerConnects(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.connect("grafana")
		e.external.specs = []domain.ToolSpec{{Name: "grafana__silence", Class: domain.ClassRead}}
		for _, back := range []bool{false, true} { // still off, and on again
			caller := e.agent()
			e.external.connecting = func() {
				e.flip(true)
				if back {
					e.flip(false)
				}
			}
			out := e.call(caller, "grafana__silence", `{}`, domain.CallCancelled)
			if row := e.row(out.CallID); row.Ran != domain.RanNo || !strings.Contains(row.Output, "switched off") || len(e.external.calls) != 0 {
				t.Errorf("on again %v: %s %q %v", back, row.Ran, row.Output, e.external.calls)
			}
			e.exec(`DELETE FROM settings WHERE key = 'responder_command'`) // for the next one
		}
		e.external.connecting = func() { e.flip(true) }
		e.call(e.person(), "grafana__silence", `{}`, domain.CallSucceeded)
	})
}

func TestSwitchingOffLeavesPeopleAlone(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.flip(true)
		e.call(e.person(), "docker_restart", restart, domain.CallSucceeded)
		if out := e.call(e.agent(), "docker_logs", `{"runner":"web-1","container":"photos"}`, domain.CallDenied); !strings.Contains(out.Output, "switched off") {
			t.Error(out.Output)
		}
	})
}
