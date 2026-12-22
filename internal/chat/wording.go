package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/words"
)

// wordsFor names a call and the host it's for.
func (s *Service) wordsFor(ctx context.Context, c domain.ToolCall) (words.Call, domain.Runner, error) {
	var runner domain.Runner
	if c.RunnerID != nil {
		var err error
		if runner, err = s.DB.Runner(ctx, *c.RunnerID); err != nil {
			return words.Call{}, runner, err
		}
	}
	return words.Of(c, runner.Name), runner, nil
}

// activity is what the responder is doing now, or nothing when no call runs.
func (p *pass) activity(ctx context.Context) string {
	doing := ""
	for _, c := range p.calls {
		if c.Status == domain.CallRunning {
			if w, _, err := p.wordsFor(ctx, c); err == nil {
				doing = redact.StoredText(w.Doing)
			}
		}
	}
	return doing
}

// steps lists what happened, with the names of tools in plain words.
func (s *Service) steps(ctx context.Context, entries []domain.TimelineEntry, calls []domain.ToolCall) []block {
	names := map[string][2]string{}
	for _, c := range calls {
		if w, runner, err := s.wordsFor(ctx, c); err == nil {
			names[c.ID] = [2]string{c.ActionName(runner.Name), w.Doing}
		}
	}
	var out []block
	for _, e := range entries {
		var data struct{ ToolCallID string }
		_ = json.Unmarshal(e.Data, &data)
		title := e.Title
		if name, ok := names[data.ToolCallID]; ok {
			before, after, found := strings.Cut(title, name[0])
			if found && before == "" {
				title = name[1] + after
			} else if found {
				title = before + words.Lower(name[1]) + after
			}
		}
		out = append(out, step(e.CreatedAt, title))
	}
	return out
}

// person is who somebody is to the others.
func (s *Service) person(ctx context.Context, key string) string {
	u, err := s.DB.User(ctx, key)
	if err != nil {
		return "a former user"
	}
	if u.Name != "" {
		return u.Name
	}
	return u.Email
}

func titleOf(i domain.Incident) string { return fmt.Sprintf("#%d %s", i.Number, i.Title) }

// about names the incident on a post that isn't in a topic of its own, where several incidents
// can be open at once.
func about(v post, i domain.Incident) post {
	if v.Thread == 0 {
		v.Facts = append([]channels.Fact{{Label: "Incident", Value: redact.StoredText(titleOf(i))}}, v.Facts...)
	}
	return v
}
