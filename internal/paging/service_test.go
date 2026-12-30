package paging

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/api"
	"github.com/zackpollard/firstline/internal/bus"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/vault"
)

var (
	_ api.OnCallService  = (*Service)(nil)
	_ api.ChannelService = (*Channels)(nil)
)

type room struct {
	core.Incidents
	core.Conversation
	db   *store.Store
	fail bool
}

func (r *room) Note(ctx context.Context, by domain.Actor, id string, n core.TimelineNote) (*domain.TimelineEntry, error) {
	data, err := json.Marshal(n.Data)
	if err != nil {
		return nil, err
	}
	v := domain.TimelineEntry{Actor: by, IncidentID: id, Kind: n.Kind, Title: n.Title, Body: n.Body, Data: data}
	return &v, r.db.AppendTimeline(ctx, &v)
}

func (r *room) Send(ctx context.Context, m domain.Message) error {
	if r.fail {
		return errors.New("conversation unavailable")
	}
	return r.db.InsertMessage(ctx, &m)
}

type inbox struct {
	mu   sync.Mutex
	mail []core.Mail
	fail bool
	// refuse picks the mail that fails while the rest gets through.
	refuse func(core.Mail) bool
}

func (b *inbox) Enabled() bool { return true }
func (b *inbox) Send(_ context.Context, m core.Mail) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.mail = append(b.mail, m)
	if b.fail || b.refuse != nil && b.refuse(m) {
		return errors.New("SMTP transcript containing credentials")
	}
	return nil
}

func (b *inbox) count() int { b.mu.Lock(); defer b.mu.Unlock(); return len(b.mail) }

type fixture struct {
	t    *testing.T
	ctx  context.Context
	db   *store.Store
	clk  *clock.Fake
	s    *Service
	u    domain.User
	i    domain.Incident
	out  *inbox
	room *room
	exec storetest.Exec
}

func each(t *testing.T, fn func(*fixture)) {
	t.Helper()
	storetest.EachExec(t, func(t *testing.T, db *store.Store, clk *clock.Fake, exec storetest.Exec) {
		f := open(t, db, clk, exec)
		f.u = f.user("Ada", domain.RoleAdmin)
		f.i = domain.Incident{Title: "Photos is down", Status: domain.IncidentInvestigating, Severity: domain.SeverityMinor}
		must(t, db.CreateIncident(f.ctx, &f.i))
		fn(f)
	})
}

func open(t *testing.T, db *store.Store, clk *clock.Fake, exec storetest.Exec) *fixture {
	t.Helper()
	box, err := secretbox.New(strings.Repeat("k", 32))
	must(t, err)
	v := vault.New(db, box, nil)
	u, err := url.Parse("https://firstline.example")
	must(t, err)
	f := &fixture{t: t, ctx: t.Context(), db: db, clk: clk, out: &inbox{}, room: &room{db: db}, exec: exec}
	f.s = New(Deps{Store: db, Publisher: bus.New(db, slog.Default()), Incidents: f.room, Conversation: f.room, Settings: v, Secrets: v, Box: box, Clock: clk, Mailer: f.out, PublicURL: u, ResponderReady: func(context.Context) bool { return true }})
	return f
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) user(name string, role domain.Role) domain.User {
	u := domain.User{Name: name, Email: name + "@example.org", Role: role}
	must(f.t, f.db.PutUser(f.ctx, &u))
	return u
}

func (f *fixture) channel(u domain.User, k domain.ChannelKind, raw string) domain.Channel {
	f.t.Helper()
	c, err := f.s.Channels().Create(f.ctx, domain.UserActor(u.ID), domain.Channel{UserID: u.ID, Kind: k, Name: "Phone", Enabled: true}, []byte(raw))
	must(f.t, err)
	return *c
}

func (f *fixture) email(u domain.User) domain.Channel {
	return f.channel(u, "email", `{"to":"`+u.Email+`"}`)
}

func (f *fixture) request(urgent bool) *domain.Page {
	f.t.Helper()
	p, err := f.s.Page(f.ctx, domain.System, core.PageRequest{Kind: domain.ReasonRequested, IncidentID: f.i.ID, Text: "Check the host.", Urgent: urgent})
	must(f.t, err)
	return p
}

func (f *fixture) tick() time.Time {
	f.t.Helper()
	next, err := f.s.Tick(f.ctx)
	must(f.t, err)
	return next
}

func (f *fixture) restart() { f.s = New(f.s.d) }
func (f *fixture) latest() domain.Page {
	f.t.Helper()
	pages, err := f.db.IncidentPages(f.ctx, f.i.ID)
	must(f.t, err)
	if len(pages) == 0 {
		f.t.Fatal("no page")
	}
	return pages[0]
}

func (f *fixture) policy(repeat int, users ...domain.User) domain.EscalationPolicy {
	p := domain.EscalationPolicy{Slug: "main", Name: "Main", IsDefault: true, Repeat: repeat}
	for _, u := range users {
		p.Steps = append(p.Steps, domain.EscalationStep{WaitMinutes: 1, Targets: []domain.PageTarget{{Kind: "user", ID: u.ID}}})
	}
	must(f.t, f.db.PutEscalationPolicy(f.ctx, &p))
	return p
}

func (f *fixture) ack(p domain.Page, user domain.User) {
	_, err := f.s.Ack(f.ctx, p.ID, user.ID, "console")
	must(f.t, err)
}

func (f *fixture) failing(want bool) {
	got, err := f.s.Failing(f.ctx)
	must(f.t, err)
	if got != want {
		f.t.Fatalf("failing = %v", got)
	}
}
