package ingest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/api"
	"github.com/zackpollard/firstline/internal/bus"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/ingest/sources"
	"github.com/zackpollard/firstline/internal/integration"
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
		src, link, err := s.Create(ctx, domain.System, "webhook", "watch", nil)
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
			if _, _, err := s.Create(ctx, domain.System, "webhook", "invalid", json.RawMessage(config)); err == nil {
				t.Fatal(config)
			}
		}
		if _, _, err := s.Create(ctx, domain.System, domain.SourceBuiltin, "another", nil); err == nil {
			t.Fatal("second builtin")
		}
		managed := domain.Source{Name: "managed", Kind: "webhook", Managed: true}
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
		kuma, link, err := s.Create(ctx, domain.System, "kuma", "kuma", nil)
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
		_, link, err = s.Create(ctx, domain.System, "healthchecks", "hc", nil)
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
		src, _, err := s.Create(ctx, domain.System, "webhook", "watch", nil)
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
		src, _, err := s.Create(ctx, domain.System, "webhook", "watch", nil)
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

// Once somebody has cleared a check, it counts again whatever its source says about it firing, also when
// that's older than the last thing it said.
func TestAnOldAlertAfterAClear(t *testing.T) {
	at := func(minutes int, state domain.CheckState) domain.Signal {
		return domain.Signal{ExternalKey: "a", Name: "Web", State: state, OccurredAt: storetest.Start.Add(time.Duration(minutes) * time.Minute)}
	}
	for name, test := range map[string]struct {
		source domain.CheckState // what it said last
		clear  bool
		late   domain.Signal
		want   domain.CheckState
	}{
		"again":                     {domain.CheckFiring, true, at(-60, domain.CheckFiring), domain.CheckFiring},
		"held up":                   {domain.CheckFiring, true, at(-55, domain.CheckFiring), domain.CheckFiring},
		"that it was fine before":   {domain.CheckFiring, true, at(-55, domain.CheckOK), domain.CheckUnknown},
		"nobody knows, says itself": {domain.CheckUnknown, false, at(-60, domain.CheckFiring), domain.CheckUnknown},
		"after it recovered":        {domain.CheckOK, false, at(-60, domain.CheckFiring), domain.CheckOK},
	} {
		t.Run(name, func(t *testing.T) {
			storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
				ctx := t.Context()
				s := service(db, clk)
				src, _, err := s.Create(ctx, domain.System, "webhook", "watch", nil)
				must(t, err)
				for _, sig := range []domain.Signal{at(-60, domain.CheckFiring), at(-50, domain.CheckFiring), at(-40, test.source)} {
					must(t, s.Record(ctx, src.ID, "", []domain.Signal{sig}))
				}
				c, err := db.CheckByKey(ctx, src.ID, "a")
				must(t, err)
				if test.clear {
					must(t, db.MarkCheckUnknown(ctx, c.ID, clk.Now()))
				}
				clk.Advance(time.Minute)
				must(t, s.Record(ctx, src.ID, "", []domain.Signal{test.late}))
				c, err = db.Check(ctx, c.ID)
				must(t, err)
				if c.State != test.want {
					t.Error(c.State)
				}
				if heard, err := db.LastFiring(ctx, c); err != nil || test.late.State == domain.CheckFiring && !heard.Equal(clk.Now()) {
					t.Error("last heard at", heard, err)
				}
			})
		})
	}
}

func TestUntimedTransitionsAndConcurrentFirstReport(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(db, clk)
		src, _, err := s.Create(ctx, domain.System, "webhook", "watch", nil)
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
		src, link, err := s.Create(ctx, domain.System, "webhook", "incoming", nil)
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

// A parser may take seconds, so nothing waits for it: whoever changes its source meanwhile would
// hang here. The alert goes by what's true once it's read, and is stored once or not at all.
func TestTheSourceChangesWhileAParserReads(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		s := service(db, clk)
		// Both databases are tested at once, in one program.
		plugin := "acme-" + path.Base(t.Name())
		info := integration.Info{Kind: plugin + ".bell", Name: "Acme bell", Description: "A test.", Plugin: &integration.PluginRef{ID: plugin, Name: "Acme", By: "Acme", Version: "1.0.0"}}
		var reads int
		var meanwhile func(read int)
		// The settings are the key of its check. A source without any can't read a thing.
		read := func(_ context.Context, r sources.Request) ([]sources.Signal, error) {
			reads++
			meanwhile(reads)
			var config struct{ Key string }
			if err := json.Unmarshal(r.Config, &config); err != nil || config.Key == "" {
				return nil, integration.Invalid("key", "is missing")
			}
			return []sources.Signal{{ExternalKey: config.Key, Name: config.Key, State: sources.Firing}}, nil
		}
		t.Cleanup(func() { must(t, sources.Providers.Replace(plugin, nil)) })
		must(t, sources.Providers.Replace(plugin, []integration.Entry[sources.Definition]{{Info: info, Provider: sources.Definition{Info: info, Parse: read}}}))

		update := func(id string, name *string, config string, enabled *bool) {
			t.Helper()
			_, err := s.Update(ctx, domain.System, id, name, json.RawMessage(config), enabled)
			must(t, err)
		}
		const refused = "key: is missing\n"
		for name, c := range map[string]struct {
			config    string
			meanwhile func(id string, read int)
			code      int
			said      string
			reads     int
			stored    []string
		}{
			"nothing":  {`{"key":"old"}`, func(string, int) {}, 202, "", 1, []string{"old"}},
			"its name": {`{"key":"old"}`, func(id string, _ int) { update(id, new("Other"), "", nil) }, 202, "", 1, []string{"old"}},
			"its settings": {`{"key":"old"}`, func(id string, read int) {
				if read == 1 {
					update(id, nil, `{"key":"new"}`, nil)
				}
			}, 202, "", 2, []string{"new"}},
			"its settings, twice": {`{"key":"old"}`, func(id string, read int) {
				if read < 3 {
					update(id, nil, fmt.Sprintf(`{"key":"new %d"}`, read), nil)
				}
			}, 202, "", 3, []string{"new 2"}},
			"settings that couldn't read it": {`{}`, func(id string, read int) {
				if read == 1 {
					update(id, nil, `{"key":"new"}`, nil)
				}
			}, 202, "", 2, []string{"new"}},
			"settings that can't read it": {`{"key":"old"}`, func(id string, read int) {
				if read == 1 {
					update(id, nil, `{}`, nil)
				}
			}, 400, refused, 2, nil},
			"nothing, and it can't read it":      {`{}`, func(string, int) {}, 400, refused, 1, nil},
			"it's switched off":                  {`{"key":"old"}`, func(id string, _ int) { update(id, nil, "", new(false)) }, 404, "404 page not found\n", 1, nil},
			"it's deleted":                       {`{"key":"old"}`, func(id string, _ int) { must(t, s.Delete(ctx, domain.System, id)) }, 404, "404 page not found\n", 1, nil},
			"it's deleted, and couldn't read it": {`{}`, func(id string, _ int) { must(t, s.Delete(ctx, domain.System, id)) }, 404, "404 page not found\n", 1, nil},
			"its address": {`{"key":"old"}`, func(id string, _ int) {
				_, err := s.Rotate(ctx, domain.System, id)
				must(t, err)
			}, 404, "404 page not found\n", 1, nil},
			"its plugin leaves": {`{"key":"old"}`, func(string, int) { must(t, sources.Providers.Replace(plugin, nil)) }, 202, "", 1, []string{"old"}},
		} {
			must(t, sources.Providers.Replace(plugin, []integration.Entry[sources.Definition]{{Info: info, Provider: sources.Definition{Info: info, Parse: read}}}))
			src, link, err := s.Create(ctx, domain.System, domain.SourceKind(info.Kind), name, json.RawMessage(c.config))
			must(t, err)
			reads, meanwhile = 0, func(read int) { c.meanwhile(src.ID, read) }
			w := httptest.NewRecorder()
			s.Handler().ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodPost, link, strings.NewReader("ring")))
			if w.Code != c.code || w.Body.String() != c.said || reads != c.reads {
				t.Errorf("%s: %d %q after %d reads", name, w.Code, w.Body, reads)
			}
			checks, err := db.Checks(ctx, store.CheckFilter{SourceID: src.ID})
			must(t, err)
			var stored []string
			for _, check := range checks {
				alerts, err := db.Alerts(ctx, 10, check.ID)
				must(t, err)
				for range alerts {
					stored = append(stored, check.ExternalKey)
				}
			}
			if !slices.Equal(stored, c.stored) {
				t.Errorf("%s: stored %q", name, stored)
			}
		}
	})
}

func TestMappedHTTPBatch(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(db, clk)
		src, link, err := s.Create(ctx, domain.System, "webhook", "incoming", nil)
		must(t, err)
		_, err = s.Update(ctx, domain.System, src.ID, nil, json.RawMessage(`{"arrayPath":"items","key":"id","state":"result","ok":["passed"],"firing":["failed"]}`), nil)
		must(t, err)
		for i, status := range []string{"invalid", "passed", "passed"} {
			body := `{"items":[{"id":1,"result":"failed","time":"2026-12-20T12:00:00Z"},{"id":1,"result":"failed","time":"2026-12-20T12:00:00Z"},{"time":"2026-12-20T12:00:00Z", "id":2,"result":"` + status + `","note":"<b>"}]}`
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
			if len(alerts) != 2 || alerts[0].Payload != `{"time":"2026-12-20T12:00:00Z", "id":2,"result":"passed","note":"<b>"}` || w.Code != 202 {
				t.Fatal(w.Code, alerts)
			}
			clk.Advance(time.Minute)
		}
	})
}

// Whoever changes several checks at once on Postgres has to lock them in the same order.
// Here an incident holds the first while a batch lists them backwards.
func TestBatchDoesNotDeadlockWithIncidents(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(db, clk)
		src, _, err := s.Create(ctx, domain.System, "alertmanager", "am", nil)
		must(t, err)
		record := func(at time.Time, keys ...string) error {
			var signals []domain.Signal
			for _, k := range keys {
				signals = append(signals, domain.Signal{ExternalKey: k, State: domain.CheckFiring, OccurredAt: at})
			}
			return s.Record(ctx, src.ID, "", signals)
		}
		must(t, record(storetest.Start, "a", "b"))
		a, err := db.CheckByKey(ctx, src.ID, "a")
		must(t, err)
		b, err := db.CheckByKey(ctx, src.ID, "b")
		must(t, err)
		done := make(chan error, 1)
		must(t, db.Tx(ctx, func(ctx context.Context) error {
			if err := db.MarkCheckUnknown(ctx, a.ID, clk.Now()); err != nil {
				return err
			}
			go func() { done <- record(storetest.Start, "b", "a") }()
			time.Sleep(300 * time.Millisecond)
			return db.MarkCheckUnknown(ctx, b.ID, clk.Now())
		}))
		must(t, <-done)
		for _, c := range []domain.Check{a, b} {
			got, err := db.Check(ctx, c.ID)
			must(t, err)
			if got.State != domain.CheckFiring {
				t.Fatal("the repeat came after someone cleared the check", got)
			}
		}
	})
}

// Two replicas never agree on the time to the second. What arrives last still counts
// when the source gave no time of its own.
func TestUntimedRecoveryThroughASlowerClock(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		src, _, err := service(db, clk).Create(ctx, domain.System, "webhook", "watch", nil)
		must(t, err)
		for i, step := range []struct {
			state domain.CheckState
			ahead time.Duration
			at    time.Time
		}{
			{domain.CheckFiring, 3 * time.Second, time.Time{}},
			{domain.CheckOK, time.Second, time.Time{}},
			{domain.CheckFiring, 5 * time.Second, storetest.Start.Add(time.Minute)}, // a source whose clock is fast
			{domain.CheckOK, 4 * time.Second, storetest.Start.Add(time.Minute + time.Second)},
		} {
			replica := clock.NewFake(storetest.Start.Add(step.ahead))
			must(t, service(db, replica).Record(ctx, src.ID, "", []domain.Signal{{ExternalKey: "a", State: step.state, OccurredAt: step.at}}))
			c, err := db.CheckByKey(ctx, src.ID, "a")
			must(t, err)
			if c.State != step.state {
				t.Fatalf("step %d: %+v", i, c)
			}
		}
	})
}

func TestChecksFollowTheirSource(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(db, clk)
		src, _, err := s.Create(ctx, domain.System, "webhook", "watch", nil)
		must(t, err)
		comp := domain.Component{Name: "Photos", Slug: "photos"}
		must(t, db.PutComponent(ctx, &comp))
		must(t, db.ReplaceCheckRules(ctx, []domain.CheckRule{{MatchLabels: map[string]string{"host": "atlas"}, ComponentID: &comp.ID}}))
		send := func(state domain.CheckState, name string, labels map[string]string) domain.Check {
			t.Helper()
			clk.Advance(time.Minute)
			must(t, s.Record(ctx, src.ID, "", []domain.Signal{{ExternalKey: "17", Name: name, Labels: labels, State: state}}))
			c, err := db.CheckByKey(ctx, src.ID, "17")
			must(t, err)
			return c
		}
		send(domain.CheckFiring, "Old NAS", map[string]string{"host": "atlas"})
		if c := send(domain.CheckOK, "Photos database", nil); c.Name != "Photos database" {
			t.Error("people are paged about a name that's gone from the source:", c.Name)
		}
		// A message without labels says nothing about them.
		must(t, s.ApplyRules(ctx))
		c := send(domain.CheckOK, "", nil)
		if c.ComponentID == nil || c.Name != "Photos database" {
			t.Error("a short message unmapped or renamed the check:", c)
		}
		if c := send(domain.CheckOK, "", map[string]string{}); len(c.Labels) != 0 {
			t.Error(c.Labels)
		}
		c.Name, c.Configured = "Photos DB", true
		must(t, db.ConfigureCheck(ctx, &c))
		if c := send(domain.CheckFiring, "Photos database", nil); c.Name != "Photos DB" {
			t.Error("overwrote a name someone chose:", c.Name)
		}
	})
}

// Alertmanager repeats every alert of a group whenever one of them changes.
func TestRepeatsAreQuiet(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(db, clk)
		src, _, err := s.Create(ctx, domain.System, "alertmanager", "am", nil)
		must(t, err)
		sig := domain.Signal{ExternalKey: "a", State: domain.CheckFiring, OccurredAt: storetest.Start, Labels: map[string]string{"job": "node"}, Impact: domain.ImpactDegraded}
		must(t, s.Record(ctx, src.ID, "", []domain.Signal{sig}))
		before, err := db.LastEventSeq(ctx)
		must(t, err)
		for range 3 {
			must(t, s.Record(ctx, src.ID, "", []domain.Signal{sig}))
		}
		seq, err := db.LastEventSeq(ctx)
		must(t, err)
		if seq != before {
			t.Fatalf("%d events for repeats", seq-before)
		}
		sig.Impact = ""
		must(t, s.Record(ctx, src.ID, "", []domain.Signal{sig}))
		if seq, err = db.LastEventSeq(ctx); err != nil || seq != before+1 {
			t.Fatal("a worse impact must be announced", seq, err)
		}
	})
}

// Uptime Kuma sends when it looked, and Alertmanager since when something is down. A look can be from
// before somebody did something about it, and its message from after that.
func TestWhenASourceLooked(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(db, clk)
		src, _, err := s.Create(ctx, domain.System, "kuma", "kuma", nil)
		must(t, err)
		says := func(at, want time.Time) {
			t.Helper()
			must(t, s.Record(ctx, src.ID, "", []domain.Signal{{ExternalKey: "1", State: domain.CheckFiring, OccurredAt: at}}))
			c, err := db.CheckByKey(ctx, src.ID, "1")
			must(t, err)
			if !c.LastSeenAt.Equal(want) {
				t.Errorf("at %s it was last seen at %s, want %s", clk.Now(), c.LastSeenAt, want)
			}
		}
		down := clk.Now()
		says(down, down)
		now := clk.Advance(time.Minute)
		says(down, now) // down since then, and still down
		clk.Advance(time.Minute)
		late := now.Add(30 * time.Second)
		says(late, late)
		now = clk.Advance(time.Minute)
		says(time.Time{}, now)
		says(now.Add(-time.Second), now) // what's known already stays
		says(now.Add(time.Hour), now)    // its clock is ahead of ours
	})
}

func TestRefusedAndFailedAlertsAreLogged(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(db, clk)
		var logs bytes.Buffer
		s.Log = slog.New(slog.NewJSONHandler(&logs, nil))
		src, link, err := s.Create(ctx, domain.System, "webhook", "watch", nil)
		must(t, err)
		comp := domain.Component{Name: "Photos", Slug: "photos"}
		must(t, db.PutComponent(ctx, &comp))
		must(t, db.ReplaceCheckRules(ctx, []domain.CheckRule{{ComponentID: &comp.ID}}))
		s.Projector = &projector{err: errors.New("projection failed")}
		for body, want := range map[string]string{`{"key":"private job","status":"odd"}`: "status:", `{"key":"private job","status":"down"}`: "projection failed"} {
			logs.Reset()
			s.Handler().ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", link, strings.NewReader(body)))
			if got := logs.String(); !strings.Contains(got, want) || !strings.Contains(got, src.ID) || strings.Contains(got, "private job") || strings.Contains(got, "fli_") {
				t.Errorf("want %q in %s", want, got)
			}
		}
	})
}

func TestGroupedAlertFiresAgainWithOriginalStart(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s := service(db, clk)
		ctx := t.Context()
		for _, kind := range []domain.SourceKind{"alertmanager", "grafana"} {
			src, link, err := s.Create(ctx, domain.System, kind, string(kind), nil)
			must(t, err)
			const firing = `{"alerts":[{"status":"firing","fingerprint":"disk","startsAt":"2026-12-20T12:00:00Z"}]}`
			const resolved = `{"alerts":[{"status":"resolved","fingerprint":"disk","startsAt":"2026-12-20T12:00:00Z","endsAt":"2026-12-20T12:02:00Z"}]}`
			for n, body := range []string{firing, resolved, firing} {
				want := domain.CheckFiring
				if n == 1 {
					want = domain.CheckOK
				}
				at := clk.Now()
				for range 2 {
					w := httptest.NewRecorder()
					s.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodPost, link, strings.NewReader(body)))
					if w.Code != http.StatusAccepted {
						t.Fatal(kind, w.Code, w.Body)
					}
					c, err := db.CheckByKey(ctx, src.ID, "disk")
					must(t, err)
					alerts, err := db.Alerts(ctx, 10, c.ID)
					must(t, err)
					if c.State != want || !c.StateSince.Equal(at) || len(alerts) != n+1 || !strings.Contains(c.Summary, "2026-12-20T12:00:00Z") {
						t.Fatal(kind, n, c, alerts)
					}
					clk.Advance(time.Minute)
				}
			}
		}
	})
}

func TestFirstSourceMessage(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(db, clk)
		for name, sig := range map[string]domain.Signal{
			"test":  {Heartbeat: true},
			"alert": {ExternalKey: "web", State: domain.CheckFiring},
		} {
			src, _, err := s.Create(ctx, domain.System, "kuma", name, nil)
			must(t, err)
			before, err := db.LastEventSeq(ctx)
			must(t, err)
			if err := s.Record(ctx, src.ID, "", []domain.Signal{{}}); err == nil {
				t.Fatal("accepted an invalid signal")
			}
			saved, err := db.Source(ctx, src.ID)
			must(t, err)
			seq, err := db.LastEventSeq(ctx)
			must(t, err)
			if saved.LastSeenAt != nil || seq != before {
				t.Fatal("a failed first message left a trace")
			}
			for range 2 {
				clk.Advance(time.Minute)
				must(t, service(db, clk).Record(ctx, src.ID, "", []domain.Signal{sig}))
			}
			events, err := db.EventsAfter(ctx, before, 10)
			must(t, err)
			changes := 0
			for _, e := range events {
				if e.Type == core.EventSettingsChanged && e.ObjectID == src.ID {
					changes++
				}
			}
			if changes != 1 {
				t.Errorf("%s: got %d first messages, want 1", name, changes)
			}
		}
	})
}

// A request can carry thousands of alerts. If each kept a copy of all of them, one
// request would fill the disk.
func TestAlertsKeepOnlyTheirOwnPayload(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(db, clk)
		const count = 200
		pad := strings.Repeat("x", 300)
		list := func(format string) string {
			entries := make([]string, count)
			for i := range entries {
				entries[i] = fmt.Sprintf(format, i, pad)
			}
			return strings.Join(entries, ",")
		}
		for _, tc := range []struct {
			kind         domain.SourceKind
			config, body string
		}{
			{"alertmanager", `{}`, `{"alerts":[` + list(`{"fingerprint":"id-%d-","status":"firing","annotations":{"summary":"%s"}}`) + `]}`},
			{"webhook", `{"arrayPath":"events"}`, `{"events":[` + list(`{"key":"id-%d-","status":"down","summary":"%s"}`) + `]}`},
		} {
			src, link, err := s.Create(ctx, domain.System, tc.kind, string(tc.kind), json.RawMessage(tc.config))
			must(t, err)
			w := httptest.NewRecorder()
			s.Handler().ServeHTTP(w, httptest.NewRequest("POST", link, strings.NewReader(tc.body)))
			if w.Code != http.StatusAccepted {
				t.Fatal(w.Code, w.Body)
			}
			checks, err := db.Checks(ctx, store.CheckFilter{SourceID: src.ID})
			must(t, err)
			stored := 0
			for _, c := range checks {
				alerts, err := db.Alerts(ctx, 2, c.ID)
				must(t, err)
				if len(alerts) != 1 || !strings.Contains(alerts[0].Payload, c.ExternalKey) {
					t.Errorf("%s: what was said about %s is gone", tc.kind, c.ExternalKey)
					break
				}
				stored += len(alerts[0].Payload)
			}
			if len(checks) != count || stored > 2*len(tc.body) {
				t.Errorf("%s: a request of %d bytes stored %d for %d checks", tc.kind, len(tc.body), stored, len(checks))
			}
		}
	})
}

// A source from another version of Firstline refuses its messages in words, and can still be
// renamed and switched off. The others don't notice.
func TestSourceOfAnUnknownKind(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(db, clk)
		old := domain.Source{Kind: "gone", Name: "Old uptime", Config: json.RawMessage(`{"region":"eu"}`), Enabled: true}
		must(t, db.CreateSource(ctx, &old, id.Hash("old-token")))
		_, link, err := s.Create(ctx, domain.System, "webhook", "watch", nil)
		must(t, err)
		send := func(path string) (int, string) {
			w := httptest.NewRecorder()
			s.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"key":"a","status":"down"}`)))
			return w.Code, w.Body.String()
		}
		if code, said := send("/ingest/old-token"); code != http.StatusBadRequest || !strings.Contains(said, `no alert source called "gone"`) {
			t.Error(code, said)
		}
		if code, said := send(strings.TrimPrefix(link, "https://fl.example")); code != http.StatusAccepted {
			t.Error(code, said)
		}
		got, err := s.Update(ctx, domain.System, old.ID, new("Retired uptime"), nil, new(false))
		must(t, err)
		if got.Name != "Retired uptime" || got.Enabled || string(got.Config) != `{"region":"eu"}` {
			t.Errorf("%+v", got)
		}
		if _, err := s.Update(ctx, domain.System, old.ID, new("x"), json.RawMessage("{}"), nil); err == nil || !strings.Contains(err.Error(), `no alert source called "gone"`) {
			t.Error(err)
		}
	})
}
