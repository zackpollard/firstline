package core

import (
	"context"
	"encoding/json"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

// Ticker is a background service driven by the leader. Tick does all work that
// is due and returns when it next wants to run; a zero time means "on the next wake-up".
type Ticker interface {
	Name() string
	// Wakes lists the event types that should trigger an early tick.
	Wakes() []string
	Tick(ctx context.Context) (next time.Time, err error)
}

// OpenIncident describes a new incident.
type OpenIncident struct {
	Title       string
	PublicTitle string // empty: built from component names
	Severity    domain.Severity
	Public      *bool // nil: public if any component is
	Automatic   bool
	Components  []domain.IncidentComponent
	CheckIDs    []string
	// Announce posts the first public update when the incident is public.
	Announce bool
}

// StatusChange moves an incident to a new status.
type StatusChange struct {
	To domain.IncidentStatus
	// PublicBody is posted as a public update with the change. Empty posts nothing.
	PublicBody string
	// Reason goes on the internal timeline.
	Reason string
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
	// AttachChecks adds checks, and the components they affect, to an open incident.
	AttachChecks(ctx context.Context, incidentID string, checks []domain.Check, root string) (*domain.Incident, error)
	// ClearChecks records that checks recovered. It reports whether every check is now clear.
	ClearChecks(ctx context.Context, incidentID string, checks []domain.Check) (allClear bool, err error)
	Reopen(ctx context.Context, by domain.Actor, incidentID, reason string) (*domain.Incident, error)
	SetStatus(ctx context.Context, by domain.Actor, incidentID string, change StatusChange) (*domain.Incident, error)
	// Edit changes several fields at once. A severity or visibility set by a person or the responder is locked.
	Edit(ctx context.Context, by domain.Actor, incidentID string, edit IncidentEdit) (*domain.Incident, error)
	SetComponentImpact(ctx context.Context, by domain.Actor, incidentID, componentID string, impact domain.Impact) (*domain.Incident, error)
	SetOwner(ctx context.Context, by domain.Actor, incidentID string, kind domain.OwnerKind, ownerID string) (*domain.Incident, error)
	SetPostmortem(ctx context.Context, by domain.Actor, incidentID, body string, public bool) (*domain.Incident, error)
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
	Record(ctx context.Context, sourceID string, payload string, signals []domain.Signal) error
}

// PageRequest asks for a human.
type PageRequest struct {
	IncidentID string
	Kind       domain.PageReasonKind
	Text       string
	RefID      string
	// Urgent asks to ignore working hours. Always-page rules can also make a page urgent.
	Urgent bool
}

type Pager interface {
	Page(ctx context.Context, by domain.Actor, req PageRequest) (*domain.Page, error)
	// Ack acknowledges a page for a user. Acknowledging twice is fine.
	Ack(ctx context.Context, pageID, userID, via string) (*domain.Page, error)
	// CancelForIncident ends any live page because it's no longer needed.
	CancelForIncident(ctx context.Context, incidentID, reason string) error
}

// ToolCaller is who is calling a tool and on which incident.
type ToolCaller struct {
	Actor      domain.Actor
	IncidentID string
	RunID      string
	Mode       domain.Mode
}

// ToolOutcome is what the caller sees.
type ToolOutcome struct {
	CallID string
	Status domain.ToolCallStatus
	// Output is safe to give to a model: capped, redacted, and not yet wrapped as untrusted.
	Output  string
	IsError bool
	// Untrusted says Output came from outside Firstline and must be wrapped.
	Untrusted bool
}

// ApprovalDecision is a person's answer to a pending tool call.
type ApprovalDecision struct {
	Approve bool
	Comment string
	// Grant, when set, also allows similar calls for the rest of the incident.
	// Keys are argument names, values are regular expressions matched against the whole value.
	Grant *map[string]string
}

type Tools interface {
	// List returns the tools this caller may see.
	List(ctx context.Context, caller ToolCaller) ([]domain.ToolSpec, error)
	Invoke(ctx context.Context, caller ToolCaller, tool string, args json.RawMessage) (ToolOutcome, error)
	// Preview says what policy would decide, without recording or running anything.
	Preview(ctx context.Context, caller ToolCaller, tool string, args json.RawMessage) (PolicyDecision, error)
	// Decide answers a pending approval and, when approved, runs the call.
	Decide(ctx context.Context, userID, callID string, decision ApprovalDecision) (*domain.ToolCall, error)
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
}

type PolicyDecision struct {
	Effect  domain.Effect
	Why     string
	RuleID  string
	GrantID string
}

type Policy interface {
	Evaluate(ctx context.Context, req PolicyRequest) (PolicyDecision, error)
}

// RunnerResult is what came back from a host.
type RunnerResult struct {
	Output    string
	IsError   bool
	Truncated bool
}

// Runners reaches tools on hosts, wherever the runner is connected.
type Runners interface {
	// Call runs a tool on a runner and waits. It returns an error only when the
	// call couldn't be carried out; a tool that ran and failed has IsError set.
	Call(ctx context.Context, runnerID, callID, tool string, args json.RawMessage, timeout time.Duration) (RunnerResult, error)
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

// Secrets reads operator secrets by name, such as "anthropic_api_key".
type Secrets interface {
	Secret(ctx context.Context, name string) (string, error)
}
