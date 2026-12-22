// Package alertmanager receives alerts from Prometheus's Alertmanager.
package alertmanager

import (
	"context"
	_ "embed"

	"github.com/zackpollard/firstline/internal/ingest/sources"
	"github.com/zackpollard/firstline/internal/integration"
)

//go:embed testdata/alertmanager.json
var example []byte

func Definition() sources.Definition {
	return sources.Definition{
		Info: integration.Info{
			Kind: "alertmanager", Name: "Alertmanager", Description: "Alerts from Prometheus.", Docs: "internal/ingest/README.md#alertmanager-and-grafana", Order: 1,
			Display: integration.Display{Guide: &integration.Guide{
				Steps: []integration.Step{
					{
						Say:  "Add a receiver to `alertmanager.yml`.",
						Code: &integration.Code{Label: "alertmanager.yml", Text: "receivers:\n  - name: firstline\n    webhook_configs:\n      - url: {{address|json}}\n        send_resolved: true"},
					},
					{
						Say:  "Send alerts to it. This sends everything; use a child route for only some of them.",
						Code: &integration.Code{Label: "alertmanager.yml", Text: "route:\n  receiver: firstline"},
					},
					{Say: "Reload Alertmanager."},
				},
				Test:  integration.Step{Say: "Each alert turns up as a check the first time it fires or resolves."},
				Notes: []integration.Step{{Say: sources.SeverityNote}},
			}},
		},
		Parse: func(_ context.Context, r sources.Request) ([]sources.Signal, error) {
			return sources.Group(r.Body, func(a sources.Alert) string { return a.GeneratorURL }, nil)
		},
		Example: example,
	}
}
