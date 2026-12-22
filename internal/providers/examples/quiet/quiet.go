// Package quiet is an example of an engine. It reads its messages and says that it has.
package quiet

import (
	"context"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/responder/engines"
)

type engine struct{}

func (engine) Status(context.Context) engines.Status {
	return engines.Status{Name: "quiet", Title: "Quiet", Installed: true, SignedIn: true, Models: []string{"quiet"}}
}

func (engine) Turn(ctx context.Context, s engines.Session, inbox <-chan engines.Message, sink engines.Sink) (engines.TurnResult, error) {
	result := engines.TurnResult{SessionID: s.SessionID}
	for {
		select {
		case <-ctx.Done():
			return result, ctx.Err()
		case m := <-inbox:
			result.Consumed = append(result.Consumed, m.ID)
			if err := sink.Text(ctx, "I read that."); err != nil {
				return result, err
			}
		default:
			return result, nil
		}
	}
}

func Definition() engines.Definition {
	return engines.Definition{
		Info: integration.Info{Kind: "quiet", Name: "Quiet", Description: "Reads everything and does nothing.", Docs: "docs/integrations.md#engines"},
		New:  func(engines.Setup) engines.Engine { return engine{} },
	}
}
