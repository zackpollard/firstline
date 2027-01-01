package author

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/zackpollard/firstline/internal/plugin/api"
	"github.com/zackpollard/firstline/internal/plugin/file"
)

// TypesFile tells an author's editor what the code can use. Nothing reads it from there again.
const TypesFile = "firstline.d.ts"

const typesHead = `// What a plugin's code can use, for your editor. Firstline makes this file and doesn't read it.
// It's a part of Firstline: https://github.com/zackpollard/firstline, AGPL-3.0.
`

// described is the part of plugin/api that authors are told about: what every code finds, and the families that
// a plugin's file can have by now. Whatever is only for a later one would be a promise that nobody made yet.
type described struct {
	families []api.Family
	objects  []api.Object
	types    []api.Type
}

var named = regexp.MustCompile(`"[^"]*"|\b[A-Z]\w*`)

func describe(families []string) described {
	var d described
	known := map[string]bool{"Context": true}
	uses := func(ty string) {
		for _, name := range named.FindAllString(ty, -1) {
			known[name] = true
		}
	}
	for _, f := range api.Families {
		if !slices.Contains(families, f.Name) {
			continue
		}
		d.families = append(d.families, f)
		for _, fn := range f.Functions {
			for _, v := range []*api.Value{fn.In, fn.Out} {
				if v != nil {
					uses(v.Type)
				}
			}
		}
	}
	for _, g := range api.Globals {
		uses(g.Type)
		if first, _, _ := strings.Cut(g.Name, "."); first[0] <= 'Z' {
			known[first] = true
		}
	}
	for _, o := range api.Objects() {
		if o.Name == "FetchOptions" && !slices.Contains(families, "channel") {
			o.Keys = slices.DeleteFunc(slices.Clone(o.Keys), func(k api.Key) bool { return k.Name == "delivers" })
		}
		if known[o.Name] {
			d.objects = append(d.objects, o)
			for _, k := range o.Keys {
				uses(k.Type)
			}
		}
	}
	d.types = slices.DeleteFunc(slices.Clone(api.Types), func(t api.Type) bool { return !known[t.Name] })
	return d
}

// typeOf is a key's type as TypeScript writes it.
func typeOf(k api.Key) string {
	if len(k.Values) == 0 {
		return k.Type
	}
	quoted := make([]string, len(k.Values))
	for i, v := range k.Values {
		quoted[i] = strconv.Quote(v)
	}
	return strings.Join(quoted, " | ")
}

func docOf(k api.Key) string {
	switch {
	case k.Unit == "":
		return k.Doc
	case k.Doc == "":
		return "In " + k.Unit + "."
	}
	return k.Doc + " In " + k.Unit + "."
}

// upper is what a family's type is called.
func upper(family string) string { return strings.ToUpper(family[:1]) + family[1:] }

// Types writes everything that code can use as TypeScript declares it.
func Types() string {
	var b strings.Builder
	say := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	doc := func(indent, text string) {
		if text != "" {
			say("%s/** %s */", indent, text)
		}
	}
	keys := func(o api.Object) {
		for _, k := range o.Keys {
			doc("  ", docOf(k))
			optional := "?"
			if k.Required {
				optional = ""
			}
			if k.Name == "constructor" {
				say("  constructor%s;", k.Type)
				continue
			}
			say("  %s%s: %s;", k.Name, optional, typeOf(k))
		}
		say("}")
	}
	d := describe(file.Families)
	b.WriteString(typesHead)
	for _, f := range d.families {
		say("")
		doc("", fmt.Sprintf("%s Each call has %d seconds. Any function can be async too.", f.Doc, int(f.Time.Seconds())))
		say("interface %s {", upper(f.Name))
		for _, fn := range f.Functions {
			in, out := "", "void"
			text := fn.Doc
			if fn.In != nil {
				in = ", input: " + fn.In.Type
				text += " The input: " + fn.In.Doc
			}
			if fn.Out != nil {
				out = fn.Out.Type
				text += " It returns: " + fn.Out.Doc
			}
			doc("  ", text)
			say("  %s(context: Context%s): %s | Promise<%s>;", fn.Name, in, out, out)
		}
		say("}")
	}
	for _, t := range d.types {
		say("")
		doc("", t.Doc)
		say("type %s = %s;", t.Name, t.Type)
	}
	classes, inside := map[string]string{}, map[string][]api.Global{}
	var groups []string
	for _, g := range api.Globals {
		if rest, ok := strings.CutPrefix(g.Type, "class"); ok {
			classes[g.Name] = rest
			continue
		}
		group, _, _ := strings.Cut(g.Name, ".")
		if inside[group] == nil {
			groups = append(groups, group)
		}
		inside[group] = append(inside[group], g)
	}
	for _, o := range d.objects {
		say("")
		rest, class := classes[o.Name]
		switch {
		case class:
			i := slices.IndexFunc(api.Globals, func(g api.Global) bool { return g.Name == o.Name })
			doc("", api.Globals[i].Doc)
			say("declare class %s%s {", o.Name, rest)
		case o.Name == "Uint8Array": // it's in the language, and this adds to it
			say("interface Uint8Array<TArrayBuffer extends ArrayBufferLike> {")
		default:
			say("interface %s {", o.Name)
		}
		keys(o)
	}
	for _, group := range groups {
		say("")
		first := inside[group][0]
		if first.Name == group {
			doc("", first.Doc)
			say("declare const %s: %s;", group, first.Type)
			continue
		}
		if group == "Uint8Array" {
			say("interface Uint8ArrayConstructor {")
		} else {
			say("declare const %s: {", group)
		}
		for _, g := range inside[group] {
			doc("  ", g.Doc)
			say("  %s: %s;", strings.TrimPrefix(g.Name, group+"."), g.Type)
		}
		say("}")
	}
	return b.String()
}
