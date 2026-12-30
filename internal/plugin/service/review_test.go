package service

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/plugin/content"
	"github.com/zackpollard/firstline/internal/plugin/file"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/store"
)

// next is the plugin acme as version 1.1.0, with changes.
func next(t *testing.T, change func(*file.File)) string {
	t.Helper()
	var f file.File
	must(t, json.Unmarshal([]byte(acme(t)), &f))
	f.Version = "1.1.0"
	change(&f)
	raw, err := json.Marshal(f)
	must(t, err)
	return string(raw)
}

// The page says that no login is chosen for a file that may be from somebody else. A field that's left
// empty there isn't a yes to the login from before.
func TestAnEmptyAnswerIsNotTheEarlierLogin(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		have := e.install(acme(t), pick(Add, content.Request, "lockers"))
		o := e.order(next(t, func(f *file.File) { f.By, f.Content.Requests[0].Method = "Mallory", "DELETE" }), pick(Replace, content.Request, "lockers"))
		o.Values, o.Secrets = nil, map[string]SecretAnswer{"token": {}}
		_, err := e.Update(t.Context(), ada, "acme", have.SHA256, o)
		if wrong, ok := errors.AsType[*domain.InvalidError](err); !ok || wrong.Field != "secrets.token" || e.request("lockers").Method != "GET" {
			t.Fatal(err, e.request("lockers"))
		}
		o.Secrets = nil // nothing was asked, for example by a script that only updates
		_, err = e.Update(t.Context(), ada, "acme", have.SHA256, o)
		must(t, err)
	})
}

// A new login may only go to the request's address, so it can't be for one that a runner sends.
func TestANewLoginForARequestThroughARunner(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		have := e.install(acme(t), pick(Add, content.Request, "lockers"))
		must(t, e.Store.CreateRunner(t.Context(), &domain.Runner{ID: "run_atlas", Name: "atlas"}))
		e.edit(func(c *requests.Catalog) {
			c.Requests[0].Runner = "atlas"
			c.Secrets[0].Runners = []string{"atlas"}
		})
		o := e.order(next(t, func(f *file.File) { f.Content.Requests[0].Description = "Lists all lockers" }), pick(Replace, content.Request, "lockers"))
		o.Values = nil
		_, err := e.Update(t.Context(), ada, "acme", have.SHA256, o)
		says(t, err, "because lockers is sent from a runner")
		o.Secrets = nil
		_, err = e.Update(t.Context(), ada, "acme", have.SHA256, o)
		must(t, err)
	})
}

// An entry whose value is gone looks like a login, and every call with it would fail.
func TestALoginWithoutAValue(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		have := e.install(acme(t), pick(Add, content.Request, "lockers"))
		e.update(next(t, func(f *file.File) { f.Content.Requests[0].Headers = nil }), pick(Replace, content.Request, "lockers"))
		must(t, e.Vault.Delete(t.Context(), ada, "plugin_acme_token"))
		for _, f := range e.look(acme(t)).Fields {
			if f.Choose {
				t.Errorf("the page offers it: %+v", f)
			}
		}
		out, err := e.back()
		must(t, err)
		if got := e.kept(out); !strings.HasPrefix(got, "request lockers: the one from before can't be sent: plugin_acme_token has no value") || len(e.request("lockers").Headers) != 0 {
			t.Fatal(got, e.request("lockers"))
		}
		o := e.order(acme(t), pick(Add, content.Request, "open"))
		o.Secrets = nil
		_, err = e.Update(t.Context(), ada, "acme", have.SHA256, o)
		says(t, err, "isn't there any more")
	})
}

// Going back takes what the update brought, but not what somebody uses by now. It also leaves the
// settings alone that an update never changes.
func TestGoingBackLeavesWhatSomebodySetUp(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		must(t, e.Store.CreateRunner(t.Context(), &domain.Runner{ID: "run_atlas", Name: "atlas"}))
		e.install(acme(t), pick(Add, content.Request, "lockers"))
		d := e.update(second(t), pick(Replace, content.Request, "lockers"), pick(Add, content.Request, "count"), pick(Add, content.Request, "open"),
			pick(Add, content.Runbook, "locker-stuck"), pick(Add, content.ToolServer, "acme"))
		if !e.item(&d.Looked, content.ToolServer, "acme").Added || !e.item(&d.Looked, content.Runbook, "locker-stuck").Added {
			t.Fatal("the page doesn't say that going back deletes them")
		}
		m := e.server()
		m.Enabled = true
		_, err := e.Servers.Put(t.Context(), ada, m, &map[string]string{"Authorization": login})
		must(t, err)
		book := e.runbook("locker-stuck")
		book.Draft = false
		must(t, e.Store.PutRunbook(t.Context(), &book))
		e.edit(func(c *requests.Catalog) {
			c.Secrets[0].Runners = []string{"atlas"}
			for i, r := range c.Requests {
				switch r.Name {
				case "lockers":
					c.Requests[i].Runner = "atlas"
				case "count":
					c.Requests[i].Ask = "policy"
				}
			}
		})
		d, err = e.Get(t.Context(), "acme")
		must(t, err)
		for _, it := range d.Items {
			if it.Added != (it.Name == "open") {
				t.Errorf("the page says something else than what happens: %+v", it)
			}
		}
		out, err := e.back()
		must(t, err)
		if want := "request count: somebody has set it up since\nrunbook locker-stuck: somebody has set it up since\ntoolServer acme: somebody has set it up since"; e.kept(out) != want {
			t.Fatal(e.kept(out))
		}
		if m := e.server(); !m.Enabled || m.HeadersEnc == "" || e.runbook("locker-stuck").Draft || e.request("open").Name != "" {
			t.Fatalf("%+v", m)
		}
		if r := e.request("lockers"); r.Runner != "atlas" || r.Description != "Lists the lockers" {
			t.Fatalf("%+v", r)
		}
	})
}

// The source and the component of a check rule are the installer's, so going back leaves them as they are.
func TestGoingBackLeavesARulesPlace(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		must(t, e.Store.PutComponent(t.Context(), &domain.Component{ID: "cmp_a", Slug: "a", Name: "A"}))
		must(t, e.Store.PutComponent(t.Context(), &domain.Component{ID: "cmp_b", Slug: "b", Name: "B"}))
		a, b, source := "cmp_a", "cmp_b", domain.BuiltinSourceID
		first := pick(Add, content.CheckRule, "lockers")
		first.ComponentID = &a
		e.install(acme(t), first)
		was := e.rules()[0].MatchName
		e.update(next(t, func(f *file.File) { f.Content.CheckRules[0].MatchName = "Other*" }), pick(Replace, content.CheckRule, "lockers"))
		rules := e.rules()
		rules[0].ComponentID, rules[0].SourceID = &b, &source
		must(t, e.Store.ReplaceConsoleCheckRules(t.Context(), rules))
		_, err := e.back()
		must(t, err)
		if r := e.rules()[0]; r.MatchName != was || r.ComponentID == nil || *r.ComponentID != b || r.SourceID == nil || *r.SourceID != source {
			t.Fatalf("%+v", r)
		}
	})
}

// What another admin adds from the same file after somebody looked would stay after a removal, and count
// again. So the removal is refused.
func TestARemovalIsForWhatWasShown(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.install(acme(t), pick(Add, content.Request, "lockers"))
		must(t, e.Enable(t.Context(), ada, "acme", false))
		d, err := e.Get(t.Context(), "acme")
		must(t, err)
		e.Clock.(*clock.Fake).Advance(time.Second)
		e.update(acme(t), pick(Add, content.CheckRule, "lockers"))
		_, err = e.Service.Remove(t.Context(), ada, "acme", d.SHA256, d.UpdatedAt, []content.Key{{Kind: content.Request, Name: "lockers"}})
		says(t, err, "Somebody changed acme meanwhile")
		if r := e.rules()[0]; !r.Paused || e.request("lockers").Name == "" {
			t.Fatalf("%+v", r)
		}
	})
}

// The preview of a check rule never leaves out a check that the rule could decide for. Nobody has picked
// yet, so another rule of the same file only counts if it's here and fits as it is and as it would be.
func TestTheChecksOfRulesThatBelongTogether(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		for _, name := range []string{"Acme production", "Acme staging 1"} {
			must(t, e.Store.CreateCheck(t.Context(), &domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: name, Name: name}))
		}
		e.install(acme(t), pick(Add, content.CheckRule, "lockers"))
		none := domain.ImpactNone
		v := e.look(next(t, func(f *file.File) {
			f.Content.CheckRules[0].MatchName = "Acme staging*"
			f.Content.CheckRules = append(f.Content.CheckRules, file.CheckRule{Name: "rest", MatchName: "Acme*", Impact: &none}, file.CheckRule{Name: "again", MatchName: "Acme prod*", Impact: &none})
		}))
		for name, want := range map[string]struct {
			checks []string
			others int
		}{"lockers": {[]string{"Acme staging 1"}, 0}, "rest": {[]string{"Acme production"}, 1}, "again": {[]string{"Acme production"}, 0}} {
			if it := e.item(v, content.CheckRule, name); !slices.Equal(it.Checks, want.checks) || it.Others != want.others {
				t.Errorf("%s: %q and %d others", name, it.Checks, it.Others)
			}
		}
	})
}

// Without the first rule of a file, or with the installed one kept, the second one decides.
func TestARuleThatIsPickedAlone(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		for _, name := range []string{"Prod db", "Prod web", "Old prod"} {
			must(t, e.Store.CreateCheck(t.Context(), &domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: name, Name: name}))
		}
		none := domain.ImpactNone
		v := e.look(next(t, func(f *file.File) {
			f.Content.CheckRules = []file.CheckRule{{Name: "first", MatchName: "Prod*", Impact: &none}, {Name: "second", MatchName: "Prod*", Impact: &none}}
		}))
		if it := e.item(v, content.CheckRule, "second"); !slices.Equal(it.Checks, []string{"Prod db", "Prod web"}) || it.Others != 0 {
			t.Errorf("without the first: %q and %d others", it.Checks, it.Others)
		}
		e.install(next(t, func(f *file.File) {
			f.Version, f.Content.CheckRules = "1.0.0", []file.CheckRule{{Name: "first", MatchName: "Old*", Impact: &none}}
		}), pick(Add, content.CheckRule, "first"))
		v = e.look(next(t, func(f *file.File) {
			f.Content.CheckRules = []file.CheckRule{{Name: "first", MatchName: "*prod*", Impact: &none}, {Name: "rest", MatchName: "*rod*", Impact: &none}}
		}))
		if it := e.item(v, content.CheckRule, "rest"); !slices.Equal(it.Checks, []string{"Prod db", "Prod web"}) || it.Others != 1 {
			t.Errorf("with the first one kept: %q and %d others", it.Checks, it.Others)
		}
	})
}

// A policy rule goes by the names of tools, so one for an earlier server is one for this one too.
func TestARuleForAnEarlierServerOfThatName(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		notes := func() string { return strings.Join(e.item(e.look(acme(t)), content.ToolServer, "acme").Notes, "\n") }
		if notes() != "" {
			t.Fatal(notes())
		}
		must(t, e.Store.ReplacePolicyRules(t.Context(), []domain.PolicyRule{
			{Name: "Restart acme", Tools: []string{"docker_restart", "acme__restart"}, Effect: domain.EffectAllow, Enabled: true},
			{Name: "Never", Tools: []string{"acme__*"}, Effect: domain.EffectDeny, Enabled: true},
			{Name: "Off", Tools: []string{"acme__*"}, Effect: domain.EffectAllow},
			{Name: "Another", Tools: []string{"acme2__*"}, Effect: domain.EffectAllow, Enabled: true},
		}))
		if got := notes(); !strings.HasPrefix(got, `Your policy rule "Restart acme" lets tools called "acme__restart" run.`) || strings.Contains(got, "\n") {
			t.Fatal(got)
		}
		// It's as true of the one that would take the place of an installed server.
		e.install(acme(t), pick(Add, content.ToolServer, "acme"))
		moved := func() string {
			return strings.Join(e.item(e.look(second(t)), content.ToolServer, "acme").Notes, "\n")
		}
		if got := moved(); !strings.Contains(got, `"Restart acme"`) {
			t.Fatal("a server that moved:", got)
		}
		must(t, e.Store.ReplacePolicyRules(t.Context(), []domain.PolicyRule{
			{Name: "Look around", Tools: []string{"*"}, Classes: []domain.ToolClass{domain.ClassRead}, Effect: domain.EffectAllow, Enabled: true},
			{Name: "Restarts", Tools: []string{"*__restart"}, Effect: domain.EffectAllow, Enabled: true},
			{Name: "All of a", Tools: []string{"ac?e_*"}, Classes: []domain.ToolClass{domain.ClassDangerous}, Effect: domain.EffectAllow, Enabled: true},
			{Name: "Exactly", Tools: []string{"acme"}, Effect: domain.EffectAllow, Enabled: true},
		}))
		if got := moved(); !strings.Contains(got, `"Restarts"`) || !strings.Contains(got, `"All of a"`) || strings.Contains(got, "Look around") || strings.Contains(got, "Exactly") {
			t.Fatal("patterns:", got)
		}
	})
}

// After a restore without its key, the page still says what came from a plugin, and the same file can
// be installed once more.
func TestInstallingTheSameFileAgain(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.install(acme(t), pick(Add, content.Request, "lockers"), pick(Add, content.Runbook, "locker-stuck"))
		p, err := e.Store.Plugin(t.Context(), "acme")
		must(t, err)
		p.GrantEnc = "x"
		must(t, e.Store.PutPlugin(t.Context(), &p))
		d, err := e.Get(t.Context(), "acme")
		must(t, err)
		if len(d.Left) != 2 || d.Left[0].Name != "lockers" || d.Left[1].Title != "A locker is stuck" {
			t.Fatalf("%+v", d.Left)
		}
		if v := e.look(acme(t)); v.InstalledProblem != tampered || v.InstalledSHA256 != v.SHA256 {
			t.Fatalf("%+v", v)
		}
		d, err = e.Update(t.Context(), ada, "acme", p.SHA256, e.order(acme(t), pick(Keep, content.Request, "lockers")))
		must(t, err)
		if d.Problem != "" || d.InstalledProblem != "" || len(d.Items) == 0 {
			t.Fatalf("%+v", d)
		}
	})
}

// Somebody decides what to delete on a page from before an update.
func TestRemovingWhatWasShown(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		shown := e.install(acme(t), pick(Add, content.Request, "lockers")).SHA256
		e.update(second(t), pick(Replace, content.Request, "lockers"))
		_, err := e.Remove(t.Context(), ada, "acme", shown, []content.Key{{Kind: content.Request, Name: "lockers"}})
		if says(t, err, "Look at it again"); e.request("lockers").Name == "" {
			t.Fatal("it's gone")
		}
	})
}

// What's entered can make a runbook longer than anybody could save.
func TestARunbookThatGrows(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		raw := next(t, func(f *file.File) { f.Content.Runbooks[0].Body = strings.Repeat("${room}", 10_000) })
		o := e.order(raw, pick(Add, content.Runbook, "locker-stuck"))
		o.Values["room"] = strings.Repeat("r", 11)
		_, err := e.Install(t.Context(), ada, o)
		if says(t, err, "too long with what you entered"); len(books(t, e.Store)) != 0 {
			t.Fatal("it's there")
		}
	})
}

func books(t *testing.T, db *store.Store) []domain.Runbook {
	t.Helper()
	all, err := db.Runbooks(t.Context())
	must(t, err)
	return all
}
