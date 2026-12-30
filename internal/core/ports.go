package core

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"time"

	"github.com/zackpollard/firstline/internal/appreport"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
)

// Every method here that only writes to the database joins the transaction in
// ctx, so callers can commit a change and the hand-off it causes together.

// Ticker is a background service driven by the leader. Tick does all work that
// is due, judged from state, and returns when it next wants to run; a zero time
// means "on the next wake-up". Each ticker has its own goroutine. The context lasts
// as long as this replica leads, so longer work runs in goroutines bound to it
// while Tick returns.
type Ticker interface {
	Name() string
	// Wakes lists the event types that should trigger an early tick.
	Wakes() []string
	Tick(ctx context.Context) (next time.Time, err error)
}

// OpenIncident describes a new incident.
type OpenIncident struct {
	Title       string
	PublicTitle string // empty: rendered from the public components, see domain.PublicTitle
	Severity    domain.Severity
	Public      *bool // nil: public if any component is
	Automatic   bool
	Components  []domain.IncidentComponent
	CheckIDs    []string
	// Announce posts a first public update for an incident opened by hand.
	// Automatic incidents always get one when they become public.
	Announce bool
}

// StatusChange moves an incident to a new status.
type StatusChange struct {
	To domain.IncidentStatus
	// PublicBody is posted as a public update with the change. Empty posts nothing.
	PublicBody string
	// Reason goes on the internal timeline.
	Reason string
	// ClearChecks names the firing checks a user says are wrong. Resolving
	// conflicts if any other check counts. Ignored for all other actors.
	ClearChecks []string
	// IfVersion, when set, makes the change ErrConflict unless the incident is still at this version.
	IfVersion int64
}

// IncidentEdit holds the fields to change; nil leaves one alone.
type IncidentEdit struct {
	Title       *string
	PublicTitle *string
	Severity    *domain.Severity
	Public      *bool
	HoldResolve *bool
	Summary     *string
	Reason      string
}

// Incidents is the only way to change an incident.
type Incidents interface {
	Open(ctx context.Context, by domain.Actor, in OpenIncident) (*domain.Incident, error)
	// RefreshComponents reconciles open incidents after a configuration edit.
	// A nil list refreshes every open incident.
	RefreshComponents(ctx context.Context, incidentIDs []string) error
	// AttachChecks adds checks, and the components they affect, to an open incident. It
	// updates check impact, raises severity, clears stable_since, takes a monitoring
	// incident back to investigating, and posts the first public update if this makes
	// an automatic incident public, or a correction if the last one said we're only monitoring. root, when set, is the component now believed to be the cause.
	AttachChecks(ctx context.Context, incidentID string, checks []domain.Check, root string) (*domain.Incident, error)
	// ClearChecks marks checks as clear and recomputes the impact on their components. In the same
	// transaction, when an automatic incident has no uncleared check and stable_since is
	// null, it sets stable_since and moves the incident to monitoring unless it's already
	// there. With no checks it only re-evaluates.
	ClearChecks(ctx context.Context, incidentID string, checks []domain.Check) (*domain.Incident, error)
	// ForgetCheck clears a check that still counts, on the word of whoever looked at its source. It's
	// unknown until its source reports again, as when a user says that it's wrong. Otherwise it does what
	// ClearChecks does. It's ErrConflict if the check doesn't count.
	ForgetCheck(ctx context.Context, by domain.Actor, incidentID, checkID, evidence string) (*domain.Incident, error)
	Merge(ctx context.Context, by domain.Actor, sourceID, keeperID, reason string) (*domain.Incident, error)
	MergeRequested(ctx context.Context, by domain.Actor, sourceID, keeperID, reason string, requestedAt time.Time) (*domain.Incident, error)
	Separate(ctx context.Context, by domain.Actor, id, reason string) (*domain.Incident, error)
	Reopen(ctx context.Context, by domain.Actor, incidentID, reason string) (*domain.Incident, error)
	SetStatus(ctx context.Context, by domain.Actor, incidentID string, change StatusChange) (*domain.Incident, error)
	// Edit changes several fields at once. Severity set by a user is locked against
	// all non-users. Without a lock they cannot go below domain.SeverityFor the incident's
	// components. Visibility set by anyone stops changing automatically.
	Edit(ctx context.Context, by domain.Actor, incidentID string, edit IncidentEdit) (*domain.Incident, error)
	SetComponentImpact(ctx context.Context, by domain.Actor, incidentID, componentID string, impact domain.Impact) (*domain.Incident, error)
	SetOwner(ctx context.Context, by domain.Actor, incidentID string, kind domain.OwnerKind, ownerID string) (*domain.Incident, error)
	// SetPostmortem is ErrForbidden for anyone but a user when public is true or the
	// postmortem is already public. Publishing on an internal incident is ErrConflict.
	SetPostmortem(ctx context.Context, by domain.Actor, incidentID, body string, public bool) (*domain.Incident, error)
	// PostUpdate publishes text. It's ErrConflict while the incident isn't public.
	PostUpdate(ctx context.Context, by domain.Actor, incidentID, body string) (*domain.Update, error)
	EditUpdate(ctx context.Context, by domain.Actor, updateID, body string) (*domain.Update, error)
	// Note appends to the internal timeline.
	Note(ctx context.Context, by domain.Actor, incidentID string, entry TimelineNote) (*domain.TimelineEntry, error)
}

// TimelineNote is a timeline entry written by another service. Data must not hold secrets.
type TimelineNote struct {
	Kind  domain.TimelineKind
	Title string
	Body  string
	Data  map[string]any
}

// Projector recomputes component status from checks, incidents, overrides and maintenance.
type Projector interface {
	// Recompute updates the given components, or all of them when none are given.
	Recompute(ctx context.Context, componentIDs ...string) error
}

// SignalSink takes what ingest adapters and monitors observed and updates checks.
type SignalSink interface {
	// Record applies signals in order. A signal whose idempotency key is already logged
	// adds no alert; if it's still the newest alert of its check, its state is applied
	// again, otherwise it's ignored.
	Record(ctx context.Context, sourceID string, payload string, signals []domain.Signal) error
	// ApplyRules maps every check that isn't configured by hand or managed. Call it after the rules change.
	ApplyRules(ctx context.Context) error
}

// PageRequest asks for a human.
type PageRequest struct {
	IncidentID string
	Kind       domain.PageReasonKind
	Text       string
	RefID      string
	// Urgent asks to ignore working hours. Always-page rules can also make a page urgent.
	Urgent bool
	// NotBefore lets a question wait to see whether everything recovers. Zero doesn't wait.
	NotBefore time.Time
}

type Pager interface {
	// Page returns nil for a question that waits, because there's no page yet.
	Page(ctx context.Context, by domain.Actor, req PageRequest) (*domain.Page, error)
	// Ack acknowledges a page for a user. Acknowledging twice is fine.
	Ack(ctx context.Context, pageID, userID, via string) (*domain.Page, error)
	// CancelForIncident ends any live page because it's no longer needed.
	CancelForIncident(ctx context.Context, incidentID, reason string) error
}

// Signed is what a person agreed to with their passkey. Their signature was checked, and that nobody else
// could have used it. Whether it's for what they ask now is up to whoever carries that out.
type Signed struct {
	UserID string
	Action string
	// Input is a hash of a request whose action doesn't say everything. An approval has none.
	Input   string
	Passkey domain.Passkey
	// What anybody can check it with, now and later.
	Statement                       string
	ClientData, AuthData, Signature []byte
}

// NeedsPasskey refuses what a person has to agree to with their passkey first.
type NeedsPasskey struct {
	Action string // what they'd sign, all of it
	Shown  string // the part that they didn't enter themselves
	Input  string // see Signed
}

func (*NeedsPasskey) Error() string { return "this needs a passkey" }

// ToolCaller is who is calling a tool and on which incident.
type ToolCaller struct {
	Actor      domain.Actor
	IncidentID string
	RunID      string
	// TokenHash is of the token a run's call came with. Each attempt has its own, and a
	// call from an earlier one is refused.
	TokenHash string
	// Mode is read by Preview and List only. Invoke works out the effective mode itself.
	Mode domain.Mode
	// Signed is what a person agreed to with their passkey, if they did.
	Signed *Signed
}

// ToolOutcome is what the caller sees.
type ToolOutcome struct {
	CallID string
	Status domain.ToolCallStatus
	Ran    domain.ToolRan
	// History says how often an action ran on its target lately, in Firstline's own words.
	History string
	// Next says when an action can be judged and by what, in Firstline's own words. The names of
	// checks in it are marked as untrusted.
	Next string
	// Output is safe to give to a model: capped, redacted, and not yet wrapped as untrusted.
	Output  string
	IsError bool
	// Untrusted is false only when Output is one of Firstline's own fixed messages.
	// Anything read from a host, a server or the database is untrusted.
	Untrusted bool
}

// ForModel is all of it that a model reads. source names the tool where its output is
// marked as untrusted.
func (o ToolOutcome) ForModel(source string) string {
	text := o.Output
	if o.Untrusted {
		text = redact.Untrusted(source, text)
		if o.Status == domain.CallFailed {
			text = o.Ran.FailureNotice() + "\n" + text
		}
	}
	if o.History != "" {
		text = o.History + "\n" + text
	}
	if o.Next != "" {
		text += "\n" + o.Next
	}
	return text
}

// ApprovalDecision is a person's answer to a pending tool call.
type ApprovalDecision struct {
	Approve bool
	Comment string
	// Grant, when set, also allows similar calls for the rest of the incident.
	// Keys are argument names, values are regular expressions matched against the whole
	// value. Arguments left out must equal the approved call's value.
	Grant *map[string]string
	// Signed is what the person agreed to with their passkey, if they did. A chat can't ask for one.
	Signed *Signed
}

type Tools interface {
	// List returns the tools this caller may see.
	List(ctx context.Context, caller ToolCaller) ([]domain.ToolSpec, error)
	// Invoke checks, records and runs a call. An error means it didn't run. If it ran, or
	// may have, the outcome says so. NeedsPasskey is one of those errors, see Decide.
	Invoke(ctx context.Context, caller ToolCaller, tool string, args json.RawMessage) (ToolOutcome, error)
	// Preview says what policy would decide, without recording or running anything.
	Preview(ctx context.Context, caller ToolCaller, tool string, args json.RawMessage) (PolicyDecision, error)
	// Decide records the answer to a pending approval and returns at once. An approved
	// call is run by the tools ticker. ErrConflict means it's no longer pending, or
	// policy now denies it. NeedsPasskey means that this person has to confirm it with one.
	Decide(ctx context.Context, userID, callID string, decision ApprovalDecision) (*domain.ToolCall, error)
	// Suggestions returns suggested rules, latest first. If the query picks none it's all that are
	// open, were answered lately, or became a rule that's still there.
	Suggestions(ctx context.Context, q SuggestionQuery) ([]SuggestedRule, error)
	// AnswerSuggestion approves or declines a suggested rule. ErrConflict means that somebody was
	// faster, or that it's no longer what was shown.
	PreviewSuggestion(ctx context.Context, callID string, rule domain.PolicyRule) (*SuggestedRule, error)
	AnswerSuggestion(ctx context.Context, userID, callID string, answer SuggestionAnswer) (*SuggestedRule, error)
}

// PolicyRequest is one tool call to judge.
type PolicyRequest struct {
	Tool       domain.ToolSpec
	Args       map[string]any
	Target     string // what the call acts on; rate limits count per tool and target
	RunnerID   string
	RunnerName string
	Incident   *domain.Incident // nil outside an incident
	Components []domain.Component
	Mode       domain.Mode
	CallID     string // set for a call that's recorded already, so that it isn't counted against itself
	JustFailed bool   // exactly this was the last thing tried, and it didn't help
	MustAsk    string // why a person has to approve this, unless a rule pins it. Empty when nobody has to
}

type PolicyDecision struct {
	Effect  domain.Effect
	Why     string
	RuleID  string
	GrantID string
	Pinned  bool // the rule says enough to stand in for a person, even if it asks now
	Counted bool // a rule allows it only so many times in one incident
	// ByRunning means that the rules want to ask, and that a person who runs it themselves has answered.
	ByRunning bool
}

type Policy interface {
	Evaluate(ctx context.Context, req PolicyRequest) (PolicyDecision, error)
}

// RunnerResult is what came back from a host.
type RunnerResult struct {
	NotSent   bool // the call definitely never left Firstline, including a withdrawn queue entry
	Output    string
	IsError   bool
	Truncated bool
}

// Runners reaches tools on hosts, wherever the runner is connected.
type Runners interface {
	// Call runs a tool on a runner, which stops it after timeout, and waits for the result
	// until ctx ends. On error it may have run unless NotSent is set.
	// A tool that failed, or a call that never reached the runner, has IsError set.
	Call(ctx context.Context, runnerID, callID, tool string, args json.RawMessage, timeout time.Duration) (RunnerResult, error)
}

// ErrRunnerGone means that a runner's connection ended, or is with another replica.
var ErrRunnerGone = errors.New("the runner isn't connected here")

// RunnerAnswerTime is how much longer than the check itself its answer may take.
const RunnerAnswerTime = 5 * time.Second

// AppReportOverhead is what an app report needs beside the app's own time: reading the
// secrets, the queue and the answer's travel. The call's deadline, the context that waits
// for it and the claim of the run are all built on it, so the claim always lasts longest
// and the monitor isn't due again while its ask is still running.
const AppReportOverhead = 30 * time.Second

// RunnerProbes looks at the addresses of monitors from the hosts connected to this replica.
type RunnerProbes interface {
	Connected() (runnerIDs []string)
	// Probe asks the monitor's runner once. Without an answer the result says so in NotChecked,
	// unless the connection ended: then it fails with ErrRunnerGone.
	Probe(ctx context.Context, m domain.Monitor) (domain.ProbeResult, error)
}

// AppReports asks an app what's wrong with it, by the named request of a monitor.
type AppReports interface {
	Ask(ctx context.Context, m domain.Monitor) (AppAnswer, error)
	// TryAsk asks once for the console's try, before the monitor is saved. Unlike Ask, the
	// use of the request's secrets is recorded in the audit log as by, under call, because
	// no saved monitor allows the call.
	TryAsk(ctx context.Context, by domain.Actor, call string, m domain.Monitor) (AppAnswer, error)
	// Usable says why a monitor can't use the request it names, as a domain.Invalid for config.request.
	Usable(ctx context.Context, m domain.Monitor) error
}

// AppAnswer is what came of asking. Only one of NotAsked, Problem and Report says something.
type AppAnswer struct {
	NotAsked  string            // why nobody could ask, such as a runner that's away. Nothing is known then
	Problem   string            // why there's no answer to read: the app refused, or took too long
	Report    *appreport.Report // the problems read out of the answer, where it arrived
	LatencyMS int64
}

// ToolSource offers the tools of operator-connected MCP servers. Names are <slug>__<tool>.
type ToolSource interface {
	Tools(ctx context.Context) ([]domain.ToolSpec, error)
	// A nonempty version must match the exact server settings used for the request. ready is
	// asked once the server is connected and only the call itself is left to send. Its error
	// stops the call, and is returned with NotSent.
	Call(ctx context.Context, tool string, args json.RawMessage, version string, ready func(context.Context) error) (RunnerResult, error)
}

// Repositories offers tools that read the connected Git repositories.
type Repositories interface {
	ChangeBase(ctx context.Context, v domain.Repository, p *domain.ChangePatch, raw json.RawMessage) (string, error)
	Tools(ctx context.Context) ([]domain.ToolSpec, error)
	// Call reads a repository. If version isn't empty, that's store.RepositoryVersion of the only
	// settings it may use. Once they're others it reads nothing and sets NotSent.
	Call(ctx context.Context, tool string, args json.RawMessage, version string) (RunnerResult, error)
}

// Conversation is the responder's side of an incident room.
type Conversation interface {
	// Send queues a message for the responder of an incident. It's kept even when no run is live.
	Send(ctx context.Context, msg domain.Message) error
	// Answer closes a question and tells the responder. ErrConflict means someone already did.
	Answer(ctx context.Context, userID, questionID, answer string) error
	// Start begins a run by hand. It fails with ErrConflict when one is live.
	Start(ctx context.Context, by domain.Actor, incidentID string) (*domain.Run, error)
	Stop(ctx context.Context, by domain.Actor, incidentID, reason string) error
}

// SettingsReader returns current settings with defaults filled in.
type SettingsReader interface {
	Settings(ctx context.Context) (domain.Settings, error)
}

// Secrets reads secrets by name, such as "anthropic_api_key".
type Secrets interface {
	// Secret returns "" when there is none.
	Secret(ctx context.Context, name string) (string, error)
	// Ensure returns the stored secret, creating it if absent. Every caller on every
	// replica gets the same value.
	Ensure(ctx context.Context, name string, generate func() (string, error)) (string, error)
}

// Names of secrets Firstline generates for itself. The secrets API hides them.
const (
	SecretRunnerSigningKey = "runner_signing_key" // Ed25519 seed, base64; runners pin its public half
	SecretVAPIDPrivateKey  = "vapid_private_key"
	SecretSetupToken       = "setup_token"
	SecretPasskeys         = "passkey_key" // seals the question between the login page and its answer
)

// GeneratedSecrets never leave Firstline, whoever asks.
var GeneratedSecrets = []string{SecretRunnerSigningKey, SecretVAPIDPrivateKey, SecretSetupToken, SecretPasskeys}

// SecretAnthropicAPIKey is the operator's key for either engine.
const SecretAnthropicAPIKey = "anthropic_api_key"

// Publisher records an event in the transaction in ctx. Implemented by bus.Bus.
type Publisher interface {
	Publish(ctx context.Context, eventType, incidentID, objectID string, data any) error
}

// Subscriber delivers events from now on. The channel closes on cancel, or when the
// subscriber falls too far behind. Implemented by bus.Bus.
type Subscriber interface {
	Subscribe(types ...string) (events <-chan domain.Event, cancel func())
}

// SnapshotRenderer renders the whole public status page as static files.
// Implemented by statuspage, used by publish.
type SnapshotRenderer interface {
	Render(ctx context.Context) (fs.FS, error)
}

// Mailer sends email through the configured SMTP server. Implemented by mail.
type Mailer interface {
	Enabled() bool
	Send(ctx context.Context, m Mail) error
}

type Mail struct {
	To, Subject, Text, HTML string
	Headers                 map[string]string
}
