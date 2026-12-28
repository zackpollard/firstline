package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/bus"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/policy"
	_ "github.com/zackpollard/firstline/internal/providers"
	"github.com/zackpollard/firstline/internal/repository"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

var bg = context.Background()

// env is the service with the real policy engine and store, and everything else faked.
type env struct {
	*Service
	t         *testing.T
	s         *store.Store
	clk       *clock.Fake
	exec      storetest.Exec
	incidents *fakeIncidents
	pager     *fakePager
	talk      *fakeConversation
	runners   *fakeRunners
	external  *fakeExternal
	repos     *fakeRepositories
	settings  *fakeSettings

	incident   *domain.Incident
	run        *domain.Run
	web1, web2 *domain.Runner
	user       *domain.User
}

func target(prop string) json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"` + prop + `":{"type":"string","minLength":1},"tail":{"type":"integer"}},"required":["` + prop + `"]}`)
}

func runnerTools(script domain.ToolClass) []domain.ToolSpec {
	return []domain.ToolSpec{
		{Name: "docker_logs", Description: "Read logs", Class: domain.ClassRead, Schema: target("container"), TargetArg: "container"},
		{Name: "read_file", Description: "Read a file", Class: domain.ClassRead, Schema: target("path"), TargetArg: "path"},
		{Name: "list_dir", Description: "List a directory", Class: domain.ClassRead, Schema: target("path"), TargetArg: "path"},
		{Name: "systemd_restart", Description: "Restart a unit", Class: domain.ClassOperate, Schema: target("unit"), TargetArg: "unit"},
		{Name: "docker_restart", Description: "Restart a container", Class: domain.ClassOperate, Schema: target("container"), TargetArg: "container"},
		{Name: "docker_stop", Description: "Stop a container", Class: domain.ClassWrite, Schema: target("container"), TargetArg: "container"},
		{Name: "shell", Description: "Run a command", Class: domain.ClassDangerous, Schema: target("command")},
		{Name: "script_tidy", Description: "A script", Class: script},
	}
}

func each(t *testing.T, fn func(t *testing.T, e *env)) {
	t.Helper()
	storetest.EachExec(t, func(t *testing.T, s *store.Store, clk *clock.Fake, exec storetest.Exec) {
		e := &env{t: t, s: s, clk: clk, exec: exec,
			incidents: &fakeIncidents{s: s}, pager: &fakePager{}, talk: &fakeConversation{s: s},
			runners: &fakeRunners{}, external: &fakeExternal{}, repos: &fakeRepositories{Repositories: repository.New(s, nil, clk, t.TempDir())}, settings: &fakeSettings{mode: domain.ModeAssist}}
		e.Service = e.fresh()
		must(t, policy.New(policy.Deps{Store: s, Clock: clk, Log: slog.New(slog.DiscardHandler)}).EnsureDefaults(bg))
		must(t, s.TouchReplica(bg, "rep_1", "test"))
		e.web1, e.web2 = e.addRunner("web-1", domain.ClassRead), e.addRunner("web-2", domain.ClassOperate)
		e.user = &domain.User{Email: "ada@example.com", Name: "Ada", Role: domain.RoleResponder}
		must(t, s.PutUser(bg, e.user))
		e.incident = e.addIncident("Photos is down")
		e.startRun()
		fn(t, e)
	})
}

// fresh is the service as a new process would have it, over the same database.
func (e *env) fresh() *Service {
	log := slog.New(slog.DiscardHandler)
	return New(Deps{
		Store: e.s, Publisher: bus.New(e.s, log), Policy: policy.New(policy.Deps{Store: e.s, Clock: e.clk, Log: log}), Runners: e.runners, External: e.external,
		Repositories: e.repos, Incidents: e.incidents, Pager: e.pager, Conversation: e.talk, Settings: e.settings, Clock: e.clk, Log: log,
	})
}

func (e *env) addRunner(name string, script domain.ToolClass) *domain.Runner {
	e.t.Helper()
	r := &domain.Runner{Name: name, PublicKey: "k", Tools: runnerTools(script)}
	must(e.t, e.s.CreateRunner(bg, r))
	e.exec(`UPDATE runners SET replica_id = 'rep_1', last_seen_at = ? WHERE id = ?`, e.clk.Now().UnixMilli(), r.ID)
	return r
}

// connect adds a tool server's row, as saving its settings would.
func (e *env) connect(slug string) *domain.MCPServer {
	e.t.Helper()
	m := &domain.MCPServer{Slug: slug, Name: slug, URL: "https://example.com", Class: domain.ClassWrite, Enabled: true}
	must(e.t, e.s.PutMCPServer(bg, m))
	return m
}

// repository connects one, or saves its new settings.
func (e *env) repository(v domain.Repository) domain.Repository {
	e.t.Helper()
	if v.ID == "" {
		v = domain.Repository{ID: id.New("repo"), Name: v.Name, URL: "https://git.example.invalid/" + v.Name, Branch: "main", CredentialEnc: "sealed", Hidden: []string{}}
	}
	must(e.t, e.s.PutRepository(bg, v))
	return v
}

func (e *env) addIncident(title string) *domain.Incident {
	e.t.Helper()
	i := &domain.Incident{Title: title, Status: domain.IncidentInvestigating, Severity: domain.SeverityMajor, Automatic: true}
	must(e.t, e.s.CreateIncident(bg, i))
	return i
}

func (e *env) addComponent(slug string, public bool) *domain.Component {
	e.t.Helper()
	c := &domain.Component{Slug: slug, Name: strings.ToUpper(slug[:1]) + slug[1:], Public: public}
	must(e.t, e.s.PutComponent(bg, c))
	return c
}

// affect adds a component to the incident, as the correlator would.
func (e *env) affect(c *domain.Component) {
	e.t.Helper()
	i := e.current()
	i.Components = append(i.Components, domain.IncidentComponent{ComponentID: c.ID, Impact: domain.ImpactOutage, AddedAt: e.clk.Now()})
	must(e.t, e.s.UpdateIncident(bg, &i))
}

func (e *env) current() domain.Incident {
	e.t.Helper()
	i, err := e.s.Incident(bg, e.incident.ID)
	must(e.t, err)
	return i
}

func (e *env) change(fn func(*domain.Incident)) {
	e.t.Helper()
	i := e.current()
	fn(&i)
	must(e.t, e.s.UpdateIncident(bg, &i))
}

func (e *env) resolve() {
	e.change(func(i *domain.Incident) { now := e.clk.Now(); i.Status, i.ResolvedAt = domain.IncidentResolved, &now })
}

func (e *env) takeOver() {
	e.change(func(i *domain.Incident) { i.OwnerKind, i.OwnerID = domain.OwnerUser, e.user.ID })
}

// startRun puts a run on the incident, with a turn in progress.
func (e *env) startRun() {
	e.t.Helper()
	e.run = &domain.Run{IncidentID: e.incident.ID, Engine: "claude-code", Model: "m", Mode: domain.ModeAssist, Status: domain.RunQueued}
	must(e.t, e.s.CreateRun(bg, e.run))
	must(e.t, e.s.ClaimRun(bg, *e.run, "token of "+e.run.ID))
	e.run.Status = domain.RunWorking
}

func (e *env) endRun(status domain.RunStatus) {
	e.exec(`UPDATE responder_runs SET status = ?, token_hash = NULL, ended_at = ? WHERE id = ?`, string(status), e.clk.Now().UnixMilli(), e.run.ID)
}

func (e *env) page(status domain.PageStatus) {
	now := e.clk.Now().UnixMilli()
	e.exec(`DELETE FROM pages`)
	e.exec(`INSERT INTO pages (id, incident_id, urgency, status, title, created_at, updated_at) VALUES (?, ?, 'normal', ?, 'x', ?, ?)`, "pag_1", e.incident.ID, string(status), now, now)
}

func (e *env) rules(rules ...domain.PolicyRule) {
	e.t.Helper()
	for i := range rules {
		rules[i].Enabled, rules[i].Name = true, "test"
	}
	must(e.t, e.s.ReplacePolicyRules(bg, rules))
}

func (e *env) agent() core.ToolCaller {
	return core.ToolCaller{Actor: domain.AgentActor(e.run.ID), IncidentID: e.incident.ID, RunID: e.run.ID, TokenHash: "token of " + e.run.ID}
}

func (e *env) token() core.ToolCaller {
	return core.ToolCaller{Actor: domain.Actor{Kind: domain.ActorToken, ID: "tok_1"}}
}

func (e *env) person() core.ToolCaller {
	return core.ToolCaller{Actor: domain.UserActor(e.user.ID), IncidentID: e.incident.ID}
}

// call invokes a tool and checks how it went.
func (e *env) call(caller core.ToolCaller, tool, args string, want domain.ToolCallStatus) core.ToolOutcome {
	e.t.Helper()
	out, err := e.Invoke(bg, caller, tool, json.RawMessage(args))
	if err != nil {
		e.t.Fatalf("%s: %v", tool, err)
	}
	if out.Status != want {
		e.t.Fatalf("%s is %s (%s), want %s", tool, out.Status, out.Output, want)
	}
	return out
}

// stillDown has the responder look once an action had its time, and record that it didn't help.
func (e *env) stillDown() {
	e.t.Helper()
	e.later(domain.SettleTime)
	e.call(e.agent(), "docker_logs", `{"runner":"web-1","container":"photos"}`, domain.CallSucceeded)
	e.call(e.agent(), "add_note", `{"title":"Still down","action_failed":true}`, domain.CallSucceeded)
}

func (e *env) refused(caller core.ToolCaller, tool, args, why string) {
	e.t.Helper()
	before := e.calls()
	_, err := e.Invoke(bg, caller, tool, json.RawMessage(args))
	var invalid *domain.InvalidError
	if !errors.As(err, &invalid) || !strings.Contains(err.Error(), why) {
		e.t.Errorf("%s %s: got %v, want %q", tool, args, err, why)
	}
	if len(e.calls()) != len(before) {
		e.t.Errorf("%s %s: a call that made no sense was recorded", tool, args)
	}
}

func (e *env) row(callID string) domain.ToolCall {
	e.t.Helper()
	c, err := e.s.ToolCall(bg, callID)
	must(e.t, err)
	return c
}

func (e *env) calls() []domain.ToolCall {
	e.t.Helper()
	list, err := e.s.RecentToolCalls(bg, e.clk.Now().Add(time.Hour), 500)
	must(e.t, err)
	return list
}

func (e *env) tick() time.Time {
	e.t.Helper()
	next, err := e.Tick(bg)
	must(e.t, err)
	return next
}

// settled waits for a call that runs in the background.
func (e *env) settled(callID string, want domain.ToolCallStatus) domain.ToolCall {
	e.t.Helper()
	for range 500 {
		if c := e.row(callID); c.Status == want {
			return c
		}
		time.Sleep(10 * time.Millisecond)
	}
	c := e.row(callID)
	e.t.Fatalf("the call is %s (%s), want %s", c.Status, c.Output, want)
	return c
}

func (e *env) decide(callID string, d core.ApprovalDecision) *domain.ToolCall {
	e.t.Helper()
	c, err := e.Decide(bg, e.user.ID, callID, d)
	must(e.t, err)
	return c
}

// timeline returns the titles of entries that point at a call.
func (e *env) timeline(callID string) []string {
	e.t.Helper()
	entries, err := e.s.Timeline(bg, e.incident.ID, 0, 100)
	must(e.t, err)
	var titles []string
	for _, entry := range entries {
		var data map[string]string
		must(e.t, json.Unmarshal(entry.Data, &data))
		if data["toolCallId"] == callID {
			titles = append(titles, entry.Title)
		}
	}
	return titles
}

func (e *env) wantTimeline(callID string, want ...string) {
	e.t.Helper()
	if got := e.timeline(callID); !slices.Equal(got, want) {
		e.t.Fatalf("timeline %q, want %q", got, want)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

const restart = `{"runner":"web-1","container":"photos","reason":"it hangs"}`

// Fakes -----------------------------------------------------------------------

// fakeIncidents changes the real rows, with none of the rules of the real service.
type fakeIncidents struct {
	core.Incidents
	s      *store.Store
	firing string // makes resolving a conflict
	bodies []string
	fail   error

	noteFail error
	noting   func()
}

func (f *fakeIncidents) edit(ctx context.Context, id string, fn func(*domain.Incident)) (*domain.Incident, error) {
	i, err := f.s.Incident(ctx, id)
	if err != nil {
		return nil, err
	}
	fn(&i)
	if err := f.s.UpdateIncident(ctx, &i); err != nil {
		return nil, err
	}
	return &i, f.fail
}

func (f *fakeIncidents) SetStatus(ctx context.Context, _ domain.Actor, id string, c core.StatusChange) (*domain.Incident, error) {
	if c.To == domain.IncidentResolved && f.firing != "" {
		return nil, fmt.Errorf("%w: still firing: %s", domain.ErrConflict, f.firing)
	}
	f.bodies = append(f.bodies, c.PublicBody)
	return f.edit(ctx, id, func(i *domain.Incident) { i.Status = c.To })
}

func (f *fakeIncidents) Edit(ctx context.Context, _ domain.Actor, id string, e core.IncidentEdit) (*domain.Incident, error) {
	return f.edit(ctx, id, func(i *domain.Incident) {
		if e.PublicTitle != nil {
			i.PublicTitle = *e.PublicTitle
		}
		if e.Severity != nil {
			i.Severity = *e.Severity
		}
		if e.HoldResolve != nil {
			i.HoldResolve = *e.HoldResolve
		}
		if e.Summary != nil {
			i.Summary = *e.Summary
		}
	})
}

func (f *fakeIncidents) SetComponentImpact(ctx context.Context, _ domain.Actor, id, componentID string, impact domain.Impact) (*domain.Incident, error) {
	return f.edit(ctx, id, func(i *domain.Incident) {
		var manual *domain.Impact
		if impact != domain.ImpactNone {
			manual = &impact
		}
		for k := range i.Components {
			if i.Components[k].ComponentID == componentID {
				i.Components[k].ManualImpact = manual
				return
			}
		}
		i.Components = append(i.Components, domain.IncidentComponent{ComponentID: componentID, Impact: domain.ImpactNone, ManualImpact: manual, AddedAt: i.OpenedAt})
	})
}

func (f *fakeIncidents) SetPostmortem(ctx context.Context, _ domain.Actor, id, body string, public bool) (*domain.Incident, error) {
	return f.edit(ctx, id, func(i *domain.Incident) { i.Postmortem, i.PostmortemPublic = body, public })
}

func (f *fakeIncidents) PostUpdate(ctx context.Context, by domain.Actor, id, body string) (*domain.Update, error) {
	u := &domain.Update{IncidentID: &id, Status: "investigating", Body: body, Actor: by}
	return u, f.s.InsertUpdate(ctx, u)
}

// Note holds the incident, as the real one does.
func (f *fakeIncidents) Note(ctx context.Context, by domain.Actor, id string, n core.TimelineNote) (*domain.TimelineEntry, error) {
	if f.noteFail != nil {
		return nil, f.noteFail
	}
	if f.noting != nil {
		f.noting()
	}
	raw, err := json.Marshal(n.Data)
	if err != nil {
		return nil, err
	}
	e := &domain.TimelineEntry{IncidentID: id, Kind: n.Kind, Actor: by, Title: n.Title, Body: n.Body, Data: raw}
	return e, f.s.Tx(ctx, func(ctx context.Context) error {
		if _, err := f.s.IncidentForChange(ctx, id); err != nil {
			return err
		}
		return f.s.AppendTimeline(ctx, e)
	})
}

type fakePager struct {
	core.Pager
	mu       sync.Mutex
	requests []core.PageRequest
	status   domain.PageStatus
	fail     error
}

func (f *fakePager) Page(_ context.Context, _ domain.Actor, r core.PageRequest) (*domain.Page, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, r)
	if !r.NotBefore.IsZero() {
		return nil, f.fail
	}
	return &domain.Page{Status: f.status}, f.fail
}

type fakeConversation struct {
	core.Conversation
	s    *store.Store
	fail error
}

func (f *fakeConversation) Send(ctx context.Context, m domain.Message) error {
	if f.fail != nil {
		return f.fail
	}
	return f.s.InsertMessage(ctx, &m)
}

func (e *env) messages() []domain.Message {
	e.t.Helper()
	list, err := e.s.Messages(bg, e.incident.ID, 0, 100)
	must(e.t, err)
	return list
}

type runnerCall struct{ runnerID, callID, tool, args string }

type fakeRunners struct {
	mu    sync.Mutex
	calls []runnerCall
	reply func(ctx context.Context, c runnerCall) (core.RunnerResult, error)
}

func (f *fakeRunners) Call(ctx context.Context, runnerID, callID, tool string, args json.RawMessage, _ time.Duration) (core.RunnerResult, error) {
	c := runnerCall{runnerID, callID, tool, string(args)}
	f.mu.Lock()
	f.calls = append(f.calls, c)
	reply := f.reply
	f.mu.Unlock()
	if reply == nil {
		return core.RunnerResult{Output: "ok"}, nil
	}
	return reply(ctx, c)
}

func (f *fakeRunners) seen() []runnerCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

type fakeExternal struct {
	specs   []domain.ToolSpec
	calls   []string
	out     core.RunnerResult
	down    error
	callErr error
	// connecting is something that happens before the server is ready for the call.
	connecting func()
}

func (f *fakeExternal) Tools(context.Context) ([]domain.ToolSpec, error) { return f.specs, f.down }

func (f *fakeExternal) Call(ctx context.Context, tool string, args json.RawMessage, _ string, ready func(context.Context) error) (core.RunnerResult, error) {
	if f.connecting != nil {
		f.connecting()
	}
	if err := ready(ctx); err != nil {
		return core.RunnerResult{NotSent: true}, err
	}
	f.calls = append(f.calls, tool+" "+string(args))
	return f.out, f.callErr
}

// fakeRepositories offers the real tools for what's connected, and only notes the calls.
type fakeRepositories struct {
	core.Repositories
	mu    sync.Mutex
	calls []string
	// edit is something that happens once a call has passed every check. The real tools take
	// it from there.
	edit func()
}

func (f *fakeRepositories) Call(ctx context.Context, tool string, args json.RawMessage, version string) (core.RunnerResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, tool+" "+string(args))
	if f.edit != nil {
		f.edit()
		return f.Repositories.Call(ctx, tool, args, version)
	}
	return core.RunnerResult{Output: "read"}, nil
}

func (f *fakeRepositories) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

type fakeSettings struct {
	mode       domain.Mode
	maxActions *int
	// read runs whenever they're read, which a decision does after its first checks.
	read func()
}

func (f *fakeSettings) Settings(context.Context) (domain.Settings, error) {
	if f.read != nil {
		f.read()
	}
	s := domain.DefaultSettings()
	s.Responder.Mode = f.mode
	if f.maxActions != nil {
		s.Responder.MaxActions = *f.maxActions
	}
	return s, nil
}
