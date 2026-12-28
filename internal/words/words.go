// Package words says in plain words what a tool call does, wherever a person reads it: in a page,
// a chat or the console.
package words

import (
	_ "embed"
	"encoding/json"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

// The console's own words, which `mise run api` copies from web/src/lib/words.ts.
//
//go:embed words.json
var vocabulary []byte

var labels map[string]map[string]string

func init() {
	if err := json.Unmarshal(vocabulary, &labels); err != nil {
		panic(err)
	}
}

// Label is what the console calls one value of a group, such as a severity.
func Label(group, value string) string {
	if label := labels[group][value]; label != "" {
		return label
	}
	return Upper(strings.ReplaceAll(value, "_", " "))
}

// Call is a tool call in plain words: as something to approve, and while it runs.
type Call struct{ Ask, Doing string }

// longTarget is as much of a path or an address as fits in a title. The approval shows it all.
const longTarget = 80

// Of names a call for people who don't know the tools. A tool without a label keeps its name,
// spelled out, because its owner chose that for it.
func Of(c domain.ToolCall, runner string) Call {
	c.ShowRequest() // what's stored with a request isn't what it's about
	w := Call{labels["toolAsk"][c.Tool], labels["toolDoing"][c.Tool]}
	on := target(c)
	script, isScript := strings.CutPrefix(c.Tool, "script_")
	switch {
	case w.Ask != "" && (on != "" || !strings.Contains(w.Ask, "{}")):
		args := texts(c)
		fill := strings.NewReplacer("{}", on, "{network}", shorten(args["network"]))
		w.Ask, w.Doing = fill.Replace(w.Ask), fill.Replace(w.Doing)
		if box := args["container"]; c.Tool == "run_command" && box != "" {
			w.Ask, w.Doing = w.Ask+" inside "+shorten(box), w.Doing+" inside "+shorten(box)
		}
	case isScript:
		w = Call{"Run the script " + script, "Running the script " + script}
	default:
		name, through := spelled(c)
		w = Call{Upper(name) + through, "Running “" + name + "”" + through}
	}
	if runner != "" {
		on := " on " + runner
		if strings.HasPrefix(c.Tool, "request_") { // the runner only passes it on
			on = " through " + runner
		}
		w.Ask += on
		w.Doing += on
	}
	if len(c.OneTimeKeys()) > 0 {
		const with = " with a secret for this one run"
		w.Ask += with
		w.Doing += with
	}
	return Call{domain.Visible(w.Ask), domain.Visible(w.Doing)}
}

// target is the argument that says what a tool of ours acts on.
func target(c domain.ToolCall) string {
	args := texts(c)
	if name := runnerproto.Builtins[c.Tool].TargetArg; name != "" {
		return shorten(args[name])
	}
	switch c.Tool {
	case domain.ReadWebPage:
		if u, err := url.Parse(args["url"]); err == nil {
			return shorten(u.Host)
		}
	case domain.SearchWeb:
		return shorten(args["query"])
	case "find_key":
		return shorten(args["store"])
	}
	if on := args["repository"]; on != "" || !strings.HasPrefix(c.Tool, "repo_") {
		return shorten(on)
	}
	return "the repository" // the only one, so the call needn't name it
}

// spelled turns storage__grow_volume into "grow volume photos" and " through storage". If the call has
// one text, that's what it's about.
func spelled(c domain.ToolCall) (name, through string) {
	server, name, external := strings.Cut(c.Tool, "__")
	if !external {
		name = c.Tool
	}
	name = strings.TrimSpace(strings.NewReplacer("_", " ", "-", " ").Replace(name))
	if args := texts(c); len(args) == 1 {
		for _, on := range args {
			name += " " + shorten(on)
		}
	}
	if external {
		through = " through " + server
	}
	return name, through
}

// texts are the arguments that are text. They're masked first, because here a value stands without
// the name that tells it's a secret, and may be cut short.
func texts(c domain.ToolCall) map[string]string {
	var args map[string]any
	masked, _ := redact.JSON(c.Args)
	_ = json.Unmarshal([]byte(masked), &args) // what isn't an object has none
	out := map[string]string{}
	for name, v := range args {
		if text, ok := v.(string); ok && text != "" {
			out[name] = text
		}
	}
	return out
}

func shorten(text string) string {
	if utf8.RuneCountInString(text) <= longTarget {
		return text
	}
	return string([]rune(text)[:longTarget-1]) + "…"
}

func Upper(text string) string {
	r, n := utf8.DecodeRuneInString(text)
	return string(unicode.ToUpper(r)) + text[min(n, len(text)):]
}

func Lower(text string) string {
	r, n := utf8.DecodeRuneInString(text)
	return string(unicode.ToLower(r)) + text[min(n, len(text)):]
}
