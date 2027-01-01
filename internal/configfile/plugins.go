package configfile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/plugin/content"
	"github.com/zackpollard/firstline/internal/plugin/file"
	plugins "github.com/zackpollard/firstline/internal/plugin/service"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
	"github.com/zackpollard/firstline/internal/vault"
)

// pinnedPlugin names the one file that may be there. What it offers isn't added, because these files
// can hold such things themselves.
type pinnedPlugin struct {
	From   string `json:"from"`
	SHA256 string `json:"sha256"`
	// Allow is what its code may do beyond asking the addresses that somebody enters. See content.Allows.
	Allow []string `json:"allow"`
}

type pluginFile struct {
	from string // as place says it
	raw  []byte
	file *file.File
	pos  position
}

// installs gives the service that installs plugins. Without one of the server's, those with code are refused.
func (d Deps) installs() *plugins.Service {
	if d.Plugins != nil {
		return d.Plugins
	}
	return &plugins.Service{Store: d.Store, Box: d.Box, Vault: vault.New(d.Store, d.Box, nil), Clock: d.Clock, Requests: d.requestService()}
}

var digest = regexp.MustCompile(`^[0-9a-f]{64}$`)

// place says where a file is, for messages, logs and the console. An address can hold a password in
// front of its host, or a token after its path.
func place(from string) string {
	if strings.Contains(from, "://") {
		u, err := url.Parse(from)
		if err != nil {
			return "its address"
		}
		from = u.Scheme + "://" + u.Host + u.EscapedPath()
	}
	from, _, _ = strings.Cut(from, "?") // somebody may have mistyped the address
	return domain.Visible(from)
}

// pluginFiles gets the files that are named. One that's installed already isn't read again, so an
// address may go away later.
func (s *Service) pluginFiles(ctx context.Context, dir string, pins []item[pinnedPlugin]) ([]pluginFile, []error) {
	var problems []error
	bad := func(pos position, format string, args ...any) {
		problems = append(problems, fmt.Errorf("%s:%d: %s", pos.file, pos.line, fmt.Sprintf(format, args...)))
	}
	// Even without any here: the files can have a store of a kind that a plugin from the console adds.
	service := s.installs()
	if err := service.Sync(ctx); err != nil {
		return nil, []error{err}
	}
	if len(pins) == 0 {
		return nil, nil
	}
	installed, err := s.Store.Plugins(ctx)
	if err != nil {
		return nil, []error{err}
	}
	have := map[string]string{} // IDs by digest
	for _, p := range installed {
		have[p.SHA256] = p.ID
	}
	var out []pluginFile
	seen := map[string]bool{}
	for _, pin := range pins {
		if pin.v.From == "" {
			bad(pin.pos, "Say where the plugin's file is with from")
			continue
		}
		if pin.v.SHA256 == "" {
			bad(pin.pos, "Pin the plugin's file with its sha256. firstline plugin show prints it")
			continue
		}
		// The console shows it in groups, and some tools print it in capitals.
		want := strings.ToLower(strings.Join(strings.Fields(pin.v.SHA256), ""))
		if !digest.MatchString(want) {
			bad(pin.field("sha256"), "This isn't a sha256, which has 64 characters from 0 to 9 and a to f. firstline plugin show prints it")
			continue
		}
		var raw []byte
		id, there := have[want]
		if there {
			p, err := s.Store.Plugin(ctx, id)
			if err != nil && !errors.Is(err, domain.ErrNotFound) {
				return nil, []error{err}
			}
			raw = []byte(p.File)
		}
		if file.Digest(raw) != want {
			if raw, err = readPlugin(ctx, dir, pin.v.From); err != nil {
				bad(pin.field("from"), "%s", err)
				continue
			}
		}
		if got := file.Digest(raw); got != want {
			bad(pin.field("sha256"), "The file at %s isn't the one that was pinned. Nothing changed. Its sha256 is %s", place(pin.v.From), got)
			continue
		}
		f, err := content.Read(raw)
		if err != nil {
			bad(pin.field("from"), "The plugin at %s can't be used. %s", place(pin.v.From), err)
			continue
		}
		if seen[f.ID] {
			bad(pin.pos, "The plugin %s is there twice", f.ID)
			continue
		}
		seen[f.ID] = true
		if why := allowed(content.Allows(f), pin.v.Allow); why != "" {
			at := pin.pos
			if pin.v.Allow != nil {
				at = pin.field("allow")
			}
			bad(at, "%s %s", file.Quote(f.Name), why)
			continue
		}
		if !there {
			if err := service.Pinnable(ctx, f); err != nil {
				bad(pin.field("from"), "The plugin at %s can't be used. %s", place(pin.v.From), err)
				continue
			}
		}
		out = append(out, pluginFile{place(pin.v.From), raw, f, pin.pos})
	}
	return out, problems
}

// allowed says what's missing from or too much in the list of what a plugin's code may do. It has to be exactly
// that, so that whoever reads the files knows it.
func allowed(wants, allow []string) string {
	var missing []string
	for _, w := range wants {
		if !slices.Contains(allow, w) {
			missing = append(missing, w)
		}
	}
	if len(missing) > 0 {
		list, _ := json.Marshal(wants) // a list of texts, which YAML reads too
		what := "could send what it's told to more than the addresses that you enter, or reads a login"
		return what + ". If that's fine, write allow: " + strings.ReplaceAll(string(list), `","`, `", "`)
	}
	for _, a := range allow {
		if !slices.Contains(wants, a) {
			return "doesn't ask for " + file.Quote(a) + ", so take that out of allow"
		}
	}
	return ""
}

func readPlugin(ctx context.Context, dir, from string) ([]byte, error) {
	if strings.Contains(from, "://") {
		raw, _, err := plugins.Fetch(ctx, from)
		if invalid, ok := errors.AsType[*domain.InvalidError](err); ok {
			return nil, fmt.Errorf("The plugin's address %s", invalid.Message) //nolint:staticcheck // it's shown to people, like the others here
		}
		return raw, err
	}
	if !filepath.IsLocal(from) {
		return nil, errors.New("Name a file inside this folder, or an address that starts with https://") //nolint:staticcheck // see above
	}
	f, err := os.Open(filepath.Join(dir, from))
	if err != nil {
		return nil, fmt.Errorf("There's no plugin at %s in this folder", place(from)) //nolint:staticcheck // see above
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, file.MaxSize+1))
	if err != nil {
		return nil, fmt.Errorf("The plugin at %s can't be read", place(from)) //nolint:staticcheck // see above
	}
	return raw, nil
}

func (a *apply) setPlugins(ctx context.Context) error {
	service := a.installs()
	rows, err := a.Store.Plugins(ctx)
	if err != nil {
		return err
	}
	have := index(rows, func(p domain.InstalledPlugin) string { return p.ID })
	for _, pin := range a.pinned {
		var old domain.Plugin
		key := ""
		if _, there := have[pin.file.ID]; there {
			if old, err = a.Store.Plugin(ctx, pin.file.ID); err != nil {
				return err
			}
			key = "plugin/" + pin.file.ID
			delete(have, pin.file.ID)
		}
		if !a.change("plugin "+pin.file.ID, key, old.Managed, !service.Pinned(old, pin.raw) || old.Origin != pin.from) {
			continue
		}
		if err := service.Pin(ctx, pin.raw, pin.file, pin.from); err != nil {
			return err
		}
		a.changed = append(a.changed, pin)
	}
	// Their logins belong to the plugins as they're installed now.
	if a.kinds, err = storesOf(ctx, service, a.pinned); err != nil {
		return err
	}
	for id, row := range have {
		if !row.Managed {
			continue
		}
		p, err := a.Store.Plugin(ctx, id)
		if err != nil {
			return err
		}
		// What was picked from it goes by it, so it stays for that, and is taken up again if it comes back.
		items, err := a.Store.PluginItems(ctx, id)
		if err != nil {
			return err
		}
		if a.remove("plugin "+p.ID, "plugin/"+p.ID, len(items) > 0) {
			err = service.Drop(ctx, p)
		} else {
			p.Managed = false
			err = a.Store.PutPlugin(ctx, &p)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// storesOf are the kinds of secret stores that the pinned plugins bring, by name. They may not be running yet, or run
// in another version.
func storesOf(ctx context.Context, service *plugins.Service, pins []pluginFile) (map[string]secretstores.Definition, error) {
	kinds := map[string]secretstores.Definition{}
	for _, pin := range pins {
		stores, err := service.Stores(ctx, pin.file)
		if err != nil {
			return nil, err
		}
		for _, d := range stores {
			kinds[d.Kind] = d
		}
	}
	return kinds, nil
}

// pluginsSuit makes sure that what somebody set up in the console goes on with the plugins as they are now.
func (a *apply) pluginsSuit(ctx context.Context) error {
	for _, pin := range a.changed {
		if err := a.installs().Suits(ctx, pin.file); err != nil {
			return fmt.Errorf("%s:%d: %w", pin.pos.file, pin.pos.line, err)
		}
	}
	return nil
}

// PluginContent writes what a plugin offers the way these files have it, for somebody who keeps
// everything in them.
func PluginContent(c file.Content) (string, error) {
	type rule struct {
		MatchName    string            `json:"matchName,omitempty"`
		MatchLabels  map[string]string `json:"matchLabels,omitempty"`
		Impact       *domain.Impact    `json:"impact,omitempty"`
		GraceSeconds *int64            `json:"graceSeconds,omitempty"`
	}
	type header struct {
		Slug   string   `json:"slug"`
		Title  string   `json:"title"`
		Checks []string `json:"checks,omitempty"`
	}
	var out struct {
		Requests   []file.Request `json:"requests,omitempty"`
		CheckRules []rule         `json:"checkRules,omitempty"`
		Monitors   []monitor      `json:"monitors,omitempty"`
	}
	out.Requests = c.Requests
	for _, r := range c.Monitors {
		m := content.ToMonitor(r)
		out.Monitors = append(out.Monitors, monitor{Name: m.Name, Kind: m.Kind, Interval: m.IntervalSeconds, Timeout: m.TimeoutSeconds, Config: m.Config, Enabled: new(false)})
	}
	for _, r := range c.CheckRules {
		out.CheckRules = append(out.CheckRules, rule{r.MatchName, r.MatchLabels, r.Impact, r.GraceSeconds})
	}
	var b strings.Builder
	if len(c.Fields) > 0 {
		b.WriteString("# Replace these first. Nothing fills them in here.\n")
	}
	for _, f := range c.Fields {
		if f.Type == file.FieldSecret {
			fmt.Fprintf(&b, "#   {{secret.%s}}: %s. Use the name of an entry under secrets\n", f.Name, f.Label)
		} else {
			fmt.Fprintf(&b, "#   ${%s}: %s\n", f.Name, f.Label)
		}
	}
	if len(out.Requests)+len(out.CheckRules)+len(out.Monitors) > 0 {
		text, err := asYAML(out, nil)
		if err != nil {
			return "", err
		}
		b.WriteString(text)
	}
	for _, r := range c.Runbooks {
		head, err := asYAML(header{r.Slug, r.Title, r.Checks}, nil)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "\n# The rest goes into runbooks/%s.md\n---\n%s---\n%s\n", r.Slug, head, strings.TrimRight(r.Body, "\n"))
	}
	for _, s := range c.ToolServers {
		fmt.Fprintf(&b, "\n# These files can't hold a tool server. Add %s in the console under Responder, Tools: %s\n", s.Name, s.URL)
	}
	return b.String(), nil
}
