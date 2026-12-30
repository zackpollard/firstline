package api

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/policy"
	"github.com/zackpollard/firstline/internal/responder/engines"
)

// Paging ----------------------------------------------------------------------

type chatRequest struct {
	Kind      string            `json:"kind"`
	Config    map[string]string `json:"config,omitempty" doc:"What was entered so far. The address isn't needed yet."`
	ChannelID string            `json:"channelId,omitempty" doc:"Your own channel, to use its stored settings"`
}
type chatLinkRequest struct {
	Kind      string            `json:"kind"`
	Config    map[string]string `json:"config,omitempty" doc:"What was entered so far. The address isn't needed yet."`
	ChannelID string            `json:"channelId,omitempty" doc:"Your own channel, to use its stored settings"`
	Code      string            `json:"code,omitempty" maxLength:"64" doc:"From the first answer, to ask whether it was used"`
}
type ChatLinkResult struct {
	Link    string `json:"link" doc:"Opens the private chat with the bot"`
	Text    string `json:"text" doc:"What to send there, for an app whose link can't do that by itself"`
	Code    string `json:"code"`
	Account string `json:"account" doc:"Who used the code, once somebody has"`
}

type channelBody struct {
	LinkCode   string             `json:"linkCode,omitempty" maxLength:"64" doc:"Private Start code when linking a group channel"`
	Kind       domain.ChannelKind `json:"kind"`
	Name       string             `json:"name" minLength:"1" maxLength:"100"`
	Config     json.RawMessage    `json:"config,omitempty" doc:"Fields from the channel kind. Left out when editing, the stored ones are kept."`
	Position   int                `json:"position,omitempty"`
	UrgentOnly bool               `json:"urgentOnly,omitempty"`
	Enabled    *bool              `json:"enabled,omitempty"`
}

type WebPushKey struct {
	Key string `json:"key"`
}

type rotaBody struct {
	Slug      string    `json:"slug" minLength:"1" maxLength:"64"`
	Name      string    `json:"name" minLength:"1" maxLength:"100"`
	Timezone  string    `json:"timezone"`
	StartsAt  time.Time `json:"startsAt" doc:"When the first member's first shift began; later shifts change at the same local time"`
	ShiftDays int       `json:"shiftDays" minimum:"1" maximum:"90"`
	Members   []string  `json:"members" minItems:"1"`
}

type rotaOverrideBody struct {
	UserID   string    `json:"userId"`
	StartsAt time.Time `json:"startsAt"`
	EndsAt   time.Time `json:"endsAt"`
}

type escalationBody struct {
	Slug      string                  `json:"slug" minLength:"1" maxLength:"64"`
	Name      string                  `json:"name" minLength:"1" maxLength:"100"`
	IsDefault bool                    `json:"isDefault,omitempty"`
	Steps     []domain.EscalationStep `json:"steps" minItems:"1" maxItems:"10"`
	Repeat    int                     `json:"repeat" minimum:"1" maximum:"10"`
}

type OnCall struct {
	Rotas     []domain.Rota             `json:"rotas"`
	Overrides []domain.RotaOverride     `json:"overrides"`
	Policies  []domain.EscalationPolicy `json:"policies"`
	Now       []core.OnCallNow          `json:"now"`
}

// mine lets people manage their own channels, and admins everyone's.
func (a *API) mine(ctx context.Context, userID string) error {
	p := auth.From(ctx)
	if p.Can(domain.RoleAdmin) || p.Token == nil && p.User != nil && p.User.ID == userID {
		return nil
	}
	return domain.ErrForbidden
}

func (a *API) registerPaging() {
	handle(a, domain.RoleViewer, tagPaging, http.MethodGet, "/channels/kinds", "listChannelKinds", "Ways to reach people, and what each needs", func(context.Context, *None) ([]core.ChannelKindInfo, error) {
		return a.Channels.Kinds(), nil
	})
	handle(a, domain.RoleViewer, tagPaging, http.MethodGet, "/channels/webpush-key", "getWebPushKey", "The key browsers subscribe with", func(ctx context.Context, _ *None) (WebPushKey, error) {
		key, err := a.Channels.WebPushKey(ctx)
		return WebPushKey{Key: key}, err
	})
	handle(a, domain.RoleViewer, tagPaging, http.MethodPost, "/channels/pairing", "startPairing", "Pair the app on your phone", func(ctx context.Context, _ *None) (*core.Pairing, error) {
		u, err := person(ctx)
		if err != nil {
			return nil, err
		}
		return a.Channels.StartPairing(ctx, u.ID)
	})
	handle(a, domain.RoleViewer, tagPaging, http.MethodDelete, "/channels/pairing", "cancelPairing", "Take the code for the app back", func(ctx context.Context, _ *None) (None, error) {
		u, err := person(ctx)
		if err != nil {
			return None{}, err
		}
		return None{}, a.Channels.CancelPairing(ctx, u.ID)
	})
	handle(a, domain.RoleViewer, tagPaging, http.MethodGet, "/users/{id}/channels", "listChannels", "How to reach someone", func(ctx context.Context, in *ByID) ([]domain.Channel, error) {
		if err := a.mine(ctx, in.ID); err != nil {
			return nil, err
		}
		return a.Channels.ForUser(ctx, in.ID)
	})
	handle(a, domain.RoleViewer, tagPaging, http.MethodPost, "/channels/link", "linkChat", "Link your private chat", func(ctx context.Context, in *Sent[chatLinkRequest]) (*ChatLinkResult, error) {
		u, err := person(ctx)
		if err != nil {
			return nil, err
		}
		if in.Body.Code != "" {
			account, err := a.Channels.LinkedChat(ctx, u.ID, in.Body.Code)
			return &ChatLinkResult{Account: account}, err
		}
		link, err := a.Channels.LinkChat(ctx, u.ID, core.ChatSetup{Kind: in.Body.Kind, Config: in.Body.Config, ChannelID: in.Body.ChannelID})
		return &ChatLinkResult{Link: link.URL, Text: link.Text, Code: link.Code}, err
	})
	handle(a, domain.RoleViewer, tagPaging, http.MethodPost, "/channels/rooms", "findChatRooms", "List the chats that a bot can post in", func(ctx context.Context, in *Sent[chatRequest]) (*core.ChatRooms, error) {
		u, err := person(ctx)
		if err != nil {
			return nil, err
		}
		found, err := a.Channels.ChatRooms(ctx, u.ID, core.ChatSetup(in.Body))
		return &found, err
	})
	fill := func(ch domain.Channel, b channelBody) domain.Channel {
		ch.LinkCode = b.LinkCode
		ch.Kind, ch.Name, ch.Position, ch.UrgentOnly, ch.Enabled = b.Kind, b.Name, b.Position, b.UrgentOnly, b.Enabled == nil || *b.Enabled
		return ch
	}
	handle(a, domain.RoleViewer, tagPaging, http.MethodPost, "/users/{id}/channels", "createChannel", "Add a way to reach someone", func(ctx context.Context, in *ByIDSent[channelBody]) (*domain.Channel, error) {
		if err := a.mine(ctx, in.ID); err != nil {
			return nil, err
		}
		return a.Channels.Create(ctx, actor(ctx), fill(domain.Channel{UserID: in.ID}, in.Body), in.Body.Config)
	})
	channel := func(ctx context.Context, id string) (domain.Channel, error) {
		ch, err := a.Store.Channel(ctx, id)
		if err != nil {
			return ch, err
		}
		return ch, a.mine(ctx, ch.UserID)
	}
	handle(a, domain.RoleViewer, tagPaging, http.MethodPut, "/channels/{id}", "updateChannel", "Change a channel", func(ctx context.Context, in *ByIDSent[channelBody]) (*domain.Channel, error) {
		ch, err := channel(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		if in.Body.Kind != ch.Kind {
			return nil, domain.Invalid("kind", "can't be changed; add a new channel instead")
		}
		return a.Channels.Update(ctx, actor(ctx), fill(ch, in.Body), in.Body.Config)
	})
	handle(a, domain.RoleViewer, tagPaging, http.MethodDelete, "/channels/{id}", "deleteChannel", "Remove a channel", func(ctx context.Context, in *ByID) (None, error) {
		if _, err := channel(ctx, in.ID); err != nil {
			return None{}, err
		}
		return None{}, a.Channels.Delete(ctx, actor(ctx), in.ID)
	})
	handle(a, domain.RoleViewer, tagPaging, http.MethodPost, "/channels/{id}/test", "testChannel", "Send a test message", func(ctx context.Context, in *ByID) (None, error) {
		if _, err := channel(ctx, in.ID); err != nil {
			return None{}, err
		}
		return None{}, a.Channels.Test(ctx, in.ID)
	})
	handle(a, domain.RoleViewer, tagPaging, http.MethodPost, "/channels/{id}/passkey-link", "sendPasskeyLink", "Send a link to try your passkey where pages reach you", func(ctx context.Context, in *ByID) (None, error) {
		if _, err := channel(ctx, in.ID); err != nil {
			return None{}, err
		}
		return None{}, a.Channels.SendPasskeyLink(ctx, in.ID)
	})
	handle(a, domain.RoleViewer, tagPaging, http.MethodPost, "/channels/{id}/night-test", "planNightTest", "Send the test in two hours, when the phone sleeps", func(ctx context.Context, in *ByID) (*domain.Channel, error) {
		if _, err := channel(ctx, in.ID); err != nil {
			return nil, err
		}
		return a.Channels.PlanNightTest(ctx, in.ID)
	})
	handle(a, domain.RoleViewer, tagPaging, http.MethodDelete, "/channels/{id}/night-test", "cancelNightTest", "Call that test off", func(ctx context.Context, in *ByID) (None, error) {
		if _, err := channel(ctx, in.ID); err != nil {
			return None{}, err
		}
		return None{}, a.Channels.CancelNightTest(ctx, in.ID)
	})

	handle(a, domain.RoleViewer, tagPaging, http.MethodGet, "/oncall", "getOnCall", "Rotas, escalation, and who would be paged now", func(ctx context.Context, _ *None) (o OnCall, err error) {
		if o.Rotas, err = a.Store.Rotas(ctx); err != nil {
			return o, err
		}
		if o.Overrides, err = a.Store.RotaOverrides(ctx, a.Clock.Now()); err != nil {
			return o, err
		}
		if o.Policies, err = a.Store.EscalationPolicies(ctx); err != nil {
			return o, err
		}
		o.Now, err = a.OnCall.Now(ctx)
		return o, err
	})
	rota := func(id string, b rotaBody) domain.Rota {
		return domain.Rota{ID: id, Slug: b.Slug, Name: b.Name, Timezone: b.Timezone, StartsAt: b.StartsAt, ShiftDays: b.ShiftDays, Members: b.Members}
	}
	handle(a, domain.RoleAdmin, tagPaging, http.MethodPost, "/rotas", "createRota", "Add a rota", func(ctx context.Context, in *Sent[rotaBody]) (*domain.Rota, error) {
		return a.OnCall.PutRota(ctx, actor(ctx), rota("", in.Body))
	})
	handle(a, domain.RoleAdmin, tagPaging, http.MethodPut, "/rotas/{id}", "updateRota", "Change a rota", func(ctx context.Context, in *ByIDSent[rotaBody]) (*domain.Rota, error) {
		return a.OnCall.PutRota(ctx, actor(ctx), rota(in.ID, in.Body))
	})
	handle(a, domain.RoleAdmin, tagPaging, http.MethodDelete, "/rotas/{id}", "deleteRota", "Remove a rota", func(ctx context.Context, in *ByID) (None, error) {
		return None{}, a.OnCall.DeleteRota(ctx, actor(ctx), in.ID)
	})
	handle(a, domain.RoleResponder, tagPaging, http.MethodPost, "/rotas/{id}/overrides", "addRotaOverride", "Cover a stretch of a rota", func(ctx context.Context, in *ByIDSent[rotaOverrideBody]) (*domain.RotaOverride, error) {
		return a.OnCall.AddOverride(ctx, actor(ctx), domain.RotaOverride{RotaID: in.ID, UserID: in.Body.UserID, StartsAt: in.Body.StartsAt, EndsAt: in.Body.EndsAt})
	})
	handle(a, domain.RoleResponder, tagPaging, http.MethodDelete, "/rota-overrides/{id}", "deleteRotaOverride", "Remove cover", func(ctx context.Context, in *ByID) (None, error) {
		return None{}, a.OnCall.DeleteOverride(ctx, actor(ctx), in.ID)
	})
	escalation := func(id string, b escalationBody) domain.EscalationPolicy {
		return domain.EscalationPolicy{ID: id, Slug: b.Slug, Name: b.Name, IsDefault: b.IsDefault, Steps: b.Steps, Repeat: b.Repeat}
	}
	handle(a, domain.RoleAdmin, tagPaging, http.MethodPost, "/escalation", "createEscalation", "Add an escalation policy", func(ctx context.Context, in *Sent[escalationBody]) (*domain.EscalationPolicy, error) {
		return a.OnCall.PutPolicy(ctx, actor(ctx), escalation("", in.Body))
	})
	handle(a, domain.RoleAdmin, tagPaging, http.MethodPut, "/escalation/{id}", "updateEscalation", "Change an escalation policy", func(ctx context.Context, in *ByIDSent[escalationBody]) (*domain.EscalationPolicy, error) {
		return a.OnCall.PutPolicy(ctx, actor(ctx), escalation(in.ID, in.Body))
	})
	handle(a, domain.RoleAdmin, tagPaging, http.MethodDelete, "/escalation/{id}", "deleteEscalation", "Remove an escalation policy", func(ctx context.Context, in *ByID) (None, error) {
		return None{}, a.OnCall.DeletePolicy(ctx, actor(ctx), in.ID)
	})
}

// Runners ---------------------------------------------------------------------

type runnerTokenBody struct {
	Name       string            `json:"name" pattern:"^[a-z0-9]([a-z0-9-]{0,62}[a-z0-9])?$" doc:"The runner's name; usually the host's"`
	Labels     map[string]string `json:"labels,omitempty"`
	TTLMinutes int64             `json:"ttlMinutes,omitempty" minimum:"5" maximum:"10080" default:"60"`
}

// CreatedRunnerToken carries an enrolment token, which is shown once.
type CreatedRunnerToken struct {
	Token   domain.RunnerToken `json:"token"`
	Secret  string             `json:"secret"`
	Command string             `json:"command" doc:"Starts a runner with Docker"`
}

func (a *API) registerRunners() {
	handle(a, domain.RoleViewer, tagRunners, http.MethodGet, "/runners", "listRunners", "Hosts the responder can reach", func(ctx context.Context, _ *None) ([]domain.Runner, error) {
		return a.RunnerAdmin.List(ctx)
	})
	handle(a, domain.RoleAdmin, tagRunners, http.MethodGet, "/runner-tokens", "listRunnerTokens", "Enrolment tokens", func(ctx context.Context, _ *None) ([]domain.RunnerToken, error) {
		return a.Store.RunnerTokens(ctx)
	})
	handle(a, domain.RoleAdmin, tagRunners, http.MethodDelete, "/runner-tokens/{id}", "withdrawRunnerToken", "Withdraw an unused enrolment token", func(ctx context.Context, in *ByID) (None, error) {
		return None{}, a.Store.WithdrawRunnerToken(ctx, actor(ctx), in.ID)
	})
	handle(a, domain.RoleAdmin, tagRunners, http.MethodPost, "/runner-tokens", "createRunnerToken", "Enrol a host", func(ctx context.Context, in *Sent[runnerTokenBody]) (CreatedRunnerToken, error) {
		t, secret, err := a.RunnerAdmin.CreateToken(ctx, actor(ctx), in.Body.Name, in.Body.Labels, time.Duration(in.Body.TTLMinutes)*time.Minute)
		if err != nil {
			return CreatedRunnerToken{}, err
		}
		return CreatedRunnerToken{Token: *t, Secret: secret, Command: a.runnerCommand(secret)}, nil
	})
	handle(a, domain.RoleAdmin, tagRunners, http.MethodPost, "/runners/{id}/revoke", "revokeRunner", "Cut a host off for good", func(ctx context.Context, in *ByID) (None, error) {
		return None{}, a.RunnerAdmin.Revoke(ctx, actor(ctx), in.ID)
	})
	handle(a, domain.RoleAdmin, tagRunners, http.MethodDelete, "/runners/{id}", "deleteRunner", "Forget a host", func(ctx context.Context, in *ByID) (None, error) {
		return None{}, a.RunnerAdmin.Delete(ctx, actor(ctx), in.ID)
	})
}

func (a *API) runnerCommand(secret string) string {
	insecure := ""
	if !a.Config.Secure() {
		insecure = "  -e FIRSTLINE_RUNNER_ALLOW_HTTP=true \\\n"
	}
	return "docker run -d --name firstline-runner --restart unless-stopped \\\n" +
		"  --group-add \"$(stat -c %g /var/run/docker.sock)\" \\\n" +
		"  -v /var/run/docker.sock:/var/run/docker.sock \\\n" +
		"  -v firstline-runner:/data \\\n" +
		"  -e FIRSTLINE_RUNNER_URL=" + a.Config.PublicURL.String() + " \\\n" +
		"  -e FIRSTLINE_RUNNER_TOKEN=" + secret + " \\\n" + insecure +
		"  " + Image + " runner"
}

// Policy ----------------------------------------------------------------------

type ruleBody struct {
	ID               string             `json:"id,omitempty"`
	Name             string             `json:"name" minLength:"1" maxLength:"100"`
	Tools            []string           `json:"tools,omitempty"`
	Classes          []domain.ToolClass `json:"classes,omitempty"`
	Runners          []string           `json:"runners,omitempty"`
	Components       []string           `json:"components,omitempty"`
	Args             map[string]string  `json:"args,omitempty"`
	Effect           domain.Effect      `json:"effect" enum:"allow,ask,deny"`
	AutonomousEffect *domain.Effect     `json:"autonomousEffect,omitempty" enum:"allow,ask,deny"`
	MaxPerIncident   *int               `json:"maxPerIncident,omitempty" minimum:"1"`
	Reason           string             `json:"reason,omitempty" maxLength:"500"`
	Enabled          *bool              `json:"enabled,omitempty"`
}

// rule is what was sent, as a new rule.
func (b ruleBody) rule() domain.PolicyRule {
	return domain.PolicyRule{Name: b.Name, Tools: b.Tools, Classes: b.Classes, Runners: b.Runners, Components: b.Components, Args: b.Args,
		Effect: b.Effect, AutonomousEffect: b.AutonomousEffect, MaxPerIncident: b.MaxPerIncident, Reason: b.Reason, Enabled: b.Enabled == nil || *b.Enabled}
}

type policyTest struct {
	Tool       string         `json:"tool"`
	Args       map[string]any `json:"args,omitempty"`
	IncidentID string         `json:"incidentId,omitempty" doc:"Left out, the rules alone decide, although the responder can only act on an open incident"`
	Mode       domain.Mode    `json:"mode" enum:"observe,assist,autonomous"`
}

type PolicyAnswer struct {
	Effect domain.Effect `json:"effect"`
	Why    string        `json:"why"`
	RuleID string        `json:"ruleId"`
}

type beforeInput struct {
	Before int64 `query:"before"`
	Limit  int   `query:"limit" default:"100" minimum:"1" maximum:"500"`
}

// takesAPerson keeps an API token from deciding what runs without anybody's approval, which would be
// approving it. It can edit the other rules, but none that stands in for a person and nothing above one,
// because that can be what holds it back.
func (a *API) takesAPerson(ctx context.Context, have, rules []domain.PolicyRule) error {
	if _, err := person(ctx); err == nil {
		return nil
	}
	kept := 0
	for i, r := range rules {
		if policy.StandsIn(r) {
			kept = i + 1
		}
	}
	if kept == 0 || kept <= len(have) && slices.EqualFunc(have[:kept], rules[:kept], func(a, b domain.PolicyRule) bool { return a.ID == b.ID && a.Says(b) }) {
		return nil
	}
	return huma.Error403Forbidden("only a signed-in person can add or change a rule that lets something run without anybody's approval, or any rule above it, not an API token")
}

func (a *API) registerPolicy() {
	a.registerSuggestions()
	handle(a, domain.RoleViewer, tagPolicy, http.MethodGet, "/policy/rules", "listPolicyRules", "What the responder may do, first match wins", func(ctx context.Context, _ *None) ([]domain.PolicyRule, error) {
		return a.Store.PolicyRules(ctx)
	})
	handleEdit(a, domain.RoleAdmin, tagPolicy, http.MethodPut, "/policy/rules", "replacePolicyRules", "Replace the whole ordered list", func(ctx context.Context, in *ruleEdit[ruleBody]) ([]domain.PolicyRule, error) {
		have, err := a.Store.PolicyRules(ctx)
		if err != nil {
			return nil, err
		}
		if err := checkVersion(in.Version, have, rulesChanged); err != nil {
			return nil, err
		}
		created := map[string]time.Time{}
		for _, r := range have {
			if r.Managed {
				return nil, domain.ErrManaged
			}
			created[r.ID] = r.CreatedAt
		}
		rules := make([]domain.PolicyRule, len(in.Body))
		for i, b := range in.Body {
			rules[i] = b.rule()
			if at, known := created[b.ID]; known {
				rules[i].ID, rules[i].CreatedAt = b.ID, at
			}
			if err := rules[i].Validate(); err != nil {
				return nil, err
			}
		}
		if err := a.takesAPerson(ctx, have, rules); err != nil {
			return nil, err
		}
		err = a.save(ctx, "policy.replace", "policy", func() string { return "" }, "", false, func(ctx context.Context) error { return a.Store.ReplacePolicyRules(ctx, rules) })
		if err != nil {
			return nil, err
		}
		return a.Store.PolicyRules(ctx)
	})
	handle(a, domain.RoleViewer, tagPolicy, http.MethodPost, "/policy/test", "testPolicy", "What would happen to this call", func(ctx context.Context, in *Sent[policyTest]) (PolicyAnswer, error) {
		args, err := json.Marshal(in.Body.Args)
		if err != nil {
			return PolicyAnswer{}, err
		}
		caller := core.ToolCaller{Actor: domain.System, IncidentID: in.Body.IncidentID, Mode: in.Body.Mode}
		if caller.IncidentID != "" {
			caller.Actor.Kind = domain.ActorAgent
		}
		d, err := a.Tools.Preview(ctx, caller, in.Body.Tool, args)
		return PolicyAnswer{Effect: d.Effect, Why: d.Why, RuleID: d.RuleID}, err
	})
	handle(a, domain.RoleViewer, tagPolicy, http.MethodGet, "/tools", "listTools", "Every tool the responder could use now", func(ctx context.Context, _ *None) ([]domain.ToolSpec, error) {
		return a.Tools.List(ctx, core.ToolCaller{Actor: domain.System, Mode: domain.ModeAssist})
	})
	handle(a, domain.RoleViewer, tagPolicy, http.MethodGet, "/toolcalls", "listToolCalls", "Recent actions on every incident", func(ctx context.Context, in *beforeInput) ([]domain.ToolCall, error) {
		before := a.Clock.Now().Add(time.Minute)
		if in.Before > 0 {
			before = time.UnixMilli(in.Before)
		}
		calls, err := a.Store.RecentToolCalls(ctx, before, in.Limit)
		if err != nil {
			return nil, err
		}
		return calls, a.approvalText(ctx, calls)
	})
}

// Responder -------------------------------------------------------------------

type EngineTest struct {
	Reply string `json:"reply"`
}

// camel turns claude-code into ClaudeCode.
func camel(kind string) string {
	var out strings.Builder
	for word := range strings.FieldsFuncSeq(kind, func(r rune) bool { return r == '-' || r == '_' }) {
		out.WriteString(strings.ToUpper(word[:1]) + word[1:])
	}
	return out.String()
}

func (a *API) registerResponder() {
	handle(a, domain.RoleViewer, tagResponder, http.MethodGet, "/responder", "getResponder", "Whether the responder is ready", func(ctx context.Context, _ *None) (core.ResponderStatus, error) {
		return a.Responder.Status(ctx)
	})
	for _, kind := range engines.Providers.With("install") {
		e, _ := engines.Providers.Lookup(kind)
		handle(a, domain.RoleAdmin, tagResponder, http.MethodPost, "/responder/"+kind+"/install", "install"+camel(kind), "Install "+e.Name, func(ctx context.Context, _ *None) (None, error) {
			return None{}, a.Responder.Install(ctx, actor(ctx), kind)
		})
	}
	handle(a, domain.RoleAdmin, tagResponder, http.MethodPost, "/responder/test", "testResponder", "Ask the engine for one short reply", func(ctx context.Context, _ *None) (EngineTest, error) {
		reply, err := a.Responder.TestEngine(ctx)
		return EngineTest{Reply: reply}, err
	})
	handle(a, domain.RoleViewer, tagResponder, http.MethodGet, "/mcp-servers", "listMcpServers", "Extra tool servers", func(ctx context.Context, _ *None) ([]domain.MCPServer, error) {
		return a.Store.MCPServers(ctx)
	})
	type mcpBody struct {
		Slug      string             `json:"slug" pattern:"^[a-z0-9]+(_[a-z0-9]+)*$" maxLength:"32"`
		Name      string             `json:"name" minLength:"1" maxLength:"100"`
		URL       string             `json:"url" format:"uri"`
		Headers   *map[string]string `json:"headers,omitempty" doc:"Left out when editing, the stored ones are kept"`
		Class     domain.ToolClass   `json:"class" enum:"read,operate,write,dangerous"`
		ReadTools []string           `json:"readTools,omitempty"`
		Enabled   *bool              `json:"enabled,omitempty"`
	}
	fill := func(s domain.MCPServer, b mcpBody) domain.MCPServer {
		s.Slug, s.Name, s.URL, s.Class, s.ReadTools, s.Enabled = b.Slug, b.Name, b.URL, b.Class, b.ReadTools, b.Enabled == nil || *b.Enabled
		return s
	}
	handle(a, domain.RoleAdmin, tagResponder, http.MethodPost, "/mcp-servers", "createMcpServer", "Connect a tool server", func(ctx context.Context, in *Sent[mcpBody]) (*domain.MCPServer, error) {
		return a.MCP.Put(ctx, actor(ctx), fill(domain.MCPServer{}, in.Body), in.Body.Headers)
	})
	handle(a, domain.RoleAdmin, tagResponder, http.MethodPut, "/mcp-servers/{id}", "updateMcpServer", "Change a tool server", func(ctx context.Context, in *ByIDSent[mcpBody]) (*domain.MCPServer, error) {
		s, err := a.Store.MCPServer(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		return a.MCP.Put(ctx, actor(ctx), fill(s, in.Body), in.Body.Headers)
	})
	handle(a, domain.RoleAdmin, tagResponder, http.MethodDelete, "/mcp-servers/{id}", "deleteMcpServer", "Disconnect a tool server", func(ctx context.Context, in *ByID) (None, error) {
		return None{}, a.MCP.Delete(ctx, actor(ctx), in.ID)
	})
	handle(a, domain.RoleAdmin, tagResponder, http.MethodGet, "/mcp-servers/{id}/tools", "listMcpServerTools", "What a tool server offers", func(ctx context.Context, in *ByID) ([]domain.ToolSpec, error) {
		return a.MCP.Tools(ctx, in.ID)
	})
}
