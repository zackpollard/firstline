package content

import (
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/plugin/file"
)

// What code may do is worked out from the file alone, and only what Firstline makes sure of is said. run.Scope holds
// where requests go and which login they get, run.Session what the code is given, and requests.Suits what an update
// can't take. Look there before you change a line.

// codeLines says what a plugin's code adds and what it could do.
func codeLines(f *file.File) []Line {
	var names []string
	for _, v := range f.Provides {
		names = append(names, file.Quote(v.Name))
	}
	adds := "A secret store, "
	if len(names) > 1 {
		adds = count(len(names), "", "secret stores") + ", "
	}
	lines := []Line{{About: "It adds", Text: adds + and(names) + "."}}
	for _, v := range f.Provides {
		lines = append(lines, providerLines(v, func(what string) string {
			if len(f.Provides) > 1 {
				return file.Quote(v.Name) + " " + what
			}
			if is, ok := strings.CutPrefix(what, "is "); ok {
				return "It's " + is
			}
			return "It " + what
		})...)
	}
	cannot := "Read other settings, secrets or files, act by itself or approve anything. "
	if len(f.Content.Monitors) > 0 { // one that's on asks by itself
		cannot = "Read other settings, secrets or files, or approve anything. "
	}
	return append(lines, Line{About: "It can't", Text: cannot +
		"Its code only runs when somebody tests the login, or when a search, a request or a script needs it."})
}

func providerLines(v file.Provider, about func(string) string) []Line {
	places := reaches(v, func(file.Reach) bool { return true })
	// One server that has the secrets anyway learns nothing new.
	elsewhere := len(places) > 1 || strings.HasPrefix(v.Network[0].Host, "*.")

	told := []string{"the key of each secret that's wanted"}
	var given, read []string
	for _, s := range v.Fields {
		switch {
		case s.Type != "secret":
			given = append(given, s.Name)
		case s.Read:
			read = append(read, s.Name)
		}
	}
	if len(given) > 0 {
		told = append(told, "what you enter for "+fields(given))
	}
	lines := []Line{
		{About: about("connects to"), Text: sentence(and(places)) + ", and nothing else."},
		{About: about("is told"), Text: capital(and(told)) + "."},
		{About: about("gives back"), Text: "The names of the keys that your login sees, and the secrets that your requests and scripts ask for. " +
			"Those are masked in answers, like any other. If it gives back the wrong one, Firstline can't tell."},
	}
	if elsewhere {
		lines[1].Text += " It could send all of that, and the secrets it gets, to any address that it connects to."
	}
	for _, name := range read {
		text := "Its code gets what you enter for " + file.Quote(name) + ", and could show it in a message or send it to " + and(places) + "."
		if elsewhere {
			text = "Its code gets what you enter for " + file.Quote(name) + ", and could show it in a message or send it to any address that it connects to."
		}
		lines = append(lines, Line{About: about("reads your login"), Text: text, Warn: true})
	}
	for _, s := range v.Fields {
		if s.Type != "secret" || s.Read {
			continue
		}
		where := reaches(v, func(r file.Reach) bool { return slices.Contains(r.Uses(), s.Name) })
		lines = append(lines, Line{About: about("uses your login"), Text: "Firstline adds what you enter for " + file.Quote(s.Name) + " to its requests to " + and(where) + ", and doesn't give it to the code."})
	}
	if slices.ContainsFunc(v.Fields, func(s file.Setting) bool { return s.Type == "secret" }) {
		lines = append(lines, Line{About: "Your login", Text: "It can use that for whatever the login allows, so use one that can only read what's needed."})
	}
	return lines
}

// sentence begins with a capital letter, unless that would change the name of a server.
func sentence(places string) string {
	if strings.HasPrefix(places, "the ") || strings.HasPrefix(places, "any ") {
		return capital(places)
	}
	return places
}

// reaches are the places that fit, in the order of the file.
func reaches(v file.Provider, fits func(file.Reach) bool) []string {
	addresses := 0
	for _, r := range v.Network {
		if r.Setting != "" {
			addresses++
		}
	}
	var out []string
	for _, r := range v.Network {
		if !fits(r) {
			continue
		}
		place := r.Host
		if below, all := strings.CutPrefix(r.Host, "*."); all {
			place = "any address under " + below
		} else if r.Setting != "" {
			place = "the address you enter"
			if addresses > 1 {
				place += " for " + file.Quote(r.Setting)
			}
		}
		if !slices.Contains(out, place) {
			out = append(out, place)
		}
	}
	return out
}

// Allows is what a plugin's code may do beyond asking the addresses that somebody enters: each server that the
// file names, and each secret that the code reads. Whoever pins the plugin in config files writes these down.
func Allows(f *file.File) []string {
	out := []string{}
	add := func(what string) {
		if !slices.Contains(out, what) {
			out = append(out, what)
		}
	}
	for _, v := range f.Provides {
		for _, r := range v.Network {
			if r.Host != "" {
				add(r.Host)
			}
		}
		for _, s := range v.Fields {
			if s.Read {
				add("read " + f.ID + "." + v.Kind + "." + s.Name)
			}
		}
	}
	return out
}
