package sources

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/integration"
)

// Alert is one alert in the message that Prometheus came up with and other tools copied.
type Alert struct {
	Fingerprint, Status, GeneratorURL, PanelURL, DashboardURL string
	StartsAt, EndsAt                                          any
	Labels, Annotations                                       map[string]string
}

// Group reads such a message, each alert by itself. link chooses where to read more. isTest
// finds what a test button sends, which nothing ever takes back, and can be nil.
func Group(body []byte, link func(Alert) string, isTest func(Alert) bool) ([]Signal, error) {
	var p struct{ Alerts []json.RawMessage }
	if err := JSON(body, &p); err != nil {
		return nil, err
	}
	if p.Alerts == nil {
		return nil, integration.Invalid("alerts", "expected an array")
	}
	var out []Signal
	for _, raw := range p.Alerts {
		var a Alert
		if err := JSON(raw, &a); err != nil {
			return nil, err
		}
		if isTest != nil && isTest(a) {
			out = append(out, Signal{Heartbeat: true})
			continue
		}
		if a.Fingerprint == "" {
			return nil, integration.Invalid("fingerprint", "is required on each alert")
		}
		sig := Signal{ExternalKey: a.Fingerprint, Name: alertName(a.Labels), Labels: a.Labels, URL: link(a),
			Summary: cmp.Or(a.Annotations["summary"], a.Annotations["description"])}
		if len(p.Alerts) > 1 {
			sig.Payload = string(raw)
		}
		// After a disconnect the source can fire again with the original start.
		start, err := Time(a.StartsAt)
		if err != nil {
			return nil, err
		}
		if !start.IsZero() {
			sig.Summary = strings.TrimSpace(sig.Summary + " (started " + start.Format(time.RFC3339Nano) + ")")
		}
		end, err := Time(a.EndsAt)
		if err != nil {
			return nil, err
		}
		switch a.Status {
		case "resolved":
			sig.State = OK
		case "firing":
			sig.State = Firing
		case "":
			if end.IsZero() {
				return nil, integration.Invalid("status", "expected firing or resolved on each alert")
			}
			sig.State = OK
		default:
			return nil, integration.Invalid("status", "expected firing or resolved on each alert")
		}
		switch strings.ToLower(a.Labels["severity"]) {
		case "warning", "info":
			sig.Impact = Degraded
		case "none": // such as kube-prometheus's Watchdog, which always fires
			sig.Impact = NoImpact
		}
		out = append(out, sig)
	}
	return out, nil
}

func alertName(labels map[string]string) string {
	var details []string
	for k, v := range labels {
		if k != "severity" && k != "alertname" {
			details = append(details, k+"="+v)
		}
	}
	slices.Sort(details)
	name := labels["alertname"]
	if len(details) > 0 {
		name = strings.TrimSpace(name + " (" + strings.Join(details, ", ") + ")")
	}
	return name
}

// SeverityNote tells people how Group reads a severity.
const SeverityNote = "A `severity` label of `warning` or `info` counts as degraded, `none` never counts, and anything else counts as an outage."
