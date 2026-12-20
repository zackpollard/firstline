package tools

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
)

const (
	maxOutputBytes = 48 << 10
	cutNote        = "\n[... %d KiB left out here ...]\n"
)

func visible(s string) string { return domain.Visible(s) }

// visibleLines is visible for text that may have several lines.
func visibleLines(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	for i, line := range lines {
		lines[i] = visible(strings.ReplaceAll(line, "\t", "  "))
	}
	return strings.Join(lines, "\n")
}

// quoted shortens and quotes a name the caller made up, for use in a message.
func quoted(s string) string {
	if utf8.RuneCountInString(s) > 80 {
		s = string([]rune(s)[:80]) + "…"
	}
	return `"` + visible(s) + `"`
}

// cleanOutput makes a tool's output fit to store and to show to a model: no secrets,
// nothing a database refuses, and no more than 48 KiB. Secrets go first, so cutting
// can't split one into halves that no longer look like one.
func cleanOutput(s string) string {
	return capOutput(redact.Secrets(storable(s)))
}

// storable drops what a Postgres text column can't hold.
func storable(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "")
}

// capOutput keeps the start and, because that's where errors usually are, more of the end.
func capOutput(s string) string {
	if len(s) <= maxOutputBytes {
		return s
	}
	room := maxOutputBytes - len(cutNote) - 8
	head, tail := s[:room/3], s[len(s)-(room-room/3):]
	for len(head) > 0 && !utf8.ValidString(head) {
		head = head[:len(head)-1]
	}
	for len(tail) > 0 && !utf8.RuneStart(tail[0]) {
		tail = tail[1:]
	}
	left := (len(s) - len(head) - len(tail) + 1023) >> 10
	return head + fmt.Sprintf(cutNote, left) + tail
}

// plainText tidies something the caller wrote before it's stored or sent to people.
func plainText(s string) string { return strings.TrimSpace(redact.Secrets(storable(s))) }

// outcomeOf describes a finished call to whoever made it.
func outcomeOf(c domain.ToolCall, untrusted bool) core.ToolOutcome {
	return core.ToolOutcome{CallID: c.ID, Status: c.Status, Ran: c.Ran, Output: c.Output, IsError: c.IsError, Untrusted: untrusted}
}
