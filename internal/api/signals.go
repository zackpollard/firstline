package api

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"path"
	"slices"

	"github.com/danielgtaylor/huma/v2"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
)

type sourceCreate struct {
	Kind   domain.SourceKind `json:"kind"`
	Name   string            `json:"name" minLength:"1" maxLength:"100"`
	Config json.RawMessage   `json:"config,omitempty"`
}

type sourceEdit struct {
	Name    *string         `json:"name,omitempty" minLength:"1" maxLength:"100"`
	Config  json.RawMessage `json:"config,omitempty"`
	Enabled *bool           `json:"enabled,omitempty"`
}

// CreatedSource carries the URL to give the tool, which is shown once.
type CreatedSource struct {
	Source domain.Source `json:"source"`
	URL    string        `json:"url"`
}

type SecretURL struct {
	URL string `json:"url" doc:"Shown once"`
}

type checksInput struct {
	SourceID string `query:"sourceId"`
	State    string `query:"state" enum:"unknown,ok,firing"`
	Unmapped bool   `query:"unmapped"`
}

type checkEdit struct {
	Name         *string `json:"name,omitempty" minLength:"1" maxLength:"200"`
	ComponentID  *string `json:"componentId,omitempty" doc:"An empty string detaches it"`
	Impact       *string `json:"impact,omitempty" enum:"none,degraded,outage,source" doc:"source follows what the source reports"`
	GraceSeconds *int64  `json:"graceSeconds,omitempty" minimum:"-1" maximum:"86400" doc:"-1 goes back to the default"`
	Muted        *bool   `json:"muted,omitempty"`
	Configured   *bool   `json:"configured,omitempty" enum:"false" doc:"Send false to go back to the check rules"`
}

type checkRuleBody struct {
	ID           string            `json:"id,omitempty" doc:"An existing rule ID. Rules from config files are left alone."`
	SourceID     *string           `json:"sourceId,omitempty"`
	MatchName    string            `json:"matchName,omitempty" maxLength:"200"`
	MatchLabels  map[string]string `json:"matchLabels,omitempty"`
	ComponentID  *string           `json:"componentId,omitempty"`
	Impact       *domain.Impact    `json:"impact,omitempty" enum:"none,degraded,outage"`
	GraceSeconds *int64            `json:"graceSeconds,omitempty" minimum:"0" maximum:"86400"`
	Muted        bool              `json:"muted,omitempty"`
}

// A pattern that can't be read matches nothing, and applying the rules takes the checks
// that nothing matches off their components.
func (b *checkRuleBody) Resolve(_ huma.Context, at *huma.PathBuffer) []error {
	problems := pattern(at.With("matchName"), b.MatchName)
	for name, glob := range b.MatchLabels {
		problems = append(problems, pattern(at.With("matchLabels."+name), glob)...)
	}
	return problems
}

func pattern(location, glob string) []error {
	if _, err := path.Match(glob, ""); err != nil {
		return []error{&huma.ErrorDetail{Location: location, Message: "isn't a pattern Firstline can read", Value: glob}}
	}
	return nil
}

type checksEdit struct {
	IDs  []string  `json:"ids" minItems:"1" maxItems:"500"`
	Edit checkEdit `json:"edit"`
}

type monitorBody struct {
	Kind            domain.MonitorKind   `json:"kind" enum:"heartbeat,http,tcp,dns,ping,app"`
	Name            string               `json:"name" minLength:"1" maxLength:"100"`
	Config          domain.MonitorConfig `json:"config"`
	Slug            *string              `json:"slug,omitempty" maxLength:"100" doc:"For heartbeats, reached with the ping key at /ping/{key}/{slug}. Left out, a change keeps the one it has"`
	RunnerID        *string              `json:"runnerId,omitempty" doc:"The runner that checks it, or empty for Firstline itself. Left out, a change keeps the one it has"`
	IntervalSeconds int64                `json:"intervalSeconds,omitempty" minimum:"0" maximum:"2678400" doc:"At least 10, or 300 for an app report, and left out for a heartbeat with a schedule"`
	TimeoutSeconds  int64                `json:"timeoutSeconds,omitempty" minimum:"1" maximum:"300" default:"10" doc:"60 for the other kinds; an app report may take up to 300"`
	FailuresToFire  int                  `json:"failuresToFire,omitempty" minimum:"1" maximum:"20" doc:"Failures in a row before it fires. Left out, it's 1 for a heartbeat and 2 for the rest"`
	Enabled         *bool                `json:"enabled,omitempty"`
	Check           core.CheckSettings   `json:"check,omitempty" doc:"Used only when creating; edit the check afterwards"`
}

// CreatedMonitor carries a heartbeat's URL, which is shown once.
type CreatedMonitor struct {
	Monitor domain.Monitor `json:"monitor"`
	URL     string         `json:"url,omitempty"`
}

// tryMonitorBody is the body of trying a monitor, the same as for creating one, but the
// kind is refused here rather than by an enum, and a name isn't needed yet: somebody tries
// before they think of one.
type tryMonitorBody struct {
	Kind            domain.MonitorKind   `json:"kind"`
	Name            string               `json:"name,omitempty" maxLength:"100"`
	Config          domain.MonitorConfig `json:"config"`
	Slug            *string              `json:"slug,omitempty" maxLength:"100" doc:"For heartbeats, reached with the ping key at /ping/{key}/{slug}. Left out, a change keeps the one it has"`
	RunnerID        *string              `json:"runnerId,omitempty" doc:"The runner that checks it, or empty for Firstline itself. Left out, a change keeps the one it has"`
	IntervalSeconds int64                `json:"intervalSeconds,omitempty" minimum:"0" maximum:"2678400" doc:"At least 10, or 300 for an app report, and left out for a heartbeat with a schedule"`
	TimeoutSeconds  int64                `json:"timeoutSeconds,omitempty" minimum:"1" maximum:"300" default:"10" doc:"60 for the other kinds; an app report may take up to 300"`
	FailuresToFire  int                  `json:"failuresToFire,omitempty" minimum:"1" maximum:"20" doc:"Failures in a row before it fires. Left out, it's 1 for a heartbeat and 2 for the rest"`
	Enabled         *bool                `json:"enabled,omitempty"`
	Check           core.CheckSettings   `json:"check,omitempty" doc:"Accepted as creating a monitor does, and ignored: nothing is saved"`
}

// TryMonitorProblem is one problem a tried app report found.
type TryMonitorProblem struct {
	Text string `json:"text"`
	Link string `json:"link,omitempty" doc:"An address to read more, or empty"`
}

// TryMonitorReport is what reading the answer of a try gave.
type TryMonitorReport struct {
	Problems []TryMonitorProblem `json:"problems" doc:"The problems found, in the order of the answer"`
	Entries  int                 `json:"entries" doc:"How many entries of the list were looked at, whether they counted or not"`
	LeftOut  int                 `json:"leftOut" doc:"How many more problems there were than are shown"`
	Unread   int                 `json:"unread" doc:"How many entries weren't looked at"`
}

// TryMonitorAnswer is what trying a monitor before it's saved gave. A failed ask is an
// answer, not an error.
type TryMonitorAnswer struct {
	NotAsked  string            `json:"notAsked,omitempty" doc:"Why nobody could ask, such as a runner that's away"`
	Problem   string            `json:"problem,omitempty" doc:"Why there's no answer to read: the app refused, or took too long"`
	LatencyMS int64             `json:"latencyMs"`
	Report    *TryMonitorReport `json:"report" doc:"The problems read out of the answer. Null when there's no answer to read"`
}

// MonitorHistory is what a monitor saw.
type MonitorHistory struct {
	Uptime    domain.MonitorUptime `json:"uptime"`
	Hours     []domain.MonitorHour `json:"hours" doc:"What its probes found, oldest first. Hours without one are left out"`
	Runs      []domain.MonitorRun  `json:"runs" doc:"What a heartbeat's job reported, newest first"`
	Incidents []domain.Incident    `json:"incidents" doc:"The newest ones it was part of"`
}

type monitorHistoryInput struct {
	ByID
	Days int `query:"days" default:"30" minimum:"1" maximum:"366" doc:"How far back the hours go"`
}

type pingKeyBody struct {
	Key string `json:"key,omitempty" maxLength:"200" doc:"One that jobs use already. Left out, it's a new one"`
}

// NewPingKey carries the ping key, which is shown once.
type NewPingKey struct {
	Key string `json:"key"`
}

func (a *API) registerSignals() {
	handle(a, domain.RoleViewer, tagSignals, http.MethodGet, "/sources", "listSources", "Where alerts come from", func(ctx context.Context, _ *None) ([]domain.Source, error) {
		return a.Store.SourcesWithStatus(ctx)
	})
	handle(a, domain.RoleAdmin, tagSignals, http.MethodPost, "/sources", "createSource", "Connect an alert source", func(ctx context.Context, in *Sent[sourceCreate]) (CreatedSource, error) {
		s, url, err := a.Sources.Create(ctx, actor(ctx), in.Body.Kind, in.Body.Name, in.Body.Config)
		if err != nil {
			return CreatedSource{}, err
		}
		return CreatedSource{Source: *s, URL: url}, nil
	})
	handle(a, domain.RoleAdmin, tagSignals, http.MethodPatch, "/sources/{id}", "updateSource", "Change an alert source", func(ctx context.Context, in *ByIDSent[sourceEdit]) (*domain.Source, error) {
		return a.Sources.Update(ctx, actor(ctx), in.ID, in.Body.Name, in.Body.Config, in.Body.Enabled)
	})
	handle(a, domain.RoleAdmin, tagSignals, http.MethodPost, "/sources/{id}/rotate", "rotateSource", "Replace a source's URL", func(ctx context.Context, in *ByID) (SecretURL, error) {
		url, err := a.Sources.Rotate(ctx, actor(ctx), in.ID)
		return SecretURL{URL: url}, err
	})
	handle(a, domain.RoleAdmin, tagSignals, http.MethodDelete, "/sources/{id}", "deleteSource", "Disconnect a source and forget its checks", func(ctx context.Context, in *ByID) (None, error) {
		return None{}, a.Sources.Delete(ctx, actor(ctx), in.ID)
	})

	handle(a, domain.RoleViewer, tagSignals, http.MethodGet, "/checks", "listChecks", "Everything the sources watch", func(ctx context.Context, in *checksInput) ([]domain.Check, error) {
		return a.Store.Checks(ctx, store.CheckFilter{SourceID: in.SourceID, State: domain.CheckState(in.State), Unmapped: in.Unmapped})
	})
	handleEdit(a, domain.RoleAdmin, tagSignals, http.MethodPatch, "/checks", "updateChecks", "Change several checks at once", func(ctx context.Context, in *Sent[checksEdit]) ([]domain.Check, error) {
		ids := []string{}
		for _, id := range in.Body.IDs {
			c, err := a.Store.Check(ctx, id)
			if err != nil {
				return nil, err
			}
			if c.Managed && !in.Body.Edit.onlyMutes() {
				return nil, domain.ErrManaged
			}
			in.Body.Edit.apply(&c)
			if err := a.Store.ConfigureCheck(ctx, &c); err != nil {
				return nil, err
			}
			// Whoever mutes a problem that's muted along with its monitor wants it to stay that way.
			if muted := in.Body.Edit.Muted; muted != nil && *muted {
				if err := a.Store.KeepMuted(ctx, c.ID); err != nil {
					return nil, err
				}
			}
			if err := a.Store.AppendAudit(ctx, actor(ctx), "check.configure", "check", c.ID, c.Name, in.Body.Edit); err != nil {
				return nil, err
			}
			if err := a.Publisher.Publish(ctx, core.EventCheckChanged, "", c.ID, nil); err != nil {
				return nil, err
			}
			if c.IncidentID != nil {
				ids = append(ids, *c.IncidentID)
			}
		}
		if reset := in.Body.Edit.Configured; reset != nil && !*reset {
			ids = nil
			if err := a.Signals.ApplyRules(ctx); err != nil {
				return nil, err
			}
		}
		slices.Sort(ids)
		if err := a.Incidents.RefreshComponents(ctx, slices.Compact(ids)); err != nil {
			return nil, err
		}
		if err := a.Projector.Recompute(ctx); err != nil {
			return nil, err
		}
		// Going back to the rules changes more than the edit said.
		out := make([]domain.Check, len(in.Body.IDs))
		for i, id := range in.Body.IDs {
			var err error
			if out[i], err = a.Store.Check(ctx, id); err != nil {
				return nil, err
			}
		}
		return out, nil
	})
	handle(a, domain.RoleViewer, tagSignals, http.MethodGet, "/check-rules", "listCheckRules", "Which component new checks belong to, first match wins", func(ctx context.Context, _ *None) ([]domain.CheckRule, error) {
		return a.Store.CheckRules(ctx)
	})
	handleEdit(a, domain.RoleAdmin, tagSignals, http.MethodPut, "/check-rules", "replaceCheckRules", "Replace console rules and apply them after rules from config files", func(ctx context.Context, in *ruleEdit[checkRuleBody]) ([]domain.CheckRule, error) {
		current, err := a.Store.CheckRules(ctx)
		if err != nil {
			return nil, err
		}
		if err := checkVersion(in.Version, current, rulesChanged); err != nil {
			return nil, err
		}
		rules := make([]domain.CheckRule, len(in.Body))
		for i, b := range in.Body {
			rules[i] = domain.CheckRule{ID: b.ID, SourceID: b.SourceID, MatchName: b.MatchName, MatchLabels: b.MatchLabels, ComponentID: b.ComponentID, Impact: b.Impact, GraceSeconds: b.GraceSeconds, Muted: b.Muted}
		}
		err = a.save(ctx, "checkrules.replace", "checkrules", func() string { return "" }, "", false, func(ctx context.Context) error {
			if err := a.Store.ReplaceConsoleCheckRules(ctx, rules); err != nil {
				return err
			}
			return a.Signals.ApplyRules(ctx)
		})
		if err != nil {
			return nil, err
		}
		if err := a.Incidents.RefreshComponents(ctx, nil); err != nil {
			return nil, err
		}
		if err := a.Projector.Recompute(ctx); err != nil {
			return nil, err
		}
		return a.Store.CheckRules(ctx)
	})
	handle(a, domain.RoleViewer, tagSignals, http.MethodGet, "/checks/{id}/alerts", "listAlerts", "What a source said about a check", func(ctx context.Context, in *ByID) ([]domain.Alert, error) {
		return a.Store.Alerts(ctx, 100, in.ID)
	})
	handleEdit(a, domain.RoleAdmin, tagSignals, http.MethodDelete, "/checks/{id}", "deleteCheck", "Forget a check until its source mentions it again", func(ctx context.Context, in *ByID) (None, error) {
		c, err := a.Store.Check(ctx, in.ID)
		if err != nil {
			return None{}, err
		}
		if c.SourceID == domain.BuiltinSourceID {
			return None{}, domain.Invalid("id", "Firstline keeps this check itself; it goes with the monitor or runner that it belongs to")
		}
		if c.IncidentID != nil {
			return None{}, domain.Invalid("id", "it's part of an open incident; resolve that first")
		}
		if err := a.save(ctx, "check.delete", "check", func() string { return c.ID }, c.Name, c.Managed, func(ctx context.Context) error { return a.Store.DeleteCheck(ctx, c.ID) }); err != nil {
			return None{}, err
		}
		return None{}, a.Projector.Recompute(ctx)
	})

	handle(a, domain.RoleViewer, tagSignals, http.MethodGet, "/monitors", "listMonitors", "Built-in checks and heartbeats", func(ctx context.Context, _ *None) ([]domain.Monitor, error) {
		return a.Monitors.List(ctx)
	})
	monitor := func(m domain.Monitor, b monitorBody) domain.Monitor {
		m.Kind, m.Name, m.Config, m.IntervalSeconds, m.TimeoutSeconds, m.FailuresToFire = b.Kind, b.Name, b.Config, b.IntervalSeconds, b.TimeoutSeconds, b.FailuresToFire
		m.Enabled = b.Enabled == nil || *b.Enabled
		return m
	}
	handleEdit(a, domain.RoleAdmin, tagSignals, http.MethodPost, "/monitors", "createMonitor", "Add a built-in check", func(ctx context.Context, in *Sent[monitorBody]) (CreatedMonitor, error) {
		var m domain.Monitor
		set(&m.Slug, in.Body.Slug)
		if in.Body.RunnerID != nil && *in.Body.RunnerID != "" {
			m.RunnerID = in.Body.RunnerID
		}
		made, url, err := a.Monitors.Create(ctx, actor(ctx), monitor(m, in.Body), in.Body.Check)
		if err != nil {
			return CreatedMonitor{}, err
		}
		return CreatedMonitor{Monitor: *made, URL: url}, nil
	})
	handle(a, domain.RoleAdmin, tagSignals, http.MethodPut, "/monitors/{id}", "updateMonitor", "Change a built-in check", func(ctx context.Context, in *ByIDSent[monitorBody]) (*domain.Monitor, error) {
		return a.Monitors.Update(ctx, actor(ctx), monitor(domain.Monitor{ID: in.ID}, in.Body), in.Body.Slug, in.Body.RunnerID)
	})
	handle(a, domain.RoleViewer, tagSignals, http.MethodGet, "/monitors/{id}/history", "getMonitorHistory", "What a built-in check saw", a.monitorHistory)
	handle(a, domain.RoleAdmin, tagSignals, http.MethodPost, "/monitors/try", "tryMonitor", "Ask an app once what's wrong, with settings that aren't saved", func(ctx context.Context, in *Sent[tryMonitorBody]) (TryMonitorAnswer, error) {
		b := in.Body
		m := domain.Monitor{Kind: b.Kind, Name: b.Name, Config: b.Config, IntervalSeconds: b.IntervalSeconds, TimeoutSeconds: b.TimeoutSeconds, FailuresToFire: b.FailuresToFire}
		m.Enabled = b.Enabled == nil || *b.Enabled
		set(&m.Slug, b.Slug)
		if b.RunnerID != nil && *b.RunnerID != "" {
			m.RunnerID = b.RunnerID
		}
		answer, err := a.Monitors.Try(ctx, actor(ctx), m)
		if err != nil {
			return TryMonitorAnswer{}, err
		}
		out := TryMonitorAnswer{NotAsked: answer.NotAsked, Problem: answer.Problem, LatencyMS: answer.LatencyMS}
		if answer.Report != nil {
			report := &TryMonitorReport{
				Entries: answer.Report.Entries, LeftOut: answer.Report.LeftOut, Unread: answer.Report.Unread,
				Problems: []TryMonitorProblem{},
			}
			for _, p := range answer.Report.Problems {
				report.Problems = append(report.Problems, TryMonitorProblem{Text: p.Text, Link: p.Link})
			}
			out.Report = report
		}
		return out, nil
	})
	handle(a, domain.RoleViewer, tagSignals, http.MethodGet, "/monitors/{id}/problems", "getMonitorProblems", "What an app says is wrong with itself", func(ctx context.Context, in *ByID) ([]domain.AppProblem, error) {
		m, err := a.Store.Monitor(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		if m.Kind != domain.MonitorApp {
			return []domain.AppProblem{}, nil
		}
		return a.Store.AppProblems(ctx, m.ID)
	})
	handle(a, domain.RoleViewer, tagSignals, http.MethodGet, "/ping-key", "getPingKey", "The key that opens every heartbeat with a slug", func(ctx context.Context, _ *None) (domain.PingKey, error) {
		return a.Monitors.PingKey(ctx)
	})
	handleEdit(a, domain.RoleAdmin, tagSignals, http.MethodPut, "/ping-key", "setPingKey", "Make or replace the ping key", func(ctx context.Context, in *Sent[pingKeyBody]) (out NewPingKey, err error) {
		old, err := a.Monitors.PingKey(ctx)
		if err != nil {
			return out, err
		}
		err = a.save(ctx, "ping_key.set", "ping_key", func() string { return "ping_key" }, "Ping key", old.Managed, func(ctx context.Context) error {
			out.Key, err = a.Monitors.SetPingKey(ctx, in.Body.Key)
			return err
		})
		return out, err
	})
	handle(a, domain.RoleAdmin, tagSignals, http.MethodPost, "/monitors/{id}/rotate", "rotateMonitor", "Replace a heartbeat's URL", func(ctx context.Context, in *ByID) (SecretURL, error) {
		url, err := a.Monitors.Rotate(ctx, actor(ctx), in.ID)
		return SecretURL{URL: url}, err
	})
	handle(a, domain.RoleResponder, tagSignals, http.MethodPost, "/monitors/{id}/run", "runMonitor", "Check it now. The answer has the result, unless a runner checks it: then it only starts", func(ctx context.Context, in *ByID) (*domain.Monitor, error) {
		return a.Monitors.RunNow(ctx, in.ID)
	})
	handle(a, domain.RoleAdmin, tagSignals, http.MethodDelete, "/monitors/{id}", "deleteMonitor", "Remove a built-in check", func(ctx context.Context, in *ByID) (None, error) {
		return None{}, a.Monitors.Delete(ctx, actor(ctx), in.ID)
	})
}

func (a *API) monitorHistory(ctx context.Context, in *monitorHistoryInput) (out MonitorHistory, err error) {
	m, err := a.Store.Monitor(ctx, in.ID)
	if err != nil {
		return out, err
	}
	if out.Uptime, err = a.Store.MonitorUptime(ctx, m); err != nil {
		return out, err
	}
	if out.Hours, err = a.Store.MonitorHours(ctx, m.ID, a.Clock.Now().AddDate(0, 0, -in.Days)); err != nil {
		return out, err
	}
	if out.Runs, err = a.Store.MonitorRuns(ctx, m.ID, math.MaxInt32); err != nil {
		return out, err
	}
	checks, err := a.Store.MonitorCheckIDs(ctx, m.ID)
	if err != nil {
		return out, err
	}
	out.Incidents, err = a.Store.Incidents(ctx, store.IncidentFilter{CheckIDs: checks, Limit: 20})
	return out, err
}

func (e checkEdit) onlyMutes() bool {
	return e.Name == nil && e.ComponentID == nil && e.Impact == nil && e.GraceSeconds == nil
}

func (e checkEdit) apply(c *domain.Check) {
	set(&c.Name, e.Name)
	set(&c.Muted, e.Muted)
	c.Configured = e.Configured == nil || *e.Configured
	if e.Impact != nil {
		impact := domain.Impact(*e.Impact)
		c.Impact = &impact
		if *e.Impact == "source" {
			c.Impact = nil
		}
	}
	if e.ComponentID != nil {
		c.ComponentID = e.ComponentID
		if *e.ComponentID == "" {
			c.ComponentID = nil
		}
	}
	if e.GraceSeconds != nil {
		c.GraceSeconds = e.GraceSeconds
		if *e.GraceSeconds < 0 {
			c.GraceSeconds = nil
		}
	}
}
