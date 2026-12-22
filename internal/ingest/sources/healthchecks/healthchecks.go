// Package healthchecks receives notifications from Healthchecks.
package healthchecks

import (
	"context"
	_ "embed"
	"strings"

	"github.com/zackpollard/firstline/internal/ingest/sources"
	"github.com/zackpollard/firstline/internal/integration"
)

// Body is the POST body for both up and down notifications.
// Healthchecks doesn't escape what it fills in, except in $NAME_JSON.
const Body = `{"code":"$CODE","name":$NAME_JSON,"slug":"$SLUG","status":"$STATUS","now":"$NOW","tags":"$TAGS"}`

func parse(_ context.Context, r sources.Request) ([]sources.Signal, error) {
	p, err := sources.Fields(r.Body)
	if err != nil {
		return nil, err
	}
	tags, tagged := p["tags"]
	// The test button reports a made-up check as down, under a new code each time, and never
	// as up. Unlike a real check called TEST, it has no slug.
	if p["name"] == "TEST" && p["slug"] == "" && tags == "" {
		return []sources.Signal{{Heartbeat: true}}, nil
	}
	sig := sources.Signal{ExternalKey: sources.Scalar(p["code"]), Name: sources.Scalar(p["name"])}
	if sig.ExternalKey == "" {
		return nil, integration.Invalid("code", "is required")
	}
	switch strings.ToLower(sources.Scalar(p["status"])) {
	case "down":
		sig.State = sources.Firing
	case "up":
		sig.State = sources.OK
	default:
		return nil, integration.Invalid("status", "expected up or down")
	}
	if tagged {
		sig.Labels = map[string]string{}
		if tags := sources.Scalar(tags); tags != "" {
			sig.Labels["tags"] = tags
		}
		for tag := range strings.FieldsSeq(sources.Scalar(tags)) {
			if k, v, ok := strings.Cut(tag, "="); ok {
				sig.Labels[k] = v
			}
		}
	}
	sig.OccurredAt, err = sources.Time(p["now"])
	if err != nil {
		return nil, err
	}
	// Once a job has moved here, its ID opens its address.
	return []sources.Signal{sources.ByHash(sig, r.Body)}, nil
}

//go:embed testdata/healthchecks.json
var example []byte

func Definition() sources.Definition {
	return sources.Definition{
		Info: integration.Info{
			Kind: "healthchecks", Name: "Healthchecks", Description: "Every scheduled job becomes a check.", Docs: "internal/ingest/README.md#healthchecks",
			Capabilities: []integration.Capability{{Name: "query"}},
			Display: integration.Display{Guide: &integration.Guide{
				Steps: []integration.Step{
					{Say: "In your Healthchecks project, open **Integrations** and add a **Webhook**."},
					{Say: "Set the method to **POST** and paste this address, both for **when a check goes down** and for **when a check goes up**.", Code: &integration.Code{Label: "URL", Text: "{{address}}"}},
					{Say: "Paste this as the **request body**, in both places too.", Code: &integration.Code{Label: "Request body", Text: Body}},
					{Say: "Save it, and check that the integration is switched on for your checks."},
				},
				Test: integration.Step{Say: "Press **Test** beside the integration. This source then shows that it was heard from. Each check turns up the first time it goes down or comes back."},
				Notes: []integration.Step{
					{Say: "Tags such as `host=atlas` become labels that rules can match."},
					{
						Say:  "Healthchecks before 3.3 doesn't know `$NAME_JSON`. There, leave the body empty and use this address instead.",
						Code: &integration.Code{Label: "URL for older versions", Text: "{{address}}?code=$CODE&name=$NAME&slug=$SLUG&status=$STATUS&now=$NOW&tags=$TAGS"},
					},
				},
			}},
		},
		Parse:   parse,
		Example: example,
	}
}
