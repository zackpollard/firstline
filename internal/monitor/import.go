package monitor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/monitor/importers"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/store"
)

const (
	// readTime is how long it may take to read what another tool has.
	readTime = 30 * time.Second
	// fileLimit is how large an uploaded file can be. It says so in the guide of every importer, in
	// the API's description and in the console.
	fileLimit = 4 << 30
	// spare is what an upload leaves free on the disk. Firstline's own database can be on it.
	spare     = 64 << 20
	nameLimit = 100
	uploads   = "monitor-import-*"
)

func importerOf(kind string) (importers.Definition, error) {
	e, ok := importers.Providers.Lookup(kind)
	if !ok {
		return importers.Definition{}, domain.UnknownKind("importer", kind, importers.Providers.Kinds())
	}
	return e.Provider, nil
}

// PreviewImport asks another tool what it watches and says how that would come in. It keeps
// neither the settings nor the answer.
func (s *Service) PreviewImport(ctx context.Context, kind string, settings map[string]string) ([]core.Proposal, error) {
	d, err := importerOf(kind)
	if err != nil {
		return nil, err
	}
	if d.Has(importers.File) {
		return nil, domain.Invalid("settings", "%s needs its file instead", d.Name)
	}
	settings = d.Complete(settings)
	if field, why := d.Check(settings); why != "" {
		return nil, domain.Invalid("settings."+field, "%s", why)
	}
	list, err := s.read(ctx, d, importers.Request{Settings: settings})
	if err != nil {
		return nil, err
	}
	return s.propose(ctx, kind, list)
}

// PreviewImportFile is PreviewImport for a tool whose file has the monitors. The file is gone
// when it returns. The size is what the sender says it is, or -1.
func (s *Service) PreviewImportFile(ctx context.Context, kind string, file io.Reader, size int64) ([]core.Proposal, error) {
	d, err := importerOf(kind)
	if err != nil {
		return nil, err
	}
	if !d.Has(importers.File) {
		return nil, domain.Invalid("file", "%s has none to read", d.Name)
	}
	path, err := s.keepUpload(file, size)
	if path != "" {
		defer func() {
			if err := os.Remove(path); err != nil {
				s.Log.Error("Could not remove an uploaded file, which can have passwords in it", "path", path, "error", err)
			}
		}()
	}
	if why, refused := errors.AsType[tooLarge](err); refused {
		if smaller := d.SmallCopy(); smaller != "" {
			return nil, domain.Invalid("file", "%s Firstline only needs the monitors. This makes a small copy with those: %s", why, smaller)
		}
		return nil, domain.Invalid("file", "%s", why)
	}
	if err != nil {
		return nil, err
	}
	list, err := s.read(ctx, d, importers.Request{File: path})
	if err != nil {
		return nil, err
	}
	return s.propose(ctx, kind, list)
}

// tooLarge is why a file can't be kept.
type tooLarge string

func (t tooLarge) Error() string { return string(t) }

const (
	overLimit = tooLarge("It's larger than 4 GB.")
	noRoom    = tooLarge("There isn't enough free space for it on Firstline's disk.")
)

// keepUpload writes the file where only Firstline can read it. There can be a path with an error.
func (s *Service) keepUpload(file io.Reader, size int64) (string, error) {
	if err := os.MkdirAll(s.DataDir, 0o750); err != nil {
		return "", err
	}
	limit, over := s.fileLimit, overLimit
	var disk unix.Statfs_t
	// Some network disks say nothing. Then writing fails when it's full.
	if unix.Statfs(s.DataDir, &disk) == nil && disk.Blocks > 0 {
		if free := disk.Bavail * uint64(disk.Bsize); free < uint64(limit)+spare {
			limit, over = max(0, int64(free)-spare), noRoom
		}
	}
	switch {
	case size > s.fileLimit:
		return "", overLimit
	case size > limit:
		return "", over
	}
	f, err := os.CreateTemp(s.DataDir, uploads)
	if err != nil {
		return "", err
	}
	defer f.Close()
	n, err := io.Copy(f, io.LimitReader(file, limit+1))
	var local *os.PathError // the rest is about whoever is sending it
	switch {
	case errors.Is(err, unix.ENOSPC) || errors.Is(err, unix.EDQUOT) || errors.Is(err, unix.EFBIG):
		return f.Name(), noRoom
	case errors.As(err, &local):
		return f.Name(), err
	case err != nil:
		return f.Name(), domain.Invalid("file", "It didn't arrive in full.")
	case n > limit:
		return f.Name(), over
	}
	return f.Name(), f.Close()
}

// RemoveUploads removes the files that a crash left behind. They can have passwords in them.
func (s *Service) RemoveUploads() error {
	left, err := fs.Glob(os.DirFS(s.DataDir), uploads)
	errs := []error{err}
	for _, name := range left {
		errs = append(errs, os.Remove(filepath.Join(s.DataDir, name)))
	}
	return errors.Join(errs...)
}

func (s *Service) read(ctx context.Context, d importers.Definition, r importers.Request) ([]importers.Proposal, error) {
	ctx, cancel := context.WithTimeout(ctx, readTime)
	defer cancel()
	// The key goes to the address that was entered and nowhere else.
	r.Runtime = integration.NewRuntime(outbound.Client(outbound.Options{NoRedirects: true, Once: true, Timeout: readTime}), s.Clock, s.Log)
	list, err := d.Read(ctx, r)
	if err == nil {
		return list, nil
	}
	safe := integration.Conceal(err, d.Secrets(r.Settings)...)
	var invalid *domain.InvalidError
	switch {
	case !errors.As(err, &invalid):
		return nil, domain.Conflict("Couldn't read what %s has: %s.", d.Name, safe)
	case safe.Error() != err.Error():
		return nil, domain.Invalid("settings", "%s", safe)
	case d.Has(importers.File):
		return nil, invalid
	}
	return nil, domain.Invalid("settings."+invalid.Field, "%s", invalid.Message)
}

// here is what decides how a monitor of another tool can come in.
type here struct {
	names map[string]domain.Monitor
	slugs map[string]bool
	rules []domain.CheckRule
	tool
}

// tool is another one that also sends its alerts here: the sources of its kind and their checks.
type tool struct {
	kind    string
	sources map[string]domain.Source
	checks  []domain.Check
}

func (s *Service) tool(ctx context.Context, kind string) (tool, error) {
	t := tool{kind: kind, sources: map[string]domain.Source{}}
	sources, err := s.Store.Sources(ctx)
	if err != nil {
		return t, err
	}
	for _, src := range sources {
		if string(src.Kind) != kind {
			continue
		}
		t.sources[src.ID] = src
		checks, err := s.Store.Checks(ctx, store.CheckFilter{SourceID: src.ID})
		if err != nil {
			return t, err
		}
		t.checks = append(t.checks, checks...)
	}
	return t, nil
}

// checkKey is what the other tool's source calls a monitor's check. See sources.ByHash.
func checkKey(key string) string {
	if domain.IsUUID(key) {
		return id.Hash(key)
	}
	return key
}

// oldCheck returns the one that a monitor in the other tool has, or nil. Every installation of Uptime
// Kuma numbers its monitors from 1, so a number needs the name to go with it, and two that fit
// are no answer.
func (s *Service) oldCheck(ctx context.Context, t tool, m domain.ComparedWith) (*domain.Check, error) {
	var found []domain.Check
	_, err := strconv.Atoi(m.Key)
	unique := err != nil
	for _, c := range t.checks {
		if m.Key == "" || c.ExternalKey != m.Key {
			continue
		}
		fits := unique || c.Name == m.Name
		if !fits { // somebody can have given the check another name
			last, err := s.Store.Alerts(ctx, 1, c.ID)
			if err != nil {
				return nil, err
			}
			fits = len(last) > 0 && last[0].Title == m.Name
		}
		if fits {
			found = append(found, c)
		}
	}
	if len(found) != 1 {
		return nil, nil
	}
	return &found[0], nil
}

func (s *Service) here(ctx context.Context, kind string) (h here, err error) {
	if h.tool, err = s.tool(ctx, kind); err != nil {
		return h, err
	}
	if h.rules, err = s.Store.CheckRules(ctx); err != nil {
		return h, err
	}
	list, err := s.Store.Monitors(ctx)
	h.names, h.slugs = map[string]domain.Monitor{}, map[string]bool{"": true}
	for _, m := range list {
		h.names[m.Name], h.slugs[m.Slug] = m, true
	}
	return h, err
}

// placed is what counts for the check of a monitor from another tool.
type placed struct {
	core.CheckSettings
	muted bool
	old   *domain.Check
}

// place has a monitor count like it does already. The other tool only tells about one when it
// goes down or comes back, so until then it's what the rules would make of that.
func (s *Service) place(ctx context.Context, h here, m core.MonitorImport) (placed, error) {
	c, err := s.oldCheck(ctx, h.tool, domain.ComparedWith{Kind: h.kind, Key: m.Key, Name: m.TheirName})
	if err != nil {
		return placed{}, err
	}
	if c != nil {
		return placed{core.CheckSettings{ComponentID: c.ComponentID, Impact: c.Impact, GraceSeconds: c.GraceSeconds}, c.Muted, c}, nil
	}
	from := []string{domain.BuiltinSourceID}
	if len(h.sources) == 1 {
		for sourceID := range h.sources {
			from = []string{sourceID, domain.BuiltinSourceID}
		}
	}
	for _, sourceID := range from {
		c := domain.Check{SourceID: sourceID, Name: m.TheirName, Labels: m.Labels}
		for _, rule := range h.rules {
			if rule.Matches(c) {
				return placed{core.CheckSettings{ComponentID: rule.ComponentID, Impact: rule.Impact, GraceSeconds: rule.GraceSeconds}, rule.Muted, nil}, nil
			}
		}
	}
	return placed{}, nil
}

// propose fits what another tool has between what's here.
func (s *Service) propose(ctx context.Context, kind string, list []importers.Proposal) ([]core.Proposal, error) {
	h, err := s.here(ctx, kind)
	if err != nil {
		return nil, err
	}
	out := make([]core.Proposal, len(list))
	for i, p := range list {
		m := p.Monitor
		theirName := redact.Storable(m.Name)
		out[i] = core.Proposal{TheirName: theirName, Changed: []string{}, Refused: p.Refused}
		if p.Refused == "" {
			out[i].Refused, err = s.fit(ctx, h, p.Address, &m, &p.Changed)
			if err != nil {
				return nil, err
			}
		}
		if out[i].Refused != "" {
			continue
		}
		in := core.MonitorImport{
			Key: checkKey(p.Key), TheirName: theirName, Address: strings.ToLower(p.Address), Labels: p.Labels,
			Name: m.Name, Kind: m.Kind, Config: m.Config, Slug: m.Slug, Enabled: m.Enabled,
			IntervalSeconds: m.IntervalSeconds, TimeoutSeconds: m.TimeoutSeconds, FailuresToFire: m.FailuresToFire,
		}
		at, err := s.place(ctx, h, in)
		if err != nil {
			return nil, err
		}
		out[i].Monitor, out[i].Check, out[i].Muted = &in, at.CheckSettings, at.muted
		if at.old != nil {
			out[i].OldCheckID = at.old.ID
		}
		out[i].Changed = append(out[i].Changed, p.Changed...)
		h.names[m.Name], h.slugs[m.Slug] = domain.Monitor{}, true
	}
	return out, nil
}

// fit gives a monitor a name and a slug that are free, or says why it can't come in.
func (s *Service) fit(ctx context.Context, h here, address string, m *domain.Monitor, changed *[]string) (refused string, err error) {
	if holdsKey(m.Config.URL) {
		return "Its address seems to have a password or a key in it. Add it by hand, with that as a stored secret in a header.", nil
	}
	name := strings.Join(strings.Fields(redact.Storable(m.Name)), " ")
	if utf8.RuneCountInString(name) > nameLimit {
		name = strings.TrimSpace(string([]rune(name)[:nameLimit]))
		*changed = append(*changed, fmt.Sprintf("Its name is cut to %d characters.", nameLimit))
	}
	m.Name = name
	var invalid *domain.InvalidError
	switch err := validate(m); {
	case errors.As(err, &invalid) && invalid.Field == "config.schedule":
		return "Its schedule " + invalid.Message + ".", nil
	case errors.As(err, &invalid):
		return "Firstline can't take its settings: " + invalid.Message + ".", nil
	case err != nil:
		return "", err
	}
	if address != "" {
		other, err := s.Store.HeartbeatByHash(ctx, id.Hash(strings.ToLower(address)))
		if err == nil {
			return alreadyHere(other), nil
		} else if !errors.Is(err, domain.ErrNotFound) {
			return "", err
		}
	}
	for n := 2; ; n++ {
		other, taken := h.names[m.Name]
		if !taken {
			break
		}
		if address == "" && sameTarget(other, *m) {
			return alreadyHere(other), nil
		}
		number := fmt.Sprintf(" %d", n)
		m.Name = strings.TrimSpace(string([]rune(name)[:min(utf8.RuneCountInString(name), nameLimit-len(number))])) + number
	}
	if n := m.Name; n != name {
		*changed = append(*changed, fmt.Sprintf("There's already a monitor with its name, so it's called %s.", n))
	}
	if m.Slug != "" && h.slugs[m.Slug] {
		*changed = append(*changed, fmt.Sprintf("Another monitor has its slug, %s, so its job can only report to the address with the ID.", m.Slug))
		m.Slug = ""
	}
	return "", nil
}

var (
	keyParameter = regexp.MustCompile(`(?i)^(?:auth|code|hash|pass|pin|pw|pwd|sid|sig)$|(?:key|passwd|secret|signature|token)$`)
	// randomText is what no word looks like: long, or shorter with everything mixed.
	randomText = regexp.MustCompile(`[A-Za-z0-9]{24,}|(?i:[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12})`)
	longText   = regexp.MustCompile(`[A-Za-z0-9_-]{16,}`)
	mixture    = []*regexp.Regexp{regexp.MustCompile(`[a-z]`), regexp.MustCompile(`[A-Z]`), regexp.MustCompile(`[0-9]`)}
)

// holdsKey reports whether an address has something in it that seems to open a door. It would be
// shown to everyone who can sign in.
func holdsKey(address string) bool {
	if redact.Secrets(address) != address {
		return true
	}
	u, err := url.Parse(address)
	if err != nil {
		return false // validate refuses it
	}
	for name, values := range u.Query() {
		if keyParameter.MatchString(name) && strings.Join(values, "") != "" {
			return true
		}
	}
	rest := u.Path + "?" + u.RawQuery + "#" + u.Fragment
	return randomText.MatchString(rest) || slices.ContainsFunc(longText.FindAllString(rest, -1), func(text string) bool {
		return !slices.ContainsFunc(mixture, func(kind *regexp.Regexp) bool { return !kind.MatchString(text) })
	})
}

func alreadyHere(m domain.Monitor) string { return "It's here already, as " + m.Name + "." }

// sameTarget reports whether two monitors with the same name watch the same thing. One that
// isn't stored yet has no kind.
func sameTarget(a, b domain.Monitor) bool {
	return a.Kind == b.Kind && a.Config.URL == b.Config.URL && a.Config.Address == b.Config.Address && a.Config.Hostname == b.Config.Hostname
}

// Import adds the chosen monitors of another tool, all or none. Each runs beside the one it came
// from until somebody uses it, unless that's muted too. The caller holds the lock for edits.
func (s *Service) Import(ctx context.Context, by domain.Actor, kind string, list []core.MonitorImport) ([]core.ImportedMonitor, error) {
	if _, err := importerOf(kind); err != nil {
		return nil, err
	}
	out := make([]core.ImportedMonitor, len(list))
	err := s.Store.Tx(ctx, func(ctx context.Context) error {
		h, err := s.here(ctx, kind)
		if err != nil {
			return err
		}
		for i, in := range list {
			if out[i], err = s.bringIn(ctx, by, h, in); err != nil {
				var invalid *domain.InvalidError
				if errors.As(err, &invalid) {
					err = domain.Invalid(fmt.Sprintf("monitors[%d].%s", i, invalid.Field), "%s", invalid.Message)
				}
				return err
			}
		}
		return nil
	})
	return out, err
}

func (s *Service) bringIn(ctx context.Context, by domain.Actor, h here, in core.MonitorImport) (out core.ImportedMonitor, err error) {
	in.Key = checkKey(in.Key)
	m := domain.Monitor{
		Name: in.Name, Kind: in.Kind, Config: in.Config, Slug: in.Slug, Enabled: in.Enabled,
		IntervalSeconds: in.IntervalSeconds, TimeoutSeconds: in.TimeoutSeconds, FailuresToFire: in.FailuresToFire,
	}
	if err := validate(&m); err != nil {
		return out, err
	}
	if _, taken := h.names[m.Name]; taken {
		return out, domain.Invalid("name", "there's already a monitor called %s", m.Name)
	}
	if m.Slug != "" && h.slugs[m.Slug] {
		return out, domain.Invalid("slug", "another monitor has %s", m.Slug)
	}
	var token string
	var link *url.URL
	switch {
	case in.Address != "":
		if m.Kind != domain.MonitorHeartbeat || !domain.IsUUID(in.Address) {
			return out, domain.Invalid("address", "expected the UUID that a job reports to")
		}
		token = strings.ToLower(in.Address)
		link = s.PublicURL.JoinPath("ping", token)
		if other, err := s.Store.HeartbeatByHash(ctx, id.Hash(token)); err == nil {
			return out, domain.Invalid("address", "it's here already, as %s", other.Name)
		} else if !errors.Is(err, domain.ErrNotFound) {
			return out, err
		}
	case m.Kind == domain.MonitorHeartbeat:
		token = id.Token("flhb_")
		link = s.PublicURL.JoinPath("hb", token)
	}
	at, err := s.place(ctx, h, in)
	if err != nil {
		return out, err
	}
	m = s.fresh(m)
	if !at.muted {
		m.Comparing, m.ComparedWith = true, &domain.ComparedWith{Kind: h.kind, Key: in.Key, Name: in.TheirName}
	}
	c := ownedBy(m, at.CheckSettings)
	// Another edit of the rules would otherwise have it count.
	c.Muted, c.Configured = true, true
	if err := s.add(ctx, by, "import", &m, c, token); err != nil {
		return out, err
	}
	h.names[m.Name], h.slugs[m.Slug] = m, true
	out.Monitor = m
	if link != nil {
		out.URL = link.String()
	}
	return out, nil
}
