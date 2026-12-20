package api

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

// The interfaces below are implemented by the package named in each comment.

// Accounts is auth.Service.
type Accounts interface {
	SetupNeeded(ctx context.Context) (bool, error)
	// Setup creates the first admin. It needs the setup token and works once.
	Setup(ctx context.Context, setupToken string, user domain.User, password string) (*domain.User, error)
	// Login checks a password and returns the session cookie to set.
	Login(ctx context.Context, email, password, userAgent, remoteAddr string) (*domain.User, *http.Cookie, error)
	// Logout ends a session and returns the cookie that clears it.
	Logout(ctx context.Context, sessionID string) (*http.Cookie, error)
	SetPassword(ctx context.Context, userID, current, next string) error
	// ResetPassword is for admins; it ends the user's sessions.
	ResetPassword(ctx context.Context, by domain.Actor, userID, next string) error
	CreateUser(ctx context.Context, by domain.Actor, user domain.User, password string) (*domain.User, error)
	UpdateUser(ctx context.Context, by domain.Actor, user domain.User) (*domain.User, error)
	DeleteUser(ctx context.Context, by domain.Actor, userID string) error
	UnlinkSSO(ctx context.Context, by domain.Actor, userID string) (*domain.User, error)
	Sessions(ctx context.Context, userID string) ([]domain.Session, error)
	EndSession(ctx context.Context, userID, sessionID string) error
	Tokens(ctx context.Context) ([]domain.APIToken, error)
	CreateToken(ctx context.Context, by domain.Actor, name string, scope domain.TokenScope, expiresAt *time.Time) (*domain.APIToken, string, error)
	RevokeToken(ctx context.Context, by domain.Actor, tokenID string) error
}

// MaintenanceService is incident.Maintenance.
type MaintenanceService interface {
	Schedule(ctx context.Context, by domain.Actor, m domain.Maintenance) (*domain.Maintenance, error)
	Edit(ctx context.Context, by domain.Actor, m domain.Maintenance) (*domain.Maintenance, error)
	StartNow(ctx context.Context, by domain.Actor, maintenanceID string) (*domain.Maintenance, error)
	Complete(ctx context.Context, by domain.Actor, maintenanceID string) (*domain.Maintenance, error)
	Cancel(ctx context.Context, by domain.Actor, maintenanceID string) (*domain.Maintenance, error)
	PostUpdate(ctx context.Context, by domain.Actor, maintenanceID, body string) (*domain.Update, error)
}

// UptimeService is status.Service.
type UptimeService interface {
	Uptime(ctx context.Context, days int, componentIDs ...string) ([]domain.Uptime, error)
}

// SourceService is ingest.Service.
type SourceService interface {
	// Create returns the source and the URL to give the tool, which is shown once.
	Create(ctx context.Context, by domain.Actor, kind domain.SourceKind, name string, config json.RawMessage) (*domain.Source, string, error)
	Update(ctx context.Context, by domain.Actor, sourceID string, name *string, config json.RawMessage, enabled *bool) (*domain.Source, error)
	Rotate(ctx context.Context, by domain.Actor, sourceID string) (url string, err error)
	Delete(ctx context.Context, by domain.Actor, sourceID string) error
}

// MonitorService is monitor.Service.
type MonitorService interface {
	List(ctx context.Context) ([]domain.Monitor, error)
	// Create returns the monitor and, for heartbeats, the URL to ping.
	Create(ctx context.Context, by domain.Actor, m domain.Monitor, check CheckSettings) (*domain.Monitor, string, error)
	Update(ctx context.Context, by domain.Actor, m domain.Monitor) (*domain.Monitor, error)
	Rotate(ctx context.Context, by domain.Actor, monitorID string) (url string, err error)
	RunNow(ctx context.Context, monitorID string) (*domain.Monitor, error)
	Delete(ctx context.Context, by domain.Actor, monitorID string) error
}

// CheckSettings is how a check counts towards a component.
type CheckSettings struct {
	ComponentID  *string        `json:"componentId,omitempty"`
	Impact       *domain.Impact `json:"impact,omitempty" enum:"none,degraded,outage"`
	GraceSeconds *int64         `json:"graceSeconds,omitempty" minimum:"0" maximum:"86400"`
}

// ChannelService is paging.Channels.
type ChannelService interface {
	Kinds() []ChannelKindInfo
	ForUser(ctx context.Context, userID string) ([]domain.Channel, error)
	Create(ctx context.Context, by domain.Actor, ch domain.Channel, config json.RawMessage) (*domain.Channel, error)
	// Update keeps the stored configuration when config is empty.
	Update(ctx context.Context, by domain.Actor, ch domain.Channel, config json.RawMessage) (*domain.Channel, error)
	Delete(ctx context.Context, by domain.Actor, channelID string) error
	// Test sends a test message and reports the provider's answer.
	Test(ctx context.Context, channelID string) error
	WebPushKey(ctx context.Context) (string, error)
}

// ChannelKindInfo lets the console build a form for a channel.
type ChannelKindInfo struct {
	Kind        domain.ChannelKind `json:"kind"`
	Name        string             `json:"name"`
	Description string             `json:"description"`
	CanAck      bool               `json:"canAck" doc:"Can acknowledge from the notification itself"`
	Available   bool               `json:"available" doc:"False when the server lacks settings it needs, such as SMTP"`
	Unavailable string             `json:"unavailable,omitempty"`
	Fields      []ChannelField     `json:"fields"`
}

type ChannelField struct {
	Name     string   `json:"name"`
	Label    string   `json:"label"`
	Help     string   `json:"help,omitempty"`
	Type     string   `json:"type" enum:"text,secret,url,email,phone,number,boolean,select"`
	Options  []string `json:"options,omitempty"`
	Default  string   `json:"default,omitempty"`
	Required bool     `json:"required"`
}

// OnCallService is paging.Service.
type OnCallService interface {
	// Now says who would be paged at each step of each policy right now.
	Now(ctx context.Context) ([]OnCallNow, error)
	PutRota(ctx context.Context, by domain.Actor, r domain.Rota) (*domain.Rota, error)
	DeleteRota(ctx context.Context, by domain.Actor, rotaID string) error
	AddOverride(ctx context.Context, by domain.Actor, o domain.RotaOverride) (*domain.RotaOverride, error)
	DeleteOverride(ctx context.Context, by domain.Actor, overrideID string) error
	PutPolicy(ctx context.Context, by domain.Actor, p domain.EscalationPolicy) (*domain.EscalationPolicy, error)
	DeletePolicy(ctx context.Context, by domain.Actor, policyID string) error
}

type OnCallNow struct {
	PolicyID string       `json:"policyId"`
	Steps    []OnCallStep `json:"steps"`
	// HeldUntil is set when nobody in the policy is in hours.
	HeldUntil *time.Time `json:"heldUntil"`
}

type OnCallStep struct {
	People []OnCallPerson `json:"people"`
}

type OnCallPerson struct {
	UserID    string     `json:"userId"`
	ViaRotaID *string    `json:"viaRotaId"`
	InHours   bool       `json:"inHours"`
	NextHours *time.Time `json:"nextHours"`
	Channels  int        `json:"channels" doc:"Enabled channels; none means they can't be reached"`
}

// RunnerAdmin is runnerhub.Hub.
type RunnerAdmin interface {
	CreateToken(ctx context.Context, by domain.Actor, name string, labels map[string]string, ttl time.Duration) (*domain.RunnerToken, string, error)
	List(ctx context.Context) ([]domain.Runner, error)
	Revoke(ctx context.Context, by domain.Actor, runnerID string) error
	Delete(ctx context.Context, by domain.Actor, runnerID string) error
}

// ResponderAdmin is responder.Admin.
type ResponderAdmin interface {
	Status(ctx context.Context) (ResponderStatus, error)
	// InstallClaudeCode runs Anthropic's installer in the background.
	InstallClaudeCode(ctx context.Context, by domain.Actor) error
	// TestEngine asks the configured engine for one short reply.
	TestEngine(ctx context.Context) (reply string, err error)
}

type ResponderStatus struct {
	Ready   bool           `json:"ready" doc:"The chosen engine could take an incident now"`
	Problem string         `json:"problem,omitempty"`
	Engines []EngineStatus `json:"engines"`
	Running int            `json:"running"`
}

type EngineStatus struct {
	Name             string   `json:"name"`
	Title            string   `json:"title"`
	Installed        bool     `json:"installed"`
	Installing       bool     `json:"installing"`
	InstallLog       string   `json:"installLog,omitempty"`
	Version          string   `json:"version,omitempty"`
	SignedIn         bool     `json:"signedIn"`
	SignInMethod     string   `json:"signInMethod,omitempty" doc:"api_key, account, or empty"`
	Problem          string   `json:"problem,omitempty"`
	Models           []string `json:"models"`
	LoginCommandHint string   `json:"loginCommandHint,omitempty"`
}

// MCPAdmin is mcp.Client.
type MCPAdmin interface {
	Put(ctx context.Context, by domain.Actor, s domain.MCPServer, headers *map[string]string) (*domain.MCPServer, error)
	Delete(ctx context.Context, by domain.Actor, serverID string) error
	Tools(ctx context.Context, serverID string) ([]domain.ToolSpec, error)
}

// Vault stores operator secrets by name.
type Vault interface {
	Names(ctx context.Context) ([]string, error)
	Put(ctx context.Context, by domain.Actor, name, value string) error
	Delete(ctx context.Context, by domain.Actor, name string) error
}

// PublishService is publish.Service.
type PublishService interface {
	Status(ctx context.Context) ([]PublishTargetStatus, error)
	PublishNow(ctx context.Context) error
}

type PublishTargetStatus struct {
	TargetID    string     `json:"targetId"`
	LastSuccess *time.Time `json:"lastSuccess"`
	LastAttempt *time.Time `json:"lastAttempt"`
	LastError   string     `json:"lastError"`
}

// SubscriberService is subscribe.Service.
type SubscriberService interface {
	List(ctx context.Context) ([]domain.Subscription, error)
	// AddWebhook registers an operator webhook and returns its signing secret once.
	AddWebhook(ctx context.Context, by domain.Actor, url string, components []string, internal bool) (*domain.Subscription, string, error)
	Delete(ctx context.Context, by domain.Actor, subscriptionID string) error
}
