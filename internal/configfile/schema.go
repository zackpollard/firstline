package configfile

import (
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

type group struct {
	Slug      string `json:"slug"`
	Name      string `json:"name"`
	Position  int    `json:"position"`
	Collapsed bool   `json:"collapsed"`
}

type component struct {
	Slug        string   `json:"slug"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Group       string   `json:"group"`
	Position    int      `json:"position"`
	Public      bool     `json:"public"`
	Critical    bool     `json:"critical"`
	AlwaysPage  bool     `json:"alwaysPage"`
	Runner      string   `json:"runner"`
	DependsOn   []string `json:"dependsOn"`
}

type source struct {
	Name    string            `json:"name"`
	Kind    domain.SourceKind `json:"kind"`
	Config  map[string]any    `json:"config"`
	Token   string            `json:"token"`
	Enabled *bool             `json:"enabled"`
}

type checkRule struct {
	Source       string            `json:"source"`
	MatchName    string            `json:"matchName"`
	MatchLabels  map[string]string `json:"matchLabels"`
	Component    string            `json:"component"`
	Impact       *domain.Impact    `json:"impact"`
	GraceSeconds *int64            `json:"graceSeconds"`
	Muted        bool              `json:"muted"`
}

type monitor struct {
	Name         string               `json:"name"`
	Kind         domain.MonitorKind   `json:"kind"`
	Config       domain.MonitorConfig `json:"config"`
	Component    string               `json:"component"`
	Impact       *domain.Impact       `json:"impact"`
	GraceSeconds *int64               `json:"graceSeconds"`
	Muted        bool                 `json:"muted"`
	Interval     int64                `json:"intervalSeconds"`
	Timeout      int64                `json:"timeoutSeconds"`
	Failures     int                  `json:"failuresToFire"`
	Token        string               `json:"token"`
	Enabled      *bool                `json:"enabled"`
}

type user struct {
	Name     string               `json:"name"`
	Email    string               `json:"email"`
	Role     domain.Role          `json:"role"`
	Timezone string               `json:"timezone"`
	Hours    []domain.HoursWindow `json:"hours"`
	Channels []channel            `json:"channels"`
}

type channel struct {
	Name       string             `json:"name"`
	Kind       domain.ChannelKind `json:"kind"`
	Config     map[string]any     `json:"config"`
	Enabled    *bool              `json:"enabled"`
	UrgentOnly bool               `json:"urgentOnly"`
}

type rota struct {
	Slug      string    `json:"slug"`
	Name      string    `json:"name"`
	Timezone  string    `json:"timezone"`
	StartsAt  time.Time `json:"startsAt"`
	ShiftDays int       `json:"shiftDays"`
	Members   []string  `json:"members"`
}

type escalation struct {
	Slug    string `json:"slug"`
	Name    string `json:"name"`
	Default bool   `json:"isDefault"`
	Repeat  int    `json:"repeat"`
	Steps   []step `json:"steps"`
}

type step struct {
	Wait    int `json:"waitMinutes"`
	Targets []struct {
		User string `json:"user"`
		Rota string `json:"rota"`
	} `json:"targets"`
}

type policyRule struct {
	Name             string             `json:"name"`
	Tools            []string           `json:"tools"`
	Classes          []domain.ToolClass `json:"classes"`
	Runners          []string           `json:"runners"`
	Components       []string           `json:"components"`
	Args             map[string]string  `json:"args"`
	Effect           domain.Effect      `json:"effect"`
	AutonomousEffect *domain.Effect     `json:"autonomousEffect"`
	MaxPerIncident   *int               `json:"maxPerIncident"`
	Reason           string             `json:"reason"`
	Enabled          *bool              `json:"enabled"`
}

func (r policyRule) rule() domain.PolicyRule {
	return domain.PolicyRule{
		Name:             r.Name,
		Tools:            r.Tools,
		Classes:          r.Classes,
		Runners:          r.Runners,
		Components:       r.Components,
		Args:             r.Args,
		Effect:           r.Effect,
		AutonomousEffect: r.AutonomousEffect,
		MaxPerIncident:   r.MaxPerIncident,
		Reason:           r.Reason,
		Enabled:          enabled(r.Enabled),
		Managed:          true,
	}
}

func enabled(v *bool) bool { return v == nil || *v }

type runbook struct {
	Slug       string   `json:"slug"`
	Title      string   `json:"title"`
	Components []string `json:"components"`
	Checks     []string `json:"checks"`
	Body       string   `json:"-"`
}
