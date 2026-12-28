package anthropic

import (
	"context"
	"errors"
	"net/http"
	"strings"

	sdk "github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"

	"github.com/zackpollard/firstline/internal/responder/engines"
	"github.com/zackpollard/firstline/internal/responder/engines/internal/models"
	"github.com/zackpollard/firstline/internal/responder/engines/internal/websearch"
)

// Search uses the search that Anthropic runs itself, in one request apart from any turn. How that
// goes says nothing about the next turn, which uses another model, so the status doesn't learn from it.
func (e *Engine) Search(ctx context.Context, query, model string, limitUSD float64) (engines.Found, error) {
	key, err := e.apiKey(ctx)
	if err != nil {
		return engines.Found{}, err
	}
	if key == "" {
		return engines.Found{}, engines.Failed(engines.FailureSignedOut, "There's no Anthropic API key.")
	}
	client := e.client(key)
	inTime, cancel := context.WithTimeout(ctx, websearch.Time)
	defer cancel()
	use := websearch.Model
	reply, err := search(inTime, client, use, query, limitUSD)
	if own := models.ID(model); own != "" && own != use && unavailable(err) {
		use = own
		reply, err = search(inTime, client, use, query, limitUSD)
	}
	_, known := errors.AsType[*engines.EngineError](err)
	switch {
	case ctx.Err() != nil:
		return engines.Found{}, ctx.Err()
	case inTime.Err() != nil:
		return engines.Found{}, websearch.ErrSlow
	case known:
		return engines.Found{}, err
	case err != nil:
		return engines.Found{}, explain(err, use, false)
	}
	return read(reply)
}

// unavailable reports whether the key can't use the model it asked for.
func unavailable(err error) bool {
	failed, ok := errors.AsType[*sdk.Error](err)
	return ok && (failed.StatusCode == http.StatusNotFound || failed.StatusCode == http.StatusForbidden)
}

func search(ctx context.Context, client sdk.Client, model, query string, limitUSD float64) (*sdk.BetaMessage, error) {
	// A request can't be stopped at a cost, so there has to be enough for all of it.
	if _, err := websearch.Limit(limitUSD, model); err != nil {
		return nil, err
	}
	return client.Beta.Messages.New(ctx, sdk.BetaMessageNewParams{
		Model: model, MaxTokens: websearch.MaxTokens,
		System:   []sdk.BetaTextBlockParam{{Text: websearch.Prompt}},
		Messages: []sdk.BetaMessageParam{sdk.NewBetaUserMessage(sdk.NewBetaTextBlock(websearch.Ask(query)))},
		// The basic search is enough. With the later ones a model filters what it reads with code.
		Tools: []sdk.BetaToolUnionParam{{OfWebSearchTool20250305: &sdk.BetaWebSearchTool20250305Param{MaxUses: sdk.Int(1)}}},
	}, option.WithMaxRetries(0))
}

func read(reply *sdk.BetaMessage) (engines.Found, error) {
	u := reply.Usage
	found := engines.Found{Used: engines.TurnResult{
		InputTokens: u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens, OutputTokens: u.OutputTokens, CostUSD: models.Cost(reply.Model, u),
	}}
	var results []engines.Result
	var answer strings.Builder // a sentence comes in several blocks when it cites something
	searched, problem := false, ""
	for _, b := range reply.Content {
		switch b := b.AsAny().(type) {
		case sdk.BetaTextBlock:
			answer.WriteString(b.Text)
		case sdk.BetaWebSearchToolResultBlock:
			if b.Content.ErrorCode != "" {
				problem = string(b.Content.ErrorCode)
				continue
			}
			searched = true
			for _, r := range b.Content.OfBetaWebSearchResultBlockArray {
				results = append(results, engines.Result{Title: r.Title, URL: r.URL})
			}
		}
	}
	found.Results = websearch.Choose(results, answer.String())
	switch {
	case searched:
		return found, nil
	case problem != "":
		return found, engines.Failed(engines.FailureOther, "Anthropic couldn't search the web: "+problem)
	case reply.StopReason == sdk.BetaStopReasonRefusal:
		return found, engines.Failed(engines.FailureOther, "The model declined to search for this.")
	}
	return found, websearch.ErrNotSearched
}
