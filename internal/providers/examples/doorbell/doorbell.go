// Package doorbell is an example of an alert source. A message is the word ring or quiet.
package doorbell

import (
	"context"
	"encoding/json"

	"github.com/zackpollard/firstline/internal/ingest/sources"
	"github.com/zackpollard/firstline/internal/integration"
)

func parse(_ context.Context, r sources.Request) ([]sources.Signal, error) {
	bell := sources.Signal{ExternalKey: "bell", Name: "Bell", State: sources.OK}
	switch string(r.Body) {
	case "ring":
		bell.State, bell.Summary = sources.Firing, "Somebody is at the door."
	case "quiet":
	default:
		return nil, integration.Invalid("body", "expected ring or quiet")
	}
	return []sources.Signal{bell}, nil
}

func Definition() sources.Definition {
	return sources.Definition{
		Info: integration.Info{
			Kind: "doorbell", Name: "Doorbell", Description: "One check for the bell.", Docs: "docs/integrations.md#alert-sources",
			Display: integration.Display{Guide: &integration.Guide{
				Steps: []integration.Step{{Say: "Send this when somebody rings.", Code: &integration.Code{Label: "Command", Text: "curl {{address|shell}} -d ring"}}},
				Test:  integration.Step{Say: "Ring the bell. A check called “Bell” turns up and fires."},
			}},
		},
		Parse: parse,
		Validate: func(raw json.RawMessage) error {
			var settings map[string]any
			if json.Unmarshal(raw, &settings) != nil || len(settings) > 0 {
				return integration.Invalid("config", "a doorbell has no settings")
			}
			return nil
		},
		Example: []byte("ring"),
	}
}
