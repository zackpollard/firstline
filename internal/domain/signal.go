package domain

import (
	"encoding/json"
	"time"
)

type SourceKind string

const (
	SourceKuma         SourceKind = "kuma"
	SourceHealthchecks SourceKind = "healthchecks"
	SourceAlertmanager SourceKind = "alertmanager"
	SourceGrafana      SourceKind = "grafana"
	SourceNetdata      SourceKind = "netdata"
	SourceWebhook      SourceKind = "webhook"
	// SourceBuiltin is the one source that owns the checks of built-in monitors.
	SourceBuiltin SourceKind = "builtin"
)

// BuiltinSourceID is the fixed ID of the built-in source.
const BuiltinSourceID = "src_builtin"

type Source struct {
	ID         string          `json:"id"`
	Kind       SourceKind      `json:"kind" enum:"kuma,healthchecks,alertmanager,grafana,netdata,webhook,builtin"`
	Name       string          `json:"name"`
	TokenHint  string          `json:"tokenHint" doc:"Last characters of the URL token"`
	Config     json.RawMessage `json:"config"`
	Enabled    bool            `json:"enabled"`
	Managed    bool            `json:"managed"`
	LastSeenAt *time.Time      `json:"lastSeenAt"`
	CreatedAt  time.Time       `json:"createdAt"`
	UpdatedAt  time.Time       `json:"updatedAt"`
}

type CheckState string

const (
	CheckUnknown CheckState = "unknown"
	CheckOK      CheckState = "ok"
	CheckFiring  CheckState = "firing"
)

// Check is the current state of one thing a source watches.
type Check struct {
	ID              string            `json:"id"`
	SourceID        string            `json:"sourceId"`
	ExternalKey     string            `json:"externalKey"`
	Name            string            `json:"name"`
	ComponentID     *string           `json:"componentId"`
	Impact          Impact            `json:"impact" enum:"none,degraded,outage"`
	GraceSeconds    *int64            `json:"graceSeconds" doc:"Null uses the default"`
	Muted           bool              `json:"muted"`
	State           CheckState        `json:"state" enum:"unknown,ok,firing"`
	StateSince      time.Time         `json:"stateSince"`
	Summary         string            `json:"summary"`
	Labels          map[string]string `json:"labels"`
	URL             string            `json:"url"`
	IncidentID      *string           `json:"incidentId"`
	LastIncidentID  *string           `json:"lastIncidentId"`
	SuppressedBy    *string           `json:"suppressedBy"`
	SuppressedUntil *time.Time        `json:"suppressedUntil"`
	Managed         bool              `json:"managed"`
	LastSeenAt      time.Time         `json:"lastSeenAt"`
	CreatedAt       time.Time         `json:"createdAt"`
}

// Signal is what an ingest adapter makes of one part of a payload.
type Signal struct {
	ExternalKey    string
	Name           string
	State          CheckState
	Summary        string
	URL            string
	Labels         map[string]string
	OccurredAt     time.Time
	IdempotencyKey string
	// Impact is a hint used only when the check is first seen.
	Impact Impact
	// Heartbeat marks a signal that only proves the source is alive.
	Heartbeat bool
}

// Alert is one state change as a source reported it. Payload is untrusted.
type Alert struct {
	ID             string     `json:"id"`
	SourceID       string     `json:"sourceId"`
	CheckID        string     `json:"checkId"`
	IdempotencyKey string     `json:"-"`
	State          CheckState `json:"state" enum:"unknown,ok,firing"`
	Title          string     `json:"title"`
	Summary        string     `json:"summary"`
	Payload        string     `json:"payload,omitempty"`
	OccurredAt     time.Time  `json:"occurredAt"`
	ReceivedAt     time.Time  `json:"receivedAt"`
}

type MonitorKind string

const (
	MonitorHeartbeat MonitorKind = "heartbeat"
	MonitorHTTP      MonitorKind = "http"
	MonitorTCP       MonitorKind = "tcp"
	MonitorDNS       MonitorKind = "dns"
)

// MonitorConfig is the settings for every kind of monitor; each uses some of them.
type MonitorConfig struct {
	URL            string            `json:"url,omitempty"`
	Method         string            `json:"method,omitempty"`
	Headers        map[string]string `json:"headers,omitempty"`
	ExpectStatus   []string          `json:"expectStatus,omitempty" doc:"Codes or ranges such as 200-299"`
	ExpectBody     string            `json:"expectBody,omitempty" doc:"Text the response must contain"`
	NoRedirects    bool              `json:"noRedirects,omitempty"`
	SkipTLSVerify  bool              `json:"skipTlsVerify,omitempty"`
	CertDaysLeft   int               `json:"certDaysLeft,omitempty" doc:"Fire when the certificate has fewer days left"`
	Address        string            `json:"address,omitempty" doc:"host:port for TCP"`
	Hostname       string            `json:"hostname,omitempty" doc:"Name to look up for DNS"`
	RecordType     string            `json:"recordType,omitempty"`
	Resolver       string            `json:"resolver,omitempty"`
	ExpectRecord   string            `json:"expectRecord,omitempty"`
	HeartbeatGrace int64             `json:"heartbeatGraceSeconds,omitempty" doc:"Extra time before a missing heartbeat fires"`
}

type Monitor struct {
	ID              string        `json:"id"`
	Kind            MonitorKind   `json:"kind" enum:"heartbeat,http,tcp,dns"`
	Name            string        `json:"name"`
	CheckID         string        `json:"checkId"`
	Config          MonitorConfig `json:"config"`
	IntervalSeconds int64         `json:"intervalSeconds"`
	TimeoutSeconds  int64         `json:"timeoutSeconds"`
	FailuresToFire  int           `json:"failuresToFire"`
	Failures        int           `json:"failures"`
	TokenHint       string        `json:"tokenHint"`
	Enabled         bool          `json:"enabled"`
	Managed         bool          `json:"managed"`
	LastOKAt        *time.Time    `json:"lastOkAt"`
	LastRunAt       *time.Time    `json:"lastRunAt"`
	NextRunAt       time.Time     `json:"nextRunAt"`
	LastError       string        `json:"lastError"`
	LastLatencyMS   *int64        `json:"lastLatencyMs"`
	CreatedAt       time.Time     `json:"createdAt"`
	UpdatedAt       time.Time     `json:"updatedAt"`
}
