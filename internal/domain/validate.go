package domain

import (
	"bytes"
	"encoding/json"
	"path"
	"regexp"
	"time"
)

// Validate checks a rule's globs, expressions and effects.
func (r PolicyRule) Validate() error {
	if r.Name == "" {
		return Invalid("name", "is required")
	}
	for field, globs := range map[string][]string{"tools": r.Tools, "runners": r.Runners, "components": r.Components} {
		for _, g := range globs {
			if _, err := path.Match(g, ""); err != nil || g == "" {
				return Invalid(field, "%q isn't a valid pattern", g)
			}
		}
	}
	for _, c := range r.Classes {
		if !c.Valid() {
			return Invalid("classes", "%q isn't a class", c)
		}
	}
	for name, expr := range r.Args {
		if _, err := WholeMatch(expr); err != nil {
			return Invalid("args", "%s: %v", name, err)
		}
	}
	if !r.Effect.Valid() {
		return Invalid("effect", "must be allow, ask or deny")
	}
	if r.AutonomousEffect != nil && !r.AutonomousEffect.Valid() {
		return Invalid("autonomousEffect", "must be allow, ask or deny")
	}
	if r.MaxPerIncident != nil && *r.MaxPerIncident < 1 {
		return Invalid("maxPerIncident", "must be at least 1")
	}
	return nil
}

// WholeMatch compiles an expression so it has to match all of a value, newlines included.
func WholeMatch(expr string) (*regexp.Regexp, error) {
	if _, err := regexp.Compile(expr); err != nil {
		return nil, err
	}
	return regexp.Compile(`(?s)\A(?:` + expr + `)\z`)
}

// SettingsSection reads a whole section and checks it. What's left out, in an item of a list
// too, gets its default. Unknown fields are refused.
func SettingsSection(section string, body json.RawMessage) (any, error) {
	s := DefaultSettings()
	var target any
	switch section {
	case "statusPage":
		target = &s.StatusPage
	case "correlation":
		target = &s.Correlation
	case "paging":
		target = &s.Paging
	case "responder":
		target = &s.Responder
	case "publish":
		target = &s.Publish
	case "retention":
		target = &s.Retention
	default:
		return nil, Invalid("section", "doesn't exist")
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(target); err != nil {
		return nil, Invalid("", "%v", err)
	}
	if err := s.Validate(); err != nil {
		return nil, err
	}
	return target, nil
}

var hexColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// Validate checks every section.
func (s Settings) Validate() error {
	within := func(field string, v, low, high int64) error {
		if v < low || v > high {
			return Invalid(field, "must be between %d and %d", low, high)
		}
		return nil
	}
	severityOrNever := func(field, v string) error {
		if v == "never" || Severity(v).Valid() {
			return nil
		}
		if field == "onOpenSeverity" {
			if v == "auto" {
				return nil
			}
			return Invalid(field, "must be auto, minor, major, critical or never")
		}
		return Invalid(field, "must be minor, major, critical or never")
	}
	if s.StatusPage.Title == "" {
		return Invalid("title", "is required")
	}
	if !hexColor.MatchString(s.StatusPage.AccentColor) {
		return Invalid("accentColor", "must look like #d9480f")
	}
	if _, err := time.LoadLocation(s.StatusPage.Timezone); err != nil || s.StatusPage.Timezone == "" {
		return Invalid("timezone", "isn't a known time zone")
	}
	for _, err := range []error{
		within("historyDays", int64(s.StatusPage.HistoryDays), 7, 365),
		within("graceSeconds", s.Correlation.GraceSeconds, 0, 86400),
		within("groupSeconds", s.Correlation.GroupSeconds, 0, 86400),
		within("reopenSeconds", s.Correlation.ReopenSeconds, 0, 604800),
		within("resolveSeconds", s.Correlation.ResolveSeconds, 0, 86400),
		within("unresolvedMinutes", s.Paging.UnresolvedMinutes, 0, 10080),
		within("remindMinutes", s.Paging.RemindMinutes, 0, 1440),
		within("maxConcurrent", int64(s.Responder.MaxConcurrent), 1, 20),
		within("maxMinutes", s.Responder.MaxMinutes, 1, 1440),
		within("maxActions", int64(s.Responder.MaxActions), 0, 1000),
		within("alertDays", s.Retention.AlertDays, 1, 3650),
		within("outputDays", s.Retention.OutputDays, 1, 3650),
		severityOrNever("onOpenSeverity", s.Paging.OnOpenSeverity),
		severityOrNever("alwaysSeverity", s.Paging.AlwaysSeverity),
	} {
		if err != nil {
			return err
		}
	}
	if u := s.Correlation.Unmapped; u != "incident" && u != "ignore" {
		return Invalid("unmapped", "must be incident or ignore")
	}
	r := s.Responder
	switch {
	case r.Engine != "claude-code" && r.Engine != "anthropic":
		return Invalid("engine", "must be claude-code or anthropic")
	case r.Model == "":
		return Invalid("model", "is required")
	case !r.Mode.Valid():
		return Invalid("mode", "must be observe, assist or autonomous")
	case !r.MinSeverity.Valid():
		return Invalid("minSeverity", "must be minor, major or critical")
	case r.MaxCostUSD < 0:
		return Invalid("maxCostUsd", "can't be negative")
	}
	seen := map[string]bool{}
	for _, t := range s.Publish.Targets {
		switch {
		case t.ID == "" || seen[t.ID]:
			return Invalid("targets", "each needs its own id")
		case t.Kind == "directory" && t.Path == "":
			return Invalid("targets", "%s needs a path", t.ID)
		case t.Kind == "s3" && t.Bucket == "":
			return Invalid("targets", "%s needs a bucket", t.ID)
		case t.Kind == "github" && t.Repository == "":
			return Invalid("targets", "%s needs a repository", t.ID)
		case t.Kind != "directory" && t.Kind != "s3" && t.Kind != "github":
			return Invalid("targets", "%q isn't a kind of target", t.Kind)
		}
		seen[t.ID] = true
	}
	return nil
}
