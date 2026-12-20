package subscribe

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/api"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/vault"
)

var _ api.SubscriberService = (*Service)(nil)

type mailbox struct {
	mu   sync.Mutex
	sent []core.Mail
	off  bool
}

func (m *mailbox) Enabled() bool { return !m.off }
func (m *mailbox) Send(_ context.Context, v core.Mail) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, v)
	return nil
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func setup(t *testing.T, db *store.Store, clk *clock.Fake) (Deps, *mailbox) {
	box, err := secretbox.New(strings.Repeat("k", 32))
	must(t, err)
	u, _ := url.Parse("https://status.example.org")
	m := &mailbox{}
	d := Deps{Store: db, Clock: clk, StatusURL: u, Settings: vault.New(db, box, nil), Box: box, Mailer: m, Client: func(r *http.Request) string { return r.RemoteAddr }}
	must(t, db.PutSetting(t.Context(), "statusPage", map[string]bool{"subscriptions": true}, false))
	return d, m
}

func req(d Deps, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	New(d).Handler().ServeHTTP(w, r)
	return w
}

func tick(t *testing.T, d Deps) time.Time {
	t.Helper()
	next, err := New(d).Tick(t.Context())
	must(t, err)
	return next
}

func TestEmail(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		d, m := setup(t, db, clk)
		signup := func() *httptest.ResponseRecorder { return req(d, "POST", "/subscribe", "email=User%40example.org") }
		m.off = true
		if signup().Code != 404 {
			t.Fatal("no SMTP")
		}
		m.off = false
		must(t, db.PutSetting(ctx, "statusPage", map[string]bool{"subscriptions": false}, false))
		if signup().Code != 404 {
			t.Fatal("disabled")
		}
		must(t, db.PutSetting(ctx, "statusPage", map[string]bool{"subscriptions": true}, false))
		result := signup()
		if result.Code != 200 {
			t.Fatal(result.Body.String())
		}
		tick(t, d)
		if len(m.sent) != 1 {
			t.Fatal(m.sent)
		}
		link := strings.Fields(m.sent[0].Text)
		confirm := link[len(link)-1]
		if req(d, "GET", confirm, "").Code != 200 {
			t.Fatal(confirm)
		}
		subs, err := New(d).List(ctx)
		must(t, err)
		if len(subs) != 1 || subs[0].ConfirmedAt != nil {
			t.Fatal(subs)
		}
		c := domain.Component{Name: "Photos", Slug: "photos", Public: true}
		h := domain.Component{Name: "secret host", Slug: "secret"}
		must(t, db.PutComponent(ctx, &c))
		must(t, db.PutComponent(ctx, &h))
		incident := domain.Incident{Title: "secret alert", Status: domain.IncidentTriggered, Public: true, Components: []domain.IncidentComponent{{ComponentID: c.ID, Impact: domain.ImpactOutage}, {ComponentID: h.ID, Impact: domain.ImpactOutage}}}
		must(t, db.CreateIncident(ctx, &incident))
		must(t, db.AppendEvent(ctx, domain.Event{Type: core.EventIncidentOpened, IncidentID: incident.ID}))
		clk.Advance(time.Second)
		if req(d, "POST", confirm, "").Code != 200 || req(d, "POST", confirm, "").Code != 404 {
			t.Fatal("confirmation is not single use")
		}
		duplicate := signup()
		if duplicate.Code != result.Code || duplicate.Body.String() != result.Body.String() {
			t.Fatal("revealed membership")
		}
		update := domain.Update{IncidentID: &incident.ID, Body: "Public news", Status: "investigating"}
		must(t, db.InsertUpdate(ctx, &update))
		must(t, db.AppendEvent(ctx, domain.Event{Type: core.EventUpdatePosted, ObjectID: update.ID, IncidentID: incident.ID, Data: []byte(`{"secret":true}`)}))
		tick(t, d)
		tick(t, d)
		if len(m.sent) != 2 {
			t.Fatal(m.sent)
		}
		msg := m.sent[1]
		if msg.Subject != "Photos is unavailable" || !strings.Contains(msg.Text, "Public news") || strings.Contains(msg.Text, "secret") || !strings.Contains(msg.Text, "investigating") {
			t.Fatal(msg)
		}
		linkURL := strings.Trim(msg.Headers["List-Unsubscribe"], "<>")
		if linkURL == confirm || msg.Headers["List-Unsubscribe-Post"] != "List-Unsubscribe=One-Click" {
			t.Fatal(msg.Headers)
		}
		if req(d, "GET", linkURL, "").Code != 200 {
			t.Fatal("link")
		}
		subs, _ = New(d).List(ctx)
		if len(subs) != 1 || subs[0].ConfirmedAt == nil {
			t.Fatal(subs)
		}
		if req(d, "POST", linkURL, "List-Unsubscribe=One-Click").Code != 200 {
			t.Fatal("unsubscribe")
		}
		if list, _ := New(d).List(ctx); len(list) != 0 {
			t.Fatal(list)
		}
	})
}

func TestRateLimit(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		d, m := setup(t, db, clk)
		for range 5 {
			req(d, "POST", "/subscribe", "email=a@example.org")
			tick(t, d)
		}
		if len(m.sent) != 3 {
			t.Fatal(len(m.sent))
		}
		for i := range 21 {
			req(d, "POST", "/subscribe", fmt.Sprintf("email=x%d@example.org", i))
		}
		list, err := New(d).List(t.Context())
		must(t, err)
		if len(list) != 16 {
			t.Fatal(len(list))
		}
		clk.Advance(time.Hour)
		req(d, "POST", "/subscribe", "email=after@example.org")
		list, _ = New(d).List(t.Context())
		if len(list) != 17 {
			t.Fatal("did not reset")
		}
	})
}

func TestWebhooks(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		d, _ := setup(t, db, clk)
		ctx := t.Context()
		var mu sync.Mutex
		secrets := map[string]string{}
		received := map[string][]string{}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			b, _ := io.ReadAll(r.Body)
			path := r.URL.Path
			mac := hmac.New(sha256.New, []byte(secrets[path]))
			mac.Write([]byte(r.Header.Get("X-Firstline-Timestamp") + "."))
			mac.Write(b)
			if r.Header.Get("X-Firstline-Signature") != "sha256="+hex.EncodeToString(mac.Sum(nil)) {
				t.Error("signature")
			}
			received[path] = append(received[path], string(b))
		}))
		defer srv.Close()
		s := New(d)
		for _, bad := range []string{"ftp://example.org", "https://user@host", "http://:88", "http://server:99999", "https://example.org/#frag", "https://example.org/" + strings.Repeat("x", 8192)} {
			if _, _, err := s.AddWebhook(ctx, domain.System, bad, nil, false); err == nil {
				t.Fatal(bad)
			}
		}
		c := domain.Component{Slug: "photos", Name: "Photos", Public: true}
		other := domain.Component{Slug: "mail", Name: "Mail", Public: true}
		must(t, db.PutComponent(ctx, &c))
		must(t, db.PutComponent(ctx, &other))
		for path, ids := range map[string][]string{"/public": {c.ID}, "/internal": nil, "/other": {other.ID}} {
			sub, key, err := s.AddWebhook(ctx, domain.System, srv.URL+path, ids, path == "/internal")
			must(t, err)
			if strings.Contains(sub.SecretEnc, key) {
				t.Fatal("plaintext")
			}
			secrets[path] = key
		}
		i := domain.Incident{Title: "private", Public: true, Status: domain.IncidentTriggered, Components: []domain.IncidentComponent{{ComponentID: c.ID, Impact: domain.ImpactOutage}}}
		must(t, db.CreateIncident(ctx, &i))
		event := domain.Event{Type: core.EventIncidentOpened, IncidentID: i.ID}
		must(t, db.AppendEvent(ctx, event))
		tick(t, d)
		if len(received) != 0 {
			t.Fatal("replayed initial history")
		}
		must(t, db.AppendEvent(ctx, event))
		must(t, s.queue(ctx))
		jobs, err := db.DueNotifications(ctx, clk.Now(), 10)
		must(t, err)
		if len(jobs) != 2 {
			t.Fatal(jobs)
		}
		ok, err := db.ClaimNotification(ctx, jobs[0], clk.Now())
		must(t, err)
		if !ok {
			t.Fatal("claim")
		}
		if ok, err := db.ClaimNotification(ctx, jobs[0], clk.Now()); err != nil || ok {
			t.Fatal("double claim")
		}
		next := tick(t, d)
		if !next.Equal(clk.Now().Add(2 * time.Minute)) {
			t.Fatal(next)
		}
		clk.Advance(2 * time.Minute)
		tick(t, d)
		i.Public = false
		must(t, db.UpdateIncident(ctx, &i))
		must(t, db.AppendEvent(ctx, event))
		tick(t, d)
		mu.Lock()
		defer mu.Unlock()
		if len(received["/internal"]) != 2 || len(received["/public"]) != 1 || len(received["/other"]) != 0 || strings.Contains(received["/public"][0], "private") || !strings.Contains(received["/internal"][1], "private") {
			t.Fatal(received)
		}
	})
}

func TestRetries(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		d, _ := setup(t, db, clk)
		ctx := t.Context()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "private", http.StatusServiceUnavailable) }))
		defer srv.Close()
		sub, _, err := New(d).AddWebhook(ctx, domain.System, srv.URL, nil, false)
		must(t, err)
		tick(t, d)
		m := domain.Maintenance{Public: true, Title: "Maintenance", Status: domain.MaintenanceActive}
		must(t, db.PutMaintenance(ctx, &m))
		must(t, db.AppendEvent(ctx, domain.Event{Type: core.EventMaintenance, ObjectID: m.ID}))
		for i := range 3 {
			next := tick(t, d)
			if !next.Equal(clk.Now().Add(time.Minute << i)) {
				t.Fatal(next)
			}
			clk.Set(next)
		}
		if next := tick(t, d); !next.IsZero() {
			t.Fatal(next)
		}
		clk.Advance(time.Hour)
		if jobs, _ := db.DueNotifications(ctx, clk.Now(), 10); len(jobs) != 0 {
			t.Fatal(jobs)
		}
		must(t, New(d).Delete(ctx, domain.System, sub.ID))
		if err := New(d).Delete(ctx, domain.System, sub.ID); !errors.Is(err, domain.ErrNotFound) {
			t.Fatal(err)
		}
	})
}

func TestRollbackAndVisibility(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		d, _ := setup(t, db, clk)
		ctx := t.Context()
		var sends atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { sends.Add(1) }))
		defer srv.Close()
		s := New(d)
		_, _, err := s.AddWebhook(ctx, domain.System, srv.URL, nil, false)
		must(t, err)
		tick(t, d)
		i := domain.Incident{Title: "private", Public: true, Status: domain.IncidentTriggered}
		must(t, db.CreateIncident(ctx, &i))
		must(t, db.AppendEvent(ctx, domain.Event{Type: core.EventIncidentOpened, IncidentID: i.ID}))
		rollback := errors.New("simulate interruption")
		err = db.Tx(ctx, func(ctx context.Context) error {
			if err := s.queue(ctx); err != nil {
				return err
			}
			return rollback
		})
		if !errors.Is(err, rollback) {
			t.Fatal(err)
		}
		cur, _, err := db.Cursor(ctx, s.Name())
		must(t, err)
		jobs, err := db.DueNotifications(ctx, clk.Now(), 10)
		must(t, err)
		if cur.Seq != 0 || len(jobs) != 0 {
			t.Fatal("partial enqueue")
		}
		must(t, New(d).queue(ctx))
		jobs, err = db.DueNotifications(ctx, clk.Now(), 10)
		must(t, err)
		if len(jobs) != 1 {
			t.Fatal(jobs)
		}
		i.Public = false
		must(t, db.UpdateIncident(ctx, &i))
		tick(t, d)
		if sends.Load() != 0 {
			t.Fatal("sent a withdrawn incident")
		}
	})
}
