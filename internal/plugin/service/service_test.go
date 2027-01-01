package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/zackpollard/firstline/internal/bus"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/mcp"
	"github.com/zackpollard/firstline/internal/plugin/content"
	"github.com/zackpollard/firstline/internal/plugin/file"
	"github.com/zackpollard/firstline/internal/plugin/run"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/vault"
)

func TestMain(m *testing.M) {
	// A host starts this binary again, as Firstline does with itself.
	if len(os.Args) > 1 && os.Args[1] == run.Command {
		os.Exit(run.Child(os.Args[2:]))
	}
	os.Exit(m.Run())
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

const login = "a-very-private-token"

// env is one replica.
type env struct {
	*Service
	t       *testing.T
	applied int
}

var ada = domain.UserActor("usr_ada")

func replica(t *testing.T, db *store.Store, clk clock.Clock) *env {
	t.Helper()
	box, err := secretbox.New(strings.Repeat("k", 32))
	must(t, err)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	pub, secrets := bus.New(db, log), vault.New(db, box, nil)
	e := &env{t: t}
	e.Service = &Service{
		Store: db, Box: box, Vault: secrets, Publisher: pub, Clock: clk,
		Requests:   requests.Service{DB: db, Box: box, Secrets: secrets, Clock: clk, Log: log},
		Servers:    mcp.NewClient(mcp.ClientDeps{Store: db, Publisher: pub, Box: box, Clock: clk, Log: log}).Admin(),
		ApplyRules: func(context.Context) error { e.applied++; return nil },
	}
	return e
}

func each(t *testing.T, fn func(t *testing.T, e *env)) {
	t.Helper()
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		must(t, db.EnsureBuiltinSource(t.Context()))
		fn(t, replica(t, db, clk))
	})
}

func acme(t testing.TB) string {
	t.Helper()
	raw, err := os.ReadFile("../file/testdata/1/whole.json")
	must(t, err)
	return string(raw)
}

// second is a later version: another request, a changed one, a changed runbook, a server that moved,
// and a check rule that's gone.
func second(t testing.TB) string {
	t.Helper()
	var f file.File
	must(t, json.Unmarshal([]byte(acme(t)), &f))
	f.Version = "1.1.0"
	f.Content.Requests[0].Description = "Lists all lockers"
	f.Content.Requests = append(f.Content.Requests, file.Request{Name: "count", Description: "Counts the lockers", Method: "GET", URL: "https://api.example.com/count", Class: domain.ClassRead})
	f.Content.Runbooks[0].Body = "Turn it off and on again.\n"
	f.Content.ToolServers[0].URL = "https://mcp.example.com/"
	f.Content.CheckRules = nil
	f.Content.Runbooks[0].Checks = nil
	raw, err := json.MarshalIndent(f, "", "  ")
	must(t, err)
	return string(raw)
}

func (e *env) look(raw string) *Looked {
	e.t.Helper()
	v, err := e.Look(e.t.Context(), []byte(raw), "upload")
	must(e.t, err)
	return v
}

// order agrees to a file as it's shown.
func (e *env) order(raw string, picks ...Pick) Order {
	e.t.Helper()
	v := e.look(raw)
	return Order{
		File: raw, SHA256: v.SHA256, Agreement: v.Agreement, Origin: "acme-" + v.Version + ".json", Picks: picks,
		Values:  map[string]string{"url": "https://lockers.example.com/", "room": "north"},
		Secrets: map[string]SecretAnswer{"token": {Value: login}},
	}
}

func pick(do, kind, name string) Pick { return Pick{Key: content.Key{Kind: kind, Name: name}, Do: do} }

func everything() []Pick {
	return []Pick{
		pick(Add, content.Request, "lockers"), pick(Add, content.Request, "open"), pick(Add, content.Runbook, "locker-stuck"),
		pick(Add, content.CheckRule, "lockers"), pick(Add, content.ToolServer, "acme"),
	}
}

func (e *env) install(raw string, picks ...Pick) *Detail {
	e.t.Helper()
	d, err := e.Install(e.t.Context(), ada, e.order(raw, picks...))
	must(e.t, err)
	return d
}

func (e *env) item(d *Looked, kind, name string) Item {
	e.t.Helper()
	i := slices.IndexFunc(d.Items, func(it Item) bool { return it.Kind == kind && it.Name == name })
	if i < 0 {
		e.t.Fatalf("no %s %s in %+v", kind, name, d.Items)
	}
	return d.Items[i]
}

func (e *env) catalog() requests.Settings {
	e.t.Helper()
	v, err := e.Requests.Load(e.t.Context())
	must(e.t, err)
	return v
}

func (e *env) request(name string) requests.Request {
	e.t.Helper()
	v := e.catalog()
	i := slices.IndexFunc(v.Requests, func(r requests.Request) bool { return r.Name == name })
	if i < 0 {
		return requests.Request{}
	}
	return v.Requests[i]
}

func (e *env) edit(change func(*requests.Catalog)) {
	e.t.Helper()
	v := e.catalog()
	next := v.Catalog
	next.Requests, next.Secrets = slices.Clone(next.Requests), slices.Clone(next.Secrets)
	change(&next)
	_, err := e.Requests.Save(e.t.Context(), ada, v, next)
	must(e.t, err)
}

func (e *env) runbook(slug string) domain.Runbook {
	e.t.Helper()
	r, err := e.Store.RunbookBySlug(e.t.Context(), slug)
	must(e.t, err)
	return r
}

func (e *env) server() domain.MCPServer {
	e.t.Helper()
	list, err := e.Store.MCPServers(e.t.Context())
	must(e.t, err)
	if len(list) != 1 {
		e.t.Fatal(list)
	}
	return list[0]
}

func (e *env) rules() []domain.CheckRule {
	e.t.Helper()
	list, err := e.Store.CheckRules(e.t.Context())
	must(e.t, err)
	return list
}

func (e *env) audited(action string) (string, bool) {
	e.t.Helper()
	list, err := e.Store.Audit(e.t.Context(), 0, 100)
	must(e.t, err)
	for _, a := range list {
		if a.Action == action {
			return a.Actor.ID + " " + string(a.Data), true
		}
	}
	return "", false
}

func says(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("got %v, want %q", err, want)
	}
}

func TestLookingChangesNothing(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		for _, name := range []string{"Acme north", "Acme south", "Mail"} {
			must(t, e.Store.CreateCheck(t.Context(), &domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: name, Name: name, Configured: name == "Acme south"}))
		}
		v := e.look(acme(t))
		if v.Installed != "" || len(v.Items) != 5 || v.Items[0].State != StateNew || v.SHA256 != file.Digest([]byte(acme(t))) {
			t.Fatalf("%+v", v)
		}
		if rule := e.item(v, content.CheckRule, "lockers"); !slices.Equal(rule.Checks, []string{"Acme north"}) || rule.Others != 1 {
			t.Fatalf("%+v", rule)
		}
		if list, err := e.List(t.Context()); err != nil || len(list) != 0 {
			t.Fatal(list, err)
		}
		_, err := e.Look(t.Context(), []byte(`{"format":1}`), "")
		says(t, err, "id: use 2 to 32")
	})
}

// What a plugin brings starts weaker than what somebody would type in by hand.
func TestInstall(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		d := e.install(acme(t), everything()...)
		if !d.Enabled || d.Problem != "" || d.Origin != "acme-1.0.0.json" || d.AgreedBy != ada || d.Before != "" {
			t.Fatalf("%+v", d)
		}
		for _, it := range d.Items {
			if it.State != StateSame || it.ItemID == "" || it.Changed {
				t.Fatalf("%+v", it)
			}
		}
		for _, l := range d.Lines {
			if l.New {
				t.Fatal("somebody just agreed to", l)
			}
		}
		r := e.request("open")
		if r.Ask != "always" || r.URL != "https://lockers.example.com/rooms/north/open?by=north" || r.Headers["Authorization"] != "Bearer {{secret.plugin_acme_token}}" || r.Body != `{"room":"north"}` {
			t.Fatalf("%+v", r)
		}
		sec := e.catalog().Secrets
		if len(sec) != 1 || sec[0].Name != "plugin_acme_token" || !slices.Equal(sec[0].Hosts, []string{"lockers.example.com"}) || len(sec[0].Runners) != 0 {
			t.Fatalf("%+v", sec)
		}
		if value, err := e.Vault.Secret(t.Context(), "plugin_acme_token"); err != nil || value != login {
			t.Fatal(value, err)
		}
		if b := e.runbook("locker-stuck"); !b.Draft || b.Plugin != "acme" || !strings.Contains(b.Body, "https://lockers.example.com/lockers first") {
			t.Fatalf("%+v", b)
		}
		if m := e.server(); m.Enabled || m.HeadersEnc != "" || m.Class != domain.ClassDangerous || len(m.ReadTools) != 0 {
			t.Fatalf("%+v", m)
		}
		if rules := e.rules(); len(rules) != 1 || rules[0].Muted || rules[0].Plugin != "acme" || e.applied != 1 {
			t.Fatalf("%+v", rules)
		}
		if about, ok := e.audited("plugin.install"); !ok || !strings.HasPrefix(about, "usr_ada ") || !strings.Contains(about, d.SHA256) || !strings.Contains(about, "runbook locker-stuck") {
			t.Fatal(about, ok)
		}
		list, err := e.List(t.Context())
		must(t, err)
		if len(list) != 1 || list[0].Name != "Acme lockers" || list[0].Items != 5 {
			t.Fatalf("%+v", list)
		}
		// Nothing that's returned, stored in clear or logged has the login.
		raw, _ := json.Marshal(d)
		p, err := e.Store.Plugin(t.Context(), "acme")
		must(t, err)
		if strings.Contains(string(raw)+p.File+p.GrantEnc+p.Origin, login) {
			t.Fatal("the login got out")
		}
		if _, err := e.Install(t.Context(), ada, e.order(acme(t))); !errors.Is(err, domain.ErrConflict) {
			t.Fatal(err)
		}
	})
}

func TestSuggestionsAreOnlyTakenOnRequest(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		p := pick(Add, content.ToolServer, "acme")
		p.Suggested = true
		e.install(acme(t), p)
		if m := e.server(); m.Enabled || m.Class != domain.ClassWrite || !slices.Equal(m.ReadTools, []string{"list_*"}) {
			t.Fatalf("%+v", m)
		}
	})
}

// A login and what tools may do are for one server. They stay with it, however the plugin words the
// rest. Behind another path there can be another server.
func TestAServerThatStaysKeepsWhatItMayDo(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.install(acme(t), pick(Add, content.ToolServer, "acme"))
		m := e.server()
		m.Enabled, m.Class, m.ReadTools = true, domain.ClassOperate, []string{"list_*"}
		_, err := e.Servers.Put(t.Context(), ada, m, &map[string]string{"Authorization": login})
		must(t, err)
		var f file.File
		must(t, json.Unmarshal([]byte(acme(t)), &f))
		f.Version, f.Content.ToolServers[0].Name = "1.1.0", "Acme's tools"
		raw, err := json.Marshal(f)
		must(t, err)
		e.update(string(raw), pick(Replace, content.ToolServer, "acme"))
		if m := e.server(); m.Enabled || m.HeadersEnc == "" || m.Class != domain.ClassOperate || !slices.Equal(m.ReadTools, []string{"list_*"}) || m.Name != "Acme's tools" {
			t.Fatalf("%+v", m)
		}
		f.Version, f.Content.ToolServers[0].URL = "1.2.0", f.Content.ToolServers[0].URL+"/v2"
		raw, err = json.Marshal(f)
		must(t, err)
		e.update(string(raw), pick(Replace, content.ToolServer, "acme"))
		if m := e.server(); m.Enabled || m.HeadersEnc != "" || m.Class != domain.ClassDangerous || len(m.ReadTools) != 0 || !strings.HasSuffix(m.URL, "/v2") {
			t.Fatalf("%+v", m)
		}
	})
}

// Somebody could show one file and send another, or change what the lines say.
func TestOnlyWhatWasShown(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		o := e.order(acme(t))
		for name, change := range map[string]func(*Order){
			"another file":         func(o *Order) { o.File = second(t) },
			"another digest":       func(o *Order) { o.SHA256 = file.Digest([]byte("x")) },
			"no digest":            func(o *Order) { o.SHA256 = "" },
			"lines nobody saw":     func(o *Order) { o.Agreement = content.Digest(nil) },
			"a space more":         func(o *Order) { o.File += " " },
			"no agreement":         func(o *Order) { o.Agreement = "" },
			"an item it lacks":     func(o *Order) { o.Picks = []Pick{pick(Add, content.Request, "other")} },
			"an item twice":        func(o *Order) { o.Picks = []Pick{everything()[2], everything()[2]} },
			"no address":           func(o *Order) { o.Picks, o.Values = everything(), nil },
			"no login":             func(o *Order) { o.Picks, o.Secrets = everything(), nil },
			"a short login":        func(o *Order) { o.Picks, o.Secrets = everything(), map[string]SecretAnswer{"token": {Value: "short"}} },
			"a secret as a value":  func(o *Order) { o.Values = map[string]string{"token": "x"} },
			"a value as a secret":  func(o *Order) { o.Secrets = map[string]SecretAnswer{"room": {Value: login}} },
			"an unknown component": func(o *Order) { id := "cmp_x"; p := everything()[3]; p.ComponentID = &id; o.Picks = []Pick{p} },
			"replacing nothing":    func(o *Order) { o.Picks = []Pick{pick(Replace, content.Runbook, "locker-stuck")} },
		} {
			bad := o
			change(&bad)
			if _, err := e.Install(t.Context(), ada, bad); err == nil {
				t.Fatalf("%s was installed", name)
			} else if strings.Contains(err.Error(), login) {
				t.Fatal("the login is in", err)
			}
		}
		if p, _ := e.Store.Plugins(t.Context()); len(p) != 0 || len(e.catalog().Requests) != 0 || len(e.rules()) != 0 {
			t.Fatal("a refused file left something behind")
		}
		if names, _ := e.Vault.Names(t.Context()); len(names) != 0 {
			t.Fatal(names)
		}
	})
}

// A name that's taken is refused, whoever has it.
func TestTakenNames(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		must(t, e.Store.PutRunbook(t.Context(), &domain.Runbook{Slug: "locker-stuck", Title: "Mine"}))
		e.edit(func(c *requests.Catalog) {
			c.Requests = append(c.Requests, requests.Request{Name: "lockers", Description: "Mine", Method: "GET", URL: "https://example.com/", Class: domain.ClassRead})
		})
		v := e.look(acme(t))
		for kind, name := range map[string]string{content.Runbook: "locker-stuck", content.Request: "lockers"} {
			if it := e.item(v, kind, name); !strings.Contains(it.Problem, "You already have a") {
				t.Fatalf("%+v", it)
			}
			_, err := e.Install(t.Context(), ada, e.order(acme(t), pick(Add, kind, name)))
			says(t, err, "Rename it first, or leave this one out")
		}
		if e.runbook("locker-stuck").Title != "Mine" || e.request("lockers").Description != "Mine" {
			t.Fatal("somebody's own was replaced")
		}
	})
}

// A stored secret only goes where it was allowed to go, whatever a plugin says.
func TestAStoredSecretKeepsItsHosts(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		must(t, e.Vault.Put(t.Context(), ada, "mail", login))
		must(t, e.Vault.Put(t.Context(), ada, "lockers", login))
		e.edit(func(c *requests.Catalog) {
			c.Secrets = append(c.Secrets, requests.RequestSecret{Name: "mail", Hosts: []string{"mail.example.com"}}, requests.RequestSecret{Name: "lockers", Hosts: []string{"lockers.example.com"}})
		})
		o := e.order(acme(t), everything()[:1]...)
		o.Secrets = map[string]SecretAnswer{"token": {Use: "mail"}}
		_, err := e.Install(t.Context(), ada, o)
		says(t, err, "that secret may not go to lockers.example.com")
		o.Secrets = map[string]SecretAnswer{"token": {Use: "nothing"}}
		_, err = e.Install(t.Context(), ada, o)
		says(t, err, "isn't there any more")
		o.Secrets = map[string]SecretAnswer{"token": {Use: "lockers"}}
		_, err = e.Install(t.Context(), ada, o)
		must(t, err)
		if e.request("lockers").Headers["Authorization"] != "Bearer {{secret.lockers}}" || !slices.Equal(e.catalog().Secrets[0].Hosts, []string{"mail.example.com"}) {
			t.Fatal(e.catalog())
		}
		// Removing the plugin leaves a secret that it didn't bring.
		_, err = e.Remove(t.Context(), ada, "acme", e.digest(), []content.Key{{Kind: content.Request, Name: "lockers"}})
		must(t, err)
		if len(e.catalog().Secrets) != 2 {
			t.Fatal(e.catalog().Secrets)
		}
	})
}

func (e *env) update(raw string, picks ...Pick) *Detail {
	e.t.Helper()
	have, err := e.Get(e.t.Context(), "acme")
	must(e.t, err)
	o := e.order(raw, picks...)
	o.Secrets, o.Values = nil, nil
	d, err := e.Update(e.t.Context(), ada, "acme", have.SHA256, o)
	must(e.t, err)
	return d
}

// back goes back from what the page shows now.
func (e *env) back() (*Changed, error) {
	e.t.Helper()
	d, err := e.Get(e.t.Context(), "acme")
	must(e.t, err)
	return e.Back(e.t.Context(), ada, "acme", d.SHA256, d.BeforeSHA256)
}

// Remove removes what the page shows now.
func (e *env) Remove(ctx context.Context, by domain.Actor, id, installed string, remove []content.Key) (*Changed, error) {
	p, err := e.Store.Plugin(ctx, id)
	if err != nil {
		return nil, err
	}
	return e.Service.Remove(ctx, by, id, installed, p.UpdatedAt, remove)
}

// digest is of the file that's installed.
func (e *env) digest() string {
	e.t.Helper()
	p, err := e.Store.Plugin(e.t.Context(), "acme")
	must(e.t, err)
	return p.SHA256
}

// kept is what stayed, each with the reason.
func (e *env) kept(c *Changed) string {
	var all []string
	for _, k := range c.Kept {
		all = append(all, k.Kind+" "+k.Name+": "+k.Why)
	}
	return strings.Join(all, "\n")
}

func TestUpdateAndBack(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		first := e.install(acme(t), everything()...)
		// The installer makes things theirs: one request may run without asking, somebody stands behind
		// the runbook, and the server is on and has a login.
		e.edit(func(c *requests.Catalog) { c.Requests[0].Ask = "policy" })
		book := e.runbook("locker-stuck")
		book.Draft, book.Components = false, []string{"lockers"}
		must(t, e.Store.PutRunbook(t.Context(), &book))
		m := e.server()
		m.Enabled, m.Class = true, domain.ClassOperate
		_, err := e.Servers.Put(t.Context(), ada, m, &map[string]string{"Authorization": login})
		must(t, err)
		before := []any{e.request("lockers"), e.runbook("locker-stuck").Body}

		v := e.look(second(t))
		if v.Installed != "1.0.0" || v.InstalledSHA256 != first.SHA256 {
			t.Fatalf("%+v", v)
		}
		for name, state := range map[string]string{"lockers": StateNewer, "open": StateSame, "count": StateNew} {
			if it := e.item(v, content.Request, name); it.State != state || it.Changed {
				t.Fatalf("%s: %+v", name, it)
			}
		}
		if it := e.item(v, content.Runbook, "locker-stuck"); it.State != StateNewer || !strings.Contains(it.Before, "open it by hand") {
			t.Fatalf("%+v", it)
		}
		// The responder goes by a request's description, so a change of that alone has to be seen.
		if it := e.item(v, content.Request, "lockers"); !strings.HasPrefix(it.Before, "Lists the lockers\n") || it.Title != "Lists all lockers" {
			t.Fatalf("%+v", it)
		}
		if len(v.Left) != 1 || v.Left[0].Kind != content.CheckRule || v.Left[0].Title != "Checks named Acme*" {
			t.Fatal(v.Left)
		}
		var news []string
		for _, l := range v.Lines {
			if l.New {
				news = append(news, l.About)
			}
		}
		if !slices.Equal(news, []string{"It offers", "It connects to", "Requests"}) {
			t.Fatal(news)
		}

		d := e.update(second(t), pick(Replace, content.Request, "lockers"), pick(Add, content.Request, "count"), pick(Replace, content.Runbook, "locker-stuck"), pick(Replace, content.ToolServer, "acme"))
		if d.Version != "1.1.0" || d.Before != "1.0.0" || d.Origin != "acme-1.1.0.json" {
			t.Fatalf("%+v", d)
		}
		// What the plugin brought anew has to earn trust again. What's the installer's stays.
		if r := e.request("lockers"); r.Ask != "always" || r.Description != "Lists all lockers" || r.Headers["Authorization"] != "Bearer {{secret.plugin_acme_token}}" {
			t.Fatalf("%+v", r)
		}
		if b := e.runbook("locker-stuck"); !b.Draft || !slices.Equal(b.Components, []string{"lockers"}) || b.Body != "Turn it off and on again.\n" {
			t.Fatalf("%+v", b)
		}
		if m := e.server(); m.Enabled || m.HeadersEnc != "" || m.Class != domain.ClassDangerous || m.URL != "https://mcp.example.com/" {
			t.Fatalf("another server got the login, or what the old one's tools may do: %+v", m)
		}
		if len(e.rules()) != 1 {
			t.Fatal("an item that's not in the file any more was taken away")
		}

		out, err := e.back()
		must(t, err)
		if len(out.Kept) != 0 {
			t.Fatal(out)
		}
		d, err = e.Get(t.Context(), "acme")
		must(t, err)
		if d.Version != "1.0.0" || d.SHA256 != first.SHA256 || d.Origin != first.Origin || d.Before != "" || d.Problem != "" {
			t.Fatalf("%+v", d)
		}
		if after := []any{e.request("lockers"), e.runbook("locker-stuck").Body}; !reflect.DeepEqual(before, after) {
			t.Fatalf("%+v\n%+v", before, after)
		}
		if e.request("count").Name != "" || e.server().URL != "https://lockers.example.com/mcp" || e.server().Enabled {
			t.Fatal("the update is still there")
		}
		if e.item(&d.Looked, content.Request, "lockers").State != StateSame {
			t.Fatal(d.Items)
		}
		_, err = e.back()
		says(t, err, "no earlier version")
	})
}

func TestKeepYours(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		first := e.install(acme(t), everything()[:3]...)
		e.edit(func(c *requests.Catalog) { c.Requests[0].Description = "In my words" })
		if it := e.item(e.look(second(t)), content.Request, "lockers"); !it.Changed || it.State != StateNewer {
			t.Fatalf("%+v", it)
		}
		// Somebody may have changed it after the page was opened, so replacing it takes a word.
		o := e.order(second(t), pick(Replace, content.Request, "lockers"))
		_, err := e.Update(t.Context(), ada, "acme", first.SHA256, o)
		says(t, err, "Somebody changed lockers")
		_, err = e.Update(t.Context(), ada, "acme", file.Digest(nil), o)
		says(t, err, "meanwhile. Look at it again")

		d := e.update(second(t), pick(Keep, content.Request, "lockers"))
		if it := e.item(&d.Looked, content.Request, "lockers"); it.State != StateSame || !it.Changed || e.request("lockers").Description != "In my words" {
			t.Fatalf("%+v", it)
		}
		// The runbook wasn't decided about, so it's still offered.
		if it := e.item(&d.Looked, content.Runbook, "locker-stuck"); it.State != StateNewer {
			t.Fatalf("%+v", it)
		}
		// Changed or added since the update: both stay when going back.
		e.update(second(t), pick(Replace, content.Runbook, "locker-stuck"), pick(Add, content.Request, "count"))
		b := e.runbook("locker-stuck")
		b.Body = "Mine now"
		must(t, e.Store.PutRunbook(t.Context(), &b))
		out, err := e.back()
		must(t, err)
		if e.kept(out) != "runbook locker-stuck: somebody changed it" || e.runbook("locker-stuck").Body != "Mine now" || e.request("count").Name == "" {
			t.Fatal(out, e.runbook("locker-stuck"))
		}
		// Now it's the plugin's old file again, and the kept request is still newer than nothing.
		v, err := e.Get(t.Context(), "acme")
		must(t, err)
		if it := e.item(&v.Looked, content.Request, "lockers"); it.State != StateSame || !it.Changed {
			t.Fatalf("%+v", it)
		}

		one := pick(Replace, content.Request, "lockers")
		one.Overwrite = true
		e.update(second(t), one)
		if e.request("lockers").Description != "Lists all lockers" {
			t.Fatal(e.request("lockers"))
		}
	})
}

func TestPickingMoreLater(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		d := e.install(acme(t), everything()[2])
		at := d.AgreedAt
		if it := e.item(&d.Looked, content.Request, "open"); it.State != StateOffered || it.ItemID != "" {
			t.Fatalf("%+v", it)
		}
		have, err := e.Get(t.Context(), "acme")
		must(t, err)
		d, err = e.Update(t.Context(), domain.UserActor("usr_bob"), "acme", have.SHA256, e.order(acme(t), everything()[1], everything()[3]))
		must(t, err)
		if e.request("open").Name == "" || d.AgreedBy != ada || !d.AgreedAt.Equal(*at) || d.Before != "" {
			t.Fatalf("%+v", d)
		}
		// Somebody deletes one and wants it back.
		must(t, e.Store.DeleteRunbook(t.Context(), e.runbook("locker-stuck").ID))
		e.update(acme(t), pick(Add, content.Runbook, "locker-stuck"))
		if !e.runbook("locker-stuck").Draft {
			t.Fatal("it isn't a draft again")
		}
	})
}

// Requests go by their name. One that somebody writes after deleting the plugin's is their own, also
// if it was the config files that had it last.
func TestAnOwnRequestUnderAnOldName(t *testing.T) {
	for _, managed := range []bool{false, true} {
		each(t, func(t *testing.T, e *env) {
			e.install(acme(t), everything()[0])
			mine := e.request("lockers")
			if managed {
				e.edit(func(c *requests.Catalog) { c.Managed["request/lockers"] = true })
			}
			e.edit(func(c *requests.Catalog) { c.Requests, c.Managed = nil, map[string]bool{} })
			mine.Description = "Mine"
			e.edit(func(c *requests.Catalog) { c.Requests = append(c.Requests, mine) })
			must(t, e.Enable(t.Context(), ada, "acme", false))
			if from, ok := e.catalog().Plugins["lockers"]; ok {
				t.Fatalf("%+v", from)
			}
			d, err := e.Get(t.Context(), "acme")
			must(t, err)
			if it := e.item(&d.Looked, content.Request, "lockers"); it.ItemID != "" || it.Problem == "" {
				t.Fatalf("%+v", it)
			}
		})
	}
}

// One that somebody renames is still what a stranger wrote, whatever it's called.
func TestARenamedRequestIsStillThePlugins(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.install(acme(t), everything()[:2]...)
		must(t, e.Enable(t.Context(), ada, "acme", false))
		e.edit(func(c *requests.Catalog) { c.Requests[1].Name = "open-it" })
		cat := e.catalog()
		if from := cat.Plugins["open-it"]; from.Plugin != "acme" || !from.Paused {
			t.Fatalf("%+v", cat.Plugins)
		}
		says(t, e.Requests.Unchanged(t.Context(), requests.Order{Name: "open-it", Version: cat.Version("open-it")}), "switched off")
		d, err := e.Get(t.Context(), "acme")
		must(t, err)
		if it := e.item(&d.Looked, content.Request, "open"); it.ItemID != "open-it" || !it.Changed || it.State != StateSame {
			t.Fatalf("%+v", it)
		}

		// An update puts its text there, and leaves the name that people use here.
		must(t, e.Enable(t.Context(), ada, "acme", true))
		var f file.File
		must(t, json.Unmarshal([]byte(acme(t)), &f))
		f.Version, f.Content.Requests[1].Description = "1.1.0", "Opens them all"
		raw, err := json.Marshal(f)
		must(t, err)
		over := pick(Replace, content.Request, "open")
		over.Overwrite = true
		e.update(string(raw), over)
		if e.request("open-it").Description != "Opens them all" || e.request("open").Name != "" || len(e.catalog().Requests) != 2 {
			t.Fatalf("%+v", e.catalog().Requests)
		}
		_, err = e.back()
		must(t, err)
		if e.request("open-it").Description != "Opens the lockers of the room" {
			t.Fatalf("%+v", e.catalog().Requests)
		}

		// One that's added while another goes is no new name for that.
		mine := e.request("lockers")
		mine.Name = "mine"
		e.edit(func(c *requests.Catalog) { c.Requests = append(c.Requests, mine) })
		e.edit(func(c *requests.Catalog) { c.Requests = c.Requests[1:] })
		if from := e.catalog().Plugins; len(from) != 1 || from["open-it"].Plugin != "acme" {
			t.Fatalf("%+v", from)
		}
		// Neither is one that takes its place in the same edit, or stands where it was before.
		mine = e.catalog().Requests[1]
		another := mine
		another.Name = "another"
		e.edit(func(c *requests.Catalog) { c.Requests = []requests.Request{another, c.Requests[0]} })
		if from := e.catalog().Plugins; len(from) != 1 || from["open-it"].Plugin != "acme" {
			t.Fatalf("%+v", from)
		}
		e.edit(func(c *requests.Catalog) { c.Requests = []requests.Request{c.Requests[1], another} })
		e.edit(func(c *requests.Catalog) { c.Requests = []requests.Request{another, mine} })
		if from := e.catalog().Plugins; len(from) != 0 {
			t.Fatalf("%+v", from)
		}
	})
}

func TestSwitchingOff(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.install(acme(t), everything()...)
		m := e.server()
		m.Enabled = true
		_, err := e.Servers.Put(t.Context(), ada, m, nil)
		must(t, err)
		version := e.catalog().Version("open")
		must(t, e.Enable(t.Context(), ada, "acme", false))
		if e.applied != 2 {
			t.Fatal("the checks weren't told")
		}
		check := domain.Check{Name: "Acme north"}
		if r := e.rules()[0]; !r.Paused || r.Matches(check) {
			t.Fatalf("%+v", r)
		}
		if m := e.server(); !m.Enabled || m.Counts() {
			t.Fatalf("%+v", m)
		}
		if b := e.runbook("locker-stuck"); !b.Paused {
			t.Fatalf("%+v", b)
		}
		err = e.Requests.Unchanged(t.Context(), requests.Order{Name: "open", Version: version})
		says(t, err, "switched off")
		must(t, e.Enable(t.Context(), ada, "acme", false)) // it's off already
		must(t, e.Enable(t.Context(), ada, "acme", true))
		must(t, e.Requests.Unchanged(t.Context(), requests.Order{Name: "open", Version: version}))
		if !e.rules()[0].Matches(check) || !e.server().Counts() {
			t.Fatal("something is still off")
		}
		for _, action := range []string{"plugin.enable", "plugin.disable"} {
			if _, ok := e.audited(action); !ok {
				t.Fatal("no", action)
			}
		}
	})
}

func TestRemove(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.install(acme(t), everything()...)
		e.edit(func(c *requests.Catalog) { c.Requests[1].Description = "In my words" })
		must(t, e.Enable(t.Context(), ada, "acme", false))
		all := []content.Key{}
		for _, p := range everything() {
			if p.Kind != content.Runbook { // that one stays by choice
				all = append(all, p.Key)
			}
		}
		_, err := e.Remove(t.Context(), ada, "acme", e.digest(), append(all, content.Key{Kind: content.Request, Name: "mail"}))
		says(t, err, "didn't come from acme")
		_, err = e.Remove(t.Context(), ada, "acme", e.digest(), []content.Key{{Kind: secretItem, Name: "plugin_acme_token"}})
		says(t, err, "didn't come from acme")
		out, err := e.Remove(t.Context(), ada, "acme", e.digest(), all)
		must(t, err)
		if e.kept(out) != "request open: somebody changed it" {
			t.Fatal(out)
		}
		if e.request("open").Name == "" || e.request("lockers").Name != "" || len(e.rules()) != 0 {
			t.Fatal(e.catalog().Requests, e.rules())
		}
		// The request that stayed still needs the login, and counts again.
		if len(e.catalog().Secrets) != 1 || e.catalog().Plugins["open"].Paused {
			t.Fatal(e.catalog())
		}
		if b := e.runbook("locker-stuck"); b.Paused || b.Plugin != "" || !b.Draft {
			t.Fatalf("%+v", b)
		}
		if servers, _ := e.Store.MCPServers(t.Context()); len(servers) != 0 {
			t.Fatal(servers)
		}
		_, err = e.Get(t.Context(), "acme")
		if !errors.Is(err, domain.ErrNotFound) {
			t.Fatal(err)
		}
	})
}

// The login that was entered for a plugin goes with the last request that needs it.
func TestRemoveTakesTheLogin(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.install(acme(t), everything()[:2]...)
		_, err := e.Remove(t.Context(), ada, "acme", e.digest(), []content.Key{everything()[0].Key, everything()[1].Key})
		must(t, err)
		if names, _ := e.Vault.Names(t.Context()); len(names) != 0 || len(e.catalog().Secrets) != 0 {
			t.Fatal(names, e.catalog().Secrets)
		}
	})
}

// The same goes for a login that somebody deleted, and one of their own that has its name now.
func TestAnOwnSecretUnderAnOldName(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.install(acme(t), everything()[0])
		mine := e.catalog().Secrets[0]
		e.edit(func(c *requests.Catalog) { c.Requests, c.Secrets = nil, nil })
		e.edit(func(c *requests.Catalog) { c.Secrets = []requests.RequestSecret{mine} })
		must(t, e.Vault.Put(t.Context(), ada, mine.Name, "one of my own"))
		_, err := e.Remove(t.Context(), ada, "acme", e.digest(), nil)
		must(t, err)
		if names, _ := e.Vault.Names(t.Context()); len(names) != 1 || len(e.catalog().Secrets) != 1 {
			t.Fatal(names, e.catalog().Secrets)
		}
	})
}

// Somebody who can write to the database, but doesn't have the key, puts another file there.
func TestAChangedFileIsNoticed(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		d := e.install(acme(t), everything()[:1]...)
		p, err := e.Store.Plugin(t.Context(), "acme")
		must(t, err)
		good := p
		other := second(t)
		for name, change := range map[string]func(*domain.Plugin){
			"the file":                  func(p *domain.Plugin) { p.File = other },
			"the file and its digest":   func(p *domain.Plugin) { p.File, p.SHA256 = other, file.Digest([]byte(other)) },
			"the digest":                func(p *domain.Plugin) { p.SHA256 = file.Digest([]byte(other)) },
			"the version":               func(p *domain.Plugin) { p.Version = "9.9.9" },
			"another plugin's grant":    func(p *domain.Plugin) { p.GrantEnc, _ = e.Box.SealJSON(sealContext("other"), grant{SHA256: p.SHA256}) },
			"no grant":                  func(p *domain.Plugin) { p.GrantEnc = "" },
			"an old file, by an update": func(p *domain.Plugin) { p.BeforeFile, p.BeforeGrantEnc = other, p.GrantEnc },
		} {
			p := good
			change(&p)
			must(t, e.Store.PutPlugin(t.Context(), &p))
			got, err := e.Get(t.Context(), "acme")
			must(t, err)
			if strings.HasPrefix(name, "an old file") {
				if _, err := e.back(); err == nil || got.Before != "" {
					t.Fatal("went back to a file that nobody agreed to")
				}
				continue
			}
			if got.Problem != tampered || len(got.Items) != 0 {
				t.Fatalf("%s: %+v", name, got)
			}
			// A list doesn't read the file, and says what the grant says.
			list, err := e.List(t.Context())
			must(t, err)
			alone := name == "the file" || name == "the version"
			if len(list) != 1 || (list[0].Problem == "") != alone || alone && (list[0].Version != "1.0.0" || list[0].Name != "Acme lockers") {
				t.Fatalf("%s: %+v", name, list)
			}
			if _, err := e.Source(t.Context(), "acme"); err == nil {
				t.Fatalf("%s: its source was shown", name)
			}
		}
		// Installing it again is an update with the same file.
		p = good
		p.File = other
		must(t, e.Store.PutPlugin(t.Context(), &p))
		d, err = e.Update(t.Context(), ada, "acme", d.SHA256, e.order(acme(t)))
		must(t, err)
		if d.Problem != "" || d.Before != "" || e.item(&d.Looked, content.Request, "lockers").State != StateSame {
			t.Fatalf("%+v", d)
		}
	})
}

// Config files own a plugin's file. What's picked from it is still up to the console.
func TestManaged(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		d := e.install(acme(t))
		p, err := e.Store.Plugin(t.Context(), "acme")
		must(t, err)
		p.Managed = true
		must(t, e.Store.PutPlugin(t.Context(), &p))
		_, err = e.Update(t.Context(), ada, "acme", d.SHA256, e.order(second(t)))
		if !errors.Is(err, domain.ErrManaged) {
			t.Fatal(err)
		}
		if err := e.Enable(t.Context(), ada, "acme", false); !errors.Is(err, domain.ErrManaged) {
			t.Fatal(err)
		}
		if _, err := e.Remove(t.Context(), ada, "acme", e.digest(), nil); !errors.Is(err, domain.ErrManaged) {
			t.Fatal(err)
		}
		if _, err := e.back(); !errors.Is(err, domain.ErrManaged) {
			t.Fatal(err)
		}
		if _, err := e.Update(t.Context(), ada, "acme", d.SHA256, e.order(acme(t), everything()...)); err != nil {
			t.Fatal(err)
		}
		// The files bring the next version. Nobody has decided about the changed request yet, and the file
		// that it was made from is gone, so the page can't say what it was.
		next, err := content.Read([]byte(second(t)))
		must(t, err)
		must(t, e.Pin(t.Context(), []byte(second(t)), next, "acme.json"))
		d, err = e.Get(t.Context(), "acme")
		must(t, err)
		if it := e.item(&d.Looked, content.Request, "lockers"); it.State != StateNewer || it.Before != "" || it.Title != "Lists all lockers" {
			t.Fatalf("%+v", it)
		}
	})
}

// An item that the config files took over isn't the plugin's any more.
func TestItemsOfConfigFiles(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.install(acme(t), everything()[2])
		b := e.runbook("locker-stuck")
		b.Managed, b.Draft = true, false
		must(t, e.Store.PutRunbook(t.Context(), &b))
		must(t, e.Enable(t.Context(), ada, "acme", false))
		if b := e.runbook("locker-stuck"); b.Paused || b.Plugin != "" || !b.Counts() {
			t.Fatalf("%+v", b)
		}
		have, err := e.Get(t.Context(), "acme")
		must(t, err)
		_, err = e.Update(t.Context(), ada, "acme", have.SHA256, e.order(second(t), pick(Replace, content.Runbook, "locker-stuck")))
		says(t, err, "config files have locker-stuck")
		out, err := e.Remove(t.Context(), ada, "acme", e.digest(), []content.Key{everything()[2].Key})
		must(t, err)
		if e.kept(out) != "runbook locker-stuck: the config files have it" || e.runbook("locker-stuck").Title == "" {
			t.Fatal(out)
		}
	})
}

// Two admins press Install on two replicas.
func TestTwoReplicasInstallOnce(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		a, b := replica(t, db, clk), replica(t, db, clk)
		o := a.order(acme(t), everything()...)
		var wg sync.WaitGroup
		errs := make([]error, 6)
		for i := range errs {
			e := []*env{a, b}[i%2]
			wg.Go(func() {
				o := o
				o.Picks = slices.Clone(o.Picks)
				_, errs[i] = e.Install(context.WithoutCancel(t.Context()), ada, o)
			})
		}
		wg.Wait()
		worked := 0
		for _, err := range errs {
			if err == nil {
				worked++
			} else if !errors.Is(err, domain.ErrConflict) {
				t.Error(err)
			}
		}
		if worked != 1 || len(a.catalog().Requests) != 2 || len(b.catalog().Secrets) != 1 || len(b.rules()) != 1 {
			t.Fatal(worked, a.catalog())
		}
		// What one replica does counts on the other at once.
		must(t, a.Enable(t.Context(), ada, "acme", false))
		if !b.catalog().Plugins["open"].Paused {
			t.Fatal("the other replica doesn't know")
		}
	})
}
