package store_test

import (
	"context"
	"log/slog"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/bus"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/paging"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/vault"
)

type approvalRoom struct {
	core.Conversation
	core.Incidents
	db *store.Store
}

func (r approvalRoom) Send(ctx context.Context, m domain.Message) error {
	return r.db.InsertMessage(ctx, &m)
}
func (r approvalRoom) Note(ctx context.Context, actor domain.Actor, id string, n core.TimelineNote) (*domain.TimelineEntry, error) {
	entry := domain.TimelineEntry{Actor: actor, IncidentID: id, Kind: n.Kind, Title: n.Title, Body: n.Body}
	return &entry, r.db.AppendTimeline(ctx, &entry)
}

func TestPagingApproval(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		u := domain.User{Role: domain.RoleAdmin, Email: "ada@example.org"}
		must(t, db.PutUser(ctx, &u))
		i := domain.Incident{Title: "Photos is down", Severity: domain.SeverityMinor, Status: domain.IncidentInvestigating}
		must(t, db.CreateIncident(ctx, &i))
		box, err := secretbox.New(strings.Repeat("k", 32))
		must(t, err)
		v := vault.New(db, box, nil)
		room := approvalRoom{db: db}
		deps := paging.Deps{Store: db, Clock: clk, Publisher: bus.New(db, slog.Default()), Incidents: room, Conversation: room, Settings: v, Secrets: v, Box: box, PublicURL: &url.URL{Scheme: "https", Host: "firstline.example"}}
		svc := paging.New(deps)
		runner := domain.Runner{Name: "db01", PublicKey: "key"}
		must(t, db.CreateRunner(ctx, &runner))
		must(t, db.Tx(ctx, func(ctx context.Context) error {
			for _, status := range []domain.ToolCallStatus{domain.CallPendingApproval, domain.CallRejected} {
				c := domain.ToolCall{ID: string(status), IncidentID: &i.ID, RunnerID: &runner.ID, Tool: "restart", Class: domain.ClassOperate, Args: []byte(`{"host":"photos","n":2}`), Reason: "It may help.\u202e", Status: status}
				if err := db.SeedPagingApproval(ctx, c); err != nil {
					return err
				}
				_, err := svc.Page(ctx, domain.AgentActor("run"), core.PageRequest{IncidentID: i.ID, Kind: domain.ReasonApproval, RefID: c.ID, Text: "invented action"})
				if err != nil {
					return err
				}
			}
			return nil
		}))
		p, err := db.LatestPage(ctx, i.ID)
		must(t, err)
		if strings.Contains(p.Body, "invented") || !strings.Contains(p.Body, "Runner: db01\n") || !strings.Contains(p.Body, `Arguments: {"host":"photos","n":2}`) || !strings.Contains(p.Body, `Responder's claim: It may help.\u202e`) {
			t.Fatal(p.Body)
		}
		_, err = svc.Ack(ctx, p.ID, u.ID, "console")
		must(t, err)
		clk.Advance(30 * time.Minute)
		_, err = paging.New(deps).Tick(ctx)
		must(t, err)
		q, err := db.LatestPage(ctx, i.ID)
		must(t, err)
		if q.ID == p.ID || len(q.Reasons) != 1 || q.Reasons[0].RefID != string(domain.CallPendingApproval) {
			t.Fatal(q)
		}
	})
}
