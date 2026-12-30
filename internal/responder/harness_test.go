package responder

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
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
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/policy"
	"github.com/zackpollard/firstline/internal/responder/engines"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/tools"
)

var _ api.ResponderAdmin = (*Service)(nil)

// harness is a responder over a real database, with everything around it faked.
type harness struct {
	t        *testing.T
	ctx      context.Context
	lose     context.CancelFunc // stop leading
	store    *store.Store
	clock    *clock.Fake
	settings *fakeSettings
	pager    *fakePager
	engine   *fakeEngine
	events   *fakePublisher
	service  *Service

	source domain.Source
	photos domain.Component
	user   domain.User
}

// each runs a test on SQLite, and on Postgres when there is one. It opens the
// databases itself, rather than through storetest.Each, because the fake pager
// writes pages with SQL of its own.
func each(t *testing.T, fn func(t *testing.T, h *harness)) {
	t.Run("sqlite", func(t *testing.T) {
		t.Parallel()
		fn(t, newSQLite(t))
	})
	t.Run("postgres", func(t *testing.T) {
		t.Parallel()
		url := storetest.Postgres(t)
		fn(t, newHarness(t, url, "pgx", url))
	})
}

func newSQLite(t *testing.T) *harness {
	path := storetest.SQLite(t)
	return newHarness(t, "sqlite://"+path, "sqlite", "file:"+path+"?_pragma=busy_timeout(10000)")
}

func newHarness(t *testing.T, url, driver, dsn string) *harness {
	clk := clock.NewFake(storetest.Start)
	s, err := store.Open(context.Background(), url, clk)
	must(t, err)
	t.Cleanup(func() { s.Close() })
	must(t, s.Migrate(context.Background()))
	raw, err := sql.Open(driver, dsn)
	must(t, err)
	t.Cleanup(func() { raw.Close() })

	set := domain.DefaultSettings()
	set.Responder.Enabled, set.Responder.Mode = true, domain.ModeAssist
	h := &harness{
		t: t, store: s, clock: clk, settings: &fakeSettings{s: set},
		pager:  &fakePager{t: t, store: s, db: raw, clock: clk},
		engine: &fakeEngine{status: core.EngineStatus{Name: "claude-code", Title: "Claude Code", Installed: true, SignedIn: true}},
	}
	h.restart()
	t.Cleanup(func() { h.lose(); h.service.Wait() })

	h.user = domain.User{Email: "grace@example.com", Name: "Grace Field", Role: domain.RoleResponder}
	must(t, s.PutUser(h.ctx, &h.user))
	h.source = domain.Source{Kind: "kuma", Name: "kuma", Enabled: true}
	must(t, s.CreateSource(h.ctx, &h.source, "hash"))
	h.photos = h.component("photos", "Photos", true)
	return h
}

// restart is a new process, or a new leader, over the same database.
func (h *harness) restart() {
	if h.lose != nil {
		h.lose()
		h.service.Wait()
	}
	h.ctx, h.lose = context.WithCancel(context.Background())
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	h.events = &fakePublisher{Publisher: bus.New(h.store, log)}
	var registry integration.Registry[engines.Engine]
	registry.Register(fakeInfo("claude-code", "Claude Code"), h.engine)
	incidents := &fakeIncidents{store: h.store}
	h.service = New(Deps{
		Store: h.store, Publisher: h.events, Incidents: incidents, Pager: h.pager,
		Tools: tools.New(tools.Deps{
			Store: h.store, Publisher: h.events, Policy: policy.New(policy.Deps{Store: h.store, Clock: h.clock, Log: log}),
			Incidents: incidents, Pager: h.pager, Settings: h.settings, Clock: h.clock, Log: log,
		}),
		Settings: h.settings, Clock: h.clock, Log: log, Engines: &registry, MCPURL: "http://127.0.0.1/mcp", Host: "host-a",
	})
}

func (h *harness) tick() time.Time {
	h.t.Helper()
	next, err := h.service.Tick(h.ctx)
	must(h.t, err)
	return next
}

// settled ticks and waits for the turns it started to end.
func (h *harness) settled() {
	h.t.Helper()
	h.tick()
	h.service.Wait()
}

func (h *harness) component(slug, name string, public bool, needs ...string) domain.Component {
	c := domain.Component{Slug: slug, Name: name, Public: public, DependsOn: needs}
	must(h.t, h.store.PutComponent(h.ctx, &c))
	return c
}

func (h *harness) check(name string) domain.Check {
	c := domain.Check{SourceID: h.source.ID, ExternalKey: name, Name: name, ComponentID: &h.photos.ID, State: domain.CheckFiring, Summary: "HTTP 502"}
	must(h.t, h.store.CreateCheck(h.ctx, &c))
	return c
}

// incident opens an automatic incident, with a check of its own.
func (h *harness) incident(change ...func(*domain.Incident)) domain.Incident {
	inc := domain.Incident{
		Title: "Photos is down", Status: domain.IncidentTriggered, Severity: domain.SeverityMajor, Automatic: true, Public: true,
		Components: []domain.IncidentComponent{{ComponentID: h.photos.ID, Impact: domain.ImpactOutage, AddedAt: h.clock.Now()}},
	}
	for _, c := range change {
		c(&inc)
	}
	must(h.t, h.store.CreateIncident(h.ctx, &inc))
	h.join(inc, h.check(fmt.Sprintf("web %d", inc.Number)))
	return inc
}

func (h *harness) join(inc domain.Incident, c domain.Check) {
	c.State, c.StateSince = domain.CheckFiring, h.clock.Now()
	must(h.t, h.store.ObserveCheck(h.ctx, &c))
	must(h.t, h.store.JoinIncidentCheck(h.ctx, inc.ID, c.ID))
}

func (h *harness) clear(inc domain.Incident, c domain.Check) {
	c.State, c.StateSince = domain.CheckOK, h.clock.Now()
	must(h.t, h.store.ObserveCheck(h.ctx, &c))
	must(h.t, h.store.ClearIncidentCheck(h.ctx, inc.ID, c.ID))
}

// change edits an incident the way the incident service would.
func (h *harness) change(incidentID string, edit func(*domain.Incident)) {
	h.t.Helper()
	inc, err := h.store.Incident(h.ctx, incidentID)
	must(h.t, err)
	edit(&inc)
	must(h.t, h.store.UpdateIncident(h.ctx, &inc))
}

func (h *harness) resolve(incidentID string) {
	now := h.clock.Now()
	h.change(incidentID, func(i *domain.Incident) { i.Status, i.ResolvedAt = domain.IncidentResolved, &now })
}

func (h *harness) reopen(incidentID string) {
	now := h.clock.Now()
	h.change(incidentID, func(i *domain.Incident) {
		i.Status, i.ResolvedAt, i.ActiveSince = domain.IncidentInvestigating, nil, now
	})
	must(h.t, h.store.AppendTimeline(h.ctx, &domain.TimelineEntry{IncidentID: incidentID, Kind: domain.TimelineReopened, Actor: domain.System, Title: "Incident reopened"}))
}

func (h *harness) own(incidentID string, kind domain.OwnerKind, owner string) {
	h.change(incidentID, func(i *domain.Incident) { i.OwnerKind, i.OwnerID = kind, owner })
}

func (h *harness) runs(incidentID string) []domain.Run {
	runs, err := h.store.Runs(h.ctx, incidentID)
	must(h.t, err)
	return runs
}

// run returns an incident's only run.
func (h *harness) run(incidentID string) domain.Run {
	h.t.Helper()
	runs := h.runs(incidentID)
	if len(runs) != 1 {
		h.t.Fatalf("got %d runs, want 1", len(runs))
	}
	return runs[0]
}

func (h *harness) wantStatus(incidentID string, want domain.RunStatus) domain.Run {
	h.t.Helper()
	run := h.run(incidentID)
	if run.Status != want {
		h.t.Fatalf("run is %s (%s), want %s", run.Status, run.Error, want)
	}
	return run
}

func (h *harness) messages(incidentID string, kinds ...domain.MessageKind) []domain.Message {
	all, err := h.store.Messages(h.ctx, incidentID, 0, 1000)
	must(h.t, err)
	var out []domain.Message
	for _, m := range all {
		for _, k := range kinds {
			if m.Kind == k {
				out = append(out, m)
			}
		}
	}
	return out
}

func (h *harness) say(incidentID, body string) {
	must(h.t, h.service.Send(h.ctx, domain.Message{IncidentID: incidentID, Kind: domain.MessageHuman, AuthorID: h.user.ID, Body: body}))
}

func (h *harness) titles(incidentID string) string {
	entries, err := h.store.Timeline(h.ctx, incidentID, 0, 1000)
	must(h.t, err)
	var out []string
	for _, e := range entries {
		out = append(out, e.Title+": "+e.Body)
	}
	return strings.Join(out, "\n")
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func wantContains(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(text, w) {
			t.Errorf("missing %q in:\n%s", w, text)
		}
	}
}

// Fakes -----------------------------------------------------------------------

type fakeSettings struct {
	mu sync.Mutex
	s  domain.Settings
}

func (f *fakeSettings) Settings(context.Context) (domain.Settings, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.s, nil
}

func (f *fakeSettings) set(change func(*domain.Settings)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(&f.s)
}

// fakePublisher lets a test act at the moment an event is published.
type fakePublisher struct {
	core.Publisher
	on func(ctx context.Context, eventType string)
}

func (f *fakePublisher) Publish(ctx context.Context, eventType, incidentID, objectID string, data any) error {
	if f.on != nil {
		f.on(ctx, eventType)
	}
	return f.Publisher.Publish(ctx, eventType, incidentID, objectID, data)
}

// fakeIncidents only writes notes, holding the incident as the real one does. The
// responder must not use anything else.
type fakeIncidents struct {
	core.Incidents
	store *store.Store
}

func (f *fakeIncidents) Note(ctx context.Context, by domain.Actor, incidentID string, n core.TimelineNote) (*domain.TimelineEntry, error) {
	data, err := json.Marshal(n.Data)
	if err != nil {
		return nil, err
	}
	e := &domain.TimelineEntry{IncidentID: incidentID, Kind: n.Kind, Actor: by, Title: n.Title, Body: n.Body, Data: data}
	return e, f.store.Tx(ctx, func(ctx context.Context) error {
		if _, err := f.store.IncidentForChange(ctx, incidentID); err != nil {
			return err
		}
		return f.store.AppendTimeline(ctx, e)
	})
}

// fakePager keeps one live page per incident, as the real one does. It writes after
// the transaction commits, so a page requested in one that fails leaves nothing.
type fakePager struct {
	core.Pager
	t     *testing.T
	store *store.Store
	db    *sql.DB
	clock clock.Clock

	mu      sync.Mutex
	fail    error
	failFor string // fail for this incident only
	tried   int
	pages   []core.PageRequest
	onNow   []core.OnCallNow
}

func (f *fakePager) Page(ctx context.Context, _ domain.Actor, req core.PageRequest) (*domain.Page, error) {
	f.mu.Lock()
	f.tried++
	fail := f.fail
	if f.failFor != "" && f.failFor != req.IncidentID {
		fail = nil
	}
	f.mu.Unlock()
	if fail != nil {
		return nil, fail
	}
	f.store.AfterCommit(ctx, func() { f.save(req) })
	return &domain.Page{IncidentID: req.IncidentID}, nil
}

func (f *fakePager) failing(err error, incidentID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail, f.failFor = err, incidentID
}

func (f *fakePager) attempts() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tried
}

func (f *fakePager) save(req core.PageRequest) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pages = append(f.pages, req)
	now := f.clock.Now()
	reasons, err := json.Marshal([]domain.PageReason{{Kind: req.Kind, Text: req.Text, At: now}})
	if err != nil {
		f.t.Error(err)
	}
	_, err = f.db.Exec(fmt.Sprintf(`INSERT INTO pages (id, incident_id, urgency, status, title, reasons, created_at, updated_at)
		VALUES ('%s', '%s', 'normal', 'acked', 'x', '%s', %d, %d)`, id.New("pag"), req.IncidentID, strings.ReplaceAll(string(reasons), "'", "''"), now.UnixMilli(), now.UnixMilli()))
	if err != nil {
		f.t.Error(err)
	}
}

// insertToolCall writes a call as the tools package would. It lives here because this
// fake holds the only connection that can write what the store doesn't offer.
func (f *fakePager) insertToolCall(run domain.Run, tool string, class domain.ToolClass, status domain.ToolCallStatus) {
	_, err := f.db.Exec(fmt.Sprintf(`INSERT INTO tool_calls (id, incident_id, run_id, actor_kind, tool, class, args, decision, status, output, requested_at)
		VALUES ('%s', '%s', '%s', 'agent', '%s', '%s', '{"container":"web"}', 'allow', '%s', 'it worked', %d)`, id.New("tcl"), run.IncidentID, run.ID, tool, class, status, f.clock.Now().UnixMilli()))
	if err != nil {
		f.t.Error(err)
	}
}

func (f *fakePager) sent(kind domain.PageReasonKind) []core.PageRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []core.PageRequest
	for _, p := range f.pages {
		if p.Kind == kind {
			out = append(out, p)
		}
	}
	return out
}

func (f *fakePager) Now(context.Context) ([]core.OnCallNow, error) { return f.onNow, nil }

// fakeEngine takes in everything it's given and ends its turn, unless a test says
// what it should do.
type fakeEngine struct {
	mu       sync.Mutex
	status   core.EngineStatus
	onStatus func()
	play     func(ctx context.Context, s engines.Session, inbox <-chan domain.Message, sink engines.Sink) (engines.TurnResult, error)
	sessions []engines.Session
	heard    []domain.Message
	install  func(ctx context.Context) error
}

func fakeInfo(kind, name string) integration.Info {
	return integration.Info{Kind: kind, Name: name, Description: "A test engine.", Docs: "docs/design.md", Capabilities: []integration.Capability{{Name: "install"}}}
}

func (f *fakeEngine) Status(context.Context) core.EngineStatus {
	if f.onStatus != nil {
		f.onStatus()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status
}

func (f *fakeEngine) Install(ctx context.Context) error { return f.install(ctx) }

func (f *fakeEngine) Turn(ctx context.Context, s engines.Session, inbox <-chan domain.Message, sink engines.Sink) (engines.TurnResult, error) {
	f.mu.Lock()
	f.sessions = append(f.sessions, s)
	play := f.play
	f.mu.Unlock()
	if play != nil {
		return play(ctx, s, inbox, sink)
	}
	return f.take(s, inbox), nil
}

func (f *fakeEngine) set(play func(ctx context.Context, s engines.Session, inbox <-chan domain.Message, sink engines.Sink) (engines.TurnResult, error)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.play = play
}

// take consumes what's in the inbox now.
func (f *fakeEngine) take(s engines.Session, inbox <-chan domain.Message) engines.TurnResult {
	res := engines.TurnResult{SessionID: s.SessionID}
	for {
		select {
		case m := <-inbox:
			f.mu.Lock()
			f.heard = append(f.heard, m)
			f.mu.Unlock()
			res.Consumed = append(res.Consumed, m.ID)
		default:
			return res
		}
	}
}

// said returns the text of everything heard since the last call.
func (f *fakeEngine) said() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, m := range f.heard {
		out = append(out, m.Body)
	}
	f.heard = nil
	return out
}

func (f *fakeEngine) turns() []engines.Session {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]engines.Session(nil), f.sessions...)
}

// failing makes every turn fail after taking its messages.
func (f *fakeEngine) failing(err error) {
	f.set(func(_ context.Context, s engines.Session, inbox <-chan domain.Message, _ engines.Sink) (engines.TurnResult, error) {
		return f.take(s, inbox), err
	})
}

// blocking makes turns last until they're stopped or released. Each reports on
// started, and takes in what arrives meanwhile.
func (f *fakeEngine) blocking() (started chan engines.Session, release chan struct{}) {
	started, release = make(chan engines.Session, 16), make(chan struct{})
	f.set(func(ctx context.Context, s engines.Session, inbox <-chan domain.Message, _ engines.Sink) (engines.TurnResult, error) {
		res := f.take(s, inbox)
		started <- s
		for {
			select {
			case <-ctx.Done():
				return res, ctx.Err()
			case m := <-inbox:
				f.mu.Lock()
				f.heard = append(f.heard, m)
				f.mu.Unlock()
				res.Consumed = append(res.Consumed, m.ID)
			case <-release:
				return res, nil
			}
		}
	})
	return started, release
}

// within waits for something another goroutine does.
func within(t *testing.T, what string, done func() bool) {
	t.Helper()
	for range 1000 {
		if done() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

var errBoom = errors.New("boom")
