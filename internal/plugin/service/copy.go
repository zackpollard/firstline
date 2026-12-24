package service

import (
	"context"
	"fmt"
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

func (c *copier) forgetPrevious(ctx context.Context) error {
	for key, row := range c.rows {
		if row.Previous == "" {
			continue
		}
		row.Previous = ""
		c.rows[key] = row
		if err := c.Store.PutPluginItem(ctx, row); err != nil {
			return err
		}
	}
	return nil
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
			return err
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
			return at("values", err)
		}
		c.grant.Values[f.Name] = value
	}
	c.fill = file.Filling{Values: c.grant.Values, Secrets: c.grant.Secrets}
	return nil
}

// at says that a field's problem is in one of the maps.
func at(where string, err error) error {
	if e, ok := err.(*domain.InvalidError); ok { //nolint:errorlint // Value returns nothing else
		return domain.Invalid(where+"."+e.Field, "%s", e.Message)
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
		answer := o.Secrets[f.Name]
		if answer.Value != "" {
			name, err := c.store(ctx, f, answer.Value, hosts[f.Name])
			if err != nil {
				return err
			}
			c.grant.Secrets[f.Name] = name
			continue
		}
		if answer.Use == "" {
			answer.Use = c.grant.Secrets[f.Name]
		}
		sec, ok := c.have.secret(answer.Use)
		if answer.Use == "" {
			return domain.Invalid(where, "is required")
		}
		if !ok {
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

// shortest is what a request needs to mask a secret in an answer.
const shortest = 8

func (c *copier) store(ctx context.Context, f file.Field, value string, hosts []string) (string, error) {
	value = strings.TrimSpace(value)
	if utf8.RuneCountInString(value) < shortest {
		return "", domain.Invalid("secrets."+f.Name, "needs at least %d characters, or Firstline couldn't mask it in answers", shortest)
	}
	names, err := c.Vault.Names(ctx)
	if err != nil {
		return "", err
	}
	base := strings.ReplaceAll(c.plugin.ID, "-", "_") + "_" + strings.ToLower(f.Name)
	name := base
	for n := 2; slices.Contains(names, name) || c.inCatalog(name); n++ {
		name = fmt.Sprintf("%s_%d", base, n)
	}
	if err := c.Vault.Put(ctx, c.by, name, value); err != nil {
		return "", err
	}
	sec := requests.RequestSecret{Name: name, Description: "Entered for the plugin " + c.plugin.ID + ".", Hosts: hosts}
	c.catalog.Secrets, c.requestsChanged = append(c.catalog.Secrets, sec), true
	return name, c.row(ctx, domain.PluginItem{Kind: secretItem, Name: name, ItemID: name}, c.added())
}

func (c *copier) inCatalog(name string) bool {
	return slices.ContainsFunc(c.catalog.Secrets, func(s requests.RequestSecret) bool { return s.Name == name })
}

// added is what to remember of something that wasn't there before.
func (c *copier) added() string {
	if c.plugin.BeforeFile == "" {
		return ""
	}
	return `{"added":true}`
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
		return c.row(ctx, row, c.added())
	}
	if pick.Do == Add {
		return domain.Conflict("%s is here already. Look at the plugin again.", it.Name)
	}
	if c.have.managed(it.Kind, row.ItemID) {
		return domain.Conflict("The config files have %s, so change it there.", it.Name)
	}
	before := row.Previous
	if before == "" && c.plugin.BeforeFile != "" {
		before = c.have.remember(row, pick.Do == Replace)
	}
	row.SourceSHA256 = it.Sum
	if pick.Do == Keep {
		return c.row(ctx, row, before)
	}
	if sum != row.SHA256 && !pick.Overwrite {
		return domain.Conflict("Somebody changed %s. Look at it again before you replace it.", it.Name)
	}
	item, err := c.write(ctx, it, row.ItemID, pick)
	if err != nil {
		return err
	}
	row.SHA256 = content.Sum(item.is)
	c.did = append(c.did, it.Key)
	return c.row(ctx, row, before)
}

type written struct {
	id string
	is any
}

// write saves an item the way it is in the file. What the installer decided about an earlier copy
// stays, except that it has to earn their trust again: a request asks, a runbook is a draft and a
// server is off.
func (c *copier) write(ctx context.Context, it content.Item, id string, pick Pick) (written, error) {
	switch it.Kind {
	case content.Request:
		i := slices.IndexFunc(c.file.Content.Requests, func(r file.Request) bool { return r.Name == it.Name })
		filled, err := c.fill.Request(c.file.Content.Requests[i])
		if err != nil {
			return written{}, at("values", err)
		}
		r := content.ToRequest(filled)
		old, _ := c.have.request(id)
		r.Runner = old.Runner
		return written{r.Name, r}, c.putRequest(r)
	case content.Runbook:
		i := slices.IndexFunc(c.file.Content.Runbooks, func(r file.Runbook) bool { return r.Slug == it.Name })
		r := content.ToRunbook(c.fill.Runbook(c.file.Content.Runbooks[i]))
		if old, ok := c.have.runbooks[id]; ok {
			r.ID, r.CreatedAt, r.Components = old.ID, old.CreatedAt, old.Components
		}
		err := c.Store.PutRunbook(ctx, &r)
		return written{r.ID, r}, err
	case content.CheckRule:
		r := ruleOf(c.file, it.Name)
		if old, ok := c.have.rule(id); ok {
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
			return written{}, at("values", err)
		}
		m := content.ToServer(filled, pick.Suggested)
		if old, ok := c.have.servers[id]; ok && !pick.Suggested {
			m.Class, m.ReadTools = old.Class, old.ReadTools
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
	if old, ok := c.have.servers[id]; ok && old.HeadersEnc != "" && !sameOrigin(old.URL, m.URL) {
		headers = &map[string]string{}
	}
	saved, err := c.Servers.Put(ctx, c.by, m, headers)
	if err != nil {
		return written{}, err
	}
	return written{saved.ID, *saved}, nil
}

func sameOrigin(a, b string) bool {
	x, errX := url.Parse(a)
	y, errY := url.Parse(b)
	return errX == nil && errY == nil && x.Scheme == y.Scheme && strings.EqualFold(x.Host, y.Host)
}

func (c *copier) delete(ctx context.Context, row domain.PluginItem) error {
	key := content.Key{Kind: row.Kind, Name: row.Name}
	c.did = append(c.did, key)
	switch row.Kind {
	case content.Request:
		c.requestsChanged = true
		c.catalog.Requests = slices.DeleteFunc(c.catalog.Requests, func(r requests.Request) bool { return r.Name == row.ItemID })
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

// dropSecrets takes out the secrets among these rows that no request and no runner uses any more.
func (c *copier) dropSecrets(rows []domain.PluginItem) {
	for _, row := range rows {
		if row.Kind != secretItem {
			continue
		}
		i := slices.IndexFunc(c.catalog.Secrets, func(s requests.RequestSecret) bool { return s.Name == row.ItemID })
		if i < 0 || c.catalog.Managed["secret/"+row.ItemID] || len(c.catalog.Secrets[i].Runners) > 0 || c.catalog.Secrets[i].Store != "" {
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
}

// back undoes the last update. It returns what somebody changed since then, which stays.
func (c *copier) back(ctx context.Context) ([]content.Key, error) {
	kept := []content.Key{}
	var gone []domain.PluginItem
	for _, key := range c.order() {
		row := c.rows[key]
		if row.Previous == "" {
			continue
		}
		v, err := decode(row.Previous)
		if err != nil {
			return nil, err
		}
		if row.Kind == secretItem {
			gone = append(gone, row)
			continue
		}
		sum, here := c.have.sum(row.Kind, row.ItemID)
		restore := v.Added || v.Request != nil || v.Runbook != nil || v.Rule != nil || v.Server != nil
		if here && restore && (sum != row.SHA256 || c.have.managed(row.Kind, row.ItemID)) {
			kept = append(kept, key)
			row.Previous = ""
			if err := c.Store.PutPluginItem(ctx, row); err != nil {
				return nil, err
			}
			continue
		}
		if v.Added {
			if here {
				if err := c.delete(ctx, row); err != nil {
					return nil, err
				}
			}
			if err := c.Store.ForgetPluginItem(ctx, row.Kind, row.ItemID); err != nil {
				return nil, err
			}
			continue
		}
		if here && restore {
			if err := c.restore(ctx, v); err != nil {
				return nil, err
			}
			c.did = append(c.did, key)
		}
		row.SHA256, row.SourceSHA256, row.Previous = v.SHA256, v.Source, ""
		if err := c.Store.PutPluginItem(ctx, row); err != nil {
			return nil, err
		}
	}
	c.dropSecrets(gone)
	for _, row := range gone {
		if c.inCatalog(row.ItemID) {
			row.Previous = ""
			if err := c.Store.PutPluginItem(ctx, row); err != nil {
				return nil, err
			}
		}
	}
	return kept, nil
}

func (c *copier) order() []content.Key {
	var keys []content.Key
	for key := range c.rows {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, content.Compare)
	return keys
}

func (c *copier) restore(ctx context.Context, v previous) error {
	switch {
	case v.Request != nil:
		return c.putRequest(*v.Request)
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
		if _, err := c.Requests.Save(ctx, c.by, c.have.requests, c.catalog); err != nil {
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
		if err := c.row(ctx, r.row, c.added()); err != nil {
			return err
		}
	}
	return c.ApplyRules(ctx)
}
