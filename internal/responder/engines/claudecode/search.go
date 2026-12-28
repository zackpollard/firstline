package claudecode

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/google/uuid"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/responder/engines"
	"github.com/zackpollard/firstline/internal/responder/engines/internal/models"
	"github.com/zackpollard/firstline/internal/responder/engines/internal/websearch"
)

// Search runs the tool once with nothing but its own web search, apart from any turn. How that
// goes says nothing about the next turn, which uses another model, so the status doesn't learn from it.
func (e *Engine) Search(ctx context.Context, query, model string, limitUSD float64) (engines.Found, error) {
	p := e.paths()
	bin, ok := p.find()
	if !ok {
		return engines.Found{}, engines.Failed(engines.FailureNotInstalled, "Claude Code isn't installed.")
	}
	key, err := e.c.Secrets.Secret(ctx, core.SecretAnthropicAPIKey)
	if err != nil {
		return engines.Found{}, err
	}
	inTime, cancel := context.WithTimeout(ctx, websearch.Time)
	defer cancel()
	first, err := e.search(inTime, p, bin, key, websearch.Model, query, limitUSD)
	own := models.ID(model)
	// --fallback-model handles overload, not a model the account can't use.
	if failure, ok := errors.AsType[*engines.EngineError](err); ok && failure.Kind == engines.FailureModel && own != "" && own != websearch.Model {
		if limitUSD > 0 && first.Used.CostUSD >= limitUSD {
			return first, err
		}
		if limitUSD > 0 {
			limitUSD -= first.Used.CostUSD
		}
		second, err := e.search(inTime, p, bin, key, own, query, limitUSD)
		second.Used.InputTokens += first.Used.InputTokens
		second.Used.OutputTokens += first.Used.OutputTokens
		second.Used.CostUSD += first.Used.CostUSD
		return second, err
	}
	return first, err
}

func (e *Engine) search(ctx context.Context, p paths, bin, key, model, query string, limitUSD float64) (engines.Found, error) {
	limit, err := websearch.Limit(limitUSD, model)
	if err != nil {
		return engines.Found{}, err
	}
	h := &hits{}
	t := &turn{
		e: e, p: p, bin: bin, key: key, sink: h, hits: h,
		s:      engines.Session{SessionID: uuid.NewString(), Model: model, SystemPrompt: websearch.Prompt, CostLeftUSD: limit},
		unsent: []domain.Message{{Body: websearch.Ask(query)}},
	}
	err = t.run(ctx)
	if len(t.estimates) > 0 && (h.searched || t.inTools > 0) {
		// Only its last line says what the search itself cost.
		t.res.CostUSD += websearch.Cost(model)
	}
	t.addEstimates()
	found := engines.Found{
		Results: websearch.Choose(h.results, strings.Join(h.said, "\n")),
		Used:    engines.TurnResult{InputTokens: t.res.InputTokens, OutputTokens: t.res.OutputTokens, CostUSD: t.res.CostUSD},
	}
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		return found, ctx.Err()
	case h.searched: // what it found is good, even if it couldn't say anything about it
		return found, nil
	case ctx.Err() != nil:
		return found, websearch.ErrSlow
	case err != nil:
		return found, err
	case h.problem != "":
		return found, engines.Failed(engines.FailureOther, "Claude Code couldn't search the web: "+redact.Secrets(h.problem))
	}
	return found, websearch.ErrNotSearched
}

// hits takes in what a search brings back, and what the model says about it.
type hits struct {
	searched bool
	results  []engines.Result
	problem  string
	said     []string
}

func (h *hits) Text(_ context.Context, text string) error {
	h.said = append(h.said, text)
	return nil
}

// hear reads a result as data. In the text that the model gets, the addresses stand next to
// what another model wrote about them, which could look like more of them.
func (h *hits) hear(ev event) {
	// Older streams only have the first Links line, followed by free text.
	if len(ev.ToolUseResult) == 0 {
		for _, b := range ev.Message.Content {
			if b.Type != "tool_result" {
				continue
			}
			var text string
			if json.Unmarshal(b.Content, &text) != nil {
				continue
			}
			if strings.HasPrefix(text, "Web search results for query: ") {
				_, text, _ = strings.Cut(text, "\n")
			}
			links, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
			raw, ok := strings.CutPrefix(links, "Links: ")
			var results []struct{ Title, URL string }
			if ok && json.Unmarshal([]byte(raw), &results) == nil {
				h.searched = true
				for _, r := range results {
					h.results = append(h.results, engines.Result{Title: r.Title, URL: r.URL})
				}
			}
		}
		return
	}
	var out struct{ Results []json.RawMessage }
	if json.Unmarshal(ev.ToolUseResult, &out) != nil {
		out.Results = []json.RawMessage{ev.ToolUseResult} // text: why the call failed
	}
	for _, raw := range out.Results {
		var list struct {
			Content []struct{ Title, URL string }
		}
		if json.Unmarshal(raw, &list) != nil {
			if h.problem == "" { // text: why there's no list, or what a model says about it
				_ = json.Unmarshal(raw, &h.problem)
			}
			continue
		}
		h.searched = true
		for _, r := range list.Content {
			h.results = append(h.results, engines.Result{Title: r.Title, URL: r.URL})
		}
	}
}
