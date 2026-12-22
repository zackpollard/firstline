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
	type named struct {
		tool string
		words.Call
	}
	names := map[string]named{}
	for _, c := range calls {
		if w, runner, err := s.wordsFor(ctx, c); err == nil {
			names[c.ID] = named{c.ActionName(runner.Name), w}
		}
	}
	var out []block
	for _, e := range entries {
		var data struct{ ToolCallID string }
		_ = json.Unmarshal(e.Data, &data)
		title := e.Title
		if name, ok := names[data.ToolCallID]; ok {
			before, after, found := strings.Cut(title, name.tool)
			switch {
			case !found:
			case before != "":
				title = before + words.Lower(name.Doing) + after
			case after == " may have run": // "Running it may have run" sounds as if it still does
				title = name.Ask + ": may have run"
			case after == " wasn't run":
				title = name.Ask + ": not run"
			default:
				title = name.Doing + after
			}
		}
		out = append(out, step(e.CreatedAt, s.byWhom(ctx, e, title)))
	}
	return out
}

// byWhom says who did a step. Only what was said to the responder is quoted, because it was meant
// to be read.
func (s *Service) byWhom(ctx context.Context, e domain.TimelineEntry, title string) string {
	if e.Actor.Kind != domain.ActorUser {
		return title
	}
	name := s.person(ctx, e.Actor.ID)
	if strings.Contains(title, name) {
		return title
	}
	switch e.Kind {
	case domain.TimelineMessage:
		said := []rune(oneLine(redact.StoredText(e.Body)))
		if len(said) > longestQuote {
			said = append(said[:longestQuote-1], '…')
		}
		return name + " to the responder: " + string(said)
	case domain.TimelineOwner:
		var to struct{ To, OwnerID string }
		_ = json.Unmarshal(e.Data, &to)
		switch {
		case to.To == string(domain.OwnerUser) && to.OwnerID == e.Actor.ID:
			return name + " took ownership"
		case to.To == string(domain.OwnerUser):
			return name + " gave ownership to " + s.person(ctx, to.OwnerID)
		}
	case domain.TimelineAnswer, domain.TimelineApproval:
		return name + " " + words.Lower(title)
	case domain.TimelineTool:
		return title + ", started by " + name
	}
	return title + " by " + name
}

// longestQuote is how much of a message a step has room for.
const longestQuote = 200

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

// titleOf is one line, whatever an alert put in its name.
func titleOf(i domain.Incident) string { return fmt.Sprintf("#%d %s", i.Number, oneLine(i.Title)) }

func oneLine(text string) string { return strings.Join(strings.Fields(text), " ") }

// about names the incident on a post that isn't in a topic of its own, where several incidents
// can be open at once.
func about(v post, i domain.Incident) post {
	if v.Thread == "" {
		i.Title = domain.Visible(i.Title)
		v.Facts = append([]channels.Fact{{Label: "Incident", Value: redact.StoredText(titleOf(i))}}, v.Facts...)
	}
	return v
}
