package paging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

func TestAckLink(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.i.Title = "Photos <script> is down"
		must(t, f.db.UpdateIncident(f.ctx, &f.i))
		f.email(f.u)
		f.request(false)
		f.tick()
		p := f.latest()
		d := p.Deliveries[0]
		token := f.s.token(d.ID)
		if id.Hash(token) != d.AckHash {
			t.Fatal("missing token hash")
		}
		call := func(method, token string, status int) string {
			t.Helper()
			w := httptest.NewRecorder()
			f.s.AckHandler().ServeHTTP(w, httptest.NewRequest(method, "/ack/"+token, nil))
			if w.Code != status {
				t.Fatalf("got %d want %d: %s", w.Code, status, w.Body)
			}
			if status != 405 && w.Header().Get("Access-Control-Allow-Origin") != "*" {
				t.Fatal("a button in a page at another address can't tell whether it worked")
			}
			if status == 200 && (w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Referrer-Policy") != "no-referrer") {
				t.Fatal(w.Header())
			}
			return w.Body.String()
		}
		call("POST", token+"x", 404)
		call("PUT", token, 405)
		html := call("GET", token, 200)
		if strings.Contains(html, "<script>") || strings.Count(html, "<button>") != 1 || !strings.Contains(html, "Photos &lt;script&gt;") || f.latest().Status != domain.PageActive {
			t.Fatal(html)
		}
		f.restart()
		for range 2 {
			html = call("POST", token, 200)
			if !strings.Contains(html, "Acknowledged by Ada") || !strings.Contains(html, "/app/incidents/1") || strings.Contains(html, "<button>") {
				t.Fatal(html)
			}
		}
		if len(f.notes("Ada saw the page, from the link on their phone")) != 1 {
			t.Fatal(f.notes(""))
		}
		if f.latest().Deliveries[0].Status != domain.DeliveryAcked {
			t.Fatal(f.latest())
		}
		f.request(false)
		call("POST", token, 404)
		call("GET", token, 404)
		if f.latest().Status != domain.PageActive {
			t.Fatal("old token acknowledged the next page")
		}
	})
}

// Everybody in a group can look up the value of a button there. It must be of no use elsewhere, and
// nobody can make one up.
func TestTheButtonOfAPageIsNotItsLink(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.channel(f.u, "telegram", `{"botToken":"123:bot","chatId":"-42"}`)
		var button, all string
		f.route(func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				Markup struct {
					Rows [][]struct {
						Value string `json:"callback_data"`
					} `json:"inline_keyboard"`
				} `json:"reply_markup"`
			}
			raw, _ := io.ReadAll(r.Body)
			if strings.HasSuffix(r.URL.Path, "/sendRichMessage") {
				must(t, json.Unmarshal(raw, &body))
				button, all = body.Markup.Rows[0][0].Value, string(raw)
			}
			fmt.Fprint(w, `{"ok":true,"result":{"message_id":7}}`)
		})
		f.request(false)
		f.tick()
		d := f.latest().Deliveries[0]
		if button == "" || strings.Contains(all, f.s.token(d.ID)) {
			t.Fatal("the message has the link's token, or no button", all)
		}
		for _, method := range []string{"GET", "POST"} {
			w := httptest.NewRecorder()
			f.s.AckHandler().ServeHTTP(w, httptest.NewRequest(method, "/ack/"+button, nil))
			if w.Code != 404 {
				t.Error(method, "takes the button for the link:", w.Code)
			}
		}
		if f.latest().Status != domain.PageActive {
			t.Fatal("somebody without an account acknowledged it")
		}
		for name, value := range map[string]string{"new": button, "from before the upgrade": f.s.token(d.ID)} {
			if got, err := f.s.Pressed(f.ctx, value); err != nil || got.ID != d.ID {
				t.Error("a button that's", name, "isn't known:", got.ID, err)
			}
		}
		for _, value := range []string{"", d.ID, d.ID + ".", button[:len(button)-1], d.ID + "x" + button[len(d.ID):], d.ID + "." + f.s.token(d.ID)[:22]} {
			if got, err := f.s.Pressed(f.ctx, value); !errors.Is(err, domain.ErrNotFound) {
				t.Errorf("%q counts as the button of %q: %v", value, got.ID, err)
			}
		}
	})
}

func TestAckRacesStep(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		b := f.user("Grace", domain.RoleResponder)
		f.email(f.u)
		f.email(b)
		f.policy(1, f.u, b)
		f.request(false)
		f.tick()
		p := f.latest()
		f.clk.Advance(time.Minute)
		var wg sync.WaitGroup
		start := make(chan struct{})
		wg.Go(func() {
			<-start
			if _, err := f.s.Ack(f.ctx, p.ID, f.u.ID, "console"); err != nil {
				t.Error(err)
			}
		})
		wg.Go(func() {
			<-start
			if _, err := f.s.Tick(f.ctx); err != nil {
				t.Error(err)
			}
		})
		close(start)
		wg.Wait()
		count := f.out.count()
		f.restart()
		f.tick()
		q := f.latest()
		if q.Status != domain.PageAcked || q.NextAt != nil || count != f.out.count() {
			t.Fatal(q)
		}
		for _, d := range q.Deliveries {
			if d.Status != domain.DeliveryDropped && d.Status != domain.DeliveryAcked {
				t.Fatal(d)
			}
		}
	})
}

func TestLeadAndActivity(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		b := f.user("Grace", domain.RoleResponder)
		f.policy(1, f.u)
		f.email(f.u)
		f.email(b)
		f.request(true)
		f.tick()
		p := f.latest()
		f.ack(p, b)
		f.clk.Advance(20 * time.Minute)
		must(t, f.db.AppendTimeline(f.ctx, &domain.TimelineEntry{IncidentID: f.i.ID, Actor: domain.UserActor(f.u.ID), Title: "Working on it"}))
		f.clk.Advance(10 * time.Minute)
		must(t, f.db.AppendTimeline(f.ctx, &domain.TimelineEntry{IncidentID: f.i.ID, Actor: domain.System, Title: "Another alert"}))
		f.tick()
		if f.latest().ID != p.ID {
			t.Fatal("ignored user activity")
		}
		f.clk.Advance(20 * time.Minute)
		f.restart()
		f.tick()
		q := f.latest()
		old, err := f.db.Page(f.ctx, p.ID)
		must(t, err)
		if old.RemindedAt == nil || q.ID == p.ID || q.Step != -1 || q.LeadUserID == nil || *q.LeadUserID != b.ID || q.Reasons[0].Kind != domain.ReasonUnresolved || len(q.Deliveries) != 1 || q.Deliveries[0].UserID != b.ID {
			t.Fatal(q)
		}
		f.clk.Advance(time.Minute)
		f.tick()
		if got := f.latest(); got.Step != 0 || len(got.Deliveries) != 2 || got.Deliveries[1].UserID != f.u.ID {
			t.Fatal(got)
		}
	})
}

func TestQuestionReminder(t *testing.T) {
	for _, mode := range []string{"open", "answered", "off", "resolved"} {
		t.Run(mode, func(t *testing.T) {
			each(t, func(f *fixture) {
				t := f.t
				cfg := domain.DefaultSettings().Paging
				cfg.UnresolvedMinutes = 0
				if mode == "off" {
					cfg.RemindMinutes = 0
				}
				must(t, f.db.PutSetting(f.ctx, "paging", cfg, false))
				f.email(f.u)
				q := domain.Question{IncidentID: f.i.ID, Body: "Can the host restart?"}
				must(t, f.db.InsertQuestion(f.ctx, &q))
				p, err := f.s.Page(f.ctx, domain.System, core.PageRequest{Kind: domain.ReasonQuestion, IncidentID: f.i.ID, RefID: q.ID, Text: q.Body})
				must(t, err)
				f.tick()
				f.ack(*p, f.u)
				switch mode {
				case "answered":
					must(t, f.db.AnswerQuestion(f.ctx, q.ID, "yes", f.u.ID))
				case "resolved":
					f.i.Status = domain.IncidentResolved
					must(t, f.db.UpdateIncident(f.ctx, &f.i))
				}
				f.clk.Advance(30 * time.Minute)
				f.tick()
				v := f.latest()
				if mode != "open" {
					if v.ID != p.ID || v.RemindedAt != nil || f.out.count() != 1 {
						t.Fatal(v)
					}
					return
				}
				if v.ID == p.ID || v.Reasons[0].RefID != q.ID || v.Reasons[0].Kind != domain.ReasonQuestion {
					t.Fatal(v)
				}
				f.ack(v, f.u)
				f.clk.Advance(time.Hour)
				f.restart()
				f.tick()
				if f.latest().ID != v.ID {
					t.Fatal("repeated question reminder")
				}
			})
		})
	}
}

func TestMonitoringAndRepeatedUrgentReminder(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.i.Severity = domain.SeverityCritical
		must(t, f.db.UpdateIncident(f.ctx, &f.i))
		f.email(f.u)
		f.tick()
		for range 2 {
			p := f.latest()
			f.ack(p, f.u)
			f.clk.Advance(30 * time.Minute)
			f.tick()
			if q := f.latest(); q.ID == p.ID || q.Step != -1 || len(q.Reasons) != 1 || q.Reasons[0].Kind != domain.ReasonUnresolved {
				t.Fatal(q)
			}
		}
		p := f.latest()
		f.ack(p, f.u)
		f.i.Status = domain.IncidentMonitoring
		must(t, f.db.UpdateIncident(f.ctx, &f.i))
		f.clk.Advance(time.Hour)
		f.tick()
		if f.latest().ID != p.ID {
			t.Fatal("reminded while monitoring")
		}
	})
}

func TestSeverityAndReopen(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.i.Severity, f.i.Automatic = domain.SeverityMajor, true
		must(t, f.db.CreateIncident(f.ctx, &f.i))
		cfg := domain.DefaultSettings().Responder
		cfg.Enabled = true
		must(t, f.db.PutSetting(f.ctx, "responder", cfg, false))
		f.email(f.u)
		f.tick()
		if f.out.count() != 0 {
			t.Fatal("major with responder ready")
		}
		f.s.d.ResponderReady = func(context.Context) bool { return false }
		f.tick()
		p := f.latest()
		if p.Urgency != domain.UrgencyNormal || p.Reasons[0].Severity != domain.SeverityMajor {
			t.Fatal(p)
		}
		f.ack(p, f.u)
		f.tick()
		if f.out.count() != 1 {
			t.Fatal("duplicate severity")
		}
		f.clk.Advance(time.Hour)
		f.tick()
		q := f.latest()
		if q.ID == p.ID || q.Reasons[0].Kind != domain.ReasonUnresolved {
			t.Fatal(q)
		}
		f.i.Status = domain.IncidentResolved
		must(t, f.db.UpdateIncident(f.ctx, &f.i))
		f.tick()
		if f.latest().Status != domain.PageCancelled {
			t.Fatal("not cancelled")
		}
		if _, err := f.s.Page(f.ctx, domain.System, core.PageRequest{IncidentID: f.i.ID, Kind: domain.ReasonRequested}); !errors.Is(err, domain.ErrConflict) {
			t.Fatal(err)
		}
		f.i.Status = domain.IncidentInvestigating
		f.i.ActiveSince = f.clk.Advance(time.Minute)
		must(t, f.db.UpdateIncident(f.ctx, &f.i))
		f.tick()
		v := f.latest()
		if v.ID == q.ID || v.LeadUserID != nil || v.Reasons[0].Kind != domain.ReasonSeverity {
			t.Fatal(v)
		}
	})
}

func TestAutoPagesOnlyUncoveredMajorIncidents(t *testing.T) {
	each(t, func(f *fixture) {
		cfg := domain.DefaultSettings().Responder
		cfg.Enabled = true
		cfg.MinSeverity = domain.SeverityCritical
		must(f.t, f.db.PutSetting(f.ctx, "responder", cfg, false))
		for _, tc := range []struct {
			name                        string
			automatic, started, stopped bool
		}{
			{"manual", false, false, false}, {"below minimum", true, false, false}, {"live manual run", false, true, false}, {"stopped", true, true, true},
		} {
			i := domain.Incident{Title: tc.name, Status: domain.IncidentTriggered, Severity: domain.SeverityMajor, Automatic: tc.automatic}
			must(f.t, f.db.CreateIncident(f.ctx, &i))
			if tc.started {
				run := domain.Run{IncidentID: i.ID, Status: domain.RunWaiting}
				must(f.t, f.db.CreateRun(f.ctx, &run))
				if tc.stopped {
					must(f.t, f.db.EndRun(f.ctx, run, domain.RunStopped, ""))
					cfg.MinSeverity = domain.SeverityMinor
					must(f.t, f.db.PutSetting(f.ctx, "responder", cfg, false))
				}
			}
			f.tick()
			pages, err := f.db.IncidentPages(f.ctx, i.ID)
			must(f.t, err)
			if (len(pages) == 0) != (tc.started && !tc.stopped) {
				f.t.Errorf("%s: %v", tc.name, pages)
			}
		}
	})
}

func TestAutoCoverageAfterReopen(t *testing.T) {
	each(t, func(f *fixture) {
		cfg := domain.DefaultSettings().Responder
		cfg.Enabled, cfg.MinSeverity = true, domain.SeverityMajor
		must(f.t, f.db.PutSetting(f.ctx, "responder", cfg, false))
		for _, automatic := range []bool{true, false} {
			i := domain.Incident{Title: "Mail", Status: domain.IncidentInvestigating, Severity: domain.SeverityMajor, Automatic: automatic}
			must(f.t, f.db.CreateIncident(f.ctx, &i))
			must(f.t, f.db.CreateRun(f.ctx, &domain.Run{IncidentID: i.ID, Status: domain.RunWaiting}))
			i.ActiveSince = f.clk.Advance(time.Minute)
			must(f.t, f.db.UpdateIncident(f.ctx, &i))
			f.tick()
			pages, err := f.db.IncidentPages(f.ctx, i.ID)
			must(f.t, err)
			if (len(pages) == 0) != automatic {
				f.t.Fatalf("automatic %v, pages %v", automatic, pages)
			}
		}
	})
}

func TestAckedRequestDoesNotCoverSeverity(t *testing.T) {
	each(t, func(f *fixture) {
		f.email(f.u)
		f.i.Severity = domain.SeverityMajor
		must(f.t, f.db.UpdateIncident(f.ctx, &f.i))
		cfg := domain.DefaultSettings().Responder
		cfg.Enabled = true
		must(f.t, f.db.PutSetting(f.ctx, "responder", cfg, false))
		run := domain.Run{IncidentID: f.i.ID, Status: domain.RunWaiting}
		must(f.t, f.db.CreateRun(f.ctx, &run))
		p := f.request(false)
		f.tick()
		f.ack(*p, f.u)
		f.clk.Advance(time.Minute)
		f.tick()
		if f.out.count() != 1 {
			f.t.Fatal("expected only the request while covered", f.out.mail)
		}
		must(f.t, f.db.EndRun(f.ctx, run, domain.RunStopped, ""))
		f.clk.Advance(time.Minute)
		f.tick()
		if f.out.count() != 2 || !strings.Contains(f.out.mail[1].Text, "The incident is major.") {
			f.t.Fatal("missing severity page after coverage ended", f.out.mail)
		}
	})
}
