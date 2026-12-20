package domain

import (
	"fmt"
	"path"
	"strings"
)

// manyPublic is how many public components in outage make an incident critical.
const manyPublic = 5

// Glob matches a shell pattern against the whole of a value, ignoring case. In
// names, * also matches slashes.
func Glob(pattern, value string) bool {
	hide := strings.NewReplacer("/", "\x00")
	ok, err := path.Match(hide.Replace(strings.ToLower(pattern)), hide.Replace(strings.ToLower(value)))
	return err == nil && ok
}

// SeverityFor is the severity an incident's components call for right now.
func SeverityFor(components []IncidentComponent, byID map[string]Component) Severity {
	public := 0
	for _, ic := range components {
		c, ok := byID[ic.ComponentID]
		if !ok || ic.EffectiveImpact() != ImpactOutage || ic.RecoveredAt != nil {
			continue
		}
		if c.Critical {
			return SeverityCritical
		}
		if c.Public {
			public++
		}
	}
	switch {
	case public >= manyPublic:
		return SeverityCritical
	case public > 0:
		return SeverityMajor
	default:
		return SeverityMinor
	}
}

func (i Incident) HasPublicComponent(byID map[string]Component) bool {
	for _, ic := range i.Components {
		if byID[ic.ComponentID].Public {
			return true
		}
	}
	return false
}

// PublicTitle is what outsiders see as an incident's title. It never reveals the
// internal one.
func PublicTitle(i Incident, byID map[string]Component) string {
	if i.PublicTitle != "" {
		return i.PublicTitle
	}
	names, worst, now := publicImpact(i, byID)
	if len(names) == 0 {
		return "Service problem"
	}
	verb := "is"
	switch {
	case now && len(names) > 1:
		verb = "are"
	case !now && len(names) > 1:
		verb = "were"
	case !now:
		verb = "was"
	}
	if worst == ImpactOutage {
		return JoinNames(names) + " " + verb + " unavailable"
	}
	return JoinNames(names) + " " + verb + " having problems"
}

// PublicNames lists the public components an incident affects, in its own order. Once
// nothing is affected any more it lists those that were.
func PublicNames(i Incident, byID map[string]Component) []string {
	names, _, _ := publicImpact(i, byID)
	return names
}

func publicImpact(i Incident, byID map[string]Component) (names []string, worst Impact, now bool) {
	for _, now := range []bool{true, false} {
		names, worst := []string(nil), ImpactDegraded
		for _, ic := range i.Components {
			impact := ic.WorstImpact
			if now {
				impact = ic.EffectiveImpact()
			}
			c, ok := byID[ic.ComponentID]
			if !ok || !c.Public || impact.Status() == StatusOperational {
				continue
			}
			names = append(names, c.Name)
			if impact == ImpactOutage {
				worst = ImpactOutage
			}
		}
		if len(names) > 0 {
			return names, worst, now
		}
	}
	return nil, ImpactNone, false
}

// JoinNames writes a list as people do: "A", "A and B", "A, B and C", "A, B, C and 4 others".
func JoinNames(names []string) string {
	switch n := len(names); {
	case n == 0:
		return ""
	case n == 1:
		return names[0]
	case n <= 4:
		return strings.Join(names[:n-1], ", ") + " and " + names[n-1]
	default:
		return fmt.Sprintf("%s and %d others", strings.Join(names[:3], ", "), n-3)
	}
}
