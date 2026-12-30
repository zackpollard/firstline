package author

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/plugin/content"
	"github.com/zackpollard/firstline/internal/plugin/file"
)

// Show writes what somebody sees when they install it. Against an earlier version, it says what's
// new since then.
func (p Plugin) Show(before *Plugin) string {
	var b strings.Builder
	say := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	say("%s %s", p.Name, p.Version)
	if p.By != "" {
		say("Plugin by %s", p.By)
	}
	if p.Home != "" {
		say("%s", p.Home)
	}
	say("id      %s", p.ID)
	say("sha256  %s", file.Digest(p.Raw))

	say("\nWhat somebody agrees to")
	var agreed []content.Line
	if before != nil {
		agreed = content.Lines(before.File)
	}
	for _, line := range content.Lines(p.File) {
		mark := ""
		if before != nil && !slices.Contains(agreed, line) {
			mark = "NEW "
		}
		say("  %s%s: %s", mark, line.About, line.Text)
	}

	if len(p.Content.Fields) > 0 {
		say("\nWhat they enter")
	}
	for _, f := range p.Content.Fields {
		more := ""
		if !f.Required {
			more = ", can be left out"
		}
		say("  %s (%s, %s%s)", f.Label, f.Name, f.Type, more)
		if f.Help != "" {
			say("    %s", f.Help)
		}
	}

	say("\nWhat they can add")
	earlier := map[content.Key]content.Item{}
	if before != nil {
		for _, item := range content.Items(before.File) {
			earlier[item.Key] = item
		}
	}
	names := map[string]string{content.Request: "Request", content.Runbook: "Runbook", content.CheckRule: "Check rule", content.ToolServer: "Tool server"}
	for _, item := range content.Items(p.File) {
		old, there := earlier[item.Key]
		delete(earlier, item.Key)
		mark := ""
		switch {
		case before == nil:
		case !there:
			mark = "NEW "
		case old.Sum != item.Sum:
			mark = "CHANGED "
		}
		say("  %s%s %s: %s", mark, names[item.Kind], item.Name, item.Title)
		for _, line := range strings.Split(strings.TrimRight(item.Preview, "\n"), "\n") {
			say("%s", strings.TrimRight("    "+line, " "))
		}
		for _, note := range item.Notes {
			say("    Note: %s", note)
		}
	}
	for _, key := range slices.SortedFunc(maps.Keys(earlier), content.Compare) {
		say("  GONE %s %s. Those who have it can keep it.", names[key.Kind], key.Name)
	}
	return b.String()
}
