package author

import (
	"fmt"
	"strings"

	"github.com/zackpollard/firstline/internal/plugin/api"
	"github.com/zackpollard/firstline/internal/plugin/file"
)

// Reference writes docs/plugins-reference.md, from the same tables as the types.
func Reference() string {
	var b strings.Builder
	say := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	code := func(s string) string { return "`" + strings.ReplaceAll(s, "|", `\|`) + "`" }
	cell := func(s string) string { return strings.ReplaceAll(s, "|", `\|`) }
	row := func(cells ...string) { say("| %s |", strings.Join(cells, " | ")) }
	table := func(heads ...string) {
		say("")
		row(heads...)
		row(strings.Split(strings.Repeat("---,", len(heads)-1)+"---", ",")...)
	}
	d := describe(file.Families)

	say("# What a plugin's code can use")
	say("")
	say("Every name and every limit. [Writing a plugin with code](plugins-code.md) says how it goes together.")
	say("")
	say("This page is made from the tables that Firstline itself goes by, as is the `%s` in a new plugin. To change it, change `internal/plugin/api` and run `UPDATE=1 go test ./internal/plugin/author`.", TypesFile)
	say("")
	say("What's listed here stays. Later releases add to it, and take nothing away.")

	for _, f := range d.families {
		say("\n## %s", f.Name)
		say("\n%s From Firstline %s on. The code exports an object with these functions and no others. Each call has %d seconds, waiting included.", f.Doc, f.Since, int(f.Time.Seconds()))
		table("Function", "Is given", "Returns", "")
		for _, fn := range f.Functions {
			in, out := code("context"), "nothing"
			text := fn.Doc
			if fn.In != nil {
				in += ", " + code(fn.In.Type)
				text += " " + fn.In.Doc
			}
			if fn.Out != nil {
				out = code(fn.Out.Type)
				text += " " + fn.Out.Doc
			}
			row(code(fn.Name), in, out, cell(text))
		}
	}

	say("\n## What's there without importing it")
	say("\nNothing else is. There's no `require` or `import`, no timers, no `URL` and no `process`.")
	table("Name", "Type", "")
	for _, g := range api.Globals {
		row(code(g.Name), code(g.Type), cell(g.Doc))
	}

	say("\n## The objects")
	for _, o := range d.objects {
		say("\n### %s", o.Name)
		if o.Name == "Uint8Array" {
			say("\nAs in the language, and these besides.")
		}
		table("Key", "Type", "", "")
		for _, k := range o.Keys {
			must := ""
			if k.Required {
				must = "always there"
				if o.Name == "StoreKey" {
					must = "required"
				}
			}
			row(code(k.Name), code(typeOf(k)), must, cell(docOf(k)))
		}
	}
	say("\n## The other types")
	table("Name", "Type", "")
	for _, t := range d.types {
		row(code(t.Name), code(t.Type), cell(t.Doc))
	}

	say("\n## Limits")
	say("\nIf an answer or all the answers together are too large, `fetch` throws a problem of kind `too_large`, which `catch` can handle. Firstline cuts off `console.log` at its limit. Going over the number of requests or running out of time for the call ends the call before `catch` can run.")
	table("What", "How much")
	for _, l := range [][2]string{
		{"Requests", fmt.Sprintf("%d, with %d seconds each", api.Requests, int(api.RequestTime.Seconds()))},
		{"A request", fmt.Sprintf("%s of body, %d headers, %s of address and headers", size(api.RequestBody), api.HeaderCount, size(api.RequestHeaders))},
		{"An answer", fmt.Sprintf("%s, of which %s headers", size(api.AnswerSize), size(api.AnswerHeaders))},
		{"All answers together", size(api.AnswersSize)},
		{"Calculating", fmt.Sprintf("%d seconds of a processor between two requests", int(api.Calculating.Seconds()))},
		{"What it returns", fmt.Sprintf("%s of JSON, and %d entries in a list", size(api.ReturnSize), api.ReturnEntries)},
		{"`state`", size(api.StateSize) + " of JSON"},
		{"`console.log`", size(api.LogSize) + ". The rest is left out"},
		{"The code itself", size(file.MaxCode)},
	} {
		row(l[0], l[1])
	}
	return b.String()
}

func size(n int) string {
	if n >= 1<<20 {
		return fmt.Sprintf("%d MB", n>>20)
	}
	return fmt.Sprintf("%d KB", n>>10)
}
