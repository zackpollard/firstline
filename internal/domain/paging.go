package domain

import (
	"slices"
	"time"
)

// ChannelKind is one of those in internal/paging/channels.
type ChannelKind string

// Channel is one way to reach a user. Its configuration holds credentials and
// is never returned by the API; Summary describes it instead.
type Channel struct {
	LinkCode     string            `json:"-"`
	ChatOptions  map[string]string `json:"chatOptions,omitempty" doc:"Chat switches, without the bot token"`
	ID           string            `json:"id"`
	UserID       string            `json:"userId"`
	Kind         ChannelKind       `json:"kind"`
	Name         string            `json:"name"`
	EndpointHash string            `json:"endpointHash,omitempty" doc:"Lowercase hexadecimal SHA-256 of the browser push endpoint in UTF-8"`
	ConfigEnc    string            `json:"-"`
	Summary      string            `json:"summary" example:"topic alerts on ntfy.sh"`
	HookHash     *string           `json:"-"`
	Position     int               `json:"position"`
	UrgentOnly   bool              `json:"urgentOnly" doc:"Used only for urgent pages"`
	Enabled      bool              `json:"enabled"`
	Managed      bool              `json:"managed"`
	Unlinked     bool              `json:"unlinked,omitempty" doc:"A chat that nobody is linked to yet, so only Acknowledge works there"`
	TestedAt     *time.Time        `json:"testedAt"`
	NightTestAt  *time.Time        `json:"nightTestAt,omitempty" doc:"When a test goes out that was asked for ahead, for a phone that sleeps by then"`
	LastError    string            `json:"lastError"`
	Device       *Device           `json:"device,omitempty" doc:"What the browser or app behind a \"This device\" channel says about itself"`
	CreatedAt    time.Time         `json:"createdAt"`
	UpdatedAt    time.Time         `json:"updatedAt"`
}

// Device is the browser or app behind a channel that pushes to it.
type Device struct {
	ChannelID string  `json:"-"`
	KeyHash   *string `json:"-"`
	Platform  string  `json:"platform" enum:",android,ios" doc:"Empty for a browser"`
	Version   string  `json:"version" doc:"The app's version"`
	Speaks    int     `json:"-"`
	// Phone is whether its silence means something. A computer is off at night.
	Phone bool `json:"-"`
	// Expired is whether it was Firstline that switched the channel off, and not its owner.
	Expired   bool       `json:"-"`
	ArrivedAt *time.Time `json:"arrivedAt" doc:"When it last said that a page or a test arrived. Null if it never has."`
}

// Rota shares on-call between members in turn, ShiftDays at a time from StartsAt.
type Rota struct {
	ID        string    `json:"id"`
	Slug      string    `json:"slug"`
	Name      string    `json:"name"`
	Timezone  string    `json:"timezone"`
	StartsAt  time.Time `json:"startsAt"`
	ShiftDays int       `json:"shiftDays"`
	Members   []string  `json:"members" doc:"User IDs in order"`
	Managed   bool      `json:"managed"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type RotaOverride struct {
	ID        string    `json:"id"`
	RotaID    string    `json:"rotaId"`
	UserID    string    `json:"userId"`
	StartsAt  time.Time `json:"startsAt"`
	EndsAt    time.Time `json:"endsAt"`
	CreatedAt time.Time `json:"createdAt"`
}

type PageTarget struct {
	Kind string `json:"kind" enum:"user,rota"`
	ID   string `json:"id"`
}

type EscalationStep struct {
	Targets     []PageTarget `json:"targets"`
	WaitMinutes int          `json:"waitMinutes" doc:"How long to wait for an acknowledgement before the next step"`
}

type EscalationPolicy struct {
	ID        string           `json:"id"`
	Slug      string           `json:"slug"`
	Name      string           `json:"name"`
	IsDefault bool             `json:"isDefault"`
	Steps     []EscalationStep `json:"steps"`
	Repeat    int              `json:"repeat" doc:"How many times to run all steps"`
	Managed   bool             `json:"managed"`
	CreatedAt time.Time        `json:"createdAt"`
	UpdatedAt time.Time        `json:"updatedAt"`
}

// Pages reports whether any step goes to the target.
func (p EscalationPolicy) Pages(target PageTarget) bool {
	return slices.ContainsFunc(p.Steps, func(s EscalationStep) bool { return slices.Contains(s.Targets, target) })
}

type Urgency string

const (
	UrgencyNormal Urgency = "normal"
	UrgencyUrgent Urgency = "urgent"
)

type PageStatus string

const (
	PageHeld      PageStatus = "held"      // nobody is in hours
	PageActive    PageStatus = "active"    // escalating
	PageAcked     PageStatus = "acked"     // someone saw it, whoever has the incident
	PageExhausted PageStatus = "exhausted" // nobody answered
	PageCancelled PageStatus = "cancelled" // no longer needed
)

func (s PageStatus) Live() bool { return s == PageHeld || s == PageActive }

// PageReasonKind says why a human is needed.
type PageReasonKind string

const (
	ReasonQuestion    PageReasonKind = "question"
	ReasonApproval    PageReasonKind = "approval"
	ReasonRequested   PageReasonKind = "requested"
	ReasonSeverity    PageReasonKind = "severity"
	ReasonUnavailable PageReasonKind = "responder_unavailable"
	ReasonHandover    PageReasonKind = "handover"
	ReasonUnresolved  PageReasonKind = "unresolved"
)

type PageReason struct {
	Kind  PageReasonKind `json:"kind" enum:"question,approval,requested,severity,responder_unavailable,handover,unresolved"`
	Text  string         `json:"text"`
	RefID string         `json:"refId,omitempty" doc:"The question or tool call behind it"`
	// Severity is the incident's severity when a severity reason was added.
	Severity Severity  `json:"severity,omitempty" enum:"minor,major,critical"`
	At       time.Time `json:"at"`
}

type Page struct {
	ID         string         `json:"id"`
	IncidentID string         `json:"incidentId"`
	PolicyID   *string        `json:"policyId"`
	Urgency    Urgency        `json:"urgency" enum:"normal,urgent"`
	Status     PageStatus     `json:"status" enum:"held,active,acked,exhausted,cancelled"`
	Title      string         `json:"title"`
	Body       string         `json:"body"`
	Reasons    []PageReason   `json:"reasons"`
	Step       int            `json:"step" doc:"-1 while only the lead is being paged"`
	Round      int            `json:"round"`
	RoundsLeft int            `json:"roundsLeft"`
	LeadUserID *string        `json:"leadUserId" doc:"Whoever acknowledged last time; they hear first"`
	NextAt     *time.Time     `json:"nextAt"`
	CreatedAt  time.Time      `json:"createdAt"`
	AckedAt    *time.Time     `json:"ackedAt"`
	AckedBy    *string        `json:"ackedBy"`
	RemindedAt *time.Time     `json:"remindedAt"`
	EndedAt    *time.Time     `json:"endedAt"`
	UpdatedAt  time.Time      `json:"updatedAt"`
	Deliveries []PageDelivery `json:"deliveries,omitempty"`
}

type DeliveryStatus string

const (
	DeliveryPending DeliveryStatus = "pending"
	DeliverySending DeliveryStatus = "sending"
	DeliverySent    DeliveryStatus = "sent"
	DeliveryFailed  DeliveryStatus = "failed"
	DeliveryAcked   DeliveryStatus = "acked"
	DeliveryDropped DeliveryStatus = "dropped" // acknowledged elsewhere before it was sent
)

type PageDelivery struct {
	ID             string         `json:"id"`
	PageID         string         `json:"pageId"`
	UserID         string         `json:"userId"`
	ChannelID      *string        `json:"channelId"`
	ChannelKind    ChannelKind    `json:"channelKind"`
	Step           int            `json:"step"`
	Round          int            `json:"round"`
	Status         DeliveryStatus `json:"status" enum:"pending,sending,sent,failed,acked,dropped"`
	Attempts       int            `json:"attempts"`
	NextAttemptAt  *time.Time     `json:"nextAttemptAt"`
	CancelTokenEnc string         `json:"-"`
	ProviderRef    string         `json:"-"`
	AckHash        string         `json:"-"`
	Error          string         `json:"error"`
	CreatedAt      time.Time      `json:"createdAt"`
	SentAt         *time.Time     `json:"sentAt"`
	// ArriveBy is only set for a device that has said before when something arrived.
	ArriveBy  *time.Time `json:"-"`
	ArrivedAt *time.Time `json:"arrivedAt" doc:"When the phone or browser said that it showed the page"`
	AckedAt   *time.Time `json:"ackedAt"`
}
