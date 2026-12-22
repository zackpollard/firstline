package core

import (
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

// What the console shows about services. They live here so services don't import the API.

// CheckSettings is how a check counts towards a component.
type CheckSettings struct {
	ComponentID  *string        `json:"componentId,omitempty"`
	Impact       *domain.Impact `json:"impact,omitempty" enum:"none,degraded,outage"`
	GraceSeconds *int64         `json:"graceSeconds,omitempty" minimum:"0" maximum:"86400"`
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
