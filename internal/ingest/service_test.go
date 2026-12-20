package ingest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/api"
	"github.com/zackpollard/firstline/internal/bus"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/vault"
)

var _ api.SourceService = (*Service)(nil)

type projector struct {
	err   error
	calls int
}

func (p *projector) Recompute(context.Context, ...string) error { p.calls++; return p.err }

func service(db *store.Store, clk *clock.Fake) *Service {
	log := slog.New(slog.DiscardHandler)
	return New(Deps{Store: db, Clock: clk, Log: log, Publisher: bus.New(db, log), Settings: vault.New(db, nil, nil), Projector: &projector{}, PublicURL: &url.URL{Scheme: "https", Host: "fl.example"}})
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestSourceHTTP(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(db, clk)
		var logs bytes.Buffer
		s.Log = slog.New(slog.NewJSONHandler(&logs, nil))
		src, link, err := s.Create(ctx, domain.System, domain.SourceWebhook, "watch", nil)
		must(t, err)
		token := strings.TrimPrefix(link, "https://fl.example/ingest/")
		saved, err := db.SourceByTokenHash(ctx, id.Hash(token))
		must(t, err)
		if saved.ID != src.ID || saved.TokenHint != id.Hint(token) || saved.TokenHint == "" {
			t.Fatal(saved)
		}
		handler := s.Handler()
		send := func(method, path, body string, want int) {
			t.Helper()
			r := httptest.NewRequest(method, path, strings.NewReader(body))
			r.Header.Set("Authorization", "Bearer "+token)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != want || want == 400 && (!strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") || w.Body.Len() == 0) || strings.Contains(w.Body.String(), token) {
				t.Fatalf("got %d %s, want %d", w.Code, w.Body, want)
			}
		}
		event := `{"key":"job","status":"down","summary":"private payload"}`
		send("GET", link, "", 405)
		send("POST", "/ingest/bad?token="+token, event, 404)
		send("POST", link, event+"{}", 400)
		send("POST", link, `{"key":"job","status":"bad"}`, 400)
		send("POST", link, strings.Repeat("x", 1<<20+1), 413)
		saved, err = db.Source(ctx, src.ID)
		must(t, err)
		if saved.LastSeenAt != nil {
			t.Fatal("invalid request touched the source")
		}
		raw := event + strings.Repeat(" ", (1<<20)-len(event))
		send("POST", link, raw, 202)
		clk.Advance(9 * time.Second)
		send("POST", link, event, 202)
		saved, err = db.Source(ctx, src.ID)
		must(t, err)
		if !saved.LastSeenAt.Equal(storetest.Start) {
			t.Fatal(saved)
		}
		clk.Advance(time.Second)
		send("POST", link, event, 202)
		saved, err = db.Source(ctx, src.ID)
		must(t, err)
		if !saved.LastSeenAt.Equal(clk.Now()) {
			t.Fatal(saved)
		}
		alerts, err := db.Alerts(ctx, 10)
		must(t, err)
		if len(alerts) != 1 || alerts[0].Payload != raw[:64<<10] {
			t.Fatal("unexpected stored payload or duplicates")
		}
		rotated, err := s.Rotate(ctx, domain.System, src.ID)
		must(t, err)
		send("POST", link, event, 404)
		send("POST", rotated, event, 202)
		_, err = s.Update(ctx, domain.System, src.ID, new("renamed"), nil, new(false))
		must(t, err)
		send("POST", rotated, event, 404)
		c, err := db.CheckByKey(ctx, src.ID, "job")
		must(t, err)
		if c.State != domain.CheckUnknown || c.BadSince != nil {
			t.Fatal(c)
		}
		if err := s.Record(ctx, src.ID, "", []domain.Signal{{ExternalKey: "job", State: domain.CheckFiring}}); !errors.Is(err, domain.ErrNotFound) {
			t.Fatal(err)
		}
		_, err = s.Update(ctx, domain.System, src.ID, nil, nil, new(true))
		must(t, err)
		send("POST", rotated, event, 202)
		c, err = db.Check(ctx, c.ID)
		must(t, err)
		if !c.Counts() {
			t.Fatal(c)
		}
		must(t, s.Delete(ctx, domain.System, src.ID))
		send("POST", rotated, event, 404)
		if _, err := db.Check(ctx, c.ID); !errors.Is(err, domain.ErrNotFound) {
			t.Fatal(err)
		}
		audit, err := db.Audit(ctx, 0, 10)
		must(t, err)
		events, err := db.EventsAfter(ctx, 0, 100)
		must(t, err)
		data, err := json.Marshal([]any{audit, events, saved, logs.String()})
		must(t, err)
		if len(audit) != 5 || bytes.Contains(data, []byte(token)) || bytes.Contains(data, []byte("private payload")) {
			t.Fatal("missing audit entries or private data leaked")
		}
	})
}

func TestSourceGuardsAndLiveness(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(db, clk)
		must(t, s.EnsureBuiltin(ctx))
		must(t, service(db, clk).EnsureBuiltin(ctx))
		src, err := db.Source(ctx, domain.BuiltinSourceID)
		must(t, err)
		if src.Kind != domain.SourceBuiltin || !src.Enabled {
			t.Fatal(src)
		}
		for _, config := range []string{`[]`, `{"state":42}`, `{"bad":1}`, `{"ok":["firing"]}`} {
			if _, _, err := s.Create(ctx, domain.System, domain.SourceWebhook, "invalid", json.RawMessage(config)); err == nil {
				t.Fatal(config)
			}
		}
		if _, _, err := s.Create(ctx, domain.System, domain.SourceBuiltin, "another", nil); err == nil {
			t.Fatal("second builtin")
		}
		managed := domain.Source{Name: "managed", Kind: domain.SourceWebhook, Managed: true}
		must(t, db.CreateSource(ctx, &managed, id.Hash("managed")))
		for key, want := range map[string]error{src.ID: domain.ErrForbidden, managed.ID: domain.ErrManaged} {
			_, err := s.Update(ctx, domain.System, key, nil, nil, new(false))
			if !errors.Is(err, want) {
				t.Fatal(err)
			}
			if _, err := s.Rotate(ctx, domain.System, key); !errors.Is(err, want) {
				t.Fatal(err)
			}
			if err := s.Delete(ctx, domain.System, key); !errors.Is(err, want) {
				t.Fatal(err)
			}
		}
		kuma, link, err := s.Create(ctx, domain.System, domain.SourceKuma, "kuma", nil)
		must(t, err)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, httptest.NewRequest("POST", link, strings.NewReader(`{"heartbeat":null,"monitor":null}`)))
		saved, err := db.Source(ctx, kuma.ID)
		must(t, err)
		checks, err := db.Checks(ctx, store.CheckFilter{})
		must(t, err)
		if w.Code != 202 || saved.LastSeenAt == nil || len(checks) != 0 {
			t.Fatal(saved, checks)
		}
		_, link, err = s.Create(ctx, domain.System, domain.SourceHealthchecks, "hc", nil)
		must(t, err)
		w = httptest.NewRecorder()
		s.Handler().ServeHTTP(w, httptest.NewRequest("POST", link+"?code=backup&status=down", nil))
		if w.Code != http.StatusAccepted {
			t.Fatal(w.Code, w.Body)
		}
	})
}

func TestRulesAndAtomicProjection(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(db, clk)
		src, _, err := s.Create(ctx, domain.System, domain.SourceWebhook, "watch", nil)
		must(t, err)
		comp := domain.Component{Name: "Photos", Slug: "photos"}
		must(t, db.PutComponent(ctx, &comp))
		must(t, s.EnsureBuiltin(ctx))
		rules := []domain.CheckRule{
			{SourceID: new(domain.BuiltinSourceID), Muted: true},
			{MatchName: "other", Muted: true},
			{MatchLabels: map[string]string{"missing": "*"}, Muted: true},
			{SourceID: &src.ID, MatchName: "photos*", MatchLabels: map[string]string{"host": "AT*"}, ComponentID: &comp.ID, GraceSeconds: new(int64(12)), Impact: new(domain.ImpactDegraded)},
			{Muted: true},
		}
		must(t, db.ReplaceCheckRules(ctx, rules))
		var signals []domain.Signal
		for _, k := range []string{"a", "b", "c"} {
			signals = append(signals, domain.Signal{ExternalKey: k, Name: "Photos / web", Labels: map[string]string{"host": "atlas"}, State: domain.CheckFiring})
		}
		p := s.Projector.(*projector)
		p.err = errors.New("projection failed")
		if err := s.Record(ctx, src.ID, "", signals); !errors.Is(err, p.err) {
			t.Fatal(err)
		}
		checks, err := db.Checks(ctx, store.CheckFilter{})
		must(t, err)
		events, err := db.LastEventSeq(ctx)
		must(t, err)
		if len(checks) != 0 || events != 0 {
			t.Fatal("partial commit")
		}
		s = service(db, clk)
		must(t, s.Record(ctx, src.ID, "", signals))
		checks, err = db.Checks(ctx, store.CheckFilter{})
		must(t, err)
		if len(checks) != 3 {
			t.Fatal(checks)
		}
		for i, c := range checks {
			if c.ComponentID == nil || *c.ComponentID != comp.ID || c.Muted || c.EffectiveImpact() != domain.ImpactDegraded || *c.GraceSeconds != 12 {
				t.Fatal(c)
			}
			c.Configured = i == 1
			c.Managed = i == 2
			must(t, db.ConfigureCheck(ctx, &c))
		}
		must(t, db.ReplaceCheckRules(ctx, []domain.CheckRule{{Muted: true}}))
		must(t, s.ApplyRules(ctx))
		for i, c := range checks {
			got, err := db.Check(ctx, c.ID)
			must(t, err)
			if i == 0 && (got.Counts() || !got.Muted || got.ComponentID != nil || got.Impact != nil || got.GraceSeconds != nil) || i != 0 && (!got.Counts() || got.ComponentID == nil) {
				t.Fatal(got)
			}
		}
		must(t, db.ReplaceCheckRules(ctx, nil))
		must(t, s.ApplyRules(ctx))
		got, err := db.Check(ctx, checks[0].ID)
		must(t, err)
		if !got.Counts() {
			t.Fatal(got)
		}
	})
}

func TestSpellsAndReplays(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(db, clk)
		src, _, err := s.Create(ctx, domain.System, domain.SourceWebhook, "watch", nil)
		must(t, err)
		first := storetest.Start.Add(-time.Hour)
		observe := func(offset int, state domain.CheckState, impact domain.Impact) domain.Check {
			t.Helper()
			sig := domain.Signal{ExternalKey: "a", Name: "Web", State: state, OccurredAt: first.Add(time.Duration(offset) * time.Second), Impact: impact}
			must(t, service(db, clk).Record(ctx, src.ID, "", []domain.Signal{sig}))
			c, err := db.CheckByKey(ctx, src.ID, "a")
			must(t, err)
			return c
		}
		c := observe(0, domain.CheckFiring, domain.ImpactDegraded)
		if !c.BadSince.Equal(first) || c.ReportedImpact != domain.ImpactDegraded {
			t.Fatal(c)
		}
		c = observe(1, domain.CheckFiring, "")
		if !c.StateSince.Equal(first) || c.EffectiveImpact() != domain.ImpactOutage {
			t.Fatal(c)
		}
		observe(5, domain.CheckOK, "")
		c = observe(1, domain.CheckFiring, "")
		if c.State != domain.CheckOK {
			t.Fatal("late repeat undid recovery")
		}
		c = observe(3, domain.CheckFiring, "")
		if c.State != domain.CheckOK {
			t.Fatal("a message held up on the way undid a later recovery")
		}
		c = observe(64, domain.CheckFiring, "")
		if !c.BadSince.Equal(first) || !c.StateSince.Equal(first.Add(64*time.Second)) {
			t.Fatal(c)
		}
		observe(70, domain.CheckOK, "")
		c = observe(130, domain.CheckFiring, domain.ImpactNone)
		if !c.BadSince.Equal(c.StateSince) || c.Counts() {
			t.Fatal(c)
		}
		must(t, db.MarkCheckUnknown(ctx, c.ID, clk.Now()))
		c = observe(130, domain.CheckFiring, domain.ImpactNone)
		if c.State != domain.CheckFiring {
			t.Fatal(c)
		}
		alerts, err := db.Alerts(ctx, 100)
		must(t, err)
		if len(alerts) != 7 {
			t.Fatal(alerts)
		}
		c.GraceSeconds = new(int64(5))
		must(t, db.ConfigureCheck(ctx, &c))
		observe(132, domain.CheckOK, "")
		c = observe(138, domain.CheckFiring, "")
		if !c.BadSince.Equal(c.StateSince) {
			t.Fatal(c)
		}
		c = observe(7200, domain.CheckOK, "")
		if c.StateSince.After(clk.Now()) {
			t.Fatal("a source's fast clock moved a check into the future")
		}
	})
}

func TestUntimedTransitionsAndConcurrentFirstReport(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(db, clk)
		src, _, err := s.Create(ctx, domain.System, domain.SourceWebhook, "watch", nil)
		must(t, err)
		record := func(state domain.CheckState) {
			if err := service(db, clk).Record(ctx, src.ID, "", []domain.Signal{{ExternalKey: "a", State: state}}); err != nil {
				t.Error(err)
			}
		}
		var wg sync.WaitGroup
		for range 6 {
			wg.Go(func() { record(domain.CheckFiring) })
		}
		wg.Wait()
		for _, state := range []domain.CheckState{domain.CheckFiring, domain.CheckOK, domain.CheckOK, domain.CheckFiring, domain.CheckFiring} {
			clk.Advance(time.Minute)
			record(state)
		}
		alerts, err := db.Alerts(ctx, 100)
		must(t, err)
		if len(alerts) != 3 || alerts[0].State != domain.CheckFiring || alerts[1].State != domain.CheckOK {
			t.Fatal(alerts)
		}
	})
}

type rotatingBody struct {
	*strings.Reader
	rotate func()
}

func (b *rotatingBody) Read(p []byte) (int, error) {
	b.rotate()
	return b.Reader.Read(p)
}

func TestRotationWhileReading(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(db, clk)
		src, link, err := s.Create(ctx, domain.System, domain.SourceWebhook, "incoming", nil)
		must(t, err)
		body := &rotatingBody{Reader: strings.NewReader(`{"key":"db","status":"down"}`), rotate: sync.OnceFunc(func() {
			_, err := s.Rotate(ctx, domain.System, src.ID)
			must(t, err)
		})}
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, httptest.NewRequest("POST", link, body))
		checks, err := db.Checks(ctx, store.CheckFilter{})
		must(t, err)
		if w.Code != 404 || len(checks) != 0 {
			t.Fatal(w.Code, checks)
		}
	})
}

func TestMappedHTTPBatch(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(db, clk)
		src, link, err := s.Create(ctx, domain.System, domain.SourceWebhook, "incoming", nil)
		must(t, err)
		_, err = s.Update(ctx, domain.System, src.ID, nil, json.RawMessage(`{"arrayPath":"items","key":"id","state":"result","ok":["passed"],"firing":["failed"]}`), nil)
		must(t, err)
		for i, status := range []string{"invalid", "passed", "passed"} {
			body := `{"items":[{"id":1,"result":"failed","time":"2026-12-20T12:00:00Z"},{"id":1,"result":"failed","time":"2026-12-20T12:00:00Z"},{"id":2,"result":"` + status + `","time":"2026-12-20T12:00:00Z"}]}`
			w := httptest.NewRecorder()
			s.Handler().ServeHTTP(w, httptest.NewRequest("POST", link, strings.NewReader(body)))
			alerts, err := db.Alerts(ctx, 10)
			must(t, err)
			if i == 0 {
				if len(alerts) != 0 || w.Code != 400 {
					t.Fatal("accepted part of an invalid batch")
				}
				continue
			}
			if len(alerts) != 2 || alerts[0].Payload != body || w.Code != 202 {
				t.Fatal(w.Code, alerts)
			}
			clk.Advance(time.Minute)
		}
	})
}
