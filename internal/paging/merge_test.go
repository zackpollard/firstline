package paging

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/incident"
	"github.com/zackpollard/firstline/internal/status"
)

func (f *fixture) keeper() domain.Incident {
	k := domain.Incident{Title: "Disk", Severity: domain.SeverityMinor, Status: domain.IncidentTriggered}
	must(f.t, f.db.CreateIncident(f.ctx, &k))
	return k
}

func (f *fixture) merging() *incident.Service {
	proj := status.New(status.Deps{Store: f.db, Clock: f.clk, Settings: f.s.d.Settings, Publisher: f.s.d.Publisher})
	svc := incident.New(incident.Deps{Store: f.db, Publisher: f.s.d.Publisher, Clock: f.clk, Settings: f.s.d.Settings, Projector: proj})
	svc.OnMerge = func(ctx context.Context, a, k domain.Incident, _ string) (func(context.Context) error, error) {
		if _, err := f.db.WithdrawMergedQuestions(ctx, a.ID); err != nil {
			return nil, err
		}
		return f.s.Merge(ctx, a, k)
	}
	return svc
}

func (f *fixture) mergeInto(k domain.Incident) *incident.Service {
	f.t.Helper()
	svc := f.merging()
	f.s.d.Incidents = svc
	got, err := svc.Merge(f.ctx, domain.UserActor(f.u.ID), f.i.ID, k.ID, "same cause")
	must(f.t, err)
	saved, err := f.db.Incident(f.ctx, k.ID)
	must(f.t, err)
	if saved.Version != got.Version {
		f.t.Fatal("stale keeper after paging")
	}
	return svc
}

func TestMergeSeverityPage(t *testing.T) {
	for _, mode := range []string{"unanswered", "source acknowledged", "keeper acknowledged", "keeper lower"} {
		t.Run(mode, func(t *testing.T) {
			each(t, func(f *fixture) {
				t, ctx, db := f.t, f.ctx, f.db
				f.email(f.u)
				f.i.Severity = domain.SeverityCritical
				must(t, db.UpdateIncident(ctx, &f.i))
				f.tick()
				source := f.latest()
				if mode == "source acknowledged" {
					f.ack(source, f.u)
				}
				f.clk.Advance(time.Second)
				k := f.keeper()
				if mode == "keeper lower" || mode == "keeper acknowledged" {
					if mode == "keeper acknowledged" {
						k.Severity = domain.SeverityCritical
						must(t, db.UpdateIncident(ctx, &k))
					}
					_, err := f.s.Page(ctx, domain.System, core.PageRequest{IncidentID: k.ID, Kind: domain.ReasonRequested, Text: "Please look"})
					must(t, err)
					if mode == "keeper acknowledged" {
						f.tick() // adds what the severity is
					}
					before, err := db.LatestPage(ctx, k.ID)
					must(t, err)
					f.ack(before, f.u)
				}
				sent := f.out.count()
				svc := f.mergeInto(k)
				p := f.latest()
				if mode == "source acknowledged" {
					if p.Status != domain.PageAcked {
						t.Fatal(p)
					}
				} else if p.Status != domain.PageCancelled || p.ID != source.ID || p.IncidentID != f.i.ID {
					t.Fatal(p)
				}
				f.tick()
				f.tick()
				if mode == "source acknowledged" || mode == "keeper acknowledged" {
					pages, err := db.IncidentPages(ctx, k.ID)
					must(t, err)
					if f.out.count() != sent || len(pages) > 1 || len(pages) == 1 && pages[0].Status != domain.PageAcked {
						t.Fatal("paged again", pages, f.out.count())
					}
					return
				}
				b, err := db.LatestPage(ctx, k.ID)
				must(t, err)
				if !b.Status.Live() || b.ID == source.ID || f.out.count() != 2 || len(b.Reasons) != 1 || b.Reasons[0].Kind != domain.ReasonSeverity {
					t.Fatal(b, f.out.count())
				}
				f.ack(b, f.u)
				f.tick()
				if f.out.count() != 2 {
					t.Fatal("paged again after acknowledgement")
				}
				f.clk.Advance(time.Second)
				_, err = svc.Separate(ctx, domain.UserActor(f.u.ID), f.i.ID, "different")
				must(t, err)
				if f.latest().Status != domain.PageCancelled {
					t.Fatal("separation revived a page")
				}
				f.tick()
				if p := f.latest(); !p.Status.Live() || p.ID == source.ID || f.out.count() != 3 {
					t.Fatal(p)
				}
			})
		})
	}
}

func TestMergeRequest(t *testing.T) {
	for _, mode := range []string{"none", "live", "held", "exhausted", "acknowledged", "answered question", "urgent"} {
		t.Run(mode, func(t *testing.T) {
			each(t, func(f *fixture) {
				t, ctx, db := f.t, f.ctx, f.db
				if mode == "held" || mode == "urgent" {
					f.u.Hours = []domain.HoursWindow{{Days: []int{1}, Start: "09:00", End: "17:00"}}
					must(t, db.PutUser(ctx, &f.u))
				}
				f.email(f.u)
				f.policy(1, f.u)
				k := f.keeper()
				var before *domain.Page
				if mode != "none" {
					req := core.PageRequest{IncidentID: k.ID, Kind: domain.ReasonRequested, Text: "Please look"}
					if mode == "answered question" {
						q := domain.Question{IncidentID: k.ID, Body: "Spare disk?"}
						must(t, db.InsertQuestion(ctx, &q))
						req.Kind, req.RefID, req.Text = domain.ReasonQuestion, q.ID, q.Body
					}
					var err error
					before, err = f.s.Page(ctx, domain.System, req)
					must(t, err)
					f.tick()
					switch mode {
					case "acknowledged":
						f.ack(*before, f.u)
					case "answered question":
						must(t, db.AnswerQuestion(ctx, req.RefID, "Yes", f.u.ID))
					case "exhausted":
						f.clk.Advance(time.Minute)
						f.tick()
					}
				}
				f.askQuestion()
				source := f.request(mode == "urgent")
				f.mergeInto(k)
				f.tick()
				p, err := db.LatestPage(ctx, k.ID)
				must(t, err)
				if !p.Status.Live() || p.ID == source.ID || !strings.Contains(p.Body, "From #1 Photos is down: Check the host.") || strings.Contains(p.Body, "Can the host restart?") || strings.Contains(p.Body, "Spare disk?") {
					t.Fatal(p)
				}
				if (p.Status == domain.PageHeld) != (mode == "held") || (p.Urgency == domain.UrgencyUrgent) != (mode == "urgent") {
					t.Fatal(p)
				}
				if before != nil && (p.ID == before.ID) != (mode == "held" || mode == "urgent") {
					t.Fatal("wrong page", p)
				}
				if mode == "exhausted" && !strings.Contains(p.Body, "Please look") {
					t.Fatal("lost the keeper's request")
				}
				if notes := f.notes("Page cancelled"); len(notes) != 1 || notes[0].Body != "Merged into #2" {
					t.Fatal(notes)
				}
			})
		})
	}
}

func TestMergeExhaustedPage(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.email(f.u)
		f.policy(1, f.u)
		k := f.keeper()
		for _, kind := range []domain.PageReasonKind{domain.ReasonHandover, domain.ReasonUnavailable} {
			_, err := f.s.Page(f.ctx, domain.System, core.PageRequest{IncidentID: f.i.ID, Kind: kind, Text: string(kind)})
			must(t, err)
		}
		f.tick()
		f.clk.Advance(time.Minute)
		f.tick()
		if f.latest().Status != domain.PageExhausted {
			t.Fatal(f.latest())
		}
		f.mergeInto(k)
		p, err := f.db.LatestPage(f.ctx, k.ID)
		must(t, err)
		if f.latest().Status != domain.PageCancelled || len(p.Reasons) != 2 || p.Reasons[0].Kind != domain.ReasonHandover || p.Reasons[1].Kind != domain.ReasonUnavailable {
			t.Fatal(p)
		}
	})
}

func TestMergeOldAcknowledgements(t *testing.T) {
	each(t, func(f *fixture) {
		t, ctx := f.t, f.ctx
		f.channel(f.u, "telegram", `{"botToken":"123:bot","chatId":"12"}`)
		bot := &telegramBot{}
		f.route(bot.serve(t))
		k := f.keeper()
		f.request(false)
		f.tick()
		old := f.latest()
		f.ack(old, f.u)
		f.clk.Advance(time.Second)
		f.request(false)
		f.tick()
		last := f.latest()
		f.mergeInto(k)
		f.tick()
		const title, address = "Merged into #2", "https://firstline.example/app/incidents/2"
		for _, page := range []domain.Page{old, last} {
			d := page.Deliveries[0]
			for _, method := range []string{"GET", "POST"} {
				w := httptest.NewRecorder()
				f.s.AckHandler().ServeHTTP(w, httptest.NewRequest(method, "/ack/"+f.s.token(d.ID), nil))
				if w.Code != 200 || !strings.Contains(w.Body.String(), title) || !strings.Contains(w.Body.String(), address) || strings.Contains(w.Body.String(), "<form") {
					t.Fatal(w.Code, w.Body.String())
				}
			}
			if _, err := f.s.Ack(ctx, page.ID, f.u.ID, "console"); !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), title+". "+address) {
				t.Fatal(err)
			}
		}
		bot.updates = append(bot.updates, "41 "+f.s.PageButton(last.Deliveries[0].ID))
		f.clk.Advance(10 * time.Second)
		f.tick()
		if len(bot.answers) != 1 || !strings.Contains(bot.answers[0], title+". "+address) {
			t.Fatal(bot.answers)
		}
		pages, err := f.db.IncidentPages(ctx, f.i.ID)
		must(t, err)
		p, err := f.db.LatestPage(ctx, k.ID)
		must(t, err)
		if len(pages) != 2 || pages[0].Status != domain.PageCancelled || pages[1].Status != domain.PageAcked || !p.Status.Live() || p.AckedBy != nil {
			t.Fatal(pages, p)
		}
	})
}

func TestMergeWithoutRequest(t *testing.T) {
	for _, mode := range []string{"no page", "withdrawn question", "earlier opening", "acknowledged request"} {
		t.Run(mode, func(t *testing.T) {
			each(t, func(f *fixture) {
				k := f.keeper()
				switch mode {
				case "withdrawn question":
					f.askQuestion()
				case "earlier opening":
					f.request(true)
					f.i.ActiveSince = f.clk.Advance(time.Minute)
					must(f.t, f.db.UpdateIncident(f.ctx, &f.i))
				case "acknowledged request":
					f.ack(*f.request(true), f.u)
				}
				f.mergeInto(k)
				f.tick()
				if _, err := f.db.LatestPage(f.ctx, k.ID); !errors.Is(err, domain.ErrNotFound) {
					f.t.Fatal("unexpected page", err)
				}
				if (mode == "withdrawn question" || mode == "earlier opening") && f.latest().Status != domain.PageCancelled {
					f.t.Fatal("page left ringing")
				}
			})
		})
	}
}

func TestMergeLateReceipt(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.channel(f.u, "pushover", `{"token":"app","user":"key"}`)
		polled := false
		f.route(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/1/receipts/old.json" {
				polled = true
				fmt.Fprint(w, `{"status":1,"acknowledged":1}`)
				return
			}
			fmt.Fprint(w, `{"status":1,"receipt":"old"}`)
		})
		k := f.keeper()
		f.request(true)
		f.tick()
		d := f.latest().Deliveries[0]
		f.mergeInto(k)
		must(t, f.s.pollReceipt(f.ctx, d))
		p, err := f.db.LatestPage(f.ctx, k.ID)
		must(t, err)
		if !polled || p.ID == d.PageID || p.AckedBy != nil || !p.Status.Live() || f.latest().Status != domain.PageCancelled {
			t.Fatal(polled, p)
		}
	})
}

func TestMergeRequestPolicy(t *testing.T) {
	for _, mode := range []string{"none", "sent", "held"} {
		t.Run(mode, func(t *testing.T) {
			each(t, func(f *fixture) {
				t, ctx, db := f.t, f.ctx, f.db
				b := f.user("Grace", domain.RoleResponder)
				f.email(f.u)
				f.email(b)
				f.policy(1, f.u)
				own := domain.EscalationPolicy{Slug: "photos", Name: "Photos team", Repeat: 1, Steps: []domain.EscalationStep{{WaitMinutes: 1, Targets: []domain.PageTarget{{Kind: "user", ID: b.ID}}}}}
				must(t, db.PutEscalationPolicy(ctx, &own))
				photos := domain.Component{Name: "Photos", Slug: "photos", EscalationPolicyID: &own.ID}
				must(t, db.PutComponent(ctx, &photos))
				k := f.keeper()
				f.i = domain.Incident{Title: "Photos is slow", Severity: domain.SeverityMinor, Status: domain.IncidentInvestigating,
					Components: []domain.IncidentComponent{{ComponentID: photos.ID, Impact: domain.ImpactDegraded, Root: true, AddedAt: f.clk.Now()}}}
				must(t, db.CreateIncident(ctx, &f.i))
				if mode == "held" {
					f.u.Hours = []domain.HoursWindow{{Days: []int{1}, Start: "09:00", End: "17:00"}}
					must(t, db.PutUser(ctx, &f.u))
				}
				if mode != "none" {
					_, err := f.s.Page(ctx, domain.System, core.PageRequest{IncidentID: k.ID, Kind: domain.ReasonRequested, Text: "Please look"})
					must(t, err)
				}
				f.request(false)
				f.tick()
				f.mergeInto(k)
				f.tick()
				p, err := db.LatestPage(ctx, k.ID)
				must(t, err)
				if f.out.count() == 0 {
					t.Fatal("no mail")
				}
				last := f.out.mail[len(f.out.mail)-1]
				if p.PolicyID == nil || *p.PolicyID != own.ID || last.To != b.Email || mode != "none" && !strings.Contains(last.Text, "Please look") {
					t.Fatal(p, f.out.mail)
				}
			})
		})
	}
}

// Fail after Page has saved the new page, when recording it on the keeper.
type failPageNote struct {
	core.Incidents
	keeper string
	err    error
}

func (r failPageNote) Note(ctx context.Context, by domain.Actor, id string, note core.TimelineNote) (*domain.TimelineEntry, error) {
	if id == r.keeper && note.Kind == domain.TimelinePage {
		return nil, r.err
	}
	return r.Incidents.Note(ctx, by, id, note)
}

func TestMergePageFailureRollsBack(t *testing.T) {
	each(t, func(f *fixture) {
		t, ctx, db := f.t, f.ctx, f.db
		k := f.keeper()
		f.email(f.u)
		f.askQuestion()
		source := f.request(false)
		f.tick()
		svc := f.merging()
		failure := errors.New("could not record the replacement page")
		f.s.d.Incidents = failPageNote{svc, k.ID, failure}
		if _, err := svc.Merge(ctx, domain.UserActor(f.u.ID), f.i.ID, k.ID, "same"); !errors.Is(err, failure) {
			t.Fatal(err)
		}
		a, err := db.Incident(ctx, f.i.ID)
		must(t, err)
		b, err := db.Incident(ctx, k.ID)
		must(t, err)
		qs, err := db.IncidentQuestions(ctx, a.ID)
		must(t, err)
		if !a.Status.Open() || a.MergedInto != nil || len(b.MergedFrom) != 0 || b.Version != k.Version || len(qs) != 1 || qs[0].Status != domain.QuestionOpen {
			t.Fatal(a, b, qs)
		}
		if p := f.latest(); p.ID != source.ID || !p.Status.Live() {
			t.Fatal(p)
		}
		if _, err := db.LatestPage(ctx, k.ID); !errors.Is(err, domain.ErrNotFound) {
			t.Fatal("replacement page survived", err)
		}
	})
}
