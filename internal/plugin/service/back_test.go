package service

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/plugin/content"
	"github.com/zackpollard/firstline/internal/plugin/file"
	"github.com/zackpollard/firstline/internal/requests"
)

func with(t testing.TB, raw string, change func(*file.File)) string {
	t.Helper()
	var f file.File
	must(t, json.Unmarshal([]byte(raw), &f))
	change(&f)
	out, err := json.MarshalIndent(f, "", "  ")
	must(t, err)
	return string(out)
}

// Firstline goes by the names of some stored secrets. What a file calls its field can't be one.
func TestASecretHasANameOfItsOwn(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		raw := with(t, acme(t), func(f *file.File) {
			f.ID, f.Content.Fields[1].Name = "anthropic-api", "key"
			for i := range f.Content.Requests {
				f.Content.Requests[i].Headers["Authorization"] = "Bearer {{secret.key}}"
			}
		})
		o := e.order(raw, pick(Add, content.Request, "lockers"))
		o.Secrets = map[string]SecretAnswer{"key": {Value: login}}
		_, err := e.Install(t.Context(), ada, o)
		must(t, err)
		if key, err := e.Vault.Secret(t.Context(), core.SecretAnthropicAPIKey); err != nil || key != "" {
			t.Fatal("a plugin's secret is the responder's key", err)
		}
		if got := e.catalog().Secrets[0].Name; got != "plugin_anthropic_api_key" {
			t.Fatal(got)
		}

		// However long the names are, the console and a monitor can use what comes out.
		raw = with(t, acme(t), func(f *file.File) {
			f.ID, f.Content.Fields[1].Name = strings.Repeat("a", 32), "t"+strings.Repeat("o", 28)+"1"
			f.Content.Fields = append(f.Content.Fields, file.Field{Name: "t" + strings.Repeat("o", 28) + "2", Label: "Another", Type: file.FieldSecret, Required: true})
			for i := range f.Content.Requests {
				f.Content.Requests[i].Name += "-too"
				f.Content.Requests[i].Headers = map[string]string{"X-A": "{{secret." + f.Content.Fields[1].Name + "}}", "X-B": "{{secret." + f.Content.Fields[len(f.Content.Fields)-1].Name + "}}"}
			}
		})
		o = e.order(raw, pick(Add, content.Request, "lockers-too"))
		o.Secrets = map[string]SecretAnswer{"t" + strings.Repeat("o", 28) + "1": {Value: login}, "t" + strings.Repeat("o", 28) + "2": {Value: login + "2"}}
		_, err = e.Install(t.Context(), ada, o)
		must(t, err)
		names, err := e.Vault.Names(t.Context())
		must(t, err)
		for _, name := range names {
			if !regexp.MustCompile(`^[a-z0-9_]{1,64}$`).MatchString(name) {
				t.Error(name)
			}
		}
		if len(names) != 3 {
			t.Fatal(names)
		}
	})
}

// Going back takes away what the update brought. What somebody picked afterwards was their own idea.
func TestGoingBackLeavesWhatCameLater(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.install(acme(t), pick(Add, content.Request, "lockers"), pick(Add, content.ToolServer, "acme"))
		d := e.update(second(t), pick(Replace, content.Request, "lockers"), pick(Add, content.Request, "count"))
		for name, added := range map[string]bool{"lockers": false, "count": true} {
			if it := e.item(&d.Looked, content.Request, name); it.Added != added {
				t.Fatalf("%+v", it)
			}
		}
		// The server wasn't decided about at the update, and is replaced later. Somebody wants the runbook too.
		d = e.update(second(t), pick(Add, content.Runbook, "locker-stuck"), pick(Replace, content.ToolServer, "acme"))
		if it := e.item(&d.Looked, content.Runbook, "locker-stuck"); it.Added {
			t.Fatalf("the page would say that going back deletes it: %+v", it)
		}
		out, err := e.back()
		must(t, err)
		if len(out.Kept) != 0 || e.request("count").Name != "" || e.request("lockers").Description != "Lists the lockers" {
			t.Fatal(out, e.catalog().Requests)
		}
		if e.runbook("locker-stuck").Plugin != "acme" || e.server().URL != "https://lockers.example.com/mcp" {
			t.Fatal(e.server())
		}
		d, err = e.Get(t.Context(), "acme")
		must(t, err)
		for _, it := range d.Items {
			if it.Added || it.Changed {
				t.Fatalf("%+v", it)
			}
		}
	})
}

// Somebody agrees to go back to one version, and another admin has updated twice since.
func TestGoingBackOnlyToWhatWasShown(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		first := e.install(acme(t))
		shown := e.update(second(t))
		if shown.BeforeSHA256 != first.SHA256 {
			t.Fatalf("%+v", shown)
		}
		e.update(with(t, second(t), func(f *file.File) { f.Version = "1.2.0" }))
		_, err := e.Back(t.Context(), ada, "acme", shown.SHA256, shown.BeforeSHA256)
		says(t, err, "meanwhile. Look at it again")
		// The same file is there again, but another one is behind it.
		e.update(second(t))
		_, err = e.Back(t.Context(), ada, "acme", shown.SHA256, shown.BeforeSHA256)
		says(t, err, "meanwhile. Look at it again")
		if d, _ := e.Get(t.Context(), "acme"); d.Version != "1.1.0" {
			t.Fatal(d.Version)
		}
		// It would go back to the version that was shown, and take away one that nobody mentioned.
		e.update(acme(t))
		shown = e.update(second(t))
		_, err = e.back()
		must(t, err)
		e.update(with(t, second(t), func(f *file.File) { f.Version = "1.2.0" }))
		_, err = e.Back(t.Context(), ada, "acme", shown.SHA256, shown.BeforeSHA256)
		says(t, err, "meanwhile. Look at it again")
	})
}

// What a copy from before the update needs can be gone. The rest still goes back.
func TestGoingBackWhenSomethingIsGone(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		c := domain.Component{Slug: "app", Name: "App"}
		must(t, e.Store.PutComponent(t.Context(), &c))
		rule := pick(Add, content.CheckRule, "lockers")
		rule.ComponentID = &c.ID
		e.install(acme(t), everything()[0], everything()[2], rule)
		src := domain.Source{ID: "src_gone", Kind: "webhook", Name: "Gone", Enabled: true}
		must(t, e.Store.CreateSource(t.Context(), &src, "x"))
		rules := e.rules()
		rules[0].SourceID = &src.ID
		must(t, e.Store.ReplaceConsoleCheckRules(t.Context(), rules))
		grace := int64(5)
		e.update(with(t, acme(t), func(f *file.File) {
			f.Version = "1.1.0"
			f.Content.CheckRules[0].GraceSeconds = &grace
			f.Content.Runbooks[0].Body = "Turn it off and on again.\n"
			f.Content.Requests[0].Headers = nil
		}), pick(Replace, content.Request, "lockers"), pick(Replace, content.Runbook, "locker-stuck"), pick(Replace, content.CheckRule, "lockers"))

		rules = e.rules()
		builtin := domain.BuiltinSourceID
		rules[0].ComponentID, rules[0].SourceID = nil, &builtin
		must(t, e.Store.ReplaceConsoleCheckRules(t.Context(), rules))
		must(t, e.Store.DeleteComponent(t.Context(), c.ID))
		must(t, e.Store.DeleteSource(t.Context(), src.ID))
		e.edit(func(c *requests.Catalog) { c.Secrets = nil })

		out, err := e.back()
		must(t, err)
		if e.kept(out) != "request lockers: the one from before can't be sent: secret plugin_acme_token isn't allowed on lockers.example.com" {
			t.Fatal(e.kept(out))
		}
		if len(e.request("lockers").Headers) != 0 || !strings.Contains(e.runbook("locker-stuck").Body, "open it by hand") {
			t.Fatal(e.request("lockers"), e.runbook("locker-stuck"))
		}
		if r := e.rules(); len(r) != 1 || r[0].GraceSeconds == nil || *r[0].GraceSeconds == grace || r[0].ComponentID != nil || *r[0].SourceID != builtin {
			t.Fatalf("%+v", r)
		}
		// The page offers the request of the file that's there now, and asks for the login again.
		d, err := e.Get(t.Context(), "acme")
		must(t, err)
		if it := e.item(&d.Looked, content.Request, "lockers"); d.Version != "1.0.0" || it.State != StateNewer || it.Changed || d.Fields[1].Choose {
			t.Fatalf("%+v", d)
		}
	})
}

// A stored secret has one name for everybody, so a monitor may send the one that was entered for a plugin.
func TestASecretThatSomethingElseUsesStays(t *testing.T) {
	for name, use := range map[string]func(e *env, secret string){
		"a monitor": func(e *env, secret string) {
			check := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: "m", Name: "Lockers"}
			must(e.t, e.Store.CreateCheck(e.t.Context(), &check))
			m := domain.Monitor{ID: "mon_1", Kind: "http", Name: "Lockers", CheckID: check.ID, IntervalSeconds: 60, TimeoutSeconds: 5, NextRunAt: time.Now(), Config: domain.MonitorConfig{URL: "https://lockers.example.com", Headers: map[string]string{"Authorization": "Bearer {{ secret." + secret + " }}"}}}
			must(e.t, e.Store.CreateMonitor(e.t.Context(), m, nil))
		},
		"a publish target": func(e *env, secret string) {
			must(e.t, e.Store.PutSetting(e.t.Context(), "publish", domain.PublishSettings{Targets: []domain.PublishTarget{{ID: "copy", Kind: "github", SecretName: secret}}}, false))
		},
	} {
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				e.install(acme(t), everything()[0])
				use(e, e.catalog().Secrets[0].Name)
				_, err := e.Remove(t.Context(), ada, "acme", e.digest(), []content.Key{everything()[0].Key})
				must(t, err)
				if value, err := e.Vault.Secret(t.Context(), "plugin_acme_token"); err != nil || value != login || len(e.catalog().Secrets) != 1 {
					t.Fatal("it's gone", err)
				}
			})
		})
	}
	// The same when going back takes away the request that it was entered for.
	each(t, func(t *testing.T, e *env) {
		e.install(acme(t))
		have, err := e.Get(t.Context(), "acme")
		must(t, err)
		_, err = e.Update(t.Context(), ada, "acme", have.SHA256, e.order(second(t), everything()[0]))
		must(t, err)
		must(t, e.Store.PutSetting(t.Context(), "publish", domain.PublishSettings{Targets: []domain.PublishTarget{{ID: "copy", Kind: "github", SecretName: "plugin_acme_token"}}}, false))
		_, err = e.back()
		must(t, err)
		if value, err := e.Vault.Secret(t.Context(), "plugin_acme_token"); err != nil || value != login || e.request("lockers").Name != "" {
			t.Fatal("it's gone", err)
		}
	})
}

// An updated check rule counts at once, so the page has to say what for, just as for a new one.
func TestAnUpdatedRuleSaysWhichChecks(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		for _, name := range []string{"Acme north", "Mail primary", "Mail backup", "Website"} {
			must(t, e.Store.CreateCheck(t.Context(), &domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: name, Name: name, Configured: name == "Website"}))
		}
		d := e.install(acme(t), everything()[3])
		if it := e.item(&d.Looked, content.CheckRule, "lockers"); len(it.Checks) != 0 || it.Others != 0 {
			t.Fatalf("%+v", it)
		}
		mine := domain.CheckRule{MatchName: "Mail backup"}
		must(t, e.Store.ReplaceConsoleCheckRules(t.Context(), []domain.CheckRule{mine, e.rules()[0], {MatchName: "Mail*"}}))
		none := domain.ImpactNone
		next := with(t, acme(t), func(f *file.File) {
			f.Version, f.Content.CheckRules[0].MatchName, f.Content.CheckRules[0].Impact = "1.1.0", "*mai*", &none
		})
		it := e.item(e.look(next), content.CheckRule, "lockers")
		if it.State != StateNewer || !slices.Equal(it.Checks, []string{"Mail primary"}) || it.Others != 1 || len(it.Notes) == 0 {
			t.Fatalf("%+v", it)
		}
		// It stays with the source that somebody chose for it.
		rules, other := e.rules(), "src_other"
		must(t, e.Store.CreateSource(t.Context(), &domain.Source{ID: other, Kind: "webhook", Name: "Other", Enabled: true}, "x"))
		rules[1].SourceID = &other
		must(t, e.Store.ReplaceConsoleCheckRules(t.Context(), rules))
		if it := e.item(e.look(next), content.CheckRule, "lockers"); len(it.Checks) != 0 {
			t.Fatalf("%+v", it)
		}
		// Putting the plugin's own version back counts at once too.
		rules = e.rules()
		rules[1].SourceID, rules[1].MatchName = nil, "Website"
		must(t, e.Store.ReplaceConsoleCheckRules(t.Context(), rules))
		if it := e.item(e.look(acme(t)), content.CheckRule, "lockers"); !it.Changed || !slices.Equal(it.Checks, []string{"Acme north"}) {
			t.Fatalf("%+v", it)
		}
	})
}

// An ID is only a word in a file, so the page says when the next version may be no such thing.
func TestDoubts(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.install(acme(t))
		for name, test := range map[string]struct {
			change func(*file.File)
			want   []string
		}{
			"the next version": {func(f *file.File) { f.Version = "1.0.1" }, nil},
			"an older one":     {func(f *file.File) { f.Version = "0.9.10" }, []string{"This is an older version. You have 1.0.0, and this is 0.9.10."}},
			"a test version":   {func(f *file.File) { f.Version = "1.0.0-beta" }, []string{"This is an older version"}},
			"the same one":     {func(f *file.File) { f.Content.Runbooks[0].Body += "More.\n" }, []string{"another file with the same version"}},
			"another maker":    {func(f *file.File) { f.Version, f.By = "1.0.1", "Somebody Else" }, []string{"this file calls itself Acme lockers by Somebody Else"}},
			"another page":     {func(f *file.File) { f.Version, f.Home = "1.0.1", "https://example.net/acme" }, []string{"(https://example.net/acme)"}},
			"another name":     {func(f *file.File) { f.Version, f.Name = "0.1.0", "Lockers" }, []string{"this file calls itself Lockers", "This is an older version"}},
		} {
			v := e.look(with(t, acme(t), test.change))
			if len(v.Doubts) != len(test.want) || v.Replaces == nil || v.Replaces.Origin != "acme-1.0.0.json" {
				t.Errorf("%s: %q %+v", name, v.Doubts, v.Replaces)
				continue
			}
			for i, want := range test.want {
				if !strings.Contains(v.Doubts[i], want) {
					t.Errorf("%s: %q", name, v.Doubts)
				}
			}
		}
		if v := e.look(acme(t)); len(v.Doubts) != 0 || v.Replaces != nil {
			t.Fatalf("the same file: %+v", v)
		}
	})
}

// Whoever is about to replace what somebody changed sees what that is.
func TestWhatIsHereNow(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		d := e.install(acme(t), everything()...)
		for _, it := range d.Items {
			if it.Now != "" {
				t.Fatalf("%+v", it)
			}
		}
		e.edit(func(c *requests.Catalog) { c.Requests[0].Description = "In my words" })
		b := e.runbook("locker-stuck")
		b.Body = "Call the locksmith."
		must(t, e.Store.PutRunbook(t.Context(), &b))
		rules := e.rules()
		rules[0].MatchName, rules[0].Muted = "Lockers*", true
		must(t, e.Store.ReplaceConsoleCheckRules(t.Context(), rules))
		m := e.server()
		m.URL = "https://mine.example.com/mcp"
		_, err := e.Servers.Put(t.Context(), ada, m, nil)
		must(t, err)
		v := e.look(second(t))
		for kind, want := range map[string][]string{
			content.Request:    {"In my words\nGET https://lockers.example.com/lockers", "{{secret.plugin_acme_token}}"},
			content.Runbook:    {"Call the locksmith."},
			content.ToolServer: {"https://mine.example.com/mcp"},
		} {
			i := slices.IndexFunc(v.Items, func(it Item) bool { return it.Kind == kind })
			for _, part := range want {
				if !strings.Contains(v.Items[i].Now, part) {
					t.Errorf("%s: %q", kind, v.Items[i].Now)
				}
			}
		}
		if it := e.item(e.look(acme(t)), content.CheckRule, "lockers"); !strings.Contains(it.Now, "Checks named Lockers*") || !strings.Contains(it.Now, "muted") {
			t.Errorf("%q", it.Now)
		}
	})
}

// Other things go by what a copy is called here, and the plugin's own name may be somebody else's now.
func TestACopyKeepsTheNameThatItHasHere(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.install(acme(t), everything()[2], everything()[4])
		b, m := e.runbook("locker-stuck"), e.server()
		b.Slug, m.Slug = "stuck", "lockers"
		must(t, e.Store.PutRunbook(t.Context(), &b))
		must(t, e.Store.PutRunbook(t.Context(), &domain.Runbook{Slug: "locker-stuck", Title: "Mine"}))
		_, err := e.Servers.Put(t.Context(), ada, m, nil)
		must(t, err)
		_, err = e.Servers.Put(t.Context(), ada, domain.MCPServer{Slug: "acme", Name: "Mine", URL: "https://mine.example.com/", Class: domain.ClassRead}, nil)
		must(t, err)
		book, server := pick(Replace, content.Runbook, "locker-stuck"), pick(Replace, content.ToolServer, "acme")
		book.Overwrite, server.Overwrite = true, true
		d := e.update(second(t), book, server)
		if e.runbook("stuck").Body != "Turn it off and on again.\n" || e.runbook("locker-stuck").Title != "Mine" {
			t.Fatal(e.runbook("stuck"))
		}
		for _, it := range d.Items {
			if it.ItemID != "" && (it.Changed || it.State != StateSame) {
				t.Fatalf("%+v", it)
			}
		}
	})
}

// Some stored secrets may not go anywhere yet, because nobody has said where. They're there, though.
func TestAStoredSecretThatMayGoNowhere(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		must(t, e.Vault.Put(t.Context(), ada, "lockers", login))
		o := e.order(acme(t), everything()[0])
		o.Secrets = map[string]SecretAnswer{"token": {Use: "lockers"}}
		_, err := e.Install(t.Context(), ada, o)
		says(t, err, "may not go anywhere yet. Allow it for lockers.example.com under Settings > Secrets")
	})
}

// What's wrong with something that was entered is said at its field.
func TestProblemsNameTheField(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		for name, value := range map[string]string{"url": "http://lockers.example.com/?a=b", "room": ".."} {
			o := e.order(acme(t), everything()[:2]...)
			o.Values[name] = value
			_, err := e.Install(t.Context(), ada, o)
			if wrong, ok := errors.AsType[*domain.InvalidError](err); !ok || wrong.Field != "values."+name {
				t.Errorf("%s: %v", name, err)
			}
		}
	})
}
