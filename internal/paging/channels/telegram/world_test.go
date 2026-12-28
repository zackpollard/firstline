package telegram_test

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/zackpollard/firstline/internal/bus"
	"github.com/zackpollard/firstline/internal/chat"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/incident"
	"github.com/zackpollard/firstline/internal/paging"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/paging/channels/telegram"
	"github.com/zackpollard/firstline/internal/policy"
	"github.com/zackpollard/firstline/internal/repository"
	"github.com/zackpollard/firstline/internal/runnerproto"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/status"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/tools"
	"github.com/zackpollard/firstline/internal/vault"
)

// The chats of three people who are paged.
const (
	sam  = "1001" // has a topic for each incident, and may approve
	alex = "2002" // has everything in one chat, and may approve
	kim  = "3003" // may not approve
)

type object = map[string]any

// world is an installation whose hosts, tool server and Telegram are made up. Its time is
// synctest's, so waiting costs nothing.
type world struct {
	t         *testing.T
	db        *store.Store
	box       *secretbox.Box
	chat      *chat.Service
	paging    *paging.Service
	tools     *tools.Service
	incidents *incident.Service
	telegram  *fakeTelegram
	hosts     *fakeHosts
	users     map[string]domain.User // by chat
	runner    domain.Runner
	source    domain.Source
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func at(day, hour, minute int) time.Time {
	return time.Date(2026, 12, day, hour, minute, 0, 0, time.UTC)
}

func (w *world) until(when time.Time) { time.Sleep(time.Until(when)); synctest.Wait() }

func newWorld(t *testing.T, start time.Time) *world {
	t.Helper()
	time.Sleep(time.Until(start))
	ctx, clk, log := t.Context(), clock.System, slog.New(slog.DiscardHandler)
	db, err := store.Open(ctx, "sqlite://"+storetest.SQLite(t), clk)
	must(t, err)
	t.Cleanup(func() { db.Close() })
	must(t, db.Migrate(ctx))
	box, err := secretbox.New(strings.Repeat("k", 32))
	must(t, err)
	public, err := url.Parse("https://firstline.example")
	must(t, err)
	w := &world{t: t, db: db, box: box, telegram: newTelegram(t), hosts: &fakeHosts{}, users: map[string]domain.User{}}
	events, settings, talk := bus.New(db, log), vault.New(db, box, nil), talk{db: db}
	ready := func(context.Context) bool { return true }
	rules := policy.New(policy.Deps{Store: db, Clock: clk, Log: log})
	must(t, db.ReplacePolicyRules(ctx, append([]domain.PolicyRule{{Name: "Restarts", Tools: []string{"docker_restart"}, Effect: domain.EffectAsk, Enabled: true, Reason: "Restarts need a person's approval"}}, policy.DefaultRules()...)))
	must(t, db.PutSetting(ctx, "responder", map[string]any{"enabled": true, "mode": domain.ModeAssist}, false))
	components := status.New(status.Deps{Store: db, Publisher: events, Settings: settings, Clock: clk, Log: log})
	w.incidents = incident.New(incident.Deps{Store: db, Publisher: events, Projector: components, Settings: settings, Clock: clk, Log: log})
	w.paging = paging.New(paging.Deps{ChatReader: true, Store: db, Publisher: events, Incidents: w.incidents, Conversation: talk, Settings: settings, Secrets: settings, Box: box, Clock: clk, Log: log, PublicURL: public, ResponderReady: ready})
	w.tools = tools.New(tools.Deps{Store: db, Publisher: events, Policy: rules, Runners: runners{w.hosts}, External: w.hosts, Repositories: repository.New(db, box, clk, t.TempDir()), Box: box, PublicURL: public, Incidents: w.incidents, Pager: w.paging, Conversation: talk, Settings: settings, Clock: clk, Log: log})
	w.chat = &chat.Service{DB: db, Bus: events, Paging: w.paging, Tools: w.tools, Conversation: talk, Incidents: w.incidents, Box: box, URL: public, Clock: clk, Log: log, Ready: ready}
	w.people()
	w.machines()
	ctx, stop := context.WithCancel(ctx)
	var readers sync.WaitGroup
	readers.Go(func() { w.chat.Readers(ctx) })
	t.Cleanup(func() { stop(); readers.Wait() })
	return w
}

// people adds everybody with their chat, and pages all of them at once.
func (w *world) people() {
	ctx := w.t.Context()
	var targets []domain.PageTarget
	for _, v := range []struct{ name, chat, topics, approve string }{{"Sam", sam, "true", "true"}, {"Alex", alex, "false", "true"}, {"Kim", kim, "true", "false"}} {
		u := domain.User{Name: v.name, Email: strings.ToLower(v.name) + "@example.invalid", Role: domain.RoleAdmin}
		must(w.t, w.db.PutUser(ctx, &u))
		w.users[v.chat] = u
		raw, err := json.Marshal(map[string]string{"botToken": "1:made-up", "chatId": v.chat, "topics": v.topics, "approve": v.approve})
		must(w.t, err)
		_, err = w.paging.Channels().Create(ctx, domain.UserActor(u.ID), domain.Channel{UserID: u.ID, Kind: "made-up", Name: "Phone", Enabled: true}, raw)
		must(w.t, err)
		targets = append(targets, domain.PageTarget{Kind: "user", ID: u.ID})
	}
	rota := domain.Rota{Slug: "nights", Name: "Nights", Timezone: "UTC", StartsAt: at(21, 8, 0), ShiftDays: 1, Members: []string{w.users[sam].ID, w.users[alex].ID}}
	must(w.t, w.db.PutRota(ctx, &rota))
	targets[0] = domain.PageTarget{Kind: "rota", ID: rota.ID}
	must(w.t, w.db.PutEscalationPolicy(ctx, &domain.EscalationPolicy{Slug: "everybody", Name: "Everybody", IsDefault: true, Repeat: 1, Steps: []domain.EscalationStep{{Targets: targets, WaitMinutes: 15}}}))
}

// machines connects a host with all the tools a runner can have, a script, and a tool server.
func (w *world) machines() {
	ctx := w.t.Context()
	w.runner = domain.Runner{Name: "web-1", PublicKey: "key"}
	for _, tool := range runnerproto.Builtins {
		w.runner.Tools = append(w.runner.Tools, tool.ToolSpec)
	}
	w.runner.Tools = append(w.runner.Tools, domain.ToolSpec{Name: "script_tidy-logs", Description: "Deletes logs older than a week.", Class: domain.ClassWrite})
	must(w.t, w.db.CreateRunner(ctx, &w.runner))
	w.source = domain.Source{Kind: "kuma", Name: "Monitoring", Enabled: true}
	must(w.t, w.db.CreateSource(ctx, &w.source, "hash"))
	must(w.t, w.db.PutMCPServer(ctx, &domain.MCPServer{Slug: "storage", Name: "Storage", URL: "https://storage.example.invalid", Class: domain.ClassWrite, Enabled: true}))
}

// connect has the host report itself, or it counts as gone after a while.
func (w *world) connect() {
	w.t.Helper()
	must(w.t, w.db.TouchReplica(w.t.Context(), "rep_1", "test"))
	_, err := w.db.ConnectRunner(w.t.Context(), "rep_1", w.runner)
	must(w.t, err)
}

// ongoing is an incident with the responder at work on it.
type ongoing struct {
	id     string
	caller core.ToolCaller
	check  domain.Check // that failed
}

func (w *world) open(title, component string, severity domain.Severity) ongoing {
	w.t.Helper()
	ctx := w.t.Context()
	c := domain.Component{Slug: strings.ToLower(component), Name: component}
	must(w.t, w.db.PutComponent(ctx, &c))
	i, err := w.incidents.Open(ctx, domain.System, core.OpenIncident{Title: title, Severity: severity, Automatic: true, Components: []domain.IncidentComponent{{ComponentID: c.ID, Impact: domain.ImpactOutage, AddedAt: time.Now()}}})
	must(w.t, err)
	k := domain.Check{SourceID: w.source.ID, ExternalKey: c.Slug, Name: component, ComponentID: &c.ID, State: domain.CheckFiring}
	must(w.t, w.db.CreateCheck(ctx, &k))
	must(w.t, w.db.LinkCheck(ctx, k.ID, i.ID))
	must(w.t, w.db.JoinIncidentCheck(ctx, i.ID, k.ID))
	k.IncidentID = &i.ID
	run := domain.Run{IncidentID: i.ID, Engine: "claude-code", Model: "m", Mode: domain.ModeAssist, Status: domain.RunQueued}
	must(w.t, w.db.CreateRun(ctx, &run))
	must(w.t, w.db.ClaimRun(ctx, run, run.ID))
	agent := domain.AgentActor(run.ID)
	_, err = w.incidents.SetOwner(ctx, agent, i.ID, domain.OwnerAgent, run.ID)
	must(w.t, err)
	_, err = w.incidents.SetStatus(ctx, agent, i.ID, core.StatusChange{To: domain.IncidentInvestigating})
	must(w.t, err)
	return ongoing{i.ID, core.ToolCaller{Actor: agent, IncidentID: i.ID, RunID: run.ID, TokenHash: run.ID}, k}
}

// recovers has the check of an incident report that all is well.
func (w *world) recovers(o ongoing) {
	w.t.Helper()
	o.check.State, o.check.StateSince = domain.CheckOK, time.Now()
	must(w.t, w.db.ObserveCheck(w.t.Context(), &o.check))
	must(w.t, w.db.ClearIncidentCheck(w.t.Context(), o.id, o.check.ID))
}

// learns has the review of an incident save something, and ask what it still wonders about.
func (w *world) learns(o ongoing, tool, args, question string) {
	w.t.Helper()
	w.connect()
	out, err := w.tools.Invoke(w.t.Context(), core.ToolCaller{Actor: domain.ReviewActor(o.id), IncidentID: o.id}, tool, json.RawMessage(args))
	must(w.t, err)
	if out.Status != domain.CallSucceeded {
		w.t.Fatal(out)
	}
	if question != "" {
		q := domain.Question{IncidentID: o.id, Body: question, Options: []string{}}
		must(w.t, w.db.InsertQuestion(w.t.Context(), &q))
		must(w.t, w.db.QuietQuestion(w.t.Context(), q.ID))
	}
}

// call has the responder use a tool.
func (w *world) call(o ongoing, tool, args string) core.ToolOutcome {
	w.t.Helper()
	w.connect()
	out, err := w.tools.Invoke(w.t.Context(), o.caller, tool, json.RawMessage(args))
	must(w.t, err)
	return out
}

func (w *world) says(o ongoing, text string) {
	w.t.Helper()
	must(w.t, w.db.InsertMessage(w.t.Context(), &domain.Message{IncidentID: o.id, RunID: &o.caller.RunID, Direction: domain.FromAgent, Kind: domain.MessageText, Body: text}))
}

// pass gives the services their turn, as the leader's loop does.
func (w *world) pass() {
	w.t.Helper()
	w.connect()
	for _, s := range []core.Ticker{w.tools, w.paging, w.chat} {
		_, err := s.Tick(w.t.Context())
		must(w.t, err)
		w.chat.Wait()
		w.settle()
	}
}

// runs lets the chats follow the incidents for a while, as the server does.
func (w *world) runs(d time.Duration) {
	w.t.Helper()
	for end := time.Now().Add(d); time.Now().Before(end); {
		next, err := w.chat.Tick(w.t.Context())
		must(w.t, err)
		time.Sleep(time.Until(next))
	}
	w.chat.Wait()
}

// press presses a button on the newest message in a chat that has all of the texts.
func (w *world) press(chat, label string, texts ...string) {
	w.t.Helper()
	w.connect()
	m := w.telegram.find(w.t, chat, append(texts, label)...)
	for _, b := range m.buttons() {
		if b["text"] == label {
			w.telegram.update("callback_query", object{"id": "press", "from": object{"id": number(chat)}, "data": b["callback_data"], "message": object{"message_id": m.id, "message_thread_id": m.thread, "chat": object{"id": number(chat)}}})
			w.settle()
			return
		}
	}
	w.t.Fatalf("%q isn't a button", label)
}

func (w *world) writes(chat, text string) {
	w.telegram.update("message", object{"message_id": 9000, "from": object{"id": number(chat)}, "chat": object{"id": number(chat)}, "text": text})
	w.settle()
}

// answers replies to the newest message in a chat that has the text.
func (w *world) answers(chat, to, text string) {
	w.t.Helper()
	m := w.telegram.find(w.t, chat, to)
	w.telegram.update("message", object{"message_id": 9001, "from": object{"id": number(chat)}, "chat": object{"id": number(chat)}, "text": text, "reply_to_message": object{"message_id": m.id}})
	w.settle()
}

// settle waits for everything that was started, also on a host.
func (w *world) settle() { time.Sleep(12 * time.Second); synctest.Wait() }

// keep checks that the newest message with these texts is there, and saves it as a sample.
func (w *world) keep(name, chat string, texts ...string) request {
	w.t.Helper()
	m := w.telegram.find(w.t, chat, texts...)
	dir := os.Getenv("CHAT_SAMPLES")
	if dir == "" {
		return m
	}
	file := filepath.Join(dir, name+"-"+m.method+".json")
	must(w.t, os.WriteFile(file, m.raw, 0600))
	must(w.t, os.Chtimes(file, m.at, m.at)) // the preview shows when it was sent
	return m
}

// talk keeps what people say to the responder.
type talk struct {
	core.Conversation
	db *store.Store
}

func (c talk) Send(ctx context.Context, m domain.Message) error {
	m.Direction = domain.ToAgent
	return c.db.InsertMessage(ctx, &m)
}

func (c talk) Answer(ctx context.Context, user, question, answer string) error {
	return c.db.AnswerQuestion(ctx, question, answer, user)
}

// fakeHosts answers for the runner and the tool server, after ten seconds.
type fakeHosts struct{ replies []core.RunnerResult }

func (f *fakeHosts) next() core.RunnerResult {
	time.Sleep(10 * time.Second)
	if len(f.replies) == 0 {
		return core.RunnerResult{Output: "ok"}
	}
	r := f.replies[0]
	f.replies = f.replies[1:]
	return r
}

type runners struct{ *fakeHosts }

func (f runners) Call(context.Context, string, string, string, json.RawMessage, time.Duration) (core.RunnerResult, error) {
	return f.next(), nil
}

func (f *fakeHosts) Tools(context.Context) ([]domain.ToolSpec, error) {
	return []domain.ToolSpec{{Name: "storage__grow_volume", Description: "Makes a volume larger.", Class: domain.ClassWrite, Schema: json.RawMessage(`{"type":"object","properties":{"volume":{"type":"string"},"gigabytes":{"type":"integer"}},"required":["volume","gigabytes"],"additionalProperties":false}`)}}, nil
}

func (f *fakeHosts) Call(ctx context.Context, _ string, _ json.RawMessage, _ string, ready func(context.Context) error) (core.RunnerResult, error) {
	if err := ready(ctx); err != nil {
		return core.RunnerResult{NotSent: true}, err
	}
	return f.next(), nil
}

// made is the Telegram that channels of the kind "made-up" talk to.
var made *fakeTelegram

func init() {
	d := telegram.Definition()
	d.Kind = "made-up"
	build := d.Build
	d.Build = func(s channels.Setup, cfg map[string]string) channels.Channel {
		ch := build(s, cfg).(telegram.Channel)
		ch.Client = made
		return ch
	}
	channels.Register(d)
}

// fakeTelegram keeps every request, once it's known to be within the reference.
type fakeTelegram struct {
	t       *testing.T
	updates chan object
	slow    string // the chat whose requests are never answered, or only after a while
	after   time.Duration
	refused string        // the chat that isn't there any more
	every   time.Duration // how long each answer takes, to anybody
	silence int           // how many requests got no answer
	stumble string        // what it has trouble with, the first time
	mu      sync.Mutex
	next    int64
	sent    []request
}

type request struct {
	method, chat, text string
	id, thread         int64
	raw                []byte
	body               object
	at                 time.Time
}

func newTelegram(t *testing.T) *fakeTelegram {
	made = &fakeTelegram{t: t, updates: make(chan object, 10)}
	return made
}

func number(chat string) int64 {
	n, _ := strconv.ParseInt(chat, 10, 64)
	return n
}

func (f *fakeTelegram) update(kind string, v object) {
	f.mu.Lock()
	f.next++
	n := f.next
	f.mu.Unlock()
	f.updates <- object{"update_id": n, kind: v}
}

func (f *fakeTelegram) Do(req *http.Request) (*http.Response, error) {
	raw, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	var result any
	switch method := path.Base(req.URL.Path); method {
	case "getUpdates":
		select {
		case u := <-f.updates:
			result = []object{u}
		case <-time.After(50 * time.Second):
			result = []object{}
		case <-req.Context().Done():
			return nil, req.Context().Err()
		}
	case "getMe":
		result = object{"username": "firstline_example_bot"}
	case "getForumTopicIconStickers":
		result = []object{}
	default:
		f.mu.Lock()
		slow, after, refused, every := f.slow, f.after, f.refused, f.every
		stumbles := f.stumble != "" && strings.Contains(string(raw), f.stumble)
		if stumbles {
			f.stumble = ""
		}
		f.mu.Unlock()
		if err := f.takes(req, every); err != nil {
			return nil, err
		}
		if slow != "" && strings.Contains(string(raw), `"chat_id":"`+slow+`"`) {
			if after == 0 { // the real client gives up by itself
				f.behave(func() { f.silence++ })
				return nil, cmp.Or(f.takes(req, 10*time.Second), context.DeadlineExceeded)
			}
			if err := f.takes(req, after); err != nil {
				return nil, err
			}
		}
		if stumbles {
			time.Sleep(3 * time.Second)
			return &http.Response{StatusCode: 502, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"ok":false,"error_code":502,"description":"Bad Gateway"}`))}, nil
		}
		id := f.keep(method, req.Header.Get("Content-Type"), raw)
		if refused != "" && strings.Contains(string(raw), `"chat_id":"`+refused+`"`) {
			return &http.Response{StatusCode: 400, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`))}, nil
		}
		result = object{"message_id": id, "message_thread_id": id}
	}
	body, err := json.Marshal(object{"ok": true, "result": result})
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(body)))}, err
}

func (f *fakeTelegram) takes(req *http.Request, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-req.Context().Done():
		return req.Context().Err()
	}
}

// behave changes how it answers from now on.
func (f *fakeTelegram) behave(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

func (f *fakeTelegram) keep(method, content string, raw []byte) int64 {
	r := request{method: method, raw: raw, at: time.Now()}
	if content == "application/json" {
		telegram.Validate(f.t, raw)
		telegram.ValidateChat(f.t, method, raw)
		if err := json.Unmarshal(raw, &r.body); err != nil {
			f.t.Error(err)
		}
	}
	switch id := r.body["chat_id"].(type) {
	case string:
		r.chat = id
	case float64:
		r.chat = strconv.FormatInt(int64(id), 10)
	}
	r.text = words(r.body["rich_message"]) + words(r.body["reply_markup"])
	f.mu.Lock()
	defer f.mu.Unlock()
	if id, ok := r.body["message_id"].(float64); ok {
		r.id = int64(id)
		for _, before := range f.sent {
			if before.id == r.id {
				r.thread = before.thread
			}
		}
	} else {
		thread, _ := r.body["message_thread_id"].(float64)
		r.thread = int64(thread)
		f.next++
		r.id = f.next
	}
	f.sent = append(f.sent, r)
	return r.id
}

// words is what somebody reads, with a line for each part.
func words(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case []any:
		var out strings.Builder
		for _, part := range v {
			out.WriteString(words(part))
		}
		return out.String()
	case object:
		var out strings.Builder
		for _, key := range []string{"summary", "text", "cells", "items", "blocks", "credit", "inline_keyboard"} {
			out.WriteString(words(v[key]))
		}
		if v["type"] != "bold" && v["type"] != "code" && v["type"] != "date_time" {
			out.WriteString("\n")
		}
		return out.String()
	}
	return ""
}

func (r request) buttons() []object {
	var out []object
	markup, _ := r.body["reply_markup"].(object)
	rows, _ := markup["inline_keyboard"].([]any)
	for _, row := range rows {
		for _, b := range row.([]any) {
			out = append(out, b.(object))
		}
	}
	return out
}

// posted counts the messages in a chat, and not their edits.
func (f *fakeTelegram) posted(chat string) (n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.sent {
		if r.chat == chat && r.method == "sendRichMessage" {
			n++
		}
	}
	return n
}

// find returns the newest message in a chat that has all of the texts, as it looks now.
// never is for what a chat wasn't told.
func (f *fakeTelegram) never(t *testing.T, chat, text string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.sent {
		if r.chat == chat && strings.Contains(r.text+string(r.raw), text) {
			t.Errorf("%s was told %q:\n%s", chat, text, r.text)
		}
	}
}

func (f *fakeTelegram) find(t *testing.T, chat string, texts ...string) request {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	var all []string
	seen := map[int64]bool{}
	for _, r := range slices.Backward(f.sent) {
		if r.chat != chat || r.text == "" || seen[r.id] && r.body["draft_id"] == nil {
			continue
		}
		seen[r.id] = true
		if !slices.ContainsFunc(texts, func(s string) bool { return !strings.Contains(r.text, s) }) {
			return r
		}
		all = append(all, r.text)
	}
	t.Fatalf("no message in %s has %q. There are:\n%s", chat, texts, cmp.Or(strings.Join(all, "\n---\n"), "none"))
	return request{}
}
