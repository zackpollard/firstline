package configfile

import (
	"context"
	"errors"
	"fmt"
	"io"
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
	from string
	raw  []byte
	file *file.File
}

var digest = regexp.MustCompile(`^[0-9a-f]{64}$`)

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
		if !digest.MatchString(pin.v.SHA256) {
			bad(pin.field("sha256"), "Pin the plugin's file with its sha256. firstline plugin show prints it")
			continue
		}
		var raw []byte
		if id, there := have[pin.v.SHA256]; there {
			p, err := s.Store.Plugin(ctx, id)
			if err != nil && !errors.Is(err, domain.ErrNotFound) {
				return nil, []error{err}
			}
			raw = []byte(p.File)
		}
		if file.Digest(raw) != pin.v.SHA256 {
			if raw, err = readPlugin(ctx, dir, pin.v.From); err != nil {
				bad(pin.field("from"), "%s", err)
				continue
			}
		}
		if got := file.Digest(raw); got != pin.v.SHA256 {
			bad(pin.field("sha256"), "The file at %s isn't the one that was pinned. Nothing changed. Its sha256 is %s", domain.Visible(pin.v.From), got)
			continue
		}
		f, err := content.Read(raw)
		if err != nil {
			bad(pin.field("from"), "The plugin at %s can't be used. %s", domain.Visible(pin.v.From), err)
			continue
		}
		if seen[f.ID] {
			bad(pin.pos, "The plugin %s is there twice", f.ID)
			continue
		}
		seen[f.ID] = true
		out = append(out, pluginFile{pin.v.From, raw, f})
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
		return nil, fmt.Errorf("There's no plugin at %s in this folder", domain.Visible(from)) //nolint:staticcheck // see above
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, file.MaxSize+1))
	if err != nil {
		return nil, fmt.Errorf("The plugin at %s can't be read", domain.Visible(from)) //nolint:staticcheck // see above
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
		origin := pin.from
		if strings.Contains(origin, "://") {
			origin, _, _ = strings.Cut(origin, "?") // which can hold a token
		}
		if !a.change("plugin "+pin.file.ID, key, old.Managed, !service.Pinned(old, pin.raw) || old.Origin != origin) {
			continue
		}
		if err := service.Pin(ctx, pin.raw, pin.file, origin); err != nil {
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
		if a.remove("plugin "+p.ID, "plugin/"+p.ID, false) {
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
