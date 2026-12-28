// Package chattest plays an incident through the real services with a chat app, the way somebody who
// is on call sees it.
package chattest

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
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
	"github.com/zackpollard/firstline/internal/paging/channels/channelstest"
	"github.com/zackpollard/firstline/internal/policy"
	"github.com/zackpollard/firstline/internal/repository"
	"github.com/zackpollard/firstline/internal/responder"
	"github.com/zackpollard/firstline/internal/runnerproto"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/status"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/tools"
	"github.com/zackpollard/firstline/internal/vault"
)

// World is an installation with one person on call, whose chat app and hosts are made up. It has to
// be made in a synctest bubble, so waiting costs nothing.
type World struct {
	*testing.T
	App   channelstest.App
	DB    *store.Store
	Chat  *chat.Service
	Pager *paging.Service
	User  domain.User
	// Account is that person's in the app, and Stranger somebody else's.
	Account, Stranger string
	// Run counts what the hosts were asked to do.
	Run int

	hears     atomic.Pointer[func(text string) error]
	rang      []string // the posts that stood in for a page
	kind      string
	tools     *tools.Service
	incidents *incident.Service
	runner    domain.Runner
	stop      func()
}

// kinds are how to open those that were registered for tests, each for the test that uses it now.
var kinds sync.Map

// register adds the kind once more, with its requests going to the app of the test that runs.
func register(t *testing.T, d channels.Definition, app channelstest.App) string {
	kind, build, runtime := "tried-"+d.Kind, d.Build, channelstest.Runtime(t, app)
	kinds.Store(kind, func(s channels.Setup, cfg map[string]string) channels.Channel {
		s.Runtime = runtime
		return build(s, cfg)
	})
	if _, ok := channels.Providers.Lookup(kind); !ok {
		d.Kind = kind
		d.Build = func(s channels.Setup, cfg map[string]string) channels.Channel {
			now, _ := kinds.Load(kind)
			return now.(func(channels.Setup, map[string]string) channels.Channel)(s, cfg)
		}
		channels.Register(d)
	}
	return kind
}

func (w *World) must(err error) {
	w.Helper()
	if err != nil {
		w.Fatal(err)
	}
}

// New starts the services. Restarts need an approval, and the responder is on.
func New(t *testing.T, d channels.Definition, app channelstest.App) *World {
	t.Helper()
	ctx, clk, log := t.Context(), clock.System, slog.New(slog.DiscardHandler)
	w := &World{T: t, App: app}
	db, err := store.Open(ctx, "sqlite://"+storetest.SQLite(t), clk)
	w.must(err)
	t.Cleanup(func() { db.Close() })
	w.must(db.Migrate(ctx))
	box, err := secretbox.New(strings.Repeat("k", 32))
	w.must(err)
	public, err := url.Parse("https://firstline.example")
	w.must(err)
	w.DB, w.kind = db, register(t, d, app)
	w.Account, w.Stranger = app.People()
	events, settings, talk := bus.New(db, log), vault.New(db, box, nil), conversation{w: w}
	ready := func(context.Context) bool { return true }
	rules := policy.New(policy.Deps{Store: db, Clock: clk, Log: log})
	w.must(db.ReplacePolicyRules(ctx, append([]domain.PolicyRule{{Name: "Restarts", Tools: []string{"docker_restart"}, Effect: domain.EffectAsk, Enabled: true, Reason: "Restarts need a person's approval"}}, policy.DefaultRules()...)))
	w.must(db.PutSetting(ctx, "responder", map[string]any{"enabled": true, "mode": domain.ModeAssist}, false))
	components := status.New(status.Deps{Store: db, Publisher: events, Settings: settings, Clock: clk, Log: log})
	w.incidents = incident.New(incident.Deps{Store: db, Publisher: events, Projector: components, Settings: settings, Clock: clk, Log: log})
	w.Pager = paging.New(paging.Deps{ChatReader: true, Store: db, Publisher: events, Incidents: w.incidents, Conversation: talk, Settings: settings, Secrets: settings, Box: box, Clock: clk, Log: log, PublicURL: public, ResponderReady: ready})
	w.tools = tools.New(tools.Deps{Store: db, Publisher: events, Policy: rules, Runners: hosts{w}, Repositories: repository.New(db, box, clk, t.TempDir()), Box: box, PublicURL: public, Incidents: w.incidents, Pager: w.Pager, Conversation: talk, Settings: settings, Clock: clk, Log: log})
	w.incidents.OnMerge = func(ctx context.Context, source, keeper domain.Incident, reason string) (func(context.Context) error, error) {
		agent := responder.New(responder.Deps{Store: db, Publisher: events, Incidents: w.incidents, Tools: w.tools, Settings: settings, Clock: clk, Log: log})
		if err := agent.Merge(ctx, source, keeper, reason); err != nil {
			return nil, err
		}
		if err := w.tools.WithdrawMerged(ctx, source, keeper); err != nil {
			return nil, err
		}
		return w.Pager.Merge(ctx, source, keeper)
	}
	w.Chat = &chat.Service{DB: db, Bus: events, Paging: w.Pager, Tools: w.tools, Conversation: talk, Incidents: w.incidents, Box: box, URL: public, Clock: clk, Log: log, Ready: ready}

	w.User = domain.User{Name: "Sam", Email: "sam@example.invalid", Role: domain.RoleAdmin}
	w.must(db.PutUser(ctx, &w.User))
	w.must(db.PutEscalationPolicy(ctx, &domain.EscalationPolicy{Slug: "everybody", Name: "Everybody", IsDefault: true, Repeat: 1, Steps: []domain.EscalationStep{{Targets: []domain.PageTarget{{Kind: "user", ID: w.User.ID}}, WaitMinutes: 60}}}))
	w.runner = domain.Runner{Name: "web-1", PublicKey: "key"}
	for _, tool := range runnerproto.Builtins {
		w.runner.Tools = append(w.runner.Tools, tool.ToolSpec)
	}
	w.must(db.CreateRunner(ctx, &w.runner))
	w.Listen()
	t.Cleanup(func() { w.stop() })
	return w
}

// Listen has this replica hold the connections, and Deaf ends that, like when another one leads.
func (w *World) Listen() {
	ctx, stop := context.WithCancel(w.Context())
	var readers sync.WaitGroup
	readers.Go(func() { w.Chat.Readers(ctx) })
	w.stop = func() { stop(); readers.Wait() }
	w.Settle()
}
func (w *World) Deaf() { w.stop(); synctest.Wait() }

// Settle waits for everything that was started.
func (w *World) Settle() {
	w.Helper()
	time.Sleep(12 * time.Second)
	synctest.Wait()
	w.Keep()
}

// Keep has the host stay connected, which a test needs to do that waits longer by itself.
func (w *World) Keep() {
	w.Helper()
	w.must(w.DB.TouchReplica(w.Context(), "rep_1", "test"))
	_, err := w.DB.ConnectRunner(w.Context(), "rep_1", w.runner)
	w.must(err)
}

// Pass gives the services their turn, as the leader's loop does.
func (w *World) Pass() {
	w.Helper()
	for range 2 {
		for _, s := range []core.Ticker{w.tools, w.Pager, w.Chat} {
			_, err := s.Tick(w.Context())
			w.must(err)
			w.Chat.Wait()
			w.Settle()
		}
	}
}

// Invite starts linking an account, as the console does.
func (w *World) Invite(config map[string]string) core.ChatLink {
	w.Helper()
	link, err := w.Pager.Channels().LinkChat(w.Context(), w.User.ID, core.ChatSetup{Kind: w.kind, Config: config})
	w.must(err)
	time.Sleep(time.Minute) // until the reader has the bot, at the latest
	return link
}

// Link proves whose account it is, and returns the code for the channel.
func (w *World) Link(config map[string]string) (code string) {
	w.Helper()
	link := w.Invite(config)
	text := link.Text
	if text == "" {
		text = "/start " + link.Code
	}
	w.App.Say(channelstest.Said{Account: w.Account, Room: w.Account, Text: text})
	w.Settle()
	got, err := w.Pager.Channels().LinkedChat(w.Context(), w.User.ID, link.Code)
	w.must(err)
	if got != w.Account {
		w.Fatalf("the link says %q used it", got)
	}
	return link.Code
}

// Channel adds a chat for the person on call. Without a code nobody is linked to it.
func (w *World) Channel(config map[string]string, code string) domain.Channel {
	w.Helper()
	raw, err := json.Marshal(config)
	w.must(err)
	ch, err := w.Pager.Channels().Create(w.Context(), domain.UserActor(w.User.ID), domain.Channel{UserID: w.User.ID, Kind: domain.ChannelKind(w.kind), Name: "Chat", Enabled: true, LinkCode: code}, raw)
	w.must(err)
	time.Sleep(time.Minute)
	w.Settle()
	return *ch
}

// Incident is one that the responder works on.
type Incident struct {
	ID     string
	caller core.ToolCaller
}

func (w *World) Open(title string) Incident {
	w.Helper()
	ctx := w.Context()
	i, err := w.incidents.Open(ctx, domain.System, core.OpenIncident{Title: title, Severity: domain.SeverityMajor})
	w.must(err)
	run := domain.Run{IncidentID: i.ID, Engine: "claude-code", Model: "m", Mode: domain.ModeAssist, Status: domain.RunQueued}
	w.must(w.DB.CreateRun(ctx, &run))
	w.must(w.DB.ClaimRun(ctx, run, run.ID))
	agent := domain.AgentActor(run.ID)
	_, err = w.incidents.SetOwner(ctx, agent, i.ID, domain.OwnerAgent, run.ID)
	w.must(err)
	_, err = w.incidents.SetStatus(ctx, agent, i.ID, core.StatusChange{To: domain.IncidentInvestigating})
	w.must(err)
	return Incident{i.ID, core.ToolCaller{Actor: agent, IncidentID: i.ID, RunID: run.ID, TokenHash: run.ID}}
}

// Call has the responder use a tool.
func (w *World) Call(i Incident, tool, args string) core.ToolOutcome {
	w.Helper()
	out, err := w.tools.Invoke(w.Context(), i.caller, tool, json.RawMessage(args))
	w.must(err)
	return out
}

// Asks has the responder ask something.
func (w *World) Asks(i Incident, text string, options ...string) domain.Question {
	w.Helper()
	q := domain.Question{IncidentID: i.ID, Body: text, Options: slices.Clip(append([]string{}, options...))}
	w.must(w.DB.InsertQuestion(w.Context(), &q))
	return q
}

// Post is the newest message that has all of the texts, also on its buttons.
func (w *World) Post(texts ...string) channelstest.Post {
	w.Helper()
	posts := w.App.Posts()
	for _, p := range slices.Backward(posts) {
		all := p.Text + strings.Join(p.Code, "\n")
		for _, b := range p.Buttons {
			all += "\n" + b.Label
		}
		if !slices.ContainsFunc(texts, func(s string) bool { return !strings.Contains(all, s) }) {
			return p
		}
	}
	w.Fatalf("no message has %q. There are: %+v", texts, posts)
	return channelstest.Post{}
}

// Press presses a button on the newest message that has it and all of the texts.
func (w *World) Press(account, label string, texts ...string) {
	w.Helper()
	w.Enter(account, label, "", texts...)
}

// Enter does that with a button that opens a form.
func (w *World) Enter(account, label, form string, texts ...string) {
	w.Helper()
	p := w.Post(append(texts, label)...)
	if !w.App.Press(account, p.ID, label, form) {
		w.Fatalf("%q can't be pressed on %+v", label, p)
	}
	w.Settle()
}

// Heard is what the last person who pressed was told.
func (w *World) Heard(account, text string) {
	w.Helper()
	if told := w.App.Told(account); len(told) == 0 || !strings.Contains(told[len(told)-1], text) {
		w.Errorf("%s should have been told %q, and was told %q", account, text, told)
	}
}

// conversation keeps what people say to the responder.
type conversation struct {
	core.Conversation
	w *World
}

func (c conversation) hears(text string) error {
	if first := c.w.hears.Load(); first != nil {
		return (*first)(text)
	}
	return nil
}

// Hears runs something from now on before the responder gets a text or an answer, which can take long
// or refuse it. Nil ends that.
func (w *World) Hears(first func(text string) error) {
	if first == nil {
		w.hears.Store(nil)
		return
	}
	w.hears.Store(&first)
}

func (c conversation) Send(ctx context.Context, m domain.Message) error {
	if err := c.hears(m.Body); err != nil {
		return err
	}
	m.Direction = domain.ToAgent
	return c.w.DB.InsertMessage(ctx, &m)
}
func (c conversation) Answer(ctx context.Context, user, question, answer string) error {
	if err := c.hears(answer); err != nil {
		return err
	}
	return c.w.DB.AnswerQuestion(ctx, question, answer, user)
}

// Said are the messages that reached the responder.
func (w *World) Said(i Incident) (list []string) {
	w.Helper()
	all, err := w.DB.Messages(w.Context(), i.ID, 0, 100)
	w.must(err)
	for _, m := range all {
		if m.Direction == domain.ToAgent {
			list = append(list, m.Body)
		}
	}
	return list
}

type hosts struct{ w *World }

func (h hosts) Call(context.Context, string, string, string, json.RawMessage, time.Duration) (core.RunnerResult, error) {
	h.w.Run++
	return core.RunnerResult{Output: "ok"}, nil
}
