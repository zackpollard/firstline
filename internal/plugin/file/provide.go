package file

import (
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/net/http/httpguts"
	"golang.org/x/net/idna"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/plugin/api"
)

// SecretStore is a family of providers that code can add. The names are those of api.Families.
const SecretStore = "secretStore"

// Families are the ones that a file can have by now.
var Families = []string{SecretStore}

// Provider is one thing that the plugin's code adds to Firstline. The code exports an object called Kind for
// it, with the functions of its family.
type Provider struct {
	Family      string    `json:"family"`
	Kind        string    `json:"kind"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Network     []Reach   `json:"network,omitempty"`
	Fields      []Setting `json:"fields,omitempty"`

	// Example is complete settings for tests, with exampleSecret in each secret.
	Example map[string]string `json:"example,omitempty"`

	// The rest is for a secret store. ExampleKey is a key in the example, and NotKeys are some that Key refuses.
	Key        *Key     `json:"key,omitempty"`
	ExampleKey string   `json:"exampleKey,omitempty"`
	NotKeys    []string `json:"notKeys,omitempty"`
}

// Reach is a place that requests may go to, and what Firstline adds to them there. In Headers, Basic and Host,
// {name} stands for what somebody entered. If two fit an address, the first one counts.
type Reach struct {
	// Setting is a url field: exactly the scheme, host and port of what somebody enters there.
	Setting string `json:"setting,omitempty"`
	// Host is a public server, always with https. It can start with "*." for every name below one.
	Host    string            `json:"host,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Basic   string            `json:"basic,omitempty"` // user and password, with a colon
}

// Setting is something that somebody enters for a provider.
type Setting struct {
	Name     string   `json:"name"`
	Label    string   `json:"label"`
	Type     string   `json:"type" enum:"text,secret,url,email,phone,number,boolean,select"`
	Required bool     `json:"required,omitempty"`
	Help     string   `json:"help,omitempty"`
	Options  []string `json:"options,omitempty"`
	Default  string   `json:"default,omitempty"`
	// Pattern has to fit the whole value.
	Pattern string `json:"pattern,omitempty"`
	// Read gives the code the value of a secret. Without it, only Network says where the secret goes.
	Read bool `json:"read,omitempty"`
}

// Key is what somebody enters to say which secret of a store they mean. Two keys are the same if they're
// written the same, but for capital letters. So Pattern should take only one way to write each: a key that
// somebody rejected can't be asked for again in another one then.
type Key struct {
	Label   string `json:"label"`
	Help    string `json:"help,omitempty"`
	Pattern string `json:"pattern"` // has to fit the whole key
}

const (
	maxNetwork = 20
	// exampleSecret is what the tests look for where no secret belongs.
	exampleSecret = "private-value"
)

var (
	kindForm    = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	hole        = regexp.MustCompile(`\{(\w+)\}`)
	hostPart    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	hostLast    = regexp.MustCompile(`^[a-z][a-z0-9-]*[a-z0-9]$`) // not an address in numbers
	enteredPart = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
	fieldTypes  = []string{"text", "secret", "url", "email", "phone", "number", "boolean", "select"}
)

// Field returns the field of that name.
func (v Provider) Field(name string) (Setting, bool) {
	for _, s := range v.Fields {
		if s.Name == name {
			return s, true
		}
	}
	return Setting{}, false
}

// Uses are the fields that Firstline puts into the headers there.
func (r Reach) Uses() []string {
	var names []string
	for _, text := range append(slices.Collect(maps.Values(r.Headers)), r.Basic) {
		for _, m := range hole.FindAllStringSubmatch(text, -1) {
			names = append(names, m[1])
		}
	}
	return names
}

// entire makes a pattern fit the whole value. It was read by itself before, so nothing in it can end the group.
func entire(pattern string) string {
	if pattern == "" {
		return ""
	}
	return `^(?:` + pattern + `)$`
}

// Info describes a provider of the file the way that a built-in one describes itself.
func (f *File) Info(v Provider) integration.Info {
	i := integration.Info{
		Kind: f.ID + "." + v.Kind, Name: v.Name, Description: v.Description, Docs: f.Home,
		Plugin: &integration.PluginRef{ID: f.ID, Name: f.Name, By: f.By, Version: f.Version},
	}
	for _, s := range v.Fields {
		i.Fields = append(i.Fields, integration.Field{
			Name: s.Name, Label: s.Label, Help: s.Help, Type: s.Type, Options: s.Options, Default: s.Default,
			Required: s.Required, Secret: s.Type == "secret", Pattern: entire(s.Pattern),
		})
	}
	if v.Key != nil {
		i.Display.Key = &integration.Field{Name: "key", Label: v.Key.Label, Help: v.Key.Help, Type: "text", Required: true, Pattern: entire(v.Key.Pattern)}
	}
	return i
}

// Leads are the fields besides an address that say where a login goes. Whoever changes one of them has to
// enter the login again, or they could send it to somebody else.
func (v Provider) Leads() []string {
	var names []string
	for _, r := range v.Network {
		for _, m := range hole.FindAllStringSubmatch(r.Host, -1) {
			names = append(names, m[1])
		}
		if strings.HasPrefix(r.Host, "*.") {
			// The code makes up the name, from whatever it's given.
			for _, s := range v.Fields {
				if s.Type != "secret" {
					names = append(names, s.Name)
				}
			}
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// Settle checks what only the plugin's file makes a rule of, in settings that passed the Check of Info. It
// returns them the way that the code and Network get them: an address has no slash at the end, and is
// written with the letters that a request can have.
func (v Provider) Settle(settings map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(settings))
	for name, value := range settings {
		switch s, _ := v.Field(name); {
		case value == "":
		case s.Type == "url":
			address, why := settled(value)
			if why != "" {
				return nil, integration.Invalid(name, "%s", why)
			}
			value = address
		case v.inHost(name) && !enteredPart.MatchString(value):
			return nil, integration.Invalid(name, "can only have letters, digits and dashes, because it's a part of an address")
		}
		out[name] = value
	}
	return out, nil
}

// inHost says whether a field is a part of a server's name.
func (v Provider) inHost(name string) bool {
	return slices.ContainsFunc(v.Network, func(r Reach) bool { return strings.Contains(r.Host, "{"+name+"}") })
}

// settled writes an address the one way that a plugin's requests can start with, or says why there's none.
func settled(address string) (string, string) {
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" {
		return "", "use an HTTP or HTTPS address without credentials"
	}
	if strings.ContainsAny(address, "?#") {
		return "", "leave out the question mark or # and what follows, because the plugin puts its own path behind the address"
	}
	for part := range strings.FieldsFuncSeq(u.Path, func(r rune) bool { return r == '/' || r == '\\' }) {
		if name, _, _ := strings.Cut(part, ";"); name == "." || name == ".." {
			return "", "write the address without . or .. in its path"
		}
	}
	if strings.ContainsFunc(u.Host, func(r rune) bool { return r > 0x7e }) {
		name, err := idna.Lookup.ToASCII(u.Hostname())
		if err != nil {
			return "", "no server can have this name. Check its letters"
		}
		if port := u.Port(); port != "" {
			name += ":" + port
		}
		u.Host = name
	}
	return strings.TrimRight(u.String(), "/"), ""
}

// provides checks what the code adds.
func (f *File) provides(p *Problems) {
	if f.Code == "" {
		p.add("code", "this has to be there, because provides names what the code adds")
	} else if len(f.Code) > MaxCode {
		p.add("code", "this has %s. Code can have up to 1 MB", size(len(f.Code)))
	}
	if len(f.Provides) == 0 {
		p.add("provides", "say what the code adds to Firstline, such as a secret store")
	}
	// Everything that code adds says who wrote it, and links to where they say more.
	p.filled("by", f.By, maxLabel)
	if f.Home == "" {
		p.add("home", "this is required")
	}
	p.many("provides", len(f.Provides), maxItems)
	kinds, names := map[string]bool{}, map[string]bool{}
	for i, v := range f.Provides {
		at := inList("provides", i)
		before := len(*p)
		if !kindForm.MatchString(v.Kind) {
			p.add(at+".kind", "use up to 32 lowercase letters, digits, dashes and underscores, with a letter first")
		}
		if kinds[v.Kind] {
			p.add(at+".kind", "there's another one of this kind")
		}
		// People tell two by their names, and don't see much of a difference in capitals or spaces.
		name := v.Family + " " + strings.ToLower(strings.Join(strings.Fields(v.Name), " "))
		if names[name] {
			p.add(at+".name", "there's another one with this name")
		}
		kinds[v.Kind], names[name] = true, true
		v.check(p, at)
		if len(*p) > before {
			continue
		}
		info := f.Info(v)
		// Whatever is left is a rule for everybody's providers.
		if err := integration.Check(info); err != nil {
			p.add(at, "%s", err)
			continue
		}
		v.examples(p, at, info)
	}
}

func (v Provider) check(p *Problems, at string) {
	if !slices.Contains(Families, v.Family) {
		p.add(at+".family", "choose %s", strings.Join(Families, " or "))
	}
	p.filled(at+".name", v.Name, maxLabel)
	p.filled(at+".description", v.Description, maxText)
	p.many(at+".fields", len(v.Fields), maxFields)
	seen := map[string]bool{}
	for i, s := range v.Fields {
		here := inList(at+".fields", i)
		if key := strings.ToLower(s.Name); seen[key] {
			p.add(here+".name", "there's another field with this name")
		} else {
			seen[key] = true
		}
		s.check(p, here)
	}
	used := v.network(p, at+".network")
	for i, s := range v.Fields {
		if s.Type == "secret" && !s.Read && !used[s.Name] {
			p.add(inList(at+".fields", i), "nothing uses this secret. Put it into a header under network, as in \"Bearer {%s}\", or add read: true if the code has to calculate with it", s.Name)
		}
	}
	if v.Family == SecretStore {
		if len(v.Network) == 0 {
			p.add(at+".network", "say where the secrets are, because a store that asks nobody can't be tested")
		}
		if v.Key == nil {
			p.add(at+".key", "say what a key looks like")
			return
		}
		p.filled(at+".key.label", v.Key.Label, maxLabel)
		p.short(at+".key.help", v.Key.Help, maxText)
		p.filled(at+".key.pattern", v.Key.Pattern, maxText)
		p.pattern(at+".key.pattern", v.Key.Pattern)
	}
}

func (s Setting) check(p *Problems, at string) {
	if !fieldForm.MatchString(s.Name) {
		p.add(at+".name", "use up to 30 letters and digits, with a lowercase letter first")
	}
	p.filled(at+".label", s.Label, maxLabel)
	p.short(at+".help", s.Help, maxText)
	if !slices.Contains(fieldTypes, s.Type) {
		p.add(at+".type", "choose one of %s", strings.Join(fieldTypes, ", "))
		return
	}
	if s.Type == "text" && slices.Contains([]string{"password", "token", "key"}, strings.ToLower(s.Name)) {
		p.add(at+".type", "a field called %s has to be a secret. If it isn't one, call it something else", s.Name)
	}
	if s.Read && s.Type != "secret" {
		p.add(at+".read", "this is for a secret. The code is given everything else anyway")
	}
	if (s.Type == "select") != (len(s.Options) > 0) {
		p.add(at+".options", "a field of the type select needs these, and no other has them")
	}
	p.many(at+".options", len(s.Options), maxValues)
	for i, option := range s.Options {
		p.filled(inList(at+".options", i), option, maxLabel)
		if slices.Contains(s.Options[:i], option) {
			p.add(inList(at+".options", i), "this is there twice")
		}
	}
	if s.Pattern != "" && (s.Type == "select" || s.Type == "boolean") {
		p.add(at+".pattern", "a field of the type %s can't have one", s.Type)
	}
	p.pattern(at+".pattern", s.Pattern)
	p.short(at+".default", s.Default, maxText)
	switch {
	case s.Default == "":
	case s.Type == "secret":
		p.add(at+".default", "a secret can't have one")
	case s.Type == "url":
		// An update could send the login there, and nobody would have entered or seen the address.
		p.add(at+".default", "a url can't have one, because only the person who enters a login says where it goes. Name a server that everybody uses under network, with host")
	}
}

// network checks where requests may go, and returns the fields that Firstline puts into them.
func (v Provider) network(p *Problems, at string) map[string]bool {
	p.many(at, len(v.Network), maxNetwork)
	used := map[string]bool{}
	for i, r := range v.Network {
		here := inList(at, i)
		switch {
		case (r.Setting == "") == (r.Host == ""):
			p.add(here, "give it either setting, with the name of a url field, or host")
		case r.Setting != "":
			if s, ok := v.Field(r.Setting); !ok {
				p.add(here+".setting", "there's no field called %s", Quote(r.Setting))
			} else if s.Type != "url" {
				p.add(here+".setting", "%s isn't a url field", r.Setting)
			}
		default:
			v.host(p, here+".host", r.Host)
		}
		for _, earlier := range v.Network[:i] {
			below, all := strings.CutPrefix(earlier.Host, "*")
			if earlier.Setting == r.Setting && earlier.Host == r.Host || all && strings.HasSuffix(r.Host, below) {
				p.add(here, "the one for %s comes first, so this one never counts", Quote(earlier.Setting+earlier.Host))
				break
			}
		}
		p.many(here+".headers", len(r.Headers), maxHeaders)
		seen := map[string]bool{}
		for _, name := range slices.Sorted(maps.Keys(r.Headers)) {
			place := inside(here+".headers", name)
			header := http.CanonicalHeaderKey(name)
			switch {
			case !httpguts.ValidHeaderFieldName(name):
				p.add(place, "a header can't have this name")
			case api.ConnectionHeader(name):
				p.add(place, "Firstline sets this header itself")
			case seen[header]:
				p.add(place, "this header is there twice")
			case header == "Authorization" && r.Basic != "":
				p.add(place, "basic makes this header already")
			}
			seen[header] = true
			p.short(place, name, maxLabel)
			p.filled(place, r.Headers[name], maxAddress)
			v.fillable(p, place, r.Headers[name], used)
		}
		if r.Basic != "" {
			p.short(here+".basic", r.Basic, maxAddress)
			if !strings.Contains(r.Basic, ":") {
				p.add(here+".basic", "write it as \"{user}:{password}\"")
			}
			v.fillable(p, here+".basic", r.Basic, used)
		}
	}
	return used
}

// fillable checks the fields in a text that Firstline sends, and notes which ones there are.
func (v Provider) fillable(p *Problems, place, text string, used map[string]bool) {
	for _, m := range hole.FindAllStringSubmatch(text, -1) {
		if _, ok := v.Field(m[1]); !ok {
			p.add(place, "there's no field called %s", Quote(m[1]))
		}
		used[m[1]] = true
	}
	if strings.ContainsAny(hole.ReplaceAllString(text, ""), "{}") {
		p.add(place, "braces are only for the name of a field, as in {token}")
	}
}

// host checks the name of a server that the author chose. Whoever installs the plugin agrees to that name, so
// what's entered can't change who it belongs to.
func (v Provider) host(p *Problems, at, host string) {
	name, number, numbered := strings.Cut(strings.TrimPrefix(host, "*."), ":")
	parts := strings.Split(name, ".")
	last := len(parts) - 1
	good := last >= 1 && len(name) <= 253 && hostLast.MatchString(parts[last]) && !inNetwork(name) && port(number) && numbered == (number != "")
	for i, part := range parts {
		holes := hole.FindAllStringSubmatch(part, -1)
		good = good && hostPart.MatchString(hole.ReplaceAllString(part, "x")) && len(holes) <= 1
		if len(holes) > 0 && i >= last-1 {
			p.add(at, "end it with a name that's always the same, as in {region}.example.com, because people agree to that")
			return
		}
		for _, m := range holes {
			switch s, ok := v.Field(m[1]); {
			case !ok:
				p.add(at, "there's no field called %s", Quote(m[1]))
			case s.Type != "text" && s.Type != "select":
				p.add(at, "%s has to be a text or select field to be a part of an address", m[1])
			case !s.Required && s.Default == "":
				p.add(at, "add required: true or a default to %s, because there's no address without it", m[1])
			}
		}
	}
	if !good {
		// Nobody who writes a plugin knows what's in somebody else's network.
		p.add(at, "write the name of a public server in lowercase, without https:// and without a path, such as api.example.com or *.example.com. For a server in somebody's own network, use setting")
	}
}

// examples checks them the way that settings and keys are checked when somebody enters them.
func (v Provider) examples(p *Problems, at string, info integration.Info) {
	for _, name := range slices.Sorted(maps.Keys(v.Example)) {
		if s, ok := v.Field(name); !ok {
			p.add(inside(at+".example", name), "there's no field with this name")
			return
		} else if s.Type == "secret" && !strings.Contains(v.Example[name], exampleSecret) {
			p.add(inside(at+".example", name), "write %s here. The tests look for it where no secret belongs", exampleSecret)
		}
	}
	settings := info.Complete(v.Example)
	if name, why := info.Check(settings); why != "" {
		p.add(inside(at+".example", name), "%s", why)
	} else if _, err := v.Settle(settings); err != nil {
		p.add(at+".example", "%s", err)
	}
	if v.Family != SecretStore {
		return
	}
	key := integration.Info{Fields: []integration.Field{*info.Display.Key}}
	fits := func(s string) bool { _, why := key.Check(map[string]string{"key": s}); return why == "" }
	if !fits(v.ExampleKey) {
		p.add(at+".exampleKey", "write a key that fits the pattern")
	}
	p.many(at+".notKeys", len(v.NotKeys), maxItems)
	for i, not := range v.NotKeys {
		if fits(not) {
			p.add(inList(at+".notKeys", i), "the pattern takes this one")
		}
	}
}
