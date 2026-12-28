package policy

import (
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
)

// Blank is a part of a suggested argument that may differ from call to call. What fits in one can't
// become another word, an option or a second command.
type Blank struct {
	Name    string `json:"name"`
	Pattern string `json:"pattern"`
	Words   string `json:"words"`
}

// Blanks are all there are. The console has the same ones, and tests both on one list of examples.
var Blanks = []Blank{
	{"{name}", `[A-Za-z0-9_][A-Za-z0-9_.:@+-]*`, "one name: letters, digits and _ . : @ + -, never an option"},
	{"{number}", `[0-9]+`, "a whole number"},
	{"{path}", `(?:/[A-Za-z0-9_][A-Za-z0-9_.:@+-]*)+`, "an absolute path, without .. and without hidden files"},
}

// mostValues is how many values an argument can list.
const mostValues = 10

var (
	anyBlank = regexp.MustCompile(`\{[a-z_]+\}`)
	// plainCommand is what a command with a blank may have around it. It has nothing in it that a
	// shell reads as more than text.
	plainCommand = regexp.MustCompile(`^[A-Za-z0-9_.,:/@%+=-]+(?: [A-Za-z0-9_.,:/@%+=-]+)*$`)
	// runsOthers are programs that run what they're given, so a blank could be a program. The list can't
	// be complete. That's why whoever approves is told about a program that isn't in takesData either.
	runsOthers = regexp.MustCompile(`^(?:(?:ba|da|a|z|k|c|tc|fi)?sh|busybox|toybox|env|sudo|su|doas|pkexec|runuser|setpriv|gosu|su-exec|chpst|capsh|xargs|parallel|ssh|docker|podman|nerdctl|crictl|ctr|lxc|kubectl|nice|ionice|chrt|taskset|numactl|prlimit|cgexec|nohup|setsid|setarch|stdbuf|unbuffer|script|screen|tmux|at|batch|flock|time|timeout|faketime|watch|entr|strace|ltrace|gdb|valgrind|perf|unshare|nsenter|chroot|bwrap|firejail|fakeroot|tini|dumb-init|start-stop-daemon|systemd-run|dbus-run-session|xvfb-run|exec|eval|source|command|builtin|trap|find|fd|make|git|rsync|socat|nc|ncat|[gmn]?awk|sed|python|pypy|perl|ruby|node|deno|bun|bunx|npm|npx|pnpm|yarn|uv|uvx|go|java|php|lua|tclsh|expect|osascript|\.)[0-9.]*$`)
	// showsNames are programs that at most tell the name, size or age of the files they're given.
	showsNames = regexp.MustCompile(`^(?:df|du|ls|stat|tree|test|realpath|readlink|basename|dirname|findmnt|mountpoint|lsblk|blkid)$`)
	// takesData are programs for which what they're given is never a program.
	takesData = regexp.MustCompile(`^(?:cat|head|tail|wc|grep|[ef]grep|zgrep|zcat|cut|uniq|md5sum|sha[0-9]+sum|cmp|diff|file|touch|mkdir|cp|mv|ln|chown|chmod|mount|umount|swapon|swapoff|zpool|zfs|btrfs|smartctl|nvme|hdparm|lsof|fuser|ps|top|pgrep|pkill|kill|killall|systemctl|service|journalctl|dmesg|ping|dig|host|nslookup|traceroute|ss|netstat|ethtool|free|uptime|vmstat|iostat|sleep|echo|printf|date|id)$`)
)

// Program is what a command starts, and what's known about it: whether it only shows names and sizes,
// and whether nothing that it's given can become a program.
func Program(command string) (name string, namesOnly, dataOnly bool) {
	name, _, _ = strings.Cut(command, " ")
	base := path.Base(name)
	return name, showsNames.MatchString(base), showsNames.MatchString(base) || takesData.MatchString(base)
}

// HasBlank reports whether a part of a value can differ from call to call.
func HasBlank(value string) bool { return anyBlank.MatchString(value) }

func blank(name string) (Blank, bool) {
	i := slices.IndexFunc(Blanks, func(b Blank) bool { return b.Name == name })
	if i < 0 {
		return Blank{}, false
	}
	return Blanks[i], true
}

// compile turns text with blanks into a pattern. Everything else in it stands for itself.
func compile(text string) string {
	var b strings.Builder
	last := 0
	for _, at := range anyBlank.FindAllStringIndex(text, -1) {
		if known, ok := blank(text[at[0]:at[1]]); ok {
			b.WriteString(regexp.QuoteMeta(text[last:at[0]]) + known.Pattern)
			last = at[1]
		}
	}
	b.WriteString(regexp.QuoteMeta(text[last:]))
	return b.String()
}

func compileAll(values []string) string {
	if len(values) == 1 {
		return compile(values[0])
	}
	patterns := make([]string, len(values))
	for i, v := range values {
		patterns[i] = compile(v)
	}
	return "(?:" + strings.Join(patterns, "|") + ")"
}

// Expand turns the values that somebody suggests for an argument into the pattern of a rule, or says
// what's wrong with them.
func Expand(name string, values []string) (string, error) {
	if len(values) == 0 || len(values) > mostValues {
		return "", domain.Invalid(name, "give one value, or a list of up to %d", mostValues)
	}
	for _, text := range values {
		if text == "" {
			return "", domain.Invalid(name, "a value can't be empty")
		}
		for _, found := range anyBlank.FindAllString(text, -1) {
			if _, ok := blank(found); !ok {
				return "", domain.Invalid(name, "there's no blank %s. Use {name}, {number} or {path}", found)
			}
		}
		if touching(text) {
			return "", domain.Invalid(name, "put some text between two blanks")
		}
		if name == "command" {
			if why := looseCommand(text); why != "" {
				return "", domain.Invalid(name, "%s", why)
			}
		}
	}
	return compileAll(values), nil
}

func touching(text string) bool {
	at := anyBlank.FindAllStringIndex(text, -1)
	for i := 1; i < len(at); i++ {
		if at[i-1][1] == at[i][0] {
			return true
		}
	}
	return false
}

// looseCommand says why a blank isn't safe in a command. Without one the command only matches itself,
// so it can be anything.
func looseCommand(text string) string {
	if !anyBlank.MatchString(text) {
		return ""
	}
	if !plainCommand.MatchString(anyBlank.ReplaceAllString(text, "x")) {
		return "with a blank it has to be one plain command: words with single spaces between them, without quotes, variables, pipes or redirects"
	}
	words := strings.Split(text, " ")
	if first := words[0]; anyBlank.MatchString(first) || strings.Contains(first, "=") {
		return "it has to start with the program, without a blank in it"
	} else if runsOthers.MatchString(path.Base(first)) {
		return path.Base(first) + " runs what it's given, so a blank after it could be any program. Leave the blank out"
	}
	does := false // whether a word already said what the program does. An option doesn't.
	for _, word := range words[1:] {
		for _, at := range anyBlank.FindAllStringIndex(word, -1) {
			before, number := word[:at[0]], word[at[0]:at[1]] == "{number}"
			if strings.HasPrefix(word, "-") && !number && !strings.Contains(before, "=") {
				return "in an option, a blank comes after ="
			}
			if !does && word[at[0]:at[1]] == "{name}" && !strings.ContainsAny(before, "/=") {
				return "the word after the program often says what it does, so it can't be {name}"
			}
		}
		does = does || !strings.HasPrefix(word, "-")
	}
	return ""
}

// Templates turns a pattern back into the values it was made from. ok is false for a pattern that a
// person wrote in another way. It only answers if the values give exactly this pattern again, so what
// people read always comes from the rule itself.
func Templates(pattern string) (values []string, ok bool) {
	if pattern == "" {
		return nil, false
	}
	parts := []string{pattern}
	if inner, listed := strings.CutPrefix(pattern, "(?:"); listed && strings.HasSuffix(inner, ")") {
		if several := strings.Split(protect(inner[:len(inner)-1]), "|"); len(several) > 1 {
			parts = several
		}
	}
	for _, part := range parts {
		text, ok := template(strings.ReplaceAll(part, "\x00", `\|`))
		if !ok {
			return nil, false
		}
		values = append(values, text)
	}
	if compileAll(values) != pattern {
		return nil, false
	}
	return values, true
}

// protect hides the bars that stand for themselves.
func protect(pattern string) string { return strings.ReplaceAll(pattern, `\|`, "\x00") }

func template(pattern string) (string, bool) {
	var b strings.Builder
next:
	for pattern != "" {
		for _, known := range Blanks {
			if rest, found := strings.CutPrefix(pattern, known.Pattern); found {
				b.WriteString(known.Name)
				pattern = rest
				continue next
			}
		}
		if pattern[0] == '\\' && len(pattern) > 1 {
			pattern = pattern[1:]
		}
		b.WriteByte(pattern[0])
		pattern = pattern[1:]
	}
	text := b.String()
	return text, text != ""
}

// Fixed returns the texts that are all a pattern matches, if that's how it was written.
func Fixed(pattern string) ([]string, bool) {
	values, ok := Templates(pattern)
	if !ok || slices.ContainsFunc(values, func(v string) bool { return compile(v) != regexp.QuoteMeta(v) }) {
		return nil, false
	}
	return values, true
}
