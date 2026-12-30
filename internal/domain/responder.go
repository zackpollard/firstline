package domain

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"
)

// Mode is how much freedom the responder has.
type Mode string

const (
	ModeObserve    Mode = "observe"
	ModeAssist     Mode = "assist"
	ModeAutonomous Mode = "autonomous"
)

func (m Mode) Valid() bool { return m == ModeObserve || m == ModeAssist || m == ModeAutonomous }

type RunStatus string

const (
	RunQueued     RunStatus = "queued"
	RunWorking    RunStatus = "working"
	RunWaiting    RunStatus = "waiting"     // nothing to do until a message arrives
	RunHandedOver RunStatus = "handed_over" // gave up and paged a human
	RunDone       RunStatus = "done"
	RunStopped    RunStatus = "stopped" // a human stopped it
)

func (s RunStatus) Live() bool { return s == RunQueued || s == RunWorking || s == RunWaiting }

// Run is one responder working one incident.
type Run struct {
	ID           string     `json:"id"`
	IncidentID   string     `json:"incidentId"`
	Engine       string     `json:"engine"`
	Model        string     `json:"model"`
	Mode         Mode       `json:"mode" enum:"observe,assist,autonomous"`
	Status       RunStatus  `json:"status" enum:"queued,working,waiting,handed_over,done,stopped"`
	SessionID    string     `json:"-"`
	SessionHost  string     `json:"-"`
	TokenHash    *string    `json:"-"`
	Attempt      int        `json:"attempt"`
	Failures     int        `json:"failures"`
	Turns        int        `json:"turns"`
	Actions      int        `json:"actions"`
	ActiveMS     int64      `json:"activeMs"`
	InputTokens  int64      `json:"inputTokens"`
	OutputTokens int64      `json:"outputTokens"`
	CostUSD      float64    `json:"costUsd"`
	Error        string     `json:"error"`
	NextAt       *time.Time `json:"nextAt"`
	CreatedAt    time.Time  `json:"createdAt"`
	StartedAt    *time.Time `json:"startedAt"`
	EndedAt      *time.Time `json:"endedAt"`
	UpdatedAt    time.Time  `json:"updatedAt"`
}

type MessageDirection string

const (
	ToAgent   MessageDirection = "in"
	FromAgent MessageDirection = "out"
)

type MessageKind string

const (
	MessageMerge    MessageKind = "merge"
	MessageBrief    MessageKind = "brief"
	MessageAlert    MessageKind = "alert"
	MessageRecovery MessageKind = "recovery"
	MessageHuman    MessageKind = "human"
	MessageAnswer   MessageKind = "answer"
	MessageApproval MessageKind = "approval"
	MessageAck      MessageKind = "ack"
	MessageFollowup MessageKind = "followup"
	MessageNote     MessageKind = "note"
	MessageOwner    MessageKind = "owner"
	MessageText     MessageKind = "text" // what the agent said
)

// Message is one entry in the conversation between people and the responder.
type Message struct {
	Seq          int64            `json:"seq"`
	ID           string           `json:"id"`
	IncidentID   string           `json:"incidentId"`
	RunID        *string          `json:"runId"`
	Direction    MessageDirection `json:"direction" enum:"in,out"`
	Kind         MessageKind      `json:"kind" enum:"merge,brief,alert,recovery,human,answer,approval,ack,followup,note,owner,text"`
	AuthorID     string           `json:"authorId"`
	Body         string           `json:"body"`
	RefID        string           `json:"refId"`
	CreatedAt    time.Time        `json:"createdAt"`
	DeliverAfter time.Time        `json:"deliverAfter"`
	DeliveredAt  *time.Time       `json:"deliveredAt"`
	MemoryIDs    []string         `json:"memoryIds,omitempty" doc:"Memories listed in this brief."`
}

// ToolClass is how risky a tool is.
type ToolClass string

const (
	ClassPlatform  ToolClass = "platform"
	ClassRead      ToolClass = "read"
	ClassOperate   ToolClass = "operate"
	ClassWrite     ToolClass = "write"
	ClassDangerous ToolClass = "dangerous"
)

func (c ToolClass) Valid() bool {
	switch c {
	case ClassPlatform, ClassRead, ClassOperate, ClassWrite, ClassDangerous:
		return true
	}
	return false
}

// Acts reports whether the class changes something outside Firstline.
func (c ToolClass) Acts() bool { return c == ClassOperate || c == ClassWrite || c == ClassDangerous }

// SettleTime is how long an action or a recovery gets to show its effect: nobody is paged about it
// before that, and no action counts as failed.
const SettleTime = 2 * time.Minute

type Effect string

const (
	EffectAllow Effect = "allow"
	EffectAsk   Effect = "ask"
	EffectDeny  Effect = "deny"
)

func (e Effect) Valid() bool { return e == EffectAllow || e == EffectAsk || e == EffectDeny }

// PolicyRule decides what happens to matching tool calls. Empty lists match everything.
type PolicyRule struct {
	ID               string            `json:"id"`
	Position         int               `json:"position"`
	Name             string            `json:"name"`
	Tools            []string          `json:"tools" doc:"Globs such as docker_*"`
	Classes          []ToolClass       `json:"classes" enum:"platform,read,operate,write,dangerous"`
	Runners          []string          `json:"runners" doc:"Globs on runner names"`
	Components       []string          `json:"components" doc:"Slugs; matches when the incident affects one of them"`
	Args             map[string]string `json:"args" doc:"Argument name to a regular expression that must match all of its value"`
	Effect           Effect            `json:"effect" enum:"allow,ask,deny"`
	AutonomousEffect *Effect           `json:"autonomousEffect" enum:"allow,ask,deny"`
	MaxPerIncident   *int              `json:"maxPerIncident" doc:"After this many runs on the same target, allow becomes ask"`
	Reason           string            `json:"reason" doc:"Shown to the responder"`
	Enabled          bool              `json:"enabled"`
	Managed          bool              `json:"managed"`
	CreatedAt        time.Time         `json:"createdAt"`
	UpdatedAt        time.Time         `json:"updatedAt"`
}

// Says reports whether two rules say the same, whichever of them it is and wherever it stands.
func (r PolicyRule) Says(o PolicyRule) bool {
	return r.Name == o.Name && slices.Equal(r.Tools, o.Tools) && slices.Equal(r.Classes, o.Classes) && slices.Equal(r.Runners, o.Runners) &&
		slices.Equal(r.Components, o.Components) && maps.Equal(r.Args, o.Args) && r.Effect == o.Effect && sameValue(r.AutonomousEffect, o.AutonomousEffect) &&
		sameValue(r.MaxPerIncident, o.MaxPerIncident) && r.Reason == o.Reason && r.Enabled == o.Enabled
}

func sameValue[T comparable](a, b *T) bool { return a == b || a != nil && b != nil && *a == *b }

// Grant turns ask into allow for matching calls on one incident.
type Grant struct {
	ID         string            `json:"id"`
	IncidentID string            `json:"incidentId"`
	Tool       string            `json:"tool"`
	RunnerID   *string           `json:"runnerId"`
	Args       map[string]string `json:"args"`
	CreatedBy  string            `json:"createdBy"`
	CreatedAt  time.Time         `json:"createdAt"`
}

type ToolCallStatus string

const (
	CallPendingApproval ToolCallStatus = "pending_approval"
	CallApproved        ToolCallStatus = "approved" // waiting to run
	CallRunning         ToolCallStatus = "running"
	CallSucceeded       ToolCallStatus = "succeeded"
	CallFailed          ToolCallStatus = "failed"
	CallDenied          ToolCallStatus = "denied"    // by policy
	CallRejected        ToolCallStatus = "rejected"  // by a person
	CallExpired         ToolCallStatus = "expired"   // nobody decided
	CallCancelled       ToolCallStatus = "cancelled" // no longer needed
)

// ToolRan records dispatch evidence, independent of what the tool printed.
type ToolRan string

const (
	RanYes     ToolRan = "yes"
	RanNo      ToolRan = "no"
	RanUnknown ToolRan = "unknown"
)

// FailureNotice is Firstline's part of a failed result, outside the tool's output.
func (r ToolRan) FailureNotice() string {
	switch r {
	case RanYes:
		return "The tool returned an error."
	case RanNo:
		return "It didn't run."
	default:
		return "It may have run, so check before repeating it."
	}
}

// Merges reports whether the action is a change to a repository. Hosts pick that up by themselves, and
// nobody knows when.
func (c ToolCall) Merges() bool { return c.Tool == "propose_change" }

// AdminOnly tells everybody who sees such a call who can decide on it.
const AdminOnly = "Only an admin can approve this."

// NeedsAdmin reports whether only an admin can approve the call, whatever policy says.
func (c ToolCall) NeedsAdmin() bool { return c.Merges() || len(c.OneTimeKeys()) > 0 }

// Place is where the incident's page in the console asks about the call. It goes at the end of a link.
func (c ToolCall) Place() string {
	if c.Merges() {
		return "#change-" + c.ID
	}
	return "#needs"
}

// Settles is when an action can be judged at the earliest. ok is false for one that's still running
// or never ran, and for one that returned an error, which says enough.
func (c ToolCall) Settles() (at time.Time, ok bool) {
	if !c.Class.Acts() || c.FinishedAt == nil || c.Ran == RanNo || c.Ran == RanYes && c.IsError {
		return at, false
	}
	return c.FinishedAt.Add(SettleTime), true
}

// ToolCall is the audit record of one tool call, whoever made it.
type ToolCall struct {
	Once        bool            `json:"once,omitempty" doc:"This call cannot grant standing approval."`
	AdminOnly   bool            `json:"adminOnly,omitempty" doc:"Only an admin can approve this call."`
	DecidedVia  string          `json:"decidedVia,omitempty"`
	Action      string          `json:"approvalAction,omitempty" doc:"The action to approve, rendered by Firstline"`
	Words       string          `json:"approvalWords,omitempty" doc:"The same action in plain words"`
	Claim       string          `json:"approvalClaim,omitempty" doc:"The caller's labelled claim, when supplied"`
	ID          string          `json:"id"`
	IncidentID  *string         `json:"incidentId"`
	RunID       *string         `json:"runId"`
	Actor       Actor           `json:"actor"`
	Tool        string          `json:"tool"`
	Class       ToolClass       `json:"class" enum:"platform,read,operate,write,dangerous"`
	Args        json.RawMessage `json:"args"`
	Reason      string          `json:"reason" doc:"Why the caller wants it"`
	RunnerID    *string         `json:"runnerId"`
	Decision    Effect          `json:"decision" enum:"allow,ask,deny"`
	DecisionWhy string          `json:"decisionWhy"`
	RuleID      string          `json:"ruleId"`
	GrantID     string          `json:"grantId"`
	Status      ToolCallStatus  `json:"status" enum:"pending_approval,approved,running,succeeded,failed,denied,rejected,expired,cancelled"`
	Ran         ToolRan         `json:"ran" enum:"yes,no,unknown" doc:"Firstline received a result (yes), knows the call did not run (no), or cannot confirm what happened (unknown)."`
	Output      string          `json:"output"`
	IsError     bool            `json:"isError"`
	RequestedAt time.Time       `json:"requestedAt"`
	ExpiresAt   *time.Time      `json:"expiresAt"`
	DecidedAt   *time.Time      `json:"decidedAt"`
	DecidedBy   string          `json:"decidedBy"`
	StartedAt   *time.Time      `json:"startedAt"`
	DeadlineAt  *time.Time      `json:"deadlineAt"`
	FinishedAt  *time.Time      `json:"finishedAt"`
}

type QuestionStatus string

const (
	QuestionOpen      QuestionStatus = "open"
	QuestionAnswered  QuestionStatus = "answered"
	QuestionWithdrawn QuestionStatus = "withdrawn"
)

type Question struct {
	ID          string         `json:"id"`
	IncidentID  string         `json:"incidentId"`
	RunID       *string        `json:"runId"`
	Body        string         `json:"body"`
	Options     []string       `json:"options" doc:"Suggested answers; any text is accepted"`
	Status      QuestionStatus `json:"status" enum:"open,answered,withdrawn"`
	Answer      string         `json:"answer"`
	AnsweredBy  string         `json:"answeredBy"`
	CreatedAt   time.Time      `json:"createdAt"`
	AnsweredAt  *time.Time     `json:"answeredAt"`
	AnsweredVia string         `json:"answeredVia,omitempty"`
	Quiet       bool           `json:"quiet" doc:"It waits without a page, and the incident can resolve without an answer."`
	// PageAt is set while it waits to see whether a fix worked.
	PageAt *time.Time `json:"pageAt,omitempty" doc:"Nobody is paged for it before then, and not at all if every check has recovered by then."`
}

// Noted is the one answer that a note offers.
const Noted = "Noted"

// PracticeRun is an answer to what fixed an incident. Whoever picks it says that nothing was broken.
const PracticeRun = "It was a practice run"

// IsNote reports whether it asks nothing. A note after recovery is shown like a question so that
// somebody can acknowledge it or add to it.
func (q Question) IsNote() bool { return len(q.Options) == 1 && q.Options[0] == Noted }

// ToolSpec describes a tool to a model. Schema is a JSON Schema object.
type ToolSpec struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Class       ToolClass       `json:"class" enum:"platform,read,operate,write,dangerous"`
	Schema      json.RawMessage `json:"schema"`
	// TargetArg names the argument saying what the call acts on. Rate limits count per target.
	TargetArg         string   `json:"targetArg,omitempty"`
	CommandSecrets    bool     `json:"commandSecrets,omitempty"`
	CommandContainers []string `json:"commandContainers,omitempty"`
	CommandNetworks   []string `json:"commandNetworks,omitempty"`
	CommandUID        string   `json:"commandUid,omitempty" doc:"Effective user ID for commands on this runner"`
	ScriptRevision    string   `json:"scriptRevision,omitempty"`
	ScriptTimeoutMS   int64    `json:"scriptTimeoutMs,omitempty"`
	Requests          []string `json:"requests,omitempty" doc:"The addresses this runner sends named requests to"`
	// Lists is only on the entry of a runner that lets people approve what its file doesn't list.
	Lists *HostList `json:"lists,omitempty" doc:"What this runner's file lists. Anything else needs a person's approval."`
}

// HostList is what a runner's file lets its host's tools reach without anybody's approval.
type HostList struct {
	Tools              []string `json:"tools,omitempty" doc:"Tools that act and are switched on"`
	Containers         []string `json:"containers,omitempty"`
	Units              []string `json:"units,omitempty"`
	Paths              []string `json:"paths,omitempty"`
	Network            []string `json:"network,omitempty"`
	Projects           []string `json:"projects,omitempty"`
	Namespaces         []string `json:"namespaces,omitempty"`
	Kernel             *bool    `json:"kernel,omitempty" doc:"Whether the kernel's log is listed. False rules it out."`
	ReadOnlyContainers []string `json:"readOnlyContainers,omitempty"`
	ReadOnlyUnits      []string `json:"readOnlyUnits,omitempty"`
	CommandContainers  []string `json:"commandContainers,omitempty" doc:"Containers for scripts, which docker_inspect shows too"`
}

type Runner struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	PublicKey   string            `json:"-"`
	Labels      map[string]string `json:"labels"`
	Tools       []ToolSpec        `json:"tools"`
	Version     string            `json:"version"`
	OS          string            `json:"os"`
	Arch        string            `json:"arch"`
	ReplicaID   *string           `json:"-"`
	Online      bool              `json:"online"`
	ConnectedAt *time.Time        `json:"connectedAt"`
	LastSeenAt  *time.Time        `json:"lastSeenAt"`
	RevokedAt   *time.Time        `json:"revokedAt"`
	CreatedAt   time.Time         `json:"createdAt"`
}

type RunnerToken struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	TokenHash string            `json:"-"`
	Labels    map[string]string `json:"labels"`
	RunnerID  *string           `json:"runnerId"`
	CreatedBy string            `json:"createdBy"`
	CreatedAt time.Time         `json:"createdAt"`
	ExpiresAt time.Time         `json:"expiresAt"`
	UsedAt    *time.Time        `json:"usedAt"`
}

type RunnerCallStatus string

const (
	RunnerCallQueued RunnerCallStatus = "queued"
	RunnerCallSent   RunnerCallStatus = "sent"
	RunnerCallDone   RunnerCallStatus = "done"
)

// RunnerCall is one tool call on its way to a runner and back.
type RunnerCall struct {
	ID         string
	RunnerID   string
	Tool       string
	Args       json.RawMessage
	Status     RunnerCallStatus
	ClaimedBy  string
	Output     string
	IsError    bool
	Truncated  bool
	CreatedAt  time.Time
	DeadlineAt time.Time
	FinishedAt *time.Time
}

// Withdrawn distinguishes Firstline closing a queued call from the host replying.
// Both end up done, but only a call sent to the host has a claimant.
func (c RunnerCall) Withdrawn() bool {
	return c.Status == RunnerCallDone && c.IsError && c.ClaimedBy == ""
}

type Runbook struct {
	ID         string    `json:"id"`
	Slug       string    `json:"slug"`
	Title      string    `json:"title"`
	Body       string    `json:"body" doc:"Markdown"`
	Components []string  `json:"components" doc:"Component slugs it applies to"`
	Checks     []string  `json:"checks" doc:"Globs on check names it applies to"`
	Draft      bool      `json:"draft,omitempty" doc:"It came from a plugin, and the responder doesn't see it until somebody takes it over"`
	Managed    bool      `json:"managed"`
	CreatedAt  time.Time `json:"createdAt"`
	UpdatedAt  time.Time `json:"updatedAt"`
	FromPlugin
}

// Counts reports whether the responder may read it. It's an instruction to the responder, so
// somebody has to stand behind it.
func (r Runbook) Counts() bool { return !r.Draft && !r.Paused }

// Change is something that happened to the infrastructure, such as a deploy.
type Change struct {
	ID         string    `json:"id"`
	Kind       string    `json:"kind" example:"deploy"`
	Title      string    `json:"title"`
	Body       string    `json:"body"`
	URL        string    `json:"url"`
	Components []string  `json:"components" doc:"Component slugs"`
	Author     string    `json:"author"`
	OccurredAt time.Time `json:"occurredAt"`
	CreatedAt  time.Time `json:"createdAt"`
}

// MCPServer is an operator-connected tool server the responder may use.
type MCPServer struct {
	ID         string    `json:"id"`
	Slug       string    `json:"slug" doc:"Prefix of its tool names"`
	Name       string    `json:"name"`
	URL        string    `json:"url"`
	HeadersEnc string    `json:"-"`
	Class      ToolClass `json:"class" doc:"Class of its tools unless listed in readTools" enum:"platform,read,operate,write,dangerous"`
	ReadTools  []string  `json:"readTools" doc:"Globs of tools that only read"`
	Enabled    bool      `json:"enabled"`
	Managed    bool      `json:"managed"`
	LastError  string    `json:"lastError"`
	CreatedAt  time.Time `json:"createdAt"`
	UpdatedAt  time.Time `json:"updatedAt"`
	FromPlugin
}

// Counts reports whether its tools can be used.
func (m MCPServer) Counts() bool { return m.Enabled && !m.Paused }

const (
	ReadWebPage = "read_web_page"
	SearchWeb   = "search_web"
)

func IsWebTool(name string) bool { return name == ReadWebPage || name == SearchWeb }

// PageForRules is how rules and limits see the address of a page, given its normal form. Many sites
// take an escaped slash for a plain one, so it mustn't get around a rule.
func PageForRules(address string) string { return strings.ReplaceAll(address, "%2F", "/") }
