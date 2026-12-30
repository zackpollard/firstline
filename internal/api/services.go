package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

// The interfaces below are implemented by the package named in each comment.

// Accounts is auth.Service.
type Accounts interface {
	SetupNeeded(ctx context.Context) (bool, error)
	// Setup needs the setup token and works while no enabled admin can sign in.
	Setup(ctx context.Context, setupToken string, user domain.User, password string) (*domain.User, error)
	// Login checks a password and returns the session cookie to set.
	Login(ctx context.Context, email, password, userAgent, remoteAddr string) (*domain.User, *http.Cookie, error)
	// Logout ends a session and returns the cookie that clears it.
	Logout(ctx context.Context, sessionID string) (*http.Cookie, error)
	SetPassword(ctx context.Context, userID, current, next string) error
	CreateUser(ctx context.Context, by domain.Actor, user domain.User, password string) (*domain.User, error)
	UpdateUser(ctx context.Context, by domain.Actor, user domain.User) (*domain.User, error)
	// UpdateUserWithPassword is for admins; it also ends the user's sessions.
	UpdateUserWithPassword(ctx context.Context, by domain.Actor, user domain.User, password string, removePasskeys bool) (*domain.User, error)
	DeleteUser(ctx context.Context, by domain.Actor, userID string) error
	UnlinkSSO(ctx context.Context, by domain.Actor, userID string) (*domain.User, error)
	Sessions(ctx context.Context, userID string) ([]domain.Session, error)
	EndSession(ctx context.Context, userID, sessionID string) error
	Tokens(ctx context.Context) ([]domain.APIToken, error)
	CreateToken(ctx context.Context, by domain.Actor, name string, scope domain.TokenScope, expiresAt *time.Time) (*domain.APIToken, string, error)
	RevokeToken(ctx context.Context, by domain.Actor, tokenID string) error

	// Passkeys says where passkeys work, which is nowhere when it's empty, and whether anybody has one.
	Passkeys(ctx context.Context) (address string, any bool, err error)
	CountPasskeys(ctx context.Context) (map[string]int, error)
	// AskWhoItIs returns a question for any passkey, and the cookie that LoginWithPasskey needs back.
	AskWhoItIs(ctx context.Context) (auth.PasskeyQuestion, *http.Cookie, error)
	LoginWithPasskey(ctx context.Context, cookies string, answer auth.PasskeyAnswer, userAgent, remoteAddr string) (*domain.User, *http.Cookie, error)
	PasskeysOf(ctx context.Context, userID string) ([]domain.Passkey, error)
	AskForNewPasskey(ctx context.Context, userID string) (auth.PasskeyQuestion, error)
	AddPasskey(ctx context.Context, userID, requestID, name string, answer auth.NewPasskey) (*domain.Passkey, error)
	RenamePasskey(ctx context.Context, userID, passkeyID, name string) (*domain.Passkey, error)
	// RemovePasskey also signs the person out everywhere else.
	RemovePasskey(ctx context.Context, userID, passkeyID string) error
	// RemovePasskeys is for admins. It signs somebody else out everywhere and says how many they had.
	RemovePasskeys(ctx context.Context, by domain.Actor, userID string) (int, error)
	// SignApprovals turns on or off that a person's passkey is asked for before anything acts for them.
	SignApprovals(ctx context.Context, userID string, on bool) error
	// Signs says whether they turned that on, and whether it's in force, which takes a passkey that works here.
	Signs(ctx context.Context, userID string) (on, inForce bool, err error)
	WhoSigns(ctx context.Context) ([]string, error)
	MustSign(ctx context.Context, userID string) (bool, error)
	// Unanswered refuses a request that was confirmed for another sign-in.
	Unanswered(ctx context.Context) error
	CanSign(ctx context.Context, userID string) (bool, error)
	// Confirm returns NeedsPasskey until the person's passkey has agreed to exactly this request.
	Confirm(ctx context.Context, action string, request []byte) (context.Context, error)
	// AskToSign is the question for the browser, for an operation that was refused with NeedsPasskey.
	AskToSign(ctx context.Context, needs *core.NeedsPasskey) (auth.PasskeyAsk, error)
}

// MaintenanceService is incident.Maintenance.
type MaintenanceService interface {
	Schedule(ctx context.Context, by domain.Actor, m domain.Maintenance) (*domain.Maintenance, error)
	Edit(ctx context.Context, by domain.Actor, m domain.Maintenance) (*domain.Maintenance, error)
	StartNow(ctx context.Context, by domain.Actor, maintenanceID string, endsAt *time.Time) (*domain.Maintenance, error)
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
	Create(ctx context.Context, by domain.Actor, m domain.Monitor, check core.CheckSettings) (*domain.Monitor, string, error)
	// Update keeps the slug and the runner when they're nil. An empty runner is Firstline itself.
	Update(ctx context.Context, by domain.Actor, m domain.Monitor, slug, runner *string) (*domain.Monitor, error)
	Rotate(ctx context.Context, by domain.Actor, monitorID string) (url string, err error)
	// RunNow returns the result, or only makes the monitor due when a runner checks it.
	RunNow(ctx context.Context, monitorID string) (*domain.Monitor, error)
	// Try asks an app report once with settings that aren't saved, and answers what came of
	// it. A failed ask is an answer; an error refuses the settings or is the caller's own
	// context ending.
	Try(ctx context.Context, by domain.Actor, m domain.Monitor) (core.AppAnswer, error)
	Delete(ctx context.Context, by domain.Actor, monitorID string) error
	PingKey(ctx context.Context) (domain.PingKey, error)
	// SetPingKey makes a key when none is given, and returns it.
	SetPingKey(ctx context.Context, key string) (string, error)
	// PreviewImport and PreviewImportFile say what another tool's monitors would become. They
	// keep neither the settings nor the file.
	PreviewImport(ctx context.Context, kind string, settings map[string]string) ([]core.Proposal, error)
	PreviewImportFile(ctx context.Context, kind string, file io.Reader, size int64) ([]core.Proposal, error)
	// Import and Use need the lock for edits. Import adds all or none.
	Import(ctx context.Context, by domain.Actor, kind string, list []core.MonitorImport) ([]core.ImportedMonitor, error)
	Use(ctx context.Context, by domain.Actor, ids []string, muteOld bool) ([]core.UsedMonitor, error)
	Comparisons(ctx context.Context) ([]core.Comparison, error)
}

// ChannelService is paging.Channels.
type ChannelService interface {
	LinkChat(ctx context.Context, user string, in core.ChatSetup) (core.ChatLink, error)
	LinkedChat(ctx context.Context, user, code string) (string, error)
	ChatRooms(ctx context.Context, user string, in core.ChatSetup) (core.ChatRooms, error)
	Kinds() []core.ChannelKindInfo
	ForUser(ctx context.Context, userID string) ([]domain.Channel, error)
	Create(ctx context.Context, by domain.Actor, ch domain.Channel, config json.RawMessage) (*domain.Channel, error)
	// Update keeps the stored configuration when config is empty.
	Update(ctx context.Context, by domain.Actor, ch domain.Channel, config json.RawMessage) (*domain.Channel, error)
	Delete(ctx context.Context, by domain.Actor, channelID string) error
	// Test sends a test message and reports the provider's answer.
	Test(ctx context.Context, channelID string) error
	// PlanNightTest sends the test in two hours, when a phone sleeps.
	PlanNightTest(ctx context.Context, channelID string) (*domain.Channel, error)
	CancelNightTest(ctx context.Context, channelID string) error
	SendPasskeyLink(ctx context.Context, channelID string) error
	WebPushKey(ctx context.Context) (string, error)
	// StartPairing returns a code that makes an app a channel of this person.
	StartPairing(ctx context.Context, userID string) (*core.Pairing, error)
	// CancelPairing makes the code that this person shows useless.
	CancelPairing(ctx context.Context, userID string) error
}

// OnCallService is paging.Service.
type OnCallService interface {
	// Now says who would be paged at each step of each policy right now.
	Now(ctx context.Context) ([]core.OnCallNow, error)
	PutRota(ctx context.Context, by domain.Actor, r domain.Rota) (*domain.Rota, error)
	DeleteRota(ctx context.Context, by domain.Actor, rotaID string) error
	AddOverride(ctx context.Context, by domain.Actor, o domain.RotaOverride) (*domain.RotaOverride, error)
	DeleteOverride(ctx context.Context, by domain.Actor, overrideID string) error
	PutPolicy(ctx context.Context, by domain.Actor, p domain.EscalationPolicy) (*domain.EscalationPolicy, error)
	DeletePolicy(ctx context.Context, by domain.Actor, policyID string) error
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
	Status(ctx context.Context) (core.ResponderStatus, error)
	// Install runs an engine's installer in the background.
	Install(ctx context.Context, by domain.Actor, engine string) error
	// TestEngine asks the configured engine for one short reply.
	TestEngine(ctx context.Context) (reply string, err error)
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
	Status(ctx context.Context) ([]core.PublishTargetStatus, error)
	PublishNow(ctx context.Context) error
}

// SubscriberService is subscribe.Service.
type SubscriberService interface {
	List(ctx context.Context) ([]domain.Subscription, error)
	// AddWebhook registers an operator webhook and returns its signing secret once.
	AddWebhook(ctx context.Context, by domain.Actor, url string, components []string, internal bool) (*domain.Subscription, string, error)
	Delete(ctx context.Context, by domain.Actor, subscriptionID string) error
}
