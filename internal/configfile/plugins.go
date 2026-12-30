package configfile

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/plugin/content"
	"github.com/zackpollard/firstline/internal/plugin/file"
	plugins "github.com/zackpollard/firstline/internal/plugin/service"
)

// pinnedPlugin names the one file that may be there. What it offers isn't added, because these files
// can hold such things themselves.
type pinnedPlugin struct {
	From   string `json:"from"`
	SHA256 string `json:"sha256"`
}

type pluginFile struct {
	from string // as place says it
	raw  []byte
	file *file.File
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
		if id, there := have[want]; there {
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
		out = append(out, pluginFile{place(pin.v.From), raw, f})
	}
	return out, problems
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
	service := plugins.Service{Store: a.Store, Box: a.Box, Clock: a.Clock}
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
			err = a.Store.DeletePlugin(ctx, p.ID)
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
	}
	out.Requests = c.Requests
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
	if len(out.Requests)+len(out.CheckRules) > 0 {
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
