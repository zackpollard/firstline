package domain

import (
	"slices"
	"time"
)

// ComponentStatus is what a component shows on the status page.
type ComponentStatus string

const (
	StatusOperational ComponentStatus = "operational"
	StatusMaintenance ComponentStatus = "maintenance"
	StatusDegraded    ComponentStatus = "degraded"
	StatusOutage      ComponentStatus = "outage"
)

var statusRank = map[ComponentStatus]int{StatusOperational: 0, StatusMaintenance: 1, StatusDegraded: 2, StatusOutage: 3}

func (s ComponentStatus) Valid() bool { _, ok := statusRank[s]; return ok }

// Worse reports whether s is worse than other.
func (s ComponentStatus) Worse(other ComponentStatus) bool { return statusRank[s] > statusRank[other] }

// WorstStatus returns the worst of the given statuses, or operational.
func WorstStatus(all ...ComponentStatus) ComponentStatus {
	worst := StatusOperational
	for _, s := range all {
		if s.Worse(worst) {
			worst = s
		}
	}
	return worst
}

// Impact is what a firing check means for its component.
type Impact string

const (
	ImpactNone     Impact = "none"
	ImpactDegraded Impact = "degraded"
	ImpactOutage   Impact = "outage"
)

func (i Impact) Valid() bool { return i == ImpactNone || i == ImpactDegraded || i == ImpactOutage }

// Status is the component status an impact produces.
func (i Impact) Status() ComponentStatus {
	switch i {
	case ImpactOutage:
		return StatusOutage
	case ImpactDegraded:
		return StatusDegraded
	default:
		return StatusOperational
	}
}

type ComponentGroup struct {
	ID        string    `json:"id"`
	Slug      string    `json:"slug"`
	Name      string    `json:"name"`
	Position  int       `json:"position"`
	Collapsed bool      `json:"collapsed" doc:"Start folded on the status page while everything in it is operational"`
	Managed   bool      `json:"managed"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Component is something people depend on. Hosts and databases are components
// too, usually internal ones that others depend on.
type Component struct {
	ID                 string           `json:"id"`
	Slug               string           `json:"slug"`
	Name               string           `json:"name"`
	Description        string           `json:"description"`
	GroupID            *string          `json:"groupId"`
	Position           int              `json:"position"`
	Public             bool             `json:"public"`
	Critical           bool             `json:"critical" doc:"An outage here makes an incident critical"`
	EscalationPolicyID *string          `json:"escalationPolicyId" doc:"Policy for new pages when this component is the likely cause. Null uses the default."`
	AlwaysPage         bool             `json:"alwaysPage" doc:"Pages about this component ignore working hours"`
	RunnerID           *string          `json:"runnerId" doc:"The runner on the host this component lives on"`
	DependsOn          []string         `json:"dependsOn" doc:"IDs of components this one needs"`
	Status             ComponentStatus  `json:"status" enum:"operational,maintenance,degraded,outage"`
	StatusSince        time.Time        `json:"statusSince"`
	OverrideStatus     *ComponentStatus `json:"overrideStatus" enum:"operational,maintenance,degraded,outage"`
	OverrideReason     string           `json:"overrideReason"`
	Managed            bool             `json:"managed"`
	CreatedAt          time.Time        `json:"createdAt"`
	UpdatedAt          time.Time        `json:"updatedAt"`
}

// StatusInterval is a stretch of time a component spent in one status.
type StatusInterval struct {
	ID          string          `json:"id"`
	ComponentID string          `json:"componentId"`
	Status      ComponentStatus `json:"status" enum:"operational,maintenance,degraded,outage"`
	StartedAt   time.Time       `json:"startedAt"`
	EndedAt     *time.Time      `json:"endedAt"`
}

// DayUptime is one bar of the uptime history.
type DayUptime struct {
	Date           string          `json:"date" example:"2026-12-20"`
	Worst          ComponentStatus `json:"worst" enum:"operational,maintenance,degraded,outage"`
	OutageSeconds  int64           `json:"outageSeconds"`
	DegradedSecs   int64           `json:"degradedSeconds"`
	HasData        bool            `json:"hasData"`
	IncidentNumber []int64         `json:"incidents,omitempty"`
}

type Uptime struct {
	ComponentID string      `json:"componentId"`
	Percent     *float64    `json:"percent" doc:"Null until there is data"`
	Days        []DayUptime `json:"days"`
}

type MaintenanceStatus string

const (
	MaintenanceScheduled MaintenanceStatus = "scheduled"
	MaintenanceActive    MaintenanceStatus = "active"
	MaintenanceCompleted MaintenanceStatus = "completed"
	MaintenanceCancelled MaintenanceStatus = "cancelled"
)

type Maintenance struct {
	ID           string            `json:"id"`
	Title        string            `json:"title"`
	Description  string            `json:"description"`
	Status       MaintenanceStatus `json:"status" enum:"scheduled,active,completed,cancelled"`
	Public       bool              `json:"public"`
	ComponentIDs []string          `json:"componentIds"`
	StartsAt     time.Time         `json:"startsAt"`
	EndsAt       time.Time         `json:"endsAt"`
	StartedAt    *time.Time        `json:"startedAt"`
	CompletedAt  *time.Time        `json:"completedAt"`
	CreatedBy    string            `json:"createdBy"`
	CreatedAt    time.Time         `json:"createdAt"`
	UpdatedAt    time.Time         `json:"updatedAt"`
}

// Window is from when to when the work goes on, as far as that's known: what happened, or else
// what's planned.
func (m Maintenance) Window() (from, to time.Time) {
	from, to = m.StartsAt, m.EndsAt
	if m.StartedAt != nil {
		from = *m.StartedAt
	}
	if m.CompletedAt != nil {
		to = *m.CompletedAt
	}
	return from, to
}

// Covers reports whether a component, or anything that it needs, is part of the work.
func (m Maintenance) Covers(deps map[string][]string, componentID string) bool {
	return slices.Contains(m.ComponentIDs, componentID) ||
		slices.ContainsFunc(Upstream(deps, componentID), func(id string) bool { return slices.Contains(m.ComponentIDs, id) })
}
