package ingest

import (
	"cmp"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

type groupedAlert struct {
	Fingerprint, Status, GeneratorURL, PanelURL, DashboardURL string
	StartsAt, EndsAt                                          any
	Labels, Annotations                                       map[string]string
}

func alertmanager(body []byte, _ http.Header, _ json.RawMessage) ([]domain.Signal, error) {
	return group(body, false)
}

func group(body []byte, isGrafana bool) ([]domain.Signal, error) {
	var p struct{ Alerts []json.RawMessage }
	if err := jsonBody(body, &p); err != nil {
		return nil, err
	}
	if p.Alerts == nil {
		return nil, domain.Invalid("alerts", "expected an array")
	}
	var out []domain.Signal
	for _, raw := range p.Alerts {
		var a groupedAlert
		if err := jsonBody(raw, &a); err != nil {
			return nil, err
		}
		// Grafana's test button sends this, and never resolves it.
		if isGrafana && len(a.Labels) == 2 && a.Labels["alertname"] == "TestAlert" && a.Labels["instance"] == "Grafana" {
			out = append(out, domain.Signal{Heartbeat: true})
			continue
		}
		if a.Fingerprint == "" {
			return nil, domain.Invalid("fingerprint", "is required on each alert")
		}
		sig := domain.Signal{ExternalKey: a.Fingerprint, Name: alertName(a.Labels), Labels: a.Labels, URL: a.GeneratorURL,
			Summary: cmp.Or(a.Annotations["summary"], a.Annotations["description"])}
		if len(p.Alerts) > 1 {
			sig.Payload = string(raw)
		}
		if isGrafana {
			sig.URL = cmp.Or(a.PanelURL, a.DashboardURL, a.GeneratorURL)
		}
		// After a disconnect the source can fire again with the original start.
		start, err := eventTime(a.StartsAt)
		if err != nil {
			return nil, err
		}
		if !start.IsZero() {
			sig.Summary = strings.TrimSpace(sig.Summary + " Started at " + start.Format(time.RFC3339Nano) + ".")
		}
		end, err := eventTime(a.EndsAt)
		if err != nil {
			return nil, err
		}
		switch a.Status {
		case "resolved":
			sig.State = domain.CheckOK
		case "firing":
			sig.State = domain.CheckFiring
		case "":
			if end.IsZero() {
				return nil, domain.Invalid("status", "expected firing or resolved on each alert")
			}
			sig.State = domain.CheckOK
		default:
			return nil, domain.Invalid("status", "expected firing or resolved on each alert")
		}
		switch strings.ToLower(a.Labels["severity"]) {
		case "warning", "info":
			sig.Impact = domain.ImpactDegraded
		case "none": // such as kube-prometheus's Watchdog, which always fires
			sig.Impact = domain.ImpactNone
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
