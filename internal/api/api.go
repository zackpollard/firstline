// Package api is Firstline's HTTP surface. Every console operation is registered
// here with its types, which is also what generates the OpenAPI document and the
// web app's client.
package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/config"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	plugins "github.com/zackpollard/firstline/internal/plugin/service"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
)

// Deps is what the API needs. Reads go straight to the store. Writes go through
// the service that owns the data.
type Deps struct {
	Requests       *requests.Service
	Plugins        *plugins.Service
	Box            *secretbox.Box
	TestRepository func(context.Context, domain.Repository) error
	ConfigProblem  func() string
	ConfigSkipped  func() string
	// MonitorConfig writes monitors as text for a config file, or all without any IDs.
	MonitorConfig func(ctx context.Context, ids []string) (string, error)
	Config        *config.Config
	Clock         clock.Clock
	Log           *slog.Logger
	Store         *store.Store
	Publisher     core.Publisher
	Signals       core.SignalSink
	Settings      core.SettingsReader

	Incidents    core.Incidents
	Projector    core.Projector
	Pager        core.Pager
	Tools        core.Tools
	Policy       core.Policy
	Conversation core.Conversation

	Accounts    Accounts
	Maintenance MaintenanceService
	Monitors    MonitorService
	Sources     SourceService
	Channels    ChannelService
	OnCall      OnCallService
	RunnerAdmin RunnerAdmin
	Responder   ResponderAdmin
	MCP         MCPAdmin
	Vault       Vault
	Publish     PublishService
	Subscribers SubscriberService
	Uptime      UptimeService
}

type API struct {
	Deps
	huma huma.API
}

const (
	tagAuth       = "Sign-in"
	tagComponents = "Components"
	tagSignals    = "Signals"
	tagIncidents  = "Incidents"
	tagRoom       = "Incident room"
	tagPaging     = "Paging"
	tagRunners    = "Runners"
	tagPolicy     = "Policy"
	tagResponder  = "Responder"
	tagKnowledge  = "Knowledge"
	tagAdmin      = "Administration"
)

// New registers every operation on mux under /api/v1.
func New(mux *http.ServeMux, deps Deps) *API {
	cfg := huma.DefaultConfig("Firstline", "1")
	cfg.OpenAPIPath, cfg.DocsPath, cfg.SchemasPath = "/api/openapi", "", "/api/schemas"
	cfg.CreateHooks = nil // no $schema fields in responses
	cfg.Components.Schemas = huma.NewMapRegistry("#/components/schemas/", schemaName)
	cfg.Transformers = append(cfg.Transformers, noNulls, noEcho, versionHeaders)
	cfg.Components.SecuritySchemes = map[string]*huma.SecurityScheme{
		"session": {Type: "apiKey", In: "cookie", Name: "firstline_session"},
		"token":   {Type: "http", Scheme: "bearer"},
	}
	a := &API{Deps: deps, huma: humago.New(mux, cfg)}
	a.registerAuth()
	a.registerPasskeys()
	a.registerComponents()
	a.registerSignals()
	a.registerMonitorImports()
	a.registerIncidents()
	a.registerRoom()
	a.registerPaging()
	a.registerRunners()
	a.registerPlugins()
	a.registerPolicy()
	a.registerResponder()
	a.registerRepositories()
	a.registerIntegrations()
	a.registerRequests()
	a.registerKnowledge()
	a.registerAdmin()
	a.documentVersions()
	a.OpenAPI().Components.Schemas.Schema(reflect.TypeFor[auth.PasskeyAsk](), true, "") // no operation returns it when all is well
	schemas := a.OpenAPI().Components.Schemas.Map()
	// Not enums, because plugins add kinds while Firstline runs, and what another version left behind
	// has to get through. The services say what's wrong with one that isn't there.
	examples := func(schema, property string, values []any) { schemas[schema].Properties[property].Examples = values }
	examples("SourceCreate", "kind", domain.SourceKinds())
	examples("Source", "kind", append(domain.SourceKinds(), string(domain.SourceBuiltin)))
	examples("Channel", "kind", domain.ChannelKinds())
	examples("ChannelBody", "kind", domain.ChannelKinds())
	examples("PageDelivery", "channelKind", domain.ChannelKinds())
	examples("PublishTarget", "kind", domain.TargetKinds())
	examples("ResponderSettings", "engine", domain.EngineKinds())
	examples("SecretStore", "kind", domain.SecretStoreKinds())
	// MarshalJSON also exposes the effective impact.
	component := a.OpenAPI().Components.Schemas.Map()["IncidentComponent"]
	component.Properties["impact"] = component.Properties["checkImpact"]
	component.Required = append(component.Required, "impact")
	// Huma's reference to an object omits the null sent for an unmerged incident.
	incident := schemas["Incident"].Properties
	incident["mergedInto"] = &huma.Schema{AnyOf: []*huma.Schema{incident["mergedInto"], {Type: huma.TypeNull}}}
	// The same for the report of a try that found no answer to read.
	tried := schemas["TryMonitorAnswer"].Properties
	tried["report"] = &huma.Schema{AnyOf: []*huma.Schema{tried["report"], {Type: huma.TypeNull}}}
	delete(a.OpenAPI().Components.Schemas.Map()["ErrorDetail"].Properties, "value") // see noEcho
	schemas["ErrorModel"].Properties["signInAgain"] = &huma.Schema{Type: huma.TypeBoolean, Description: "Signing in again is all it takes to be allowed this"}
	schemas["ErrorModel"].Properties["passkey"] = &huma.Schema{Ref: "#/components/schemas/PasskeyAsk"}
	for _, schema := range a.OpenAPI().Components.Schemas.Map() {
		for _, p := range schema.Properties {
			// Huma marks these nullable but leaves null out of the values it allows.
			if p.Nullable && len(p.Enum) > 0 && !slices.Contains(p.Enum, nil) {
				p.Enum = append(p.Enum, nil)
			}
		}
	}
	return a
}

// OpenAPI is the generated document.
func (a *API) OpenAPI() *huma.OpenAPI { return a.huma.OpenAPI() }

// anyone marks operations that need no sign-in.
const anyone domain.Role = ""

// Reply wraps a response body.
type Reply[T any] struct{ Body T }

// None is an empty input or a 204 reply.
type None struct{}

// Sent is an input that is only a JSON body.
type Sent[T any] struct{ Body T }

type ByID struct {
	ID string `path:"id" maxLength:"64"`
}

// ByIDSent is an object's ID and a JSON body.
type ByIDSent[T any] struct {
	ID   string `path:"id" maxLength:"64"`
	Body T
}

// handle registers one operation. It checks the role, and turns domain errors
// into HTTP ones. A handler that returns None replies 204.
func handle[I, O any](a *API, role domain.Role, tag, method, path, id, summary string, h func(ctx context.Context, in *I) (O, error)) {
	op := huma.Operation{OperationID: id, Method: method, Path: "/api/v1" + path, Summary: summary, Tags: []string{tag}, MaxBodyBytes: 1 << 20}
	if role != anyone {
		op.Security = []map[string][]string{{"session": {}}, {"token": {}}}
		op.Description = "Needs the " + string(role) + " role."
	}
	guard := func(ctx context.Context) error {
		if role == anyone {
			return nil
		}
		p := auth.From(ctx)
		if p == nil {
			return huma.Error401Unauthorized("sign in first")
		}
		if !p.Can(role) {
			return huma.Error403Forbidden("this needs the " + string(role) + " role")
		}
		return nil
	}
	sign := signingOf[I](id, method)
	op.Description = strings.TrimSpace(op.Description + " " + sign.said())
	do := func(ctx context.Context, in *I) (out O, err error) {
		if err := guard(ctx); err != nil {
			return out, err
		}
		agreed, err := a.agreed(ctx, sign, op, in)
		if err == nil && method != http.MethodGet && a.Accounts != nil {
			err = a.Accounts.Unanswered(ctx)
		}
		if err == nil {
			out, err = h(agreed, in)
		}
		if err == nil {
			a.announce(ctx, method, path, id)
		}
		return out, a.httpError(ctx, id, err)
	}
	var zero O
	if _, empty := any(zero).(None); empty {
		op.DefaultStatus = http.StatusNoContent
		huma.Register(a.huma, op, func(ctx context.Context, in *I) (*struct{}, error) {
			_, err := do(ctx, in)
			return nil, err
		})
		return
	}
	huma.Register(a.huma, op, func(ctx context.Context, in *I) (*Reply[O], error) {
		out, err := do(ctx, in)
		if err != nil {
			return nil, err
		}
		return &Reply[O]{Body: out}, nil
	})
}

// People, rotas, sources and the like are written by their own packages, which don't
// say so. Other open consoles need to hear.
var announced = regexp.MustCompile(`^/(users|me/passkeys|channels|rotas|escalation|runner-tokens|runners|sources|monitors|tokens|secrets|webhooks)\b`)

func (a *API) announce(ctx context.Context, method, path, operation string) {
	if method == http.MethodGet || !announced.MatchString(path) || strings.HasSuffix(path, "/test") || strings.HasSuffix(path, "/run") || strings.HasSuffix(path, "/try") {
		return
	}
	if err := a.Publisher.Publish(ctx, core.EventSettingsChanged, "", "", map[string]string{"operation": operation}); err != nil {
		a.Log.WarnContext(ctx, "couldn't tell open consoles about a change", "operation", operation, "error", err)
	}
}

var errNotBuilt = errors.New("not built yet")

// refusal is a problem that the person can do something about.
type refusal struct {
	huma.ErrorModel
	SignInAgain bool             `json:"signInAgain,omitempty"`
	Passkey     *auth.PasskeyAsk `json:"passkey,omitempty"`
}

func refuse(detail string) *refusal {
	return &refusal{ErrorModel: huma.ErrorModel{Status: http.StatusForbidden, Title: http.StatusText(http.StatusForbidden), Detail: detail}}
}

func (a *API) httpError(ctx context.Context, op string, err error) error {
	if err == nil {
		return nil
	}
	var invalid *domain.InvalidError
	var conflict *domain.ConflictError
	var already huma.StatusError
	var needs *core.NeedsPasskey
	if errors.As(err, &needs) {
		var ask auth.PasskeyAsk
		if ask, err = a.Accounts.AskToSign(ctx, needs); err == nil {
			no := refuse("this needs your passkey")
			no.Passkey = &ask
			return no
		}
	}
	switch {
	case errors.As(err, &already):
		return err
	case errors.As(err, &invalid):
		return huma.Error422UnprocessableEntity(invalid.Error(), &huma.ErrorDetail{Location: "body." + invalid.Field, Message: invalid.Message})
	case errors.Is(err, domain.ErrNotFound):
		return huma.Error404NotFound("not found")
	case errors.Is(err, domain.ErrManaged):
		return huma.Error409Conflict("this comes from your config files, so change it there")
	case errors.As(err, &conflict):
		return huma.Error409Conflict(conflict.Message)
	case errors.Is(err, domain.ErrConflict):
		return huma.Error409Conflict("it clashes with something that already exists, or it changed since you loaded it")
	case errors.Is(err, domain.ErrSignInAgain):
		no := refuse("this needs a sign-in from the last ten minutes, so sign in again")
		no.SignInAgain = true
		return no
	case errors.Is(err, domain.ErrForbidden):
		return huma.Error403Forbidden("not allowed")
	case errors.Is(err, errNotBuilt):
		return huma.Error501NotImplemented("not built yet")
	case errors.Is(err, context.Canceled):
		return huma.NewError(499, "the request was cancelled")
	}
	a.Log.ErrorContext(ctx, "request failed", "operation", op, "error", err)
	return huma.Error500InternalServerError("something went wrong; the server log has the details")
}

// actor is who is making the request.
func actor(ctx context.Context) domain.Actor { return auth.From(ctx).Actor() }

// person is the signed-in user, for operations a token must not do.
func person(ctx context.Context) (*domain.User, error) {
	p := auth.From(ctx)
	if p == nil || p.User == nil || p.Token != nil {
		return nil, huma.Error403Forbidden("only a signed-in person can do this, not an API token")
	}
	return p.User, nil
}

// adminPerson guards what even an admin token must not do, such as creating
// someone who could approve actions.
func adminPerson(ctx context.Context) error {
	_, err := person(ctx)
	return err
}
