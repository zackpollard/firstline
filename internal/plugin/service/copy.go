package service

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/plugin/content"
	"github.com/zackpollard/firstline/internal/plugin/file"
	"github.com/zackpollard/firstline/internal/requests"
)

// copier carries out one change. Requests, secrets and check rules are saved as whole lists, so it
// collects those and saves them once at the end.
type copier struct {
	*Service
	by     domain.Actor
	plugin domain.Plugin
	file   *file.File
	grant  *grant
	fill   file.Filling
	have   *installed
	rows   map[content.Key]domain.PluginItem
	did    []content.Key
	// updating is while another file takes the place of one that somebody can go back to.
	updating bool

	catalog         requests.Catalog
	rules           []domain.CheckRule
	requestsChanged bool
	rulesChanged    bool
	forget          []string  // values in the vault that nothing needs any more
	newRules        []newRule // they get their IDs when the list is saved
}

type newRule struct {
	row domain.PluginItem
	at  int // its place in rules
}

func (s *Service) begin(ctx context.Context, by domain.Actor, p domain.Plugin, f *file.File, g *grant) (*copier, error) {
	have, err := s.installed(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.Store.PluginItems(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	c := &copier{Service: s, by: by, plugin: p, file: f, grant: g, have: have, rows: map[content.Key]domain.PluginItem{}}
	for _, row := range rows {
		c.rows[content.Key{Kind: row.Kind, Name: row.Name}] = row
	}
	c.catalog = have.requests.Catalog
	c.catalog.Requests, c.catalog.Secrets = slices.Clone(c.catalog.Requests), slices.Clone(c.catalog.Secrets)
	c.rules = slices.Clone(have.rules)
	return c, nil
}

// rememberAll notes which file each copy came from, in the place of what was noted at the last
// update. The copies themselves are only remembered when they're replaced.
func (c *copier) rememberAll(ctx context.Context) error {
	for key, row := range c.rows {
		before := ""
		if c.updating && row.Kind != secretItem {
			before = previous{SHA256: row.SHA256, Source: row.SourceSHA256}.String()
		}
		if row.Previous == before {
			continue
		}
		row.Previous = before
		c.rows[key] = row
		if err := c.Store.PutPluginItem(ctx, row); err != nil {
			return err
		}
	}
	return nil
}

func (c *copier) stays(row domain.PluginItem, why string) Kept {
	return Kept{Key: content.Key{Kind: row.Kind, Name: row.Name}, Title: c.have.title(row.Kind, row.ItemID), Why: why}
}

func (c *copier) pick(ctx context.Context, o Order) error {
	items := map[content.Key]content.Item{}
	for _, it := range content.Items(c.file) {
		items[it.Key] = it
	}
	wanted, hosts := map[string]bool{}, map[string][]string{}
	seen := map[content.Key]bool{}
	for _, pick := range o.Picks {
		it, ok := items[pick.Key]
		if !ok || seen[pick.Key] {
			return domain.Invalid("picks", "names %s, which isn't in the file, or is there twice", file.Quote(pick.Name))
		}
		seen[pick.Key] = true
		if pick.Do == Keep {
			continue
		}
		for _, name := range it.Fields {
			wanted[name] = true
		}
	}
	if err := c.answers(o, wanted); err != nil {
		return err
	}
	for _, r := range c.file.Content.Requests {
		pick := slices.IndexFunc(o.Picks, func(p Pick) bool { return p.Kind == content.Request && p.Name == r.Name && p.Do != Keep })
		if pick < 0 {
			continue
		}
		filled, err := c.fill.Request(r)
		if err != nil {
			return inValues(err)
		}
		if u, err := url.Parse(filled.URL); err == nil {
			for _, name := range c.file.Content.RequestFields(r) {
				if !slices.Contains(hosts[name], u.Host) {
					hosts[name] = append(hosts[name], u.Host)
				}
			}
		}
	}
	if err := c.secrets(ctx, o, wanted, hosts); err != nil {
		return err
	}
	slices.SortStableFunc(o.Picks, func(a, b Pick) int { return content.Compare(a.Key, b.Key) })
	// In the order of the file, because the first check rule that fits wins.
	for _, it := range content.Items(c.file) {
		i := slices.IndexFunc(o.Picks, func(p Pick) bool { return p.Key == it.Key })
		if i < 0 {
			continue
		}
		if err := c.take(ctx, it, o.Picks[i]); err != nil {
			return err
		}
	}
	return nil
}

// answers checks what was entered for the fields that the picked items need.
func (c *copier) answers(o Order, wanted map[string]bool) error {
	for name := range o.Values {
		if f, ok := c.file.Content.Field(name); !ok || f.Type == file.FieldSecret {
			return domain.Invalid("values", "has %s, which isn't a field for that", file.Quote(name))
		}
	}
	for _, f := range c.file.Content.Fields {
		given, ok := o.Values[f.Name]
		if f.Type == file.FieldSecret || !ok && !wanted[f.Name] {
			continue
		}
		if !ok {
			given = c.grant.Values[f.Name]
		}
		if !wanted[f.Name] && strings.TrimSpace(given) == "" {
			continue // it was left empty, and nothing needs it now
		}
		value, err := f.Value(given)
		if err != nil {
			return inValues(err)
		}
		c.grant.Values[f.Name] = value
	}
	c.fill = file.Filling{Values: c.grant.Values, Secrets: c.grant.Secrets}
	return nil
}

// inValues says that a field's problem is in the map of values.
func inValues(err error) error {
	if e, ok := err.(*domain.InvalidError); ok { //nolint:errorlint // Value returns nothing else
		return domain.Invalid("values."+e.Field, "%s", e.Message)
	}
	return err
}

// secrets makes sure that each secret that's needed is there. A new one may only go where the
// picked requests go. One that's there already keeps its own list of hosts.
func (c *copier) secrets(ctx context.Context, o Order, wanted map[string]bool, hosts map[string][]string) error {
	for name := range o.Secrets {
		if f, ok := c.file.Content.Field(name); !ok || f.Type != file.FieldSecret {
			return domain.Invalid("secrets", "has %s, which isn't a field for that", file.Quote(name))
		}
	}
	for _, f := range c.file.Content.Fields {
		if f.Type != file.FieldSecret || !wanted[f.Name] {
			continue
		}
		where := "secrets." + f.Name
		answer, given := o.Secrets[f.Name]
		if answer.Value != "" {
			if name := c.throughRunner(o, f.Name); name != "" {
				return domain.Invalid(where, "can't be entered here, because %s is sent from a runner. Store it under Settings > Secrets, allow it there for that runner, and choose it here", name)
			}
			name, err := c.store(ctx, f, answer.Value, hosts[f.Name])
			if err != nil {
				return err
			}
			c.grant.Secrets[f.Name] = name
			continue
		}
		if !given { // an empty answer isn't one. Whoever left it empty was told that nothing is chosen
			answer.Use = c.grant.Secrets[f.Name]
		}
		sec, ok := c.have.secret(answer.Use)
		if answer.Use == "" {
			return domain.Invalid(where, "is required")
		}
		if !ok {
			names, err := c.Vault.Names(ctx)
			if err != nil {
				return err
			}
			if slices.Contains(names, answer.Use) {
				return domain.Invalid(where, "can't be %s, because that secret may not go anywhere yet. Allow it for %s under Settings > Secrets, or enter one here", answer.Use, strings.Join(hosts[f.Name], " and "))
			}
			return domain.Invalid(where, "isn't there any more. Enter it again, or choose another one")
		}
		for _, host := range hosts[f.Name] {
			if !slices.ContainsFunc(sec.Hosts, func(h string) bool { return strings.EqualFold(h, host) }) {
				return domain.Invalid(where, "can't be %s, because that secret may not go to %s. Allow it under Settings > Secrets, or enter one here", sec.Name, host)
			}
		}
		c.grant.Secrets[f.Name] = sec.Name
	}
	return nil
}

// throughRunner is the request that a runner sends with this login, once it's replaced. A new secret
// may go nowhere but to the request's address, and only an admin lets one onto a runner.
func (c *copier) throughRunner(o Order, field string) string {
	for _, it := range content.Items(c.file) {
		old, here := c.have.request(c.rows[it.Key].ItemID)
		if it.Kind == content.Request && here && old.Runner != "" && slices.Contains(it.Fields, field) &&
			slices.ContainsFunc(o.Picks, func(p Pick) bool { return p.Key == it.Key && p.Do != Keep }) {
			return old.Name
		}
	}
	return ""
}

const (
	// longestRunbook is what the API takes when somebody saves one.
	longestRunbook = 100_000
	// shortest is what a request needs to mask a secret in an answer.
	shortest = 8
	// longestName leaves room for a number within what the API takes as the name of a secret.
	longestName = 60
)

func (c *copier) store(ctx context.Context, f file.Field, value string, hosts []string) (string, error) {
	value = strings.TrimSpace(value)
	if utf8.RuneCountInString(value) < shortest {
		return "", domain.Invalid("secrets."+f.Name, "needs at least %d characters, or Firstline couldn't mask it in answers", shortest)
	}
	names, err := c.Vault.Names(ctx)
	if err != nil {
		return "", err
	}
	// Firstline goes by the names of some secrets, such as the responder's own key. None of those can
	// be made from what a file says, and no later one will start with this.
	base := "plugin_" + strings.ReplaceAll(c.plugin.ID, "-", "_") + "_" + strings.ToLower(f.Name)
	base = base[:min(len(base), longestName)]
	name := base
	for n := 2; slices.Contains(names, name) || c.inCatalog(name); n++ {
		name = fmt.Sprintf("%s_%d", base, n)
	}
	if err := c.Vault.Put(ctx, c.by, name, value); err != nil {
		return "", err
	}
	sec := requests.RequestSecret{Name: name, Description: "Entered for the plugin " + c.plugin.ID + ".", Hosts: hosts}
	c.catalog.Secrets, c.requestsChanged = append(c.catalog.Secrets, sec), true
	return name, c.row(ctx, domain.PluginItem{Kind: secretItem, Name: name, ItemID: name}, c.brought())
}

func (c *copier) inCatalog(name string) bool {
	return slices.ContainsFunc(c.catalog.Secrets, func(s requests.RequestSecret) bool { return s.Name == name })
}

// brought is what to remember of something that wasn't there before. Going back takes away what the
// update brought, and not what somebody picks from the same file later.
func (c *copier) brought() string {
	if c.updating {
		return added
	}
	return ""
}

func (c *copier) row(ctx context.Context, row domain.PluginItem, before string) error {
	row.PluginID, row.Previous = c.plugin.ID, before
	c.rows[content.Key{Kind: row.Kind, Name: row.Name}] = row
	return c.Store.PutPluginItem(ctx, row)
}

// take adds, replaces or keeps one item.
func (c *copier) take(ctx context.Context, it content.Item, pick Pick) error {
	row, copied := c.rows[it.Key]
	sum, here := c.have.sum(it.Kind, row.ItemID)
	here = here && copied
	if !here {
		if pick.Do != Add {
			return domain.Conflict("%s isn't here any more. Look at the plugin again.", it.Name)
		}
		if problem := c.have.taken(it.Key); problem != "" {
			return domain.Conflict("%s", problem)
		}
		if err := c.told(it, it.Name, pick); err != nil {
			return err
		}
		row = domain.PluginItem{Kind: it.Kind, Name: it.Name, SourceSHA256: it.Sum}
		item, err := c.write(ctx, it, "", pick)
		if err != nil {
			return err
		}
		row.ItemID, row.SHA256 = item.id, content.Sum(item.is)
		c.did = append(c.did, it.Key)
		if it.Kind == content.CheckRule {
			c.newRules = append(c.newRules, newRule{row, len(c.rules) - 1})
			return nil
		}
		return c.row(ctx, row, c.brought())
	}
	if pick.Do == Add {
		return domain.Conflict("%s is here already. Look at the plugin again.", it.Name)
	}
	if c.have.managed(it.Kind, row.ItemID) {
		return domain.Conflict("The config files have %s, so change it there.", it.Name)
	}
	row.SourceSHA256 = it.Sum
	if pick.Do == Keep {
		return c.row(ctx, row, row.Previous)
	}
	if sum != row.SHA256 && !pick.Overwrite {
		return domain.Conflict("Somebody changed %s. Look at it again before you replace it.", it.Name)
	}
	if err := c.told(it, row.ItemID, pick); err != nil {
		return err
	}
	before, err := c.have.remember(row)
	if err != nil {
		return err
	}
	item, err := c.write(ctx, it, row.ItemID, pick)
	if err != nil {
		return err
	}
	row.SHA256 = content.Sum(item.is)
	c.did = append(c.did, it.Key)
	return c.row(ctx, row, before)
}

// told stops an edit if a monitor would send a request without asking and the page didn't say so.
func (c *copier) told(it content.Item, name string, pick Pick) error {
	if it.Kind == content.Monitor && pick.Do == Replace {
		m, _ := c.have.monitor(name)
		if !m.Enabled {
			return nil
		}
		if !pick.Running {
			return domain.Conflict("The monitor %s is on now. Look at the plugin again.", file.Quote(m.Name))
		}
		// Requests are picked first. A new or replaced one had its own check.
		key := content.Key{Kind: content.Request, Name: it.Request}
		if slices.Contains(c.did, key) {
			return nil
		}
		if sum, here := c.have.sum(key.Kind, c.rows[key].ItemID); !here || sum != pick.RequestSum {
			return domain.Conflict("The request %s changed meanwhile. Look at the plugin again.", it.Request)
		}
	}
	if it.Kind != content.Request {
		return nil
	}
	for _, monitor := range c.have.unasked(name) {
		if !slices.Contains(pick.Monitors, monitor) {
			return domain.Conflict("The monitor %s sends %s by now. Look at the plugin again.", file.Quote(monitor), name)
		}
	}
	return nil
}

type written struct {
	id string
	is any
}

// write saves an item the way it is in the file. What the installer decided about an earlier copy
// stays, except that it has to earn their trust again: a request asks, a runbook is a draft and a
// server is off. It also keeps the name that it has here, because other things go by that.
func (c *copier) write(ctx context.Context, it content.Item, id string, pick Pick) (written, error) {
	switch it.Kind {
	case content.Request:
		i := slices.IndexFunc(c.file.Content.Requests, func(r file.Request) bool { return r.Name == it.Name })
		filled, err := c.fill.Request(c.file.Content.Requests[i])
		if err != nil {
			return written{}, inValues(err)
		}
		r := content.ToRequest(filled)
		if old, ok := c.have.request(id); ok {
			r.Name, r.Runner = old.Name, old.Runner
		}
		return written{r.Name, r}, c.putRequest(r)
	case content.Monitor:
		return c.writeMonitor(ctx, monitorOf(c.file, it.Name), id)
	case content.Runbook:
		i := slices.IndexFunc(c.file.Content.Runbooks, func(r file.Runbook) bool { return r.Slug == it.Name })
		r := content.ToRunbook(c.fill.Runbook(c.file.Content.Runbooks[i]))
		if utf8.RuneCountInString(r.Body) > longestRunbook {
			return written{}, domain.Invalid("picks", "has the runbook %s, which is too long with what you entered", it.Name)
		}
		if old, ok := c.have.runbooks[id]; ok {
			r.ID, r.CreatedAt, r.Slug, r.Components = old.ID, old.CreatedAt, old.Slug, old.Components
		}
		err := c.Store.PutRunbook(ctx, &r)
		return written{r.ID, r}, err
	case content.CheckRule:
		r := ruleOf(c.file, it.Name)
		if old, at := c.have.rule(id); at >= 0 {
			r.ID, r.SourceID, r.ComponentID, r.CreatedAt = old.ID, old.SourceID, old.ComponentID, old.CreatedAt
		}
		if pick.ComponentID != nil {
			r.ComponentID = nil
			if *pick.ComponentID != "" {
				if _, err := c.Store.Component(ctx, *pick.ComponentID); err != nil {
					return written{}, domain.Invalid("picks", "has a component that isn't there")
				}
				r.ComponentID = pick.ComponentID
			}
		}
		return c.putRule(r), nil
	default:
		i := slices.IndexFunc(c.file.Content.ToolServers, func(s file.ToolServer) bool { return s.Slug == it.Name })
		filled, err := c.fill.ToolServer(c.file.Content.ToolServers[i])
		if err != nil {
			return written{}, inValues(err)
		}
		m := content.ToServer(filled, pick.Suggested)
		// What its tools may do was said about the server at the old address. Another path can be another
		// server too, where one host has many.
		if old, ok := c.have.servers[id]; ok {
			m.Slug = old.Slug
			if !pick.Suggested && old.URL == m.URL {
				m.Class, m.ReadTools = old.Class, old.ReadTools
			}
		}
		return c.putServer(ctx, m, id)
	}
}

func (c *copier) putRequest(r requests.Request) error {
	c.requestsChanged = true
	if i := slices.IndexFunc(c.catalog.Requests, func(old requests.Request) bool { return old.Name == r.Name }); i >= 0 {
		c.catalog.Requests[i] = r
	} else {
		c.catalog.Requests = append(c.catalog.Requests, r)
	}
	return nil
}

func (c *copier) putRule(r domain.CheckRule) written {
	c.rulesChanged = true
	if i := slices.IndexFunc(c.rules, func(old domain.CheckRule) bool { return old.ID == r.ID }); r.ID != "" && i >= 0 {
		c.rules[i] = r
	} else {
		c.rules = append(c.rules, r)
	}
	return written{r.ID, r}
}

// putServer leaves a server switched off. Its login goes if the address isn't the one that the
// login was entered for.
func (c *copier) putServer(ctx context.Context, m domain.MCPServer, id string) (written, error) {
	m.ID, m.Enabled = id, false
	var headers *map[string]string
	if old, ok := c.have.servers[id]; ok && old.HeadersEnc != "" && old.URL != m.URL {
		headers = &map[string]string{}
	}
	saved, err := c.Servers.Put(ctx, c.by, m, headers)
	if err != nil {
		return written{}, err
	}
	return written{saved.ID, *saved}, nil
}

func (c *copier) delete(ctx context.Context, row domain.PluginItem) error {
	key := content.Key{Kind: row.Kind, Name: row.Name}
	c.did = append(c.did, key)
	switch row.Kind {
	case content.Request:
		c.requestsChanged = true
		c.catalog.Requests = slices.DeleteFunc(c.catalog.Requests, func(r requests.Request) bool { return r.Name == row.ItemID })
	case content.Monitor:
		return c.deleteMonitor(ctx, row.ItemID)
	case content.Runbook:
		return c.Store.DeleteRunbook(ctx, row.ItemID)
	case content.CheckRule:
		c.rulesChanged = true
		c.rules = slices.DeleteFunc(c.rules, func(r domain.CheckRule) bool { return r.ID == row.ItemID })
	case content.ToolServer:
		return c.Servers.Delete(ctx, c.by, row.ItemID)
	}
	return nil
}

// dropSecrets takes out the secrets among these rows that nothing uses any more.
func (c *copier) dropSecrets(ctx context.Context, rows []domain.PluginItem) error {
	rows = slices.DeleteFunc(rows, func(row domain.PluginItem) bool { return row.Kind != secretItem })
	if len(rows) == 0 {
		return nil
	}
	elsewhere, err := c.usedElsewhere(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		i := slices.IndexFunc(c.catalog.Secrets, func(s requests.RequestSecret) bool { return s.Name == row.ItemID })
		if i < 0 || c.catalog.Managed["secret/"+row.ItemID] || len(c.catalog.Secrets[i].Runners) > 0 || c.catalog.Secrets[i].Store != "" || elsewhere[row.ItemID] {
			continue
		}
		used := slices.ContainsFunc(c.catalog.Requests, func(r requests.Request) bool {
			return slices.ContainsFunc(content.Alone(r).Secrets, func(s requests.RequestSecret) bool { return s.Name == row.ItemID })
		})
		if !used {
			c.catalog.Secrets, c.requestsChanged = slices.Delete(c.catalog.Secrets, i, i+1), true
			c.forget = append(c.forget, row.ItemID)
		}
	}
	return nil
}

// usedElsewhere has the stored secrets that monitors and publish targets go by. Nobody stops an
// admin from giving them one that was entered for a plugin.
func (c *copier) usedElsewhere(ctx context.Context) (map[string]bool, error) {
	used := map[string]bool{}
	monitors, err := c.Store.Monitors(ctx)
	if err != nil {
		return nil, err
	}
	for _, m := range monitors {
		for _, name := range m.Config.Secrets() {
			used[name] = true
		}
	}
	settings, err := c.Vault.Settings(ctx)
	for _, t := range settings.Publish.Targets {
		used[t.SecretName] = true
	}
	return used, err
}

// back undoes the last update. It returns what stays as it is.
func (c *copier) back(ctx context.Context) ([]Kept, error) {
	kept := []Kept{}
	var brought []domain.PluginItem // secrets
	for _, key := range inOrder(c.rows) {
		row := c.rows[key]
		if row.Previous == "" {
			continue
		}
		if row.Kind == secretItem {
			brought = append(brought, row)
			continue
		}
		v, err := decode(row.Previous)
		if err != nil {
			return nil, err
		}
		row.Previous = ""
		if _, here := c.have.copy(row.Kind, row.ItemID); here && (v.Added || v.replaced()) {
			c.have.settle(v)
			why := c.have.kept(row)
			if why == "" && v.Added && c.have.setUp(row.Kind, row.ItemID) {
				why = whySetUp
			}
			if why == "" && v.Added {
				why = c.have.sentBy(row.Kind, row.ItemID)
			}
			if why == "" {
				why = c.unfit(v)
			}
			if why != "" {
				kept = append(kept, c.stays(row, why))
				if err := c.Store.PutPluginItem(ctx, row); err != nil {
					return nil, err
				}
				continue
			}
			if v.Added {
				err = c.delete(ctx, row)
			} else {
				err = c.restore(ctx, v)
				c.did = append(c.did, key)
			}
			if err != nil {
				return nil, err
			}
		}
		if v.Added {
			err = c.Store.ForgetPluginItem(ctx, row.Kind, row.ItemID)
		} else {
			row.SHA256, row.SourceSHA256 = v.SHA256, v.Source
			err = c.Store.PutPluginItem(ctx, row)
		}
		if err != nil {
			return nil, err
		}
	}
	if err := c.dropSecrets(ctx, slices.Clone(brought)); err != nil {
		return nil, err
	}
	for _, row := range brought {
		if c.inCatalog(row.ItemID) {
			row.Previous = ""
			if err := c.Store.PutPluginItem(ctx, row); err != nil {
				return nil, err
			}
		}
	}
	return kept, nil
}

// unfit says why a monitor or request from before the update can't be saved again, or nothing. The secret that
// it needs may be gone since, or not allowed there any more. A monitor may have started to use the
// new one, and can't use the old one.
func (c *copier) unfit(v previous) string {
	if v.Monitor != nil {
		return c.have.cannotRestore(*v.Monitor, c.rows)
	}
	if v.Request == nil {
		return ""
	}
	if _, err := (requests.Settings{Catalog: c.catalog}).Spec(*v.Request); err != nil {
		return "the one from before can't be sent: " + err.Error()
	}
	for _, sec := range content.Alone(*v.Request).Secrets {
		if _, there := c.have.secret(sec.Name); !there {
			return "the one from before can't be sent: " + sec.Name + " has no value any more"
		}
	}
	if used, why := c.have.lost(v.Request.Name, *v.Request); why != "" {
		return used + ", and can't use the one from before"
	}
	return ""
}

// inOrder puts the monitors first, because the requests they send can only go or change after them. One that
// an update added goes before the others get their names back.
func inOrder(rows map[content.Key]domain.PluginItem) []content.Key {
	rank := func(key content.Key) int {
		switch {
		case key.Kind != content.Monitor:
			return 2
		case rows[key].Previous != added:
			return 1
		}
		return 0
	}
	return slices.SortedFunc(maps.Keys(rows), func(a, b content.Key) int { return cmp.Or(rank(a)-rank(b), content.Compare(a, b)) })
}

func (c *copier) restore(ctx context.Context, v previous) error {
	switch {
	case v.Request != nil:
		return c.putRequest(*v.Request)
	case v.Monitor != nil:
		_, err := c.putMonitor(ctx, *v.Monitor)
		return err
	case v.Runbook != nil:
		return c.Store.PutRunbook(ctx, v.Runbook)
	case v.Rule != nil:
		c.putRule(*v.Rule)
		return nil
	default:
		_, err := c.putServer(ctx, *v.Server, v.Server.ID)
		return err
	}
}

// finish saves the lists.
func (c *copier) finish(ctx context.Context) error {
	if c.requestsChanged {
		// An update can also make a request into one that an app report can't use.
		if _, err := c.Requests.SaveChecked(ctx, c.by, c.have.requests, c.catalog); err != nil {
			return err
		}
	}
	for _, name := range c.forget {
		if err := c.Vault.Delete(ctx, c.by, name); err != nil {
			return err
		}
	}
	if !c.rulesChanged {
		return nil
	}
	if err := c.Store.ReplaceConsoleCheckRules(ctx, c.rules); err != nil {
		return err
	}
	for _, r := range c.newRules {
		r.row.ItemID = c.rules[r.at].ID
		if err := c.row(ctx, r.row, c.brought()); err != nil {
			return err
		}
	}
	return c.ApplyRules(ctx)
}
