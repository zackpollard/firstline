package responder

import (
	"context"
	_ "embed"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
)

//go:embed prompt.md
var basePrompt string

// commandPrompt is only for those who allow commands on a runner.
//
//go:embed prompt_commands.md
var commandPrompt string

// systemPrompt is the same for every run with the same settings, so engines can
// cache it. Anything about one incident belongs in its brief.
func systemPrompt(set domain.ResponderSettings, commands bool) string {
	prompt := strings.TrimSpace(basePrompt)
	if commands {
		const steps = "\n\n1. " // the first of them says how to begin
		before, after, _ := strings.Cut(prompt, steps)
		prompt = before + "\n\n" + strings.TrimSpace(commandPrompt) + steps + after
	}
	if own := strings.TrimSpace(set.Instructions); own != "" {
		prompt += "\n\n# Standing instructions from the people who run this\n\n" + own
	}
	return prompt
}

// commandsAllowed reports whether a runner takes commands, connected or not: the prompt shouldn't
// change each time that one comes and goes.
func (s *Service) commandsAllowed(ctx context.Context) (bool, error) {
	runners, err := s.d.Store.Runners(ctx)
	return slices.ContainsFunc(runners, func(r domain.Runner) bool {
		return r.RevokedAt == nil && slices.ContainsFunc(r.Tools, func(t domain.ToolSpec) bool { return domain.IsCommand(t.Name) })
	}), err
}
