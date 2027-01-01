package domain

import (
	"encoding/json"
	"regexp"
	"strings"
	"time"
)

type SourceKind string

// SourceBuiltin is the one source that owns the checks of built-in monitors. The other kinds
// are in internal/ingest/sources.
const SourceBuiltin SourceKind = "builtin"

// BuiltinSourceID is the fixed ID of the built-in source.
const BuiltinSourceID = "src_builtin"

type Source struct {
	ID         string          `json:"id"`
	Kind       SourceKind      `json:"kind"`
	Name       string          `json:"name"`
	LastError  string          `json:"lastError,omitempty"`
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
	Impact          *Impact           `json:"impact" enum:"none,degraded,outage" doc:"Null follows what the source reports"`
	ReportedImpact  Impact            `json:"reportedImpact" enum:"none,degraded,outage"`
	Configured      bool              `json:"configured" doc:"Edited by hand, so check rules no longer apply"`
	GraceSeconds    *int64            `json:"graceSeconds" doc:"Null uses the default"`
	Muted           bool              `json:"muted"`
	State           CheckState        `json:"state" enum:"unknown,ok,firing"`
	StateSince      time.Time         `json:"stateSince"`
	BadSince        *time.Time        `json:"badSince" doc:"When the current bad spell began, flapping included"`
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
	// Impact is what this signal means for the component. Empty is outage.
	Impact Impact
	// Heartbeat marks a signal that only proves the source is alive.
	Heartbeat bool
	// Payload is this signal's own part of a request that carried several.
	Payload string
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

// UnnamedJob is what a job without a name is called, by the hash of its ID. The ID opens the job's
// address, so it's no name for it.
func UnnamedJob(hash string) string { return "Job without a name (" + hash[:8] + ")" }

type MonitorKind string

const (
	MonitorHeartbeat MonitorKind = "heartbeat"
	MonitorHTTP      MonitorKind = "http"
	MonitorTCP       MonitorKind = "tcp"
	MonitorDNS       MonitorKind = "dns"
	MonitorPing      MonitorKind = "ping"
	MonitorApp       MonitorKind = "app"
)

// DefaultFailures is how many failures in a row fire a monitor when its settings don't
// say. Probes get a second try. A heartbeat has waited out its grace already, and a job
// that reports a failure has failed.
func (k MonitorKind) DefaultFailures() int {
	if k == MonitorHeartbeat {
		return 1
	}
	return 2
}

// MonitorConfig is the settings for every kind of monitor; each uses some of them.
type MonitorConfig struct {
	URL            string            `json:"url,omitempty"`
	Method         string            `json:"method,omitempty"`
	Headers        map[string]string `json:"headers,omitempty" doc:"Write {{secret.name}} for a stored secret"`
	ExpectStatus   []string          `json:"expectStatus,omitempty" doc:"Codes or ranges such as 200-299"`
	ExpectBody     string            `json:"expectBody,omitempty" doc:"Text the response must contain"`
	NoRedirects    bool              `json:"noRedirects,omitempty"`
	SkipTLSVerify  bool              `json:"skipTlsVerify,omitempty"`
	CertWarnDays   *int              `json:"certWarnDays,omitempty" minimum:"0" maximum:"365" doc:"Days before the certificate expires that a check of its own warns. 14 if left out, or a quarter of the certificate's lifetime if that's shorter. 0 for never"`
	CertDaysLeft   int               `json:"certDaysLeft,omitempty" doc:"Fire when the certificate has fewer days left. The monitor itself then counts as down, and certWarnDays doesn't apply"`
	Address        string            `json:"address,omitempty" doc:"host:port for TCP"`
	Hostname       string            `json:"hostname,omitempty" doc:"Name to look up for DNS, or a name or address to ping"`
	RecordType     string            `json:"recordType,omitempty"`
	Resolver       string            `json:"resolver,omitempty"`
	ExpectRecord   string            `json:"expectRecord,omitempty"`
	Schedule       string            `json:"schedule,omitempty" example:"0 3 * * *" doc:"When a heartbeat's job runs, as five cron fields or a word such as @daily. It takes the place of intervalSeconds"`
	Timezone       string            `json:"timezone,omitempty" example:"Europe/London" doc:"The schedule's time zone. UTC if left out"`
	HeartbeatGrace int64             `json:"heartbeatGraceSeconds,omitempty" doc:"Extra time before a missing heartbeat fires, and how long a run may take. With a schedule it's an hour if left out"`
	// IgnoreUnfinished is what an upgrade sets, so nil keeps what's stored.
	IgnoreUnfinished *bool    `json:"ignoreUnfinished,omitempty" doc:"Don't fire for a run that has started and not finished within the grace"`
	Request          string   `json:"request,omitempty" doc:"The named request to call, for an app report"`
	Read             *AppRead `json:"read,omitempty" doc:"How to read the problems out of the answer, for an app report"`
	Help             string   `json:"help,omitempty" doc:"What to do about a problem, shown with it, for an app report"`
}

// AppRead says where the problems are in an app's answer. Its fields are those of
// appreport.Rules, in the same order, so that the monitor package can turn one into the
// other without copying; domain itself doesn't import appreport.
type AppRead struct {
	List   string              `json:"list,omitempty"`
	Only   map[string][]string `json:"only,omitempty"`
	Except map[string][]string `json:"except,omitempty"`
	ID     []string            `json:"id,omitempty"`
	Text   []string            `json:"text,omitempty"`
	Link   string              `json:"link,omitempty"`
}

// SecretRef is how a header of a monitor names a stored secret.
var SecretRef = regexp.MustCompile(`\{\{\s*secret\.([a-z0-9_]{1,64})\s*\}\}`)

// Secrets names the stored secrets that the headers refer to.
func (c MonitorConfig) Secrets() []string {
	var names []string
	for _, value := range c.Headers {
		for _, ref := range SecretRef.FindAllStringSubmatch(value, -1) {
			names = append(names, ref[1])
		}
	}
	return names
}

type Monitor struct {
	FromPlugin
	ID              string        `json:"id"`
	Kind            MonitorKind   `json:"kind" enum:"heartbeat,http,tcp,dns,ping,app"`
	Name            string        `json:"name"`
	CheckID         string        `json:"checkId"`
	Config          MonitorConfig `json:"config"`
	Slug            string        `json:"slug" doc:"A heartbeat with one can be reached with the ping key, at /ping/{key}/{slug}"`
	RunnerID        *string       `json:"runnerId" doc:"The runner that checks it. Null when Firstline does, and for a heartbeat"`
	IntervalSeconds int64         `json:"intervalSeconds" doc:"0 for a heartbeat with a schedule"`
	TimeoutSeconds  int64         `json:"timeoutSeconds"`
	FailuresToFire  int           `json:"failuresToFire"`
	Failures        int           `json:"failures"`
	TokenHint       string        `json:"tokenHint"`
	Enabled         bool          `json:"enabled"`
	Managed         bool          `json:"managed"`
	Comparing       bool          `json:"comparing" doc:"It came from another tool and still runs beside it. Its check is muted, so it opens no incident and isn't on the status page"`
	ComparedWith    *ComparedWith `json:"-"` // set while Comparing
	LastOKAt        *time.Time    `json:"lastOkAt"`
	LastRunAt       *time.Time    `json:"lastRunAt" doc:"The last probe, or a heartbeat's last report"`
	NextRunAt       time.Time     `json:"nextRunAt"`
	CutOffAt        *time.Time    `json:"cutOffAt" doc:"The deadline that a heartbeat was given more time for, because the connection to its component's runner was down. Null again after its next report"`
	UncheckedSince  *time.Time    `json:"uncheckedSince" doc:"Since when nobody could look at it. lastError says why, or still what was wrong before if a runner's connection broke less than a minute ago. Null while it's being checked"`
	AwayMS          int64         `json:"-"` // see UncheckedFor
	LastError       string        `json:"lastError" doc:"What went wrong last, or why it isn't being checked"`
	LastLatencyMS   *int64        `json:"lastLatencyMs"`
	CreatedAt       time.Time     `json:"createdAt"`
	UpdatedAt       time.Time     `json:"updatedAt"`
}

// EffectiveImpact is what the check means for its component now.
func (c Check) EffectiveImpact() Impact {
	if c.Impact != nil {
		return *c.Impact
	}
	if c.ReportedImpact == "" {
		return ImpactOutage
	}
	return c.ReportedImpact
}

// Derived reports whether Firstline made the check by itself: for a certificate, a runner's
// connection or what can't be checked. The key of a monitor's own check is the monitor's ID.
func (c Check) Derived() bool {
	return c.SourceID == BuiltinSourceID && strings.Contains(c.ExternalKey, ":")
}

// ProblemMonitorID is the ID of the monitor a problem's check belongs to, read from the check's
// external key. The second result is false for a check that isn't Firstline's own — a webhook's
// check can have any key — or for a key that only looks like a problem's.
func (c Check) ProblemMonitorID() (string, bool) {
	if c.SourceID != BuiltinSourceID {
		return "", false
	}
	return ProblemMonitorID(c.ExternalKey)
}

// Counts reports whether the check affects components and incidents at all.
func (c Check) Counts() bool {
	return c.State == CheckFiring && !c.Muted && c.EffectiveImpact() != ImpactNone
}

// InIncident reports whether an incident waits for the check to recover.
func (c Check) InIncident() bool { return c.IncidentID != nil && c.Counts() }

// CheckImpacts returns the worst current check impact on each affected component.
func CheckImpacts(checks []Check) map[string]Impact {
	out := map[string]Impact{}
	for _, c := range checks {
		if !c.Counts() || c.ComponentID == nil || c.SuppressedBy != nil {
			continue
		}
		id := *c.ComponentID
		if impact := c.EffectiveImpact(); impact.Status().Worse(out[id].Status()) {
			out[id] = impact
		}
	}
	return out
}

// Grace is how long the check must fire before anyone hears about it.
func (c Check) Grace(s CorrelationSettings) time.Duration {
	if c.GraceSeconds != nil {
		return time.Duration(*c.GraceSeconds) * time.Second
	}
	return time.Duration(s.GraceSeconds) * time.Second
}

// DueAt is when a firing check starts to count towards status and incidents, and
// false if it doesn't. lastResolvedAt is when its last incident resolved, if it did.
func (c Check) DueAt(s CorrelationSettings, lastResolvedAt *time.Time) (at time.Time, ok bool) {
	if !c.Counts() || c.SuppressedBy != nil {
		return time.Time{}, false
	}
	if c.IncidentID != nil {
		return c.StateSince, true
	}
	if lastResolvedAt != nil && !c.StateSince.Before(*lastResolvedAt) && c.StateSince.Sub(*lastResolvedAt) <= time.Duration(s.ReopenSeconds)*time.Second {
		return c.StateSince, true
	}
	from := c.StateSince
	if c.BadSince != nil {
		from = *c.BadSince
	}
	if c.SuppressedUntil != nil && c.SuppressedUntil.After(from) {
		from = *c.SuppressedUntil
	}
	return from.Add(c.Grace(s)), true
}

// CheckRule maps checks to a component when they're first seen. Empty matchers
// match anything; names and label values are globs, ignoring case.
type CheckRule struct {
	ID           string            `json:"id"`
	Position     int               `json:"position"`
	SourceID     *string           `json:"sourceId"`
	MatchName    string            `json:"matchName" example:"photos*"`
	MatchLabels  map[string]string `json:"matchLabels"`
	ComponentID  *string           `json:"componentId"`
	Impact       *Impact           `json:"impact" enum:"none,degraded,outage"`
	GraceSeconds *int64            `json:"graceSeconds"`
	Muted        bool              `json:"muted"`
	Managed      bool              `json:"managed"`
	CreatedAt    time.Time         `json:"createdAt"`
	UpdatedAt    time.Time         `json:"updatedAt"`
	FromPlugin
}

// Matches reports whether the rule applies to a check.
func (r CheckRule) Matches(c Check) bool {
	if r.Paused || r.SourceID != nil && *r.SourceID != c.SourceID || r.MatchName != "" && !Glob(r.MatchName, c.Name) {
		return false
	}
	for name, glob := range r.MatchLabels {
		if value, ok := c.Labels[name]; !ok || !Glob(glob, value) {
			return false
		}
	}
	return true
}

// Apply sets what the rule decides.
func (r CheckRule) Apply(c *Check) {
	c.ComponentID, c.Impact, c.GraceSeconds, c.Muted = r.ComponentID, r.Impact, r.GraceSeconds, r.Muted
}
