// Package redact keeps private details out of public text, and secrets out of
// text that goes to a model or the timeline.
package redact

import (
	"fmt"
	"net/netip"
	"regexp"
	"strings"
)

// escaped is a line break or tab as JSON writes it. A word or line can start after one.
const escaped = `\\[nrt]`

var secretShapes = []*regexp.Regexp{
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?(?:-----END [A-Z ]*PRIVATE KEY-----|\z)`),
	regexp.MustCompile(`(` + escaped + `|\b)eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`),
	regexp.MustCompile(`(` + escaped + `|\b)(?:sk-ant-|sk-|ghp_|gho_|ghs_|ghu_|github_pat_|glpat-|xox[abprs]-|whsec_|AKIA|ASIA|tskey-|fl[a-z]{1,2}_)[A-Za-z0-9_-]{12,}`),
	regexp.MustCompile(`(` + escaped + `|\b)\d{8,10}:[A-Za-z0-9_-]{35}\b`),
}

const (
	credential = `(?:pass(?:w(?:or)?d|phrase)|secret|token|api[_-]?key|access[_-]?key|private[_-]?key|credential|client[_-]?secret)`
	value      = `(?:\\"(?:[^"\\\r\n]|\\[^"\r\n])*\\"|"(?:[^"\\\r\n]|\\.)*"|'[^'\r\n]*'|[^\s,;&"'}]+)`
)

var (
	assignment = regexp.MustCompile(`(?i)([A-Z0-9_.-]*` + credential + `[A-Z0-9_]*(?:\\?["'])?[ \t]*[=:][ \t]*)` + value)
	flag       = regexp.MustCompile(`(?im)((?:^|[ \t]|` + escaped + `)--(?:[a-z]+[-_])*(?:pass|pwd|key|` + credential + `)(?:[ \t]+|=))` + value)
	// Elsewhere -p is a port, or makes parent directories.
	shortFlag    = regexp.MustCompile(`(?i)((?:` + escaped + `|\b)(?:mysql|mariadb|mongo|sshpass|docker[ \t]+login)[^\r\n;|&]*?[ \t](?-i:-p)[ \t=]*)` + value)
	cookie       = regexp.MustCompile(`(?im)((?:^|[ \t'"]|` + escaped + `)(?:set-)?cookie:[ \t]*)(?:=\\?"[^"\r\n]*\\?"|\\[^nr"\r\n]|[^"\\\r\n])+`)
	authHeader   = regexp.MustCompile(`(?i)((?:` + escaped + `|\b)authorization\\?["']?[ \t]*[:=][ \t]*\\?["']?(?:bearer|basic|token)[ \t]+)(?:[^\s"',;\\]|\\/)+`)
	urlUser      = regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]*://[^\s:/"]*:)[^\s"]+@`)
	untrustedTag = regexp.MustCompile(`(?i)<\s*/?\s*u\s*n\s*t\s*r\s*u\s*s\s*t\s*e\s*d`)
)

const mask = "[redacted]"

// Secrets masks anything shaped like a credential.
func Secrets(text string) string {
	for _, re := range secretShapes {
		text = re.ReplaceAllString(text, "${1}"+mask)
	}
	text = cookie.ReplaceAllString(text, "${1}"+mask)
	text = authHeader.ReplaceAllString(text, "${1}"+mask)
	text = urlUser.ReplaceAllString(text, "${1}"+mask+"@")
	text = flag.ReplaceAllString(text, "${1}"+mask)
	text = shortFlag.ReplaceAllString(text, "${1}"+mask)
	return assignment.ReplaceAllString(text, "${1}"+mask)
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
	pathLike = regexp.MustCompile(`(?:^|[\s("'` + "`" + `])((?:/(?:etc|var|mnt|home|root|opt|srv|usr|data|proc|sys|run|tmp)/|[A-Z]:\\)[^\s"')` + "`" + `]*)`)
	portLike = regexp.MustCompile(`(?i)\b(?:localhost|port)\s*:?\s*\d{2,5}\b`)
)

// Public checks text meant for outsiders. It returns the problems in plain
// words, or nothing when the text is fine.
func Public(text string, private Private) []string {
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
		end := i + len(word)
		if (i == 0 || !wordByte(text[i-1])) && (end == len(text) || !wordByte(text[end])) {
			return true
		}
		start = i + 1
	}
}

func wordByte(b byte) bool {
	return b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= 0x80
}

// Untrusted wraps text from outside so a model can tell it from instructions.
// The closing tag can't be forged from inside.
func Untrusted(source, text string) string {
	text = untrustedTag.ReplaceAllStringFunc(text, func(tag string) string {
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
