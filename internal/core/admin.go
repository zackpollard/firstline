package core

import (
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/integration"
)

// What the console shows about services. They live here so services don't import the API.

// CheckSettings is how a check counts towards a component.
type CheckSettings struct {
	ComponentID  *string        `json:"componentId,omitempty"`
	Impact       *domain.Impact `json:"impact,omitempty" enum:"none,degraded,outage"`
	GraceSeconds *int64         `json:"graceSeconds,omitempty" minimum:"0" maximum:"86400"`
}

// MonitorImport is a monitor that another tool has, the way it would come in. A preview has them,
// and the chosen ones are sent back as they are.
type MonitorImport struct {
	Key             string               `json:"key" maxLength:"200" doc:"What the other tool calls it in its alerts"`
	TheirName       string               `json:"theirName" maxLength:"1000" doc:"Its name in the other tool"`
	Address         string               `json:"address,omitempty" format:"uuid" doc:"What a job's address ends with, which stays the same"`
	Labels          map[string]string    `json:"labels,omitempty" doc:"Its tags there. Check rules can match them"`
	Name            string               `json:"name" minLength:"1" maxLength:"100"`
	Kind            domain.MonitorKind   `json:"kind" enum:"heartbeat,http,tcp,dns,ping"`
	Config          domain.MonitorConfig `json:"config"`
	Slug            string               `json:"slug,omitempty" maxLength:"100"`
	IntervalSeconds int64                `json:"intervalSeconds,omitempty" minimum:"0" maximum:"2678400"`
	TimeoutSeconds  int64                `json:"timeoutSeconds,omitempty" minimum:"1" maximum:"60"`
	FailuresToFire  int                  `json:"failuresToFire,omitempty" minimum:"1" maximum:"20"`
	Enabled         bool                 `json:"enabled"`
}

// Proposal is what would come of a monitor in another tool.
type Proposal struct {
	Monitor    *MonitorImport `json:"monitor,omitempty" doc:"Left out when it can't come in"`
	TheirName  string         `json:"theirName"`
	Check      CheckSettings  `json:"check" doc:"From the check that the other tool's source has for it, or else from the check rules"`
	Muted      bool           `json:"muted" doc:"That check or rule is muted, so this one will be too, without a comparison"`
	OldCheckID string         `json:"oldCheckId,omitempty" doc:"The check that the other tool's source has for it"`
	Changed    []string       `json:"changed" doc:"What will be different, a sentence each"`
	Refused    string         `json:"refused,omitempty" doc:"Why it can't come in"`
}

// ImportedMonitor has the address of a job, which is shown once.
type ImportedMonitor struct {
	Monitor domain.Monitor `json:"monitor"`
	URL     string         `json:"url,omitempty"`
}

// Comparison is a monitor that came from another tool, beside the check that the tool's source
// has for it.
type Comparison struct {
	MonitorID   string            `json:"monitorId"`
	State       domain.CheckState `json:"state" enum:"unknown,ok,firing"`
	Since       time.Time         `json:"since"`
	NoReport    bool              `json:"noReport" doc:"Its job hasn't reported to Firstline yet"`
	Kind        domain.SourceKind `json:"kind" doc:"The kind of tool that it came from"`
	Other       *OtherCheck       `json:"other,omitempty" doc:"Left out until the tool has told Firstline about it"`
	DifferSince *time.Time        `json:"differSince" doc:"Since when they've said different things, once that's two minutes"`
}

type OtherCheck struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Source     string            `json:"source" doc:"The name of the source"`
	State      domain.CheckState `json:"state" enum:"unknown,ok,firing"`
	Since      time.Time         `json:"since"`
	Muted      bool              `json:"muted"`
	InIncident bool              `json:"inIncident" doc:"It's part of an open incident"`
}

// UsedMonitor says whether a monitor now counts instead of the one that it was compared with.
type UsedMonitor struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Used bool   `json:"used"`
	Note string `json:"note,omitempty" doc:"Why not, or what's left to do"`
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

type ChannelField integration.Field

// ChatSetup is a chat app that somebody sets up. The settings are what they typed so far, or those
// of the channel with that ID, which has to be theirs.
type ChatSetup struct {
	Kind      string
	Config    map[string]string
	ChannelID string
}

// ChatLink is how to show whose account it is: open the URL, or send the Text to the bot. The Code
// then tells which account did.
type ChatLink struct{ URL, Text, Code string }

// ChatRooms are the chats that a bot can post in, and a link that adds it to more of them.
type ChatRooms struct {
	Rooms []ChatRoom `json:"rooms"`
	Add   string     `json:"add"`
}
type ChatRoom struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Pairing is a code that makes an app a channel of whoever shows it.
type Pairing struct {
	Link      string    `json:"link" doc:"For the app, as a QR code or opened on the phone itself. Treat it like a password until it's used."`
	ExpiresAt time.Time `json:"expiresAt"`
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
	UserID         string     `json:"userId"`
	ViaRotaID      *string    `json:"viaRotaId"`
	InHours        bool       `json:"inHours"`
	NextHours      *time.Time `json:"nextHours"`
	Channels       int        `json:"channels" doc:"Enabled channels for a normal page"`
	UrgentChannels int        `json:"urgentChannels" doc:"All enabled channels, including urgent-only channels"`
}

type ResponderStatus struct {
	OffAt   *time.Time     `json:"offAt,omitempty" doc:"When the command line switch disabled the responder"`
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

type PublishTargetStatus struct {
	TargetID    string     `json:"targetId"`
	LastSuccess *time.Time `json:"lastSuccess"`
	LastAttempt *time.Time `json:"lastAttempt"`
	LastError   string     `json:"lastError"`
}
