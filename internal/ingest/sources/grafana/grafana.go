// Package grafana receives alerts from Grafana's own alerting.
package grafana

import (
	"cmp"
	"context"
	_ "embed"

	"github.com/zackpollard/firstline/internal/ingest/sources"
	"github.com/zackpollard/firstline/internal/integration"
)

//go:embed testdata/grafana.json
var example []byte

func link(a sources.Alert) string { return cmp.Or(a.PanelURL, a.DashboardURL, a.GeneratorURL) }

// isTest finds what Grafana's test button sends, and never resolves.
func isTest(a sources.Alert) bool {
	return len(a.Labels) == 2 && a.Labels["alertname"] == "TestAlert" && a.Labels["instance"] == "Grafana"
}

func Definition() sources.Definition {
	return sources.Definition{
		Info: integration.Info{
			Kind: "grafana", Name: "Grafana", Description: "Alerts from Grafana's own alerting.", Docs: "internal/ingest/README.md#alertmanager-and-grafana", Order: 1,
			Display: integration.Display{Guide: &integration.Guide{
				Steps: []integration.Step{
					{Say: "In Grafana, open **Alerting**, then **Contact points**, and add one with the integration **Webhook**."},
					{Say: "Paste this as the **URL**, with **POST** as the HTTP method.", Code: &integration.Code{Label: "URL", Text: "{{address}}"}},
					{Say: "Leave **Disable resolved message** off, so Firstline hears when things recover."},
					{Say: "Under **Notification policies**, send your alerts to this contact point."},
				},
				Test:  integration.Step{Say: "Press **Test** on the contact point. This source then shows that it was heard from. Each alert turns up as a check the first time it fires."},
				Notes: []integration.Step{{Say: sources.SeverityNote}},
			}},
		},
		Parse: func(_ context.Context, r sources.Request) ([]sources.Signal, error) {
			return sources.Group(r.Body, link, isTest)
		},
		Example: example,
	}
}
