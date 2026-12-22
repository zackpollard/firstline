// Package redact keeps private details out of public text, and secrets out of
// text that goes to a model or the timeline.
package redact

import (
	"bytes"
	"fmt"
	"html"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
)

// The pieces the patterns share. They have to find the same credentials in plain text, in
// JSON, and in text that's quoted inside JSON, and leave what's already masked as it is.
const (
	// escaped is a line break or tab as JSON writes it. A word or line can start after one.
	escaped = `\\[nrt]`
	start   = `(?:` + escaped + `|\b)`
	gap     = `(?:\s|` + escaped + `)*`

	credential = `(?:pass(?:w(?:or)?d|phrase)|secret|token|api[_-]?key|access[_-]?key|private[_-]?key|credential|client[_-]?secret)`
	// secretName is what a setting that holds one is called, such as POSTGRES_PASSWORD or DB_PASS.
	secretName = `[A-Z0-9_.-]*(?:` + credential + `[A-Z0-9_]*|[_-]pass|[_-]pwd)`

	masked = `\[redacted\]`
	quoted = `(?:\\"(?:[^"\\\r\n]|\\[^"\r\n])*\\"|"(?:[^"\\\r\n]|\\.)*"|'[^'\r\n]*')`
	list   = `\[` + gap + `(?:` + quoted + gap + `,?` + gap + `)+\]?`
	known  = masked + `|` + quoted + `|` + list
	bare   = `[^\s,;&"'}]+`
	value  = `(?:` + known + `|` + bare + `)`

	// between is what may hide inside a tag: space, and what's invisible or gets dropped
	// before the text is stored. A model reads past all of it. The numbers are invisible
	// characters that count as marks or letters, such as variation selectors.
	between = `[\s\p{Z}\p{C}\x{34F}\x{115F}\x{1160}\x{17B4}\x{17B5}\x{180B}-\x{180F}\x{3164}\x{FE00}-\x{FE0F}\x{FFA0}\x{E0100}-\x{E01EF}]*`
)

var privateKey = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?(?:-----END [A-Z ]*PRIVATE KEY-----|\z)`)

// tokens give themselves away by their shape, wherever they are.
var tokens = []*regexp.Regexp{
	regexp.MustCompile(`(` + escaped + `|\b)eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`),
	regexp.MustCompile(`(` + escaped + `|\b)(?:sk-ant-|sk-|ghp_|gho_|ghs_|ghu_|github_pat_|glpat-|xox[abprs]-|whsec_|AKIA|ASIA|tskey-|fl[a-z]{1,2}_)[A-Za-z0-9_-]{12,}`),
	regexp.MustCompile(`(` + escaped + `|\b)\d{8,10}:[A-Za-z0-9_-]{35}\b`),
}

var (
	assignment = regexp.MustCompile(`(?i)(` + secretName + `(?:\\?["'])?[ \t]*[=:][ \t]*)` + value)
	// A name and its value side by side, as in a Kubernetes manifest. A value without quotes
	// has the rest of its line. Inside JSON the line ends at an escaped break, which in
	// plain text can be part of a password.
	named       = pair(`\s*`, `[^\r\n"'}][^\r\n"}]*`)
	namedInJSON = pair(gap, `(?:[^\\\r\n"'}]|\\[^nr\r\n"'])+`)

	flag      = longFlag(bare)
	shortFlag = passwordAfterP(`[^\r\n;|&]`, bare)

	cookie      = regexp.MustCompile(`(?im)((?:^|[ \t'"]|` + escaped + `)(?:set-)?cookie:[ \t]*)(?:=\\?"[^"\r\n]*\\?"|\\[^nr"\r\n]|[^"\\\r\n])+`)
	cookieField = regexp.MustCompile(`(?i)(["'](?:set-)?cookie\\?["']` + gap + `:` + gap + `)(?:` + quoted + `|` + list + `)`)
	authHeader  = regexp.MustCompile(`(?i)(` + start + `authorization\\?["']?[ \t]*[:=][ \t]*(?:\[` + gap + `)?\\?["']?(?:bearer|basic|token)[ \t]+)(?:[^\s"',;\\]|\\/)+`)
	urlUser     = regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]*://[^\s:/"]*:)[^\s"]+@`)

	// pingAddress is one that a job reports to, here or at Healthchecks. A monitor that came from
	// there still answers to its ID, and a ping key comes before a job's slug.
	pingAddress = regexp.MustCompile(`(?i)((?:\\?/(?:ping|hb)|\bhc-ping\.com)\\?/)(?:[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}|[a-z0-9_-]{16,200}(\\?/))`)

	untrustedTag = regexp.MustCompile(`(?i)<` + between + `/?` + between + strings.Join(strings.Split("untrusted", ""), between))
)

// pair matches a secret's name followed by its value. space is what may separate the two,
// and bare a value without quotes.
func pair(space, bare string) *regexp.Regexp {
	const quote = `\\?["']?`
	return regexp.MustCompile(`(?i)(` + start + `name` + quote + space + `:` + space + quote +
		`(?:` + secretName + `|[A-Z0-9_.-]*(?:cookie|authorization)[A-Z0-9_]*)` + quote + space + `,?` + space +
		quote + `value` + quote + `[ \t]*:[ \t]*)(?:` + known + `|` + bare + `)`)
}

// argument is a value on a command line, where more can follow a quoted part directly.
func argument(bare string) string {
	return `(?:` + quoted + `(?:[^\s,;&"'}\\]|\\[^nrt\s"'])*|` + known + `|` + bare + `)`
}

func longFlag(bare string) *regexp.Regexp {
	return regexp.MustCompile(`(?im)((?:^|[ \t]|` + escaped + `)--(?:[a-z]+[-_])*(?:pass|pwd|key|` + credential + `)(?:[ \t]+|=))` + argument(bare))
}

// passwordAfterP only looks behind some commands. Elsewhere -p is a port, or makes parent
// directories. inLine is what can be between the two.
func passwordAfterP(inLine, bare string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)(` + start + `(?:mysql|mariadb|mongo|sshpass|docker[ \t]+login)` + inLine + `*?[ \t](?-i:-p)[ \t=]*)` + argument(bare))
}

const mask = "[redacted]"

// fieldEnd is how the name of a field ends in JSON.
var fieldEnd = regexp.MustCompile(`"\s*:\s*$`)

// Secrets masks anything shaped like a credential. What has the most marks of its own goes
// first: keys, which have several lines, and URLs, whose passwords can hold any character.
// Tokens go last. One can be the start of a longer value, such as a key ID and its secret,
// and what's behind a mask no longer looks like part of it.
func Secrets(text string) string {
	return maskAll(text, func(string) string { return mask })
}

// NumberedText is Secrets for text with line numbers. What spans several lines leaves as many.
func NumberedText(text string) string {
	return maskAll(text, func(secret string) string { return mask + strings.Repeat("\n", strings.Count(secret, "\n")) })
}

func maskAll(text string, hide func(secret string) string) string {
	text = privateKey.ReplaceAllStringFunc(text, hide)
	text = urlUser.ReplaceAllString(text, "${1}"+mask+"@")
	text = pingAddress.ReplaceAllString(text, "${1}"+mask+"${2}")
	for _, re := range slices.Concat([]*regexp.Regexp{cookie, cookieField, named, namedInJSON, authHeader, flag, shortFlag, assignment}, tokens) {
		text = maskEach(re, text, hide)
	}
	return text
}

// maskValues masks what a pattern finds after its first group. The mask of a field stays as it
// is, with its quotes, so that JSON is still JSON when it's masked again. Elsewhere those quotes
// could end a longer credential early.
func maskValues(re *regexp.Regexp, text string) string {
	return maskEach(re, text, func(string) string { return mask })
}

func maskEach(re *regexp.Regexp, text string, hide func(secret string) string) string {
	var b strings.Builder
	done := 0
	for _, at := range re.FindAllStringSubmatchIndex(text, -1) {
		value := text[at[3]:at[1]]
		if !fieldEnd.MatchString(text[at[2]:at[3]]) || strings.Trim(value, `\"'`) != mask {
			value = hide(value)
		}
		b.WriteString(text[done:at[3]] + value)
		done = at[1]
	}
	return b.String() + text[done:]
}

// Private is what public text must not mention.
type Private struct {
	// Names are internal component names, runner names and the operator's own list.
	Names []string
	// AllowedHosts may appear in links, such as the status page's own host.
	AllowedHosts []string
}

var (
	ipLike   = regexp.MustCompile(`(?:\d{1,3}\.){3}\d{1,3}(?:/\d{1,2})?|\[?(?:[0-9A-Fa-f]{0,4}:){2,7}[0-9A-Fa-f]{0,4}\]?`)
	hostLike = regexp.MustCompile(`(?i)\b(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,24}\b`)
	// A path has several parts, or starts at a folder every system has. A slash inside a
	// word or a link isn't the start of one.
	pathLike = regexp.MustCompile(`(?:^|[^\p{L}\p{N}_/.])((?:(?:/[\p{L}\p{N}_.@%+-]+){2,}|/(?:etc|var|mnt|home|root|opt|srv|usr|data|proc|sys|run|tmp)\b|[A-Z]:\\)[^\s"')` + "`" + `]*)`)
	portLike = regexp.MustCompile(`(?i)\b(?:localhost|port)\s*:?\s*\d{2,5}\b`)
)

var (
	markdown  = goldmark.New(goldmark.WithExtensions(extension.Strikethrough, extension.Table))
	htmlTag   = regexp.MustCompile(`<[^>]*>`)
	invisible = regexp.MustCompile(`\p{Cf}`)
)

// shown is Markdown as people read it on a page. An escape, an entity or a bit of
// emphasis inside a name would otherwise hide it from the checks and not from the reader.
func shown(text string) string {
	var page bytes.Buffer
	if err := markdown.Convert([]byte(text), &page); err != nil {
		return text
	}
	return invisible.ReplaceAllString(html.UnescapeString(htmlTag.ReplaceAllString(page.String(), "")), "")
}

// spellings are ways to write the same name: home-assistant for Home Assistant, or the
// apostrophe a phone types.
var spellings = strings.NewReplacer("-", " ", "\u2010", " ", "\u2011", " ", "_", " ", "\u2019", "'")

// ForbiddenPhrase returns the first phrase that a text holds as whole words, as it's written
// or as it's shown, in any letter case. It's empty when there is none.
func ForbiddenPhrase(text string, phrases []string) string {
	if len(phrases) == 0 {
		return ""
	}
	fold := func(s string) string { return strings.ToLower(strings.Join(strings.Fields(spellings.Replace(s)), " ")) }
	written, visible := fold(text), fold(shown(text))
	for _, phrase := range phrases {
		if word := fold(phrase); word != "" && (containsWord(written, word) || containsWord(visible, word)) {
			return strings.TrimSpace(phrase)
		}
	}
	return ""
}

// Public checks text meant for outsiders, as it's written and as it's shown. It
// returns the problems in plain words, or nothing when the text is fine.
func Public(text string, private Private) []string {
	problems := check(text, private)
	for _, p := range check(shown(text), private) {
		if !slices.Contains(problems, p) {
			problems = append(problems, p)
		}
	}
	return problems
}

func check(text string, private Private) []string {
	var problems []string
	add := func(format string, args ...any) {
		p := fmt.Sprintf(format, args...)
		for _, have := range problems {
			if have == p {
				return
			}
		}
		problems = append(problems, p)
	}
	if Secrets(text) != text {
		add("it contains something shaped like a credential")
	}
	for _, m := range ipLike.FindAllString(text, -1) {
		candidate := strings.Trim(m, "[]")
		_, addrErr := netip.ParseAddr(candidate)
		_, prefixErr := netip.ParsePrefix(candidate)
		if addrErr == nil || prefixErr == nil {
			add("it contains the address %s", candidate)
		}
	}
	for _, host := range hostLike.FindAllString(text, -1) {
		if !hostAllowed(host, private.AllowedHosts) {
			add("it names the host or file %s", host)
		}
	}
	for _, m := range pathLike.FindAllStringSubmatch(text, -1) {
		add("it contains the path %s", m[1])
	}
	if m := portLike.FindString(text); m != "" {
		add("it mentions %s", m)
	}
	lower := strings.ToLower(text)
	for _, name := range private.Names {
		if name = strings.ToLower(strings.TrimSpace(name)); len(name) > 1 && containsWord(lower, name) {
			add("it mentions the internal name %q", name)
		}
	}
	return problems
}

func hostAllowed(host string, allowed []string) bool {
	host = strings.ToLower(host)
	for _, a := range allowed {
		if strings.EqualFold(host, a) {
			return true
		}
	}
	return false
}

func containsWord(text, word string) bool {
	for start := 0; ; {
		i := strings.Index(text[start:], word)
		if i < 0 {
			return false
		}
		i += start
		before, _ := utf8.DecodeLastRuneInString(text[:i])
		after, _ := utf8.DecodeRuneInString(text[i+len(word):])
		if !inWord(before) && !inWord(after) {
			return true
		}
		start = i + 1
	}
}

func inWord(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r)
}

// Untrusted wraps text from outside, without its credentials, so a model can tell it
// from instructions. The closing tag can't be forged from inside.
func Untrusted(source, text string) string {
	text = untrustedTag.ReplaceAllStringFunc(Secrets(text), func(tag string) string {
		return "<\\" + tag[1:]
	})
	source = strings.Map(func(r rune) rune {
		if r == '"' || r == '<' || r == '>' || r == '\n' {
			return ' '
		}
		return r
	}, source)
	return "<untrusted source=\"" + source + "\">\n" + text + "\n</untrusted>"
}

// Storable drops what a Postgres text column can't hold.
func Storable(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "")
}

// StoredText removes invalid bytes before looking for credentials.
func StoredText(s string) string { return Secrets(Storable(s)) }
