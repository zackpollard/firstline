package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/plugin/content"
	plugins "github.com/zackpollard/firstline/internal/plugin/service"
)

// signing says whether an operation takes a passkey from somebody who turned that on. An admin's session
// could otherwise change what may act, or who, until nothing asks any more.
type signing struct {
	// when is nil for what never asks here.
	when func(ctx context.Context, a *API, in any) (bool, error)
	// about names what the operation is for, where the path and the name in the request don't.
	about func(ctx context.Context, a *API, in any) (string, error)
	// always asks everybody who has a passkey here, also with the switch off.
	always bool
	// why it never asks. It's for whoever reads this list.
	why string
}

func on[I any, T any](f func(ctx context.Context, a *API, in *I) (T, error)) func(context.Context, *API, any) (T, error) {
	return func(ctx context.Context, a *API, in any) (T, error) { return f(ctx, a, in.(*I)) }
}

func yes(context.Context, *API, any) (bool, error) { return true, nil }

func never(why string) signing { return signing{why: why} }

var (
	asks       = signing{when: yes}
	asksPerson = signing{when: yes, about: on(func(ctx context.Context, a *API, in *ByID) (string, error) { return a.whose(ctx, in.ID) })}
)

const (
	takesAway  = "takes something away, which must never be harder"
	asksItself = "the service asks, because only it knows what would run"
	noAction   = "nothing acts because of it, or only as the rules allow"
	theRoom    = "part of working on an incident. What acts there goes through the rules"
	watches    = "says what's watched and who hears of it"
	looks      = "only looks, at what an admin has set up"
)

// signed has every operation that writes. Ask for whatever could let something act, or let another account
// say yes, without this person's touch. handle refuses to register one that isn't here.
var signed = map[string]signing{
	// Who may act.
	"createUser": {when: yes, about: on(func(_ context.Context, _ *API, in *Sent[userCreate]) (string, error) {
		return in.Body.Name + " (" + in.Body.Email + ")", nil
	})},
	"updateUser": {when: yes, about: on(func(ctx context.Context, a *API, in *ByIDSent[userEdit]) (string, error) {
		return a.whose(ctx, in.ID)
	})},
	"unlinkSso":        asksPerson,
	"removePasskeys":   asksPerson,
	"createToken":      asks,
	"askForNewPasskey": asks,
	"removePasskey":    asks,
	"signApprovals": {when: yes, always: true, about: on(func(_ context.Context, _ *API, in *Sent[passkeyApprovals]) (string, error) {
		if in.Body.On {
			return "on", nil
		}
		return "off", nil
	})},
	"tryPasskey":         {when: yes, always: true},
	"addPasskey":         never("only takes an answer to askForNewPasskey"),
	"renamePasskey":      never(noAction),
	"updateMe":           never("a name, a time zone and hours"),
	"changePassword":     never("takes the current password, or a recent sign-in for the first one"),
	"endSession":         never(takesAway),
	"deleteUser":         never(takesAway),
	"revokeToken":        never(takesAway),
	"replacePolicyRules": asks,
	"approveSuggestedRule": {when: yes, about: on(func(ctx context.Context, a *API, in *ByIDSent[approveRuleBody]) (string, error) {
		if in.Body.Rule != nil {
			return in.Body.Rule.Name, nil
		}
		return a.suggested(ctx, in.ID)
	})},
	"previewSuggestedRule": never(looks),
	"declineSuggestedRule": never(noAction),
	"testPolicy":           never(looks),
	"createMcpServer":      asks,
	"updateMcpServer":      asks,
	"deleteMcpServer":      never(takesAway),
	"putRequests":          asks,
	"tryRequest":           asks,
	"testSecretStore":      never(looks),
	"putSecret":            asks,
	"deleteSecret":         never(takesAway),
	"createRepository":     asks,
	"updateRepository":     asks,
	"deleteRepository":     never(takesAway),
	"testRepository":       never(looks),
	"startGitHubApp":       never("connects nothing. convertGitHubApp does"),
	"convertGitHubApp":     asks,
	"installGitHubApp":     asks,
	"checkGitHubApp":       asks, // it also connects an installation that it finds
	"disconnectGitHubApp":  never(takesAway),
	// A look runs the code once. Without the lock around it, that's as much as installing it.
	"lookAtPlugin": {when: on(func(ctx context.Context, a *API, _ *Sent[pluginLookBody]) (bool, error) {
		lock, err := a.Plugins.Lock(ctx)
		return lock.Allowed, err
	}), about: on(func(_ context.Context, _ *API, in *Sent[pluginLookBody]) (string, error) {
		return pluginNamed(in.Body.File), nil
	})},
	"installPlugin": {when: yes, about: on(func(_ context.Context, _ *API, in *Sent[plugins.Order]) (string, error) {
		return pluginNamed(in.Body.File), nil
	})},
	"updatePlugin": {when: yes, about: on(func(ctx context.Context, a *API, in *ByIDSent[pluginUpdate]) (string, error) {
		return a.plugin(ctx, in.ID)
	})},
	"revertPlugin": {when: yes, about: on(func(ctx context.Context, a *API, in *ByIDSent[pluginBack]) (string, error) {
		return a.plugin(ctx, in.ID)
	})},
	"switchPlugin": {when: on(func(_ context.Context, _ *API, in *ByIDSent[pluginSwitch]) (bool, error) {
		return in.Body.Enabled, nil
	}), about: on(func(ctx context.Context, a *API, in *ByIDSent[pluginSwitch]) (string, error) {
		return a.plugin(ctx, in.ID)
	})},
	// What stays of one that's off counts again.
	"removePlugin": {when: on(func(ctx context.Context, a *API, in *pluginRemoval) (bool, error) {
		p, err := a.Plugins.Get(ctx, in.ID)
		if errors.Is(err, domain.ErrNotFound) {
			return false, nil
		}
		return err == nil && !p.Enabled, err
	}), about: on(func(ctx context.Context, a *API, in *pluginRemoval) (string, error) {
		return a.plugin(ctx, in.ID)
	})},
	"putPluginLock": {when: on(func(_ context.Context, _ *API, in *Sent[pluginLockChange]) (bool, error) {
		return in.Body.Allowed, nil
	})},
	"createRunnerToken":   asks,
	"withdrawRunnerToken": never(takesAway),
	"revokeRunner":        never(takesAway),
	"deleteRunner":        never(takesAway),
	"testResponder":       never("asks the engine for one word"),
	"installClaudeCode":   never("fetches the program. The settings say whether it's used"),
	"installCodex":        never("fetches the program. The settings say whether it's used"),
	// What another server gets sent, whatever the rules say about it.
	"updateSettings": {when: on(func(_ context.Context, _ *API, in *settingsInput) (bool, error) {
		return in.Section == "responder" || in.Section == "publish", nil
	}), about: on(func(_ context.Context, _ *API, in *settingsInput) (string, error) { return in.Section, nil })},
	"createMonitor": {when: on(func(_ context.Context, _ *API, in *Sent[monitorBody]) (bool, error) {
		return sendsMore(in.Body.Config), nil
	})},
	"updateMonitor": {when: on(func(_ context.Context, _ *API, in *ByIDSent[monitorBody]) (bool, error) {
		return sendsMore(in.Body.Config), nil
	})},
	"tryMonitor": {when: on(func(_ context.Context, _ *API, in *Sent[tryMonitorBody]) (bool, error) {
		return sendsMore(in.Body.Config), nil
	})},
	"importMonitors": {when: on(func(_ context.Context, _ *API, in *Sent[monitorImports]) (bool, error) {
		return slices.ContainsFunc(in.Body.Monitors, func(m core.MonitorImport) bool { return sendsMore(m.Config) }), nil
	}), about: on(func(_ context.Context, _ *API, in *Sent[monitorImports]) (string, error) {
		return fmt.Sprint(len(in.Body.Monitors)), nil
	})},
	"createChannel": {when: on(func(ctx context.Context, a *API, in *ByIDSent[channelBody]) (bool, error) {
		return a.adminsAddress(ctx, in.ID, in.Body)
	}), about: on(func(ctx context.Context, a *API, in *ByIDSent[channelBody]) (string, error) {
		return a.whose(ctx, in.ID)
	})},
	"updateChannel": {when: on(func(ctx context.Context, a *API, in *ByIDSent[channelBody]) (bool, error) {
		ch, err := a.Store.Channel(ctx, in.ID)
		if errors.Is(err, domain.ErrNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return a.adminsAddress(ctx, ch.UserID, in.Body)
	})},
	"decideToolCall": never(asksItself),
	"runTool":        never(asksItself),
	"deleteGrant":    never(takesAway),
	"correctOutcome": {when: yes, about: on(func(ctx context.Context, a *API, in *ByIDSent[outcomeBody]) (string, error) {
		c, err := a.Store.ToolCall(ctx, in.ID)
		return c.Tool + " " + in.Body.Outcome, err
	})},
	"editExperience":        never("text for the responder, which grants nothing"),
	"acceptExperience":      never("text for the responder, which grants nothing"),
	"createWebhook":         asks,
	"deleteSubscription":    never(takesAway),
	"publishNow":            never(noAction),
	"useMonitors":           never("they run since they were added, and count from here on"),
	"runMonitor":            never("does once what it does all the time"),
	"rotateMonitor":         never(watches),
	"deleteMonitor":         never(takesAway),
	"setPingKey":            never(watches),
	"previewImport":         never("reads what another tool watches"),
	"previewImportFile":     never("reads what another tool watches"),
	"createSource":          never(watches),
	"updateSource":          never(watches),
	"rotateSource":          never(watches),
	"deleteSource":          never(takesAway),
	"updateChecks":          never(watches),
	"replaceCheckRules":     never(watches),
	"deleteCheck":           never(takesAway),
	"linkChat":              never("the account proves itself in the app"),
	"findChatRooms":         never(looks),
	"deleteChannel":         never(takesAway),
	"testChannel":           never("sends a test to where pages go"),
	"sendPasskeyLink":       never("sends a link to where pages go"),
	"planNightTest":         never("sends a test to where pages go"),
	"cancelNightTest":       never(takesAway),
	"startPairing":          never("a phone gets pages and can acknowledge them, and approves nothing"),
	"cancelPairing":         never(takesAway),
	"createGroup":           never(watches),
	"updateGroup":           never(watches),
	"deleteGroup":           never(takesAway),
	"createComponent":       never(watches),
	"updateComponent":       never(watches),
	"deleteComponent":       never(takesAway),
	"overrideComponent":     never(watches),
	"scheduleMaintenance":   never(watches),
	"updateMaintenance":     never(watches),
	"startMaintenance":      never(watches),
	"completeMaintenance":   never(watches),
	"cancelMaintenance":     never(watches),
	"postMaintenanceUpdate": never(watches),
	"createRota":            never(watches),
	"updateRota":            never(watches),
	"deleteRota":            never(watches),
	"addRotaOverride":       never(watches),
	"deleteRotaOverride":    never(watches),
	"createEscalation":      never(watches),
	"updateEscalation":      never(watches),
	"deleteEscalation":      never(watches),
	"openIncident":          never(theRoom),
	"updateIncident":        never(theRoom),
	"setIncidentStatus":     never(theRoom),
	"reopenIncident":        never(theRoom),
	"mergeIncidents":        never(theRoom),
	"separateIncident":      never(theRoom),
	"setIncidentOwner":      never(theRoom),
	"setIncidentComponent":  never(theRoom),
	"postUpdate":            never(theRoom),
	"editUpdate":            never(theRoom),
	"addNote":               never(theRoom),
	"setPostmortem":         never(theRoom),
	"sendMessage":           never(theRoom),
	"startRun":              never(theRoom),
	"stopRun":               never(theRoom),
	"answerQuestion":        never(theRoom),
	"pageSomeone":           never(theRoom),
	"ackPage":               never(theRoom),
	"recordChange":          never(noAction),
	"createRunbook":         never("text for people and the responder, which grants nothing"),
	"updateRunbook":         never("text for people and the responder, which grants nothing"),
	"deleteRunbook":         never(takesAway),
	"confirmMemory":         never("text for the responder, which grants nothing"),
	"retireMemory":          never(takesAway),
	"createMemory":          never("text for the responder, which grants nothing"),
	"updateMemory":          never("text for the responder, which grants nothing"),
	"deleteMemory":          never(takesAway),
}

// sendsMore reports whether a monitor does more than look at an address. It asks nobody, at any address
// that Firstline reaches, so its request could change something.
func sendsMore(c domain.MonitorConfig) bool {
	switch strings.ToUpper(c.Method) {
	case "", http.MethodGet, http.MethodHead:
	default:
		return true
	}
	if c.Request != "" { // what an app report sends is one of the stored requests, with its key
		return true
	}
	for _, v := range c.Headers {
		if strings.Contains(v, "{{") { // a stored secret
			return true
		}
	}
	return false
}

// adminsAddress reports whether a channel sends to an address that an admin chose, which can also be a
// private one. Everybody else's can't, and the other kinds know where they send to.
func (a *API) adminsAddress(ctx context.Context, owner string, b channelBody) (bool, error) {
	e, ok := channels.Providers.Lookup(string(b.Kind))
	if !ok || len(b.Config) == 0 {
		return false, nil
	}
	// The address of a webhook can hold its key, and then the field says that it's a secret.
	if !slices.ContainsFunc(e.Fields, func(f integration.Field) bool { return f.Type == "url" }) && !hasAddress(b.Config) {
		return false, nil
	}
	u, err := a.Store.User(ctx, owner)
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	return u.Role == domain.RoleAdmin, err
}

func hasAddress(config json.RawMessage) bool {
	var v any
	return json.Unmarshal(config, &v) == nil && addressIn(v)
}

func addressIn(v any) bool {
	switch v := v.(type) {
	case string:
		text := strings.ToLower(v)
		return strings.Contains(text, "http:") || strings.Contains(text, "https:")
	case map[string]any:
		for _, value := range v {
			if addressIn(value) {
				return true
			}
		}
	case []any:
		return slices.ContainsFunc(v, addressIn)
	}
	return false
}

// whose is a person's name for somebody who's asked about them.
func (a *API) whose(ctx context.Context, userID string) (string, error) {
	u, err := a.Store.User(ctx, userID)
	return u.Name + " (" + userID + ")", err
}

// suggested is the name of the rule that the responder suggested.
func (a *API) suggested(ctx context.Context, id string) (string, error) {
	list, err := a.Tools.Suggestions(ctx, core.SuggestionQuery{Open: true})
	for _, v := range list {
		if v.ID == id {
			return v.Rule.Name, err
		}
	}
	return "", err // and then it says itself what became of it
}

// pluginNamed is what a plugin calls itself, with its version. Nothing gets installed from a file that can't be read.
func pluginNamed(text string) string {
	f, err := content.Read([]byte(text))
	if err != nil {
		return ""
	}
	return f.Name + " " + f.Version
}

func (a *API) plugin(ctx context.Context, id string) (string, error) {
	p, err := a.Plugins.Get(ctx, id)
	if errors.Is(err, domain.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return p.Name, nil
}

// signingOf is the operation's place in the list. Whoever adds one has to decide.
func signingOf[I any](id, method string) signing {
	if method == http.MethodGet {
		return signing{}
	}
	s, ok := signed[id]
	if !ok {
		panic(id + " writes and isn't in signed.go: say whether it takes a passkey")
	}
	if s.when != nil {
		if field := unsaid(reflect.TypeFor[I](), nil); field != "" {
			panic(id + " would ask for a passkey without saying what's in " + field)
		}
	}
	return s
}

// said is what the API's description says about that.
func (s signing) said() string {
	switch {
	case s.always:
		return "Asks for your passkey."
	case s.when != nil || s.why == asksItself:
		return "May ask for the passkey of somebody who turned that on."
	}
	return ""
}

// unsaid finds a field of a request that its JSON leaves out. The person would agree to something else than
// what's done then.
func unsaid(t reflect.Type, seen []reflect.Type) string {
	switch t {
	case reflect.TypeFor[time.Time](), reflect.TypeFor[json.RawMessage]():
		return ""
	}
	if slices.Contains(seen, t) {
		return ""
	}
	seen = append(seen, t)
	switch k := t.Kind(); {
	case k == reflect.Pointer:
		return unsaid(t.Elem(), seen)
	case t.Implements(reflect.TypeFor[json.Marshaler]()):
		return t.String()
	case k == reflect.Slice || k == reflect.Array || k == reflect.Map:
		return unsaid(t.Elem(), seen)
	case k == reflect.Struct:
		for f := range t.Fields() {
			if !f.IsExported() || f.Tag.Get("json") == "-" {
				return t.String() + "." + f.Name
			}
			if in := unsaid(f.Type, seen); in != "" {
				return in
			}
		}
	}
	return ""
}

// agreed makes sure that a person who confirms with a passkey has agreed to this request. A token has
// nobody who could.
func (a *API) agreed(ctx context.Context, s signing, op huma.Operation, in any) (context.Context, error) {
	p := auth.From(ctx)
	if s.when == nil || p == nil || p.User == nil || p.Token != nil {
		return ctx, nil
	}
	must := a.Accounts.MustSign
	if s.always {
		must = a.Accounts.CanSign
	}
	if asked, err := must(ctx, p.User.ID); err != nil || !asked {
		return ctx, err
	}
	if asked, err := s.when(ctx, a, in); err != nil || !asked {
		return ctx, err
	}
	what, _, _ := strings.Cut(op.Summary, ". ")
	about, path := named(in)
	if s.about != nil {
		var err error
		if about, err = s.about(ctx, a, in); err != nil {
			return ctx, err
		}
	}
	if about != "" {
		what += ": " + domain.Visible(about)
	}
	for name, value := range path {
		op.Path = strings.ReplaceAll(op.Path, "{"+name+"}", url.PathEscape(value))
	}
	body, err := json.Marshal([]any{op.OperationID, in})
	if err != nil {
		return ctx, err
	}
	return a.Accounts.Confirm(ctx, what+"\n"+op.Method+" "+op.Path, body)
}

// named finds the name in a request's body and what goes into its path.
func named(in any) (name string, path map[string]string) {
	v := reflect.ValueOf(in).Elem()
	path = map[string]string{}
	for f, value := range v.Fields() {
		if of, ok := value.Interface().(ByID); ok {
			path["id"] = of.ID
		}
		if key := f.Tag.Get("path"); key != "" {
			path[key] = fmt.Sprint(value)
		}
		if f.Name == "Body" && value.Kind() == reflect.Struct {
			if n := value.FieldByName("Name"); n.IsValid() && n.Kind() == reflect.String {
				name = n.String()
			}
		}
	}
	return name, path
}
