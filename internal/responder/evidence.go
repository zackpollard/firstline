package responder

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
)

// evidence is something on record that a review may quote to show that a question is answered.
type evidence struct{ source, text string }

// source says where these words are on record, if they are. What only the responder wrote down
// isn't there: it may have guessed.
func (r reviewFacts) source(words string) (string, bool) {
	for _, e := range r.evidence {
		if domain.Quotes(e.text, words) {
			return e.source, true
		}
	}
	return "", false
}

// ownWords reports whether a person wrote the text of their timeline entry, as in Store.WhoSaid.
// That of an approval is what Firstline showed them.
func ownWords(kind domain.TimelineKind) bool {
	switch kind {
	case domain.TimelineMessage, domain.TimelineAnswer, domain.TimelineNote, domain.TimelineStatus, domain.TimelineResolved, domain.TimelineReopened, domain.TimelineUpdate:
		return true
	}
	return false
}

// lookups are the calls of this opening that looked at something and returned what they saw. A
// command is one too, because many of them only look. If it helped is on record elsewhere.
func lookups(i domain.Incident, calls []domain.ToolCall) []domain.ToolCall {
	return slices.DeleteFunc(slices.Clone(calls), func(c domain.ToolCall) bool {
		return domain.IsWebTool(c.Tool) || c.Class != domain.ClassRead && c.Tool != "run_command" || c.Ran != domain.RanYes || c.RequestedAt.Before(i.ActiveSince) || strings.TrimSpace(c.Output) == ""
	})
}

const (
	lookedUpRoom = 12 << 10
	lookupRoom   = 3 << 10 // for each call
	longestPiece = 400     // of a line
)

// lookedUp shortens what lookups returned to what a review can read, oldest first. What names one
// of the things concerned goes first, then what is newest: the log of whatever deploys things is
// mostly about everything else.
func lookedUp(calls []domain.ToolCall, concerns *regexp.Regexp) []string {
	texts, room, shown := make([]string, len(calls)), lookedUpRoom, map[string]bool{}
	for _, named := range []bool{true, false} {
		for n, c := range slices.Backward(calls) {
			// Its times are in a part of their own, and the rest is long and about how it's set up.
			if c.Tool == "docker_inspect" || concerns.MatchString(c.Output) != named {
				continue
			}
			text := excerpt(c.Output, concerns, min(room, lookupRoom), shown)
			if text == "" {
				continue
			}
			texts[n] = fmt.Sprintf("%s %s %s\n%s", clockTime(c.RequestedAt), c.Tool, arguments(c.Args, nameLimit), text)
			room -= len(texts[n])
		}
	}
	return slices.DeleteFunc(texts, func(text string) bool { return text == "" })
}

// excerpt keeps the last lines of a text that name something concerned, and fills up with the last
// of the others. It leaves out what was shown before, and marks each gap.
func excerpt(text string, concerns *regexp.Regexp, room int, shown map[string]bool) string {
	var lines []string
	for line := range strings.Lines(text) {
		lines = append(lines, pieces(strings.TrimSpace(line))...)
	}
	kept := make([]bool, len(lines))
	for _, pass := range []struct {
		named bool
		left  int // for the pass after it
	}{{true, room / 3}, {false, 0}} {
		for n, line := range slices.Backward(lines) {
			if line == "" || shown[line] || concerns.MatchString(line) != pass.named {
				continue
			}
			if room-len(line)-8 < pass.left {
				break
			}
			room -= len(line) + 8 // with the mark of a gap
			kept[n], shown[line] = true, true
		}
	}
	var b strings.Builder
	gap := false
	for n, line := range lines {
		if !kept[n] {
			gap = gap || line != ""
			continue
		}
		if gap {
			b.WriteString("[...]\n")
		}
		gap = false
		b.WriteString(line + "\n")
	}
	if b.Len() > 0 && gap {
		b.WriteString("[...]\n")
	}
	return strings.TrimSpace(b.String())
}

// pieces splits a line that is too long by itself, so the part that matters can stay.
func pieces(line string) []string {
	var list []string
	for len(line) > longestPiece {
		end := strings.LastIndexByte(line[:longestPiece], ' ')
		if end <= 0 {
			end = len(strings.ToValidUTF8(line[:longestPiece], ""))
		}
		list, line = append(list, line[:end]), strings.TrimSpace(line[end:])
	}
	return append(list, line)
}

// naming matches a text with one of these names in it, as a word or a part of one that is set off,
// such as photos in photos_server.
func naming(names []string) *regexp.Regexp {
	var list []string
	for _, name := range names {
		if name = strings.TrimSpace(name); name != "" {
			list = append(list, regexp.QuoteMeta(name))
		}
	}
	if len(list) == 0 {
		return regexp.MustCompile(`[^\s\S]`) // matches nothing
	}
	return regexp.MustCompile(`(?i)(?:^|[^\pL\pN])(?:` + strings.Join(list, "|") + `)(?:[^\pL\pN]|$)`)
}

// actedOn lists the containers that actions named.
func actedOn(calls []domain.ToolCall) []string {
	var names []string
	for _, c := range calls {
		var args struct{ Container string }
		if c.Class.Acts() && json.Unmarshal(c.Args, &args) == nil {
			names = append(names, args.Container)
		}
	}
	return names
}
