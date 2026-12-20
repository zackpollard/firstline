package responder

import (
	_ "embed"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
)

//go:embed prompt.md
var basePrompt string

// systemPrompt is the same for every run with the same settings, so engines can
// cache it. Anything about one incident belongs in its brief.
func systemPrompt(set domain.ResponderSettings) string {
	prompt := strings.TrimSpace(basePrompt)
	if own := strings.TrimSpace(set.Instructions); own != "" {
		prompt += "\n\n# Standing instructions from the people who run this\n\n" + own
	}
	return prompt
}
