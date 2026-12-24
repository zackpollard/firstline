package api

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func TestOverviewUnmapped(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		c := newConsole(db, clk)
		must(t, db.EnsureBuiltinSource(ctx))
		component := domain.Component{Slug: "web", Name: "Web"}
		must(t, db.PutComponent(ctx, &component))
		for name, check := range map[string]domain.Check{
			"healthy":       {State: domain.CheckOK},
			"muted":         {Muted: true, State: domain.CheckFiring},
			"mapped":        {ComponentID: &component.ID},
			"no impact":     {Impact: new(domain.ImpactNone)},
			"reported none": {ReportedImpact: domain.ImpactNone},
			"override":      {ReportedImpact: domain.ImpactNone, Impact: new(domain.ImpactDegraded)},
		} {
			check.SourceID, check.ExternalKey, check.Name = domain.BuiltinSourceID, name, name
			must(t, db.CreateCheck(ctx, &check))
		}
		must(t, db.CreateCheck(ctx, &domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: "mon_1:certificate", Name: "Certificate of Web"}))
		var o Overview
		c.request(t, domain.RoleViewer, "GET", "/overview", "", 200, &o)
		if o.Unmapped != 2 {
			t.Errorf("got %d unmapped, want 2", o.Unmapped)
		}
		must(t, db.PutSetting(ctx, "correlation", domain.CorrelationSettings{Unmapped: "ignore"}, false))
		c.request(t, domain.RoleViewer, "GET", "/overview", "", 200, &o)
		if o.Unmapped != 0 {
			t.Errorf("got %d when ignoring unmapped checks", o.Unmapped)
		}
	})
}

func TestWaitingPages(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		c := newConsole(db, clk)
		open := func() domain.Incident {
			i := domain.Incident{Status: domain.IncidentInvestigating}
			must(t, db.CreateIncident(ctx, &i))
			return i
		}
		add := func(i domain.Incident, status domain.PageStatus) domain.Page {
			p := domain.Page{ID: id.New("pag"), IncidentID: i.ID, Status: status, CreatedAt: clk.Now(), UpdatedAt: clk.Now()}
			must(t, db.SavePage(ctx, domain.Page{}, p))
			return p
		}
		i := open()
		add(i, domain.PageExhausted)
		add(i, domain.PageAcked)
		add(open(), domain.PageCancelled)
		closed := open()
		add(closed, domain.PageExhausted)
		closed.Status = domain.IncidentResolved
		must(t, db.UpdateIncident(ctx, &closed))
		reopened := open()
		add(reopened, domain.PageExhausted)
		reopened.ActiveSince = clk.Advance(time.Minute)
		must(t, db.UpdateIncident(ctx, &reopened))
		want := []domain.Page{add(open(), domain.PageHeld), add(open(), domain.PageActive), add(open(), domain.PageExhausted)}
		var got Waiting
		c.request(t, domain.RoleViewer, "GET", "/waiting", "", 200, &got)
		if len(got.Pages) != len(want) {
			t.Fatal(got.Pages)
		}
		for j, p := range got.Pages {
			if p.ID != want[j].ID || p.Status != want[j].Status {
				t.Fatal(p)
			}
		}
	})
}

func TestRoomOutput(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		c := newConsole(db, clk)
		i := domain.Incident{Status: domain.IncidentInvestigating}
		must(t, db.CreateIncident(ctx, &i))
		prefix := strings.Repeat("界", 1999) + "🚀"
		whole := prefix + redact.Secrets(" token=hidden")
		var call domain.ToolCall
		for _, output := range []string{"ok", prefix, whole} {
			call = domain.ToolCall{IncidentID: &i.ID, Actor: domain.System, Tool: "read_file", Class: domain.ClassRead, Args: json.RawMessage(`{}`), Status: domain.CallSucceeded, Output: output}
			must(t, db.InsertToolCall(ctx, &call))
		}
		var room struct {
			ToolCalls []struct {
				Output    string
				OutputCut bool
				Ran       string
			}
		}
		c.request(t, domain.RoleViewer, "GET", "/incidents/"+i.ID+"/room", "", 200, &room)
		if len(room.ToolCalls) != 3 {
			t.Fatal(len(room.ToolCalls))
		}
		for j, v := range room.ToolCalls {
			want := prefix
			if j == 0 {
				want = "ok"
			}
			if v.Ran != "yes" || v.Output != want || v.OutputCut != (j == 2) {
				t.Errorf("call %d: wrong preview or cut flag", j)
			}
		}
		path := "/toolcalls/" + call.ID
		var got domain.ToolCall
		c.request(t, domain.RoleViewer, "GET", path, "", 200, &got)
		if got.Ran != "yes" || got.Output != whole || got.ID != call.ID || got.Tool != call.Tool {
			t.Fatal("missing full redacted call")
		}
		pending := domain.ToolCall{Actor: domain.AgentActor("run"), Tool: "restart", Class: domain.ClassOperate,
			Args: json.RawMessage(`{"service":"web"}`), Status: domain.CallPendingApproval, Reason: "Recover web"}
		must(t, db.InsertToolCall(ctx, &pending))
		c.request(t, domain.RoleViewer, "GET", "/toolcalls/"+pending.ID, "", 200, &got)
		if got.Ran != "no" || got.Action != pending.ApprovalAction("") || got.Claim != pending.ApprovalClaim() {
			t.Fatal("missing approval details", got)
		}
		var recent []domain.ToolCall
		c.request(t, domain.RoleViewer, "GET", "/toolcalls", "", 200, &recent)
		if len(recent) != 4 || recent[0].Ran != "no" || recent[1].Ran != "yes" {
			t.Fatal(recent)
		}
		var waiting Waiting
		c.request(t, domain.RoleViewer, "GET", "/waiting", "", 200, &waiting)
		if len(waiting.Approvals) != 1 || waiting.Approvals[0].Ran != "no" {
			t.Fatal(waiting.Approvals)
		}
		c.request(t, "", "GET", path, "", 401, nil)
		c.request(t, domain.RoleViewer, "GET", "/toolcalls/missing", "", 404, nil)
	})
}

// The console offers to take back what's so now, not what was so before it opened again.
func TestTheRoomSaysIfItWasPractice(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		c := newConsole(db, clk)
		i := domain.Incident{Title: "Down", Status: domain.IncidentInvestigating}
		must(t, db.CreateIncident(t.Context(), &i))
		for _, v := range []struct {
			kind domain.TimelineKind
			data string
			want bool
		}{{domain.TimelineNote, `{}`, false}, {domain.TimelineNote, `{"practice":true}`, true}, {domain.TimelineReopened, `{}`, false}} {
			must(t, db.AppendTimeline(t.Context(), &domain.TimelineEntry{IncidentID: i.ID, Kind: v.kind, Actor: domain.System, Title: "-", Data: []byte(v.data)}))
			var room struct{ Practice bool }
			c.request(t, domain.RoleViewer, "GET", "/incidents/"+i.ID+"/room", "", 200, &room)
			if room.Practice != v.want {
				t.Errorf("after %s %s practice is %v", v.kind, v.data, room.Practice)
			}
		}
	})
}

func TestWaitingDeliveries(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		c := newConsole(db, clk)
		u := domain.User{Email: "ada@example.org"}
		must(t, db.PutUser(ctx, &u))
		for _, status := range []domain.PageStatus{domain.PageHeld, domain.PageActive, domain.PageExhausted} {
			i := domain.Incident{Status: domain.IncidentInvestigating}
			must(t, db.CreateIncident(ctx, &i))
			p := domain.Page{ID: id.New("pag"), IncidentID: i.ID, Status: domain.PageActive, Round: 2, CreatedAt: clk.Now(), UpdatedAt: clk.Now()}
			must(t, db.SavePage(ctx, domain.Page{}, p))
			for _, round := range []int{1, 2} {
				for step := range 2 {
					d := domain.PageDelivery{ID: id.New("dlv"), PageID: p.ID, UserID: u.ID, ChannelKind: "email", Step: step, Round: round, AckHash: id.New("ack"), CreatedAt: clk.Now()}
					must(t, db.QueuePageDelivery(ctx, d))
					if round == p.Round && step == p.Step {
						claimed, err := db.ClaimPageDelivery(ctx, d, clk.Now())
						must(t, err)
						if !claimed {
							t.Fatal("could not claim delivery")
						}
						d.Status, d.SentAt, d.Attempts = domain.DeliverySent, new(clk.Now()), 1
						must(t, db.RecordPageDelivery(ctx, d))
					}
				}
			}
			old := p
			p.Status, p.Step = status, 1
			must(t, db.SavePage(ctx, old, p))
		}
		var got Waiting
		var o Overview
		c.request(t, domain.RoleViewer, "GET", "/waiting", "", 200, &got)
		c.request(t, domain.RoleViewer, "GET", "/overview", "", 200, &o)
		for _, w := range []Waiting{got, o.Waiting} {
			if len(w.Pages) != 3 {
				t.Fatal(w.Pages)
			}
			for _, p := range w.Pages {
				if len(p.Deliveries) != 2 || p.Deliveries[0].Status != domain.DeliverySent || p.Deliveries[0].SentAt == nil || p.Deliveries[1].Status != domain.DeliveryPending {
					t.Fatal(p)
				}
				for step, d := range p.Deliveries {
					if d.PageID != p.ID || d.Round != p.Round || d.Step != step || d.AckHash != "" {
						t.Fatal(d)
					}
				}
			}
		}
	})
}
