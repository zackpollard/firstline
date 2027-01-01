package configfile

import (
	"encoding/json"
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
	Slug             string   `json:"slug"`
	Name             string   `json:"name"`
	Description      string   `json:"description"`
	Group            string   `json:"group"`
	Position         int      `json:"position"`
	Public           bool     `json:"public"`
	Critical         bool     `json:"critical"`
	EscalationPolicy string   `json:"escalationPolicy"`
	AlwaysPage       bool     `json:"alwaysPage"`
	Runner           string   `json:"runner"`
	DependsOn        []string `json:"dependsOn"`
}

type source struct {
	Name    string            `json:"name"`
	Kind    domain.SourceKind `json:"kind"`
	Config  map[string]any    `json:"config"`
	Token   string            `json:"token"`
	Enabled *bool             `json:"enabled"`
}

func (s source) source() (domain.Source, error) {
	if s.Config == nil {
		s.Config = map[string]any{}
	}
	config, err := json.Marshal(s.Config)
	return domain.Source{Name: s.Name, Kind: s.Kind, Config: config, Enabled: enabled(s.Enabled)}, err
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

// monitor is written too, in this order.
type monitor struct {
	Name         string               `json:"name"`
	Kind         domain.MonitorKind   `json:"kind"`
	Component    string               `json:"component,omitempty"`
	Runner       string               `json:"runner,omitempty"`
	Enabled      *bool                `json:"enabled,omitempty"`
	Muted        bool                 `json:"muted,omitempty"`
	Impact       *domain.Impact       `json:"impact,omitempty"`
	GraceSeconds *int64               `json:"graceSeconds,omitempty"`
	Interval     int64                `json:"intervalSeconds,omitempty"`
	Timeout      int64                `json:"timeoutSeconds,omitempty"`
	Failures     int                  `json:"failuresToFire,omitempty"`
	Slug         string               `json:"slug,omitempty"`
	Token        string               `json:"token,omitempty"`
	Config       domain.MonitorConfig `json:"config"`
}

func (v monitor) monitor() domain.Monitor {
	// What's stored leaves out empty collections, so they compare as missing.
	if len(v.Config.Headers) == 0 {
		v.Config.Headers = nil
	}
	if len(v.Config.ExpectStatus) == 0 {
		v.Config.ExpectStatus = nil
	}
	if r := v.Config.Read; r != nil {
		if len(r.Only) == 0 {
			r.Only = nil
		}
		if len(r.Except) == 0 {
			r.Except = nil
		}
		if len(r.ID) == 0 {
			r.ID = nil
		}
		if len(r.Text) == 0 {
			r.Text = nil
		}
	}
	m := domain.Monitor{
		Kind: v.Kind, Name: v.Name, Config: v.Config, Slug: v.Slug, IntervalSeconds: v.Interval, TimeoutSeconds: v.Timeout,
		FailuresToFire: v.Failures, Enabled: enabled(v.Enabled),
	}
	if v.Runner != "" { // its name stands in for its ID until the monitor is saved
		m.RunnerID = &v.Runner
	}
	return m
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

	// What validation makes of Config.
	stored  string
	summary string
	skip    bool // because this version doesn't have its kind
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

type appConfig struct {
	ID           int64  `json:"id"`
	PrivateKey   string `json:"privateKey"`
	Installation int64  `json:"installation"`
	Server       string `json:"server"`
}
