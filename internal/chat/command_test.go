package chat

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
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
