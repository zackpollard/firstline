package domain

import (
	"encoding/json"
	"time"
)

type SubscriptionKind string

const (
	SubscribeEmail   SubscriptionKind = "email"
	SubscribeWebhook SubscriptionKind = "webhook"
)

// Subscription sends incident and maintenance news to someone outside. Internal
// subscriptions are operator webhooks that also see internal incidents.
type Subscription struct {
	ID          string           `json:"id"`
	Kind        SubscriptionKind `json:"kind" enum:"email,webhook"`
	Target      string           `json:"target"`
	SecretEnc   string           `json:"-"`
	TokenHash   string           `json:"-"`
	Components  []string         `json:"components" doc:"Component IDs; empty means all"`
	Internal    bool             `json:"internal"`
	ConfirmedAt *time.Time       `json:"confirmedAt"`
	CreatedAt   time.Time        `json:"createdAt"`
}

type Notification struct {
	ID             string
	SubscriptionID string
	EventKey       string
	Payload        json.RawMessage
	Status         DeliveryStatus
	Attempts       int
	NextAttemptAt  *time.Time
	Error          string
	CreatedAt      time.Time
	SentAt         *time.Time
}

type AuditEntry struct {
	Seq        int64           `json:"seq"`
	ID         string          `json:"id"`
	Actor      Actor           `json:"actor"`
	Action     string          `json:"action" example:"component.update"`
	ObjectKind string          `json:"objectKind"`
	ObjectID   string          `json:"objectId"`
	ObjectName string          `json:"objectName"`
	Data       json.RawMessage `json:"data"`
	CreatedAt  time.Time       `json:"createdAt"`
}

// Event is a row of the outbox. Data never holds secrets or untrusted payloads.
type Event struct {
	Seq        int64           `json:"seq"`
	Type       string          `json:"type"`
	IncidentID string          `json:"incidentId,omitempty"`
	ObjectID   string          `json:"objectId,omitempty"`
	Data       json.RawMessage `json:"data"`
	CreatedAt  time.Time       `json:"createdAt"`
}

// Settings is everything an admin can change at run time. Each top-level field
// is stored under its own key, and omitted fields take their defaults.
type Settings struct {
	StatusPage  StatusPageSettings  `json:"statusPage"`
	Correlation CorrelationSettings `json:"correlation"`
	Paging      PagingSettings      `json:"paging"`
	Responder   ResponderSettings   `json:"responder"`
	Publish     PublishSettings     `json:"publish"`
	Retention   RetentionSettings   `json:"retention"`
}

type StatusPageSettings struct {
	Title          string   `json:"title"`
	Description    string   `json:"description"`
	LogoURL        string   `json:"logoUrl"`
	SupportURL     string   `json:"supportUrl"`
	AccentColor    string   `json:"accentColor" example:"#d9480f"`
	Timezone       string   `json:"timezone"`
	HistoryDays    int      `json:"historyDays"`
	ShowUptime     bool     `json:"showUptime"`
	Subscriptions  bool     `json:"subscriptions" doc:"Let visitors subscribe by email"`
	NeverSay       []string `json:"neverSay" doc:"Words and phrases that nobody, people included, may write in public text or the name of a public component"`
	PrivateMatches []string `json:"privateMatches" doc:"Words the responder and API tokens may not write in public text, such as internal domains"`
}

type CorrelationSettings struct {
	GraceSeconds   int64  `json:"graceSeconds"`
	GroupSeconds   int64  `json:"groupSeconds"`
	ReopenSeconds  int64  `json:"reopenSeconds"`
	ResolveSeconds int64  `json:"resolveSeconds"`
	Unmapped       string `json:"unmapped" enum:"incident,ignore"`
}

type PagingSettings struct {
	OnOpenSeverity    string `json:"onOpenSeverity" enum:"auto,minor,major,critical,never"`
	AlwaysSeverity    string `json:"alwaysSeverity" enum:"minor,major,critical,never"`
	UnresolvedMinutes int64  `json:"unresolvedMinutes"`
	RemindMinutes     int64  `json:"remindMinutes"`
}

type ResponderSettings struct {
	Web           bool     `json:"web" doc:"Read public pages and search the web"`
	Enabled       bool     `json:"enabled"`
	Engine        string   `json:"engine"`
	Model         string   `json:"model"`
	Mode          Mode     `json:"mode" enum:"observe,assist,autonomous"`
	MinSeverity   Severity `json:"minSeverity" enum:"minor,major,critical"`
	MaxConcurrent int      `json:"maxConcurrent"`
	MaxMinutes    int64    `json:"maxMinutes"`
	MaxActions    int      `json:"maxActions"`
	MaxCostUSD    float64  `json:"maxCostUsd" doc:"0 means no limit"`
	Instructions  string   `json:"instructions" doc:"Standing instructions from the operator"`
}

type PublishSettings struct {
	Targets []PublishTarget `json:"targets"`
}

// PublishTarget is somewhere the static copy of the status page goes. Credentials
// are referenced by the name of a stored secret, never held here.
type PublishTarget struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	Path       string `json:"path,omitempty"`
	Endpoint   string `json:"endpoint,omitempty"`
	Region     string `json:"region,omitempty"`
	Bucket     string `json:"bucket,omitempty"`
	Prefix     string `json:"prefix,omitempty"`
	Repository string `json:"repository,omitempty"`
	Branch     string `json:"branch,omitempty"`
	SecretName string `json:"secretName,omitempty"`
	Enabled    bool   `json:"enabled"`
}

type RetentionSettings struct {
	AlertDays  int64 `json:"alertDays"`
	OutputDays int64 `json:"outputDays" doc:"Tool output is cleared after this; the call itself is kept"`
}

func DefaultSettings() Settings {
	return Settings{
		StatusPage: StatusPageSettings{
			Title: "Status", AccentColor: "#d9480f", Timezone: "UTC", HistoryDays: 90,
			ShowUptime: true, NeverSay: []string{}, PrivateMatches: []string{},
		},
		Correlation: CorrelationSettings{GraceSeconds: 60, GroupSeconds: 300, ReopenSeconds: 900, ResolveSeconds: 300, Unmapped: "incident"},
		Paging:      PagingSettings{OnOpenSeverity: "auto", AlwaysSeverity: "critical", UnresolvedMinutes: 60, RemindMinutes: 30},
		Responder: ResponderSettings{
			Web: true, Engine: defaultEngine, Model: "sonnet", Mode: ModeObserve, MinSeverity: SeverityMinor,
			MaxConcurrent: 3, MaxMinutes: 60, MaxActions: 20,
		},
		Publish:   PublishSettings{Targets: []PublishTarget{}},
		Retention: RetentionSettings{AlertDays: 90, OutputDays: 90},
	}
}
