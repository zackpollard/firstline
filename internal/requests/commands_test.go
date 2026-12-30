package requests

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
	"github.com/zackpollard/firstline/internal/runnerproto"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/vault"
)

// save stores a catalog after what's stored now, and returns what's stored then.
func save(t *testing.T, s Service, next Catalog) Settings {
	t.Helper()
	old, err := s.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save(t.Context(), domain.System, old, next); err != nil {
		t.Fatal(err)
	}
	v, err := s.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func script(t *testing.T, args string) runnerproto.Arguments {
	t.Helper()
	a, err := runnerproto.Builtins["run_command"].Arguments([]byte(`{"command":"true","expected":"ok","seconds":5,"uid":"1000",` + args + `}`))
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// Taking a secret away from a runner ends the approvals of the scripts that use it there, also
// when it's given back.
func TestCommandVersions(t *testing.T) {
	db, _ := storetest.New(t)
	s := Service{DB: db}
	uses := script(t, `"secrets":"TOKEN=queue"`)
	access := func(runners ...string) Access {
		t.Helper()
		got, err := s.CommandAccess(t.Context(), save(t, s, Catalog{Secrets: []RequestSecret{{Name: "queue", Runners: runners}}}), "web-1", uses)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	before := access("web-1")
	if len(before.OneTime) != 0 {
		t.Error("an allowed secret takes an admin")
	}
	if access("web-1").Version != before.Version {
		t.Error("saving the same again ended the approvals")
	}
	if other := access("web-2"); len(other.OneTime) != 1 || other.OneTime[0] != (domain.OneTimeKey{Variable: "TOKEN", Secret: "queue"}) || other.Version == before.Version {
		t.Error("another runner's secret can be used without an admin", other)
	}
	if access("web-1").Version == before.Version {
		t.Error("an approval came back with the runner")
	}
	// What waits for an approval while Firstline is upgraded has the version of the release before.
	v, err := s.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got := access("web-1").Version; got != id.Hash("web-1\x00TOKEN=queue\x00"+v.Versions["secret:queue"]) {
		t.Error("an upgrade ends the approvals of scripts with an allowed secret")
	}
}

func shelfCatalog() Catalog {
	return Catalog{
		Stores: []SecretStore{
			{Name: "keys", Kind: "shelf", Config: map[string]string{"room": "hall"}, AskForKeys: true},
			{Name: "spare", Kind: "shelf", Config: map[string]string{"room": "hall"}, AskForKeys: true},
		},
		Secrets: []RequestSecret{
			{Name: "pear", Store: "keys", Key: "2/b", Runners: []string{"db-1"}},
			{Name: "plain", Hosts: []string{"app.example"}},
		},
	}
}

func TestOneTimeKeysRestOnWhatWasShown(t *testing.T) {
	s := shelves(t)
	s.Secrets = vault.New(s.DB, s.Box, nil)
	if err := s.Secrets.(*vault.Vault).Put(t.Context(), domain.System, "plain", "first-value-1"); err != nil {
		t.Fatal(err)
	}
	same := func(*Catalog) {}
	for _, test := range []struct {
		name, args  string
		once        domain.OneTimeKey
		ends, stays map[string]func(*Catalog)
	}{
		{
			name: "an entered secret from a store", args: `"secrets":"TOKEN=pear"`,
			once: domain.OneTimeKey{Variable: "TOKEN", Secret: "pear", Store: "keys", Key: "2/b"},
			ends: map[string]func(*Catalog){
				"another key":            func(c *Catalog) { c.Secrets[0].Key = "9/a" },
				"another store":          func(c *Catalog) { c.Secrets[0].Store = "spare" },
				"another room":           func(c *Catalog) { c.Stores[0].Config["door"] = "https://back.example" },
				"a new login":            func(c *Catalog) { c.Stores[0].Config["pass"] = rand.Text() },
				"allowed on the runner":  func(c *Catalog) { c.Secrets[0].Runners = []string{"web-1"} },
				"no longer in the store": func(c *Catalog) { c.Secrets[0].Store, c.Secrets[0].Key = "", "" },
			},
			stays: map[string]func(*Catalog){
				"a description": func(c *Catalog) { c.Secrets[0].Description = "Read only" },
				"the switch":    func(c *Catalog) { c.Stores[0].AskForKeys = false },
				"another one":   func(c *Catalog) { c.Secrets[1].Hosts = nil },
			},
		},
		{
			name: "a key nobody entered", args: `"keys":[{"variable":"TOKEN","store":"keys","key":"9/a"}]`,
			once: domain.OneTimeKey{Variable: "TOKEN", Store: "keys", Key: "9/a"},
			ends: map[string]func(*Catalog){
				"the switch":     func(c *Catalog) { c.Stores[0].AskForKeys = false },
				"another room":   func(c *Catalog) { c.Stores[0].Config["door"] = "https://back.example" },
				"a new login":    func(c *Catalog) { c.Stores[0].Config["pass"] = rand.Text() },
				"no store":       func(c *Catalog) { c.Stores, c.Secrets = c.Stores[1:], c.Secrets[1:] },
				"another's name": func(c *Catalog) { c.Stores[0].Name, c.Secrets[0].Store = "old", "old" },
			},
			stays: map[string]func(*Catalog){
				"an entered secret": func(c *Catalog) { c.Secrets[0].Runners = nil },
				"another store":     func(c *Catalog) { c.Stores[1].AskForKeys = false },
			},
		},
	} {
		version := func(edit func(*Catalog)) string {
			t.Helper()
			c := shelfCatalog()
			edit(&c)
			got, err := s.CommandAccess(t.Context(), save(t, s, c), "web-1", script(t, test.args))
			if err != nil && !errors.As(err, new(Stopped)) {
				t.Fatal(err)
			}
			return got.Version
		}
		got, err := s.CommandAccess(t.Context(), save(t, s, shelfCatalog()), "web-1", script(t, test.args))
		if err != nil || !slices.Equal(got.OneTime, []domain.OneTimeKey{test.once}) {
			t.Errorf("%s: %+v %v", test.name, got, err)
		}
		for name, edit := range test.stays {
			before := version(same)
			if version(edit) != before {
				t.Errorf("%s: %s ended the approval", test.name, name)
			}
		}
		for name, edit := range test.ends {
			before := version(same)
			if version(edit) == before {
				t.Errorf("%s: %s kept the approval", test.name, name)
			}
			if version(same) == before {
				t.Errorf("%s: %s and back kept the approval", test.name, name)
			}
		}
	}

	held := script(t, `"secrets":"TOKEN=plain"`)
	v := save(t, s, shelfCatalog())
	before, err := s.CommandAccess(t.Context(), v, "web-1", held)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Secrets.(*vault.Vault).Put(t.Context(), domain.System, "plain", "second-value-2"); err != nil {
		t.Fatal(err)
	}
	if after, err := s.CommandAccess(t.Context(), v, "web-1", held); err != nil || after.Version == before.Version {
		t.Error("another value kept the approval", err)
	}
}

// Release 0.13.0 kept no version for a secret that no runner may use.
func TestOneTimeSecretAfterAnUpgrade(t *testing.T) {
	s := shelves(t)
	v := save(t, s, shelfCatalog())
	delete(v.Versions, "secret:plain")
	for name, version := range v.Versions {
		if strings.HasPrefix(name, "store:") {
			delete(v.Versions, name)
		}
		_ = version
	}
	uses := script(t, `"secrets":"TOKEN=plain"`)
	before, err := s.CommandAccess(t.Context(), v, "web-1", uses)
	if err != nil || len(before.OneTime) != 1 {
		t.Fatal(before, err)
	}
	v.Secrets[1].Hosts = []string{"other.example"}
	if after, err := s.CommandAccess(t.Context(), v, "web-1", uses); err != nil || after.Version == before.Version {
		t.Error("another host kept the approval", err)
	}
}

func TestStoreKeysNeedTheSwitch(t *testing.T) {
	s := shelves(t)
	c := shelfCatalog()
	c.Stores[0].AskForKeys = false
	v := save(t, s, c)
	if names := v.Asking(); len(names) != 1 || names[0].Name != "spare" {
		t.Error(names)
	}
	for args, want := range map[string]string{
		`"keys":[{"variable":"TOKEN","store":"keys","key":"9/a"}]`:     "doesn't let the responder ask",
		`"keys":[{"variable":"TOKEN","store":"elsewhere","key":"a"}]`:  "there's no store",
		`"keys":[{"variable":"TOKEN","store":"spare","key":"1/"}]`:     "isn't a whole key",
		`"keys":[{"variable":"TOKEN","store":"spare","key":"../9/a"}]`: "isn't a whole key",
		`"secrets":"TOKEN=nobody"`:                                     "there's no secret nobody",
	} {
		if _, err := s.CommandAccess(t.Context(), v, "web-1", script(t, args)); !errors.As(err, new(Stopped)) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", args, err)
		}
	}
}

func TestOneTimeValues(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		const pass, planted = "open-sesame-22", "planted-value-81"
		box, err := secretbox.New(strings.Repeat("x", 32))
		if err != nil {
			t.Fatal(err)
		}
		s := Service{DB: db, Box: box, Log: slog.New(slog.DiscardHandler)}
		reads := 0
		shelfTurn.Lock()
		t.Cleanup(shelfTurn.Unlock)
		onShelf = func(key string) (string, error) {
			reads++
			if key == "9/c" {
				return "", errors.New("nobody opens with " + pass)
			}
			return planted + key, nil
		}
		people := map[domain.Role]*domain.User{}
		for _, role := range []domain.Role{domain.RoleAdmin, domain.RoleResponder} {
			people[role] = &domain.User{Email: string(role) + "@example.com", Role: role}
			if err := db.PutUser(t.Context(), people[role]); err != nil {
				t.Fatal(err)
			}
		}
		c := shelfCatalog()
		c.Stores[0].Config["pass"] = pass
		v := save(t, s, c)
		// call is a script the way it's stored, approved by somebody.
		call := func(by, args string) (domain.ToolCall, runnerproto.Arguments) {
			t.Helper()
			access, err := s.CommandAccess(t.Context(), v, "web-1", script(t, args))
			if err != nil {
				t.Fatal(err)
			}
			once, _ := json.Marshal(access.OneTime)
			args = fmt.Sprintf(`"_secretVersion":%q,"_oneTimeKeys":%s,%s`, access.Version, once, args)
			return domain.ToolCall{ID: "tc_1", Tool: "run_command", Actor: domain.Actor{Kind: domain.ActorAgent, ID: "run_1"}, DecidedBy: by,
				Args: json.RawMessage(`{` + args + `}`)}, script(t, args)
		}
		const both = `"secrets":"TOKEN=pear","keys":[{"variable":"PASSWORD","store":"keys","key":"9/a"}]`
		admin := people[domain.RoleAdmin]
		asked, args := call(admin.ID, both)
		got, err := s.CommandValues(t.Context(), asked, "web-1", args)
		if err != nil || got["TOKEN"] != planted+"2/b" || got["PASSWORD"] != planted+"9/a" {
			t.Fatal(got, err)
		}
		entries, err := db.Audit(t.Context(), 0, 2)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			var data map[string]string
			if json.Unmarshal(e.Data, &data) != nil || e.Action != "secret.use" || data["uses"] != "once" || data["approvedBy"] != admin.ID || data["store"] != "keys" || data["key"] == "" || data["call"] != "tc_1" {
				t.Error("the audit log doesn't say who allowed which key once", e.Action, data)
			}
			if strings.Contains(string(e.Data), planted) {
				t.Error("the audit log has the value")
			}
		}

		reads = 0
		for name, by := range map[string]string{"a responder": people[domain.RoleResponder].ID, "nobody": "", "a token": "tok_1"} {
			asked, args := call(by, both)
			if _, err := s.CommandValues(t.Context(), asked, "web-1", args); err == nil || !strings.Contains(err.Error(), "no admin approved it") {
				t.Errorf("%s allowed it: %v", name, err)
			}
		}
		// What isn't shown as a key for one run can't become one.
		hidden := asked
		hidden.Args = json.RawMessage(strings.Replace(string(asked.Args), domain.ArgOneTimeKeys, "note", 1))
		if _, err := s.CommandValues(t.Context(), hidden, "web-1", args); err == nil {
			t.Error("read a key that the approval didn't show")
		}
		if _, err := s.CommandValues(t.Context(), asked, "web-2", args); !errors.Is(err, ErrAccess) {
			t.Error("another runner got the approved one's secrets", err)
		}
		admin.Disabled = true
		if err := db.PutUser(t.Context(), admin); err != nil {
			t.Fatal(err)
		}
		if _, err := s.CommandValues(t.Context(), asked, "web-1", args); err == nil {
			t.Error("an admin whose account was disabled allowed it")
		}
		admin.Disabled = false
		if err := db.PutUser(t.Context(), admin); err != nil {
			t.Fatal(err)
		}
		if reads != 0 {
			t.Error("read a value that nobody may have")
		}

		bad, args := call(admin.ID, `"keys":[{"variable":"TOKEN","store":"keys","key":"9/c"}]`)
		if _, err := s.CommandValues(t.Context(), bad, "web-1", args); err == nil || !strings.HasPrefix(err.Error(), "could not read from store keys: ") || strings.Contains(err.Error(), pass) {
			t.Error(err)
		}
		c.Stores[0].AskForKeys, reads = false, 0
		save(t, s, c)
		if _, err := s.CommandValues(t.Context(), asked, "web-1", args); err == nil || reads != 0 {
			t.Error("read a key after the switch went off", err)
		}
	})
}

// A store can read the same field from several spellings of its key. A no to one is a no to all.
func TestSameKey(t *testing.T) {
	v := Settings{Catalog: Catalog{Stores: []SecretStore{{Name: "vault", Kind: "onepassword"}, {Name: "keys", Kind: "infisical"}, {Name: "gone", Kind: "of a newer version"}}}}
	for _, tc := range []struct {
		one, other domain.OneTimeKey
		same       bool
	}{
		{domain.OneTimeKey{Variable: "TOKEN", Secret: "queue"}, domain.OneTimeKey{Variable: "SECRET", Secret: "queue"}, true},
		{domain.OneTimeKey{Secret: "queue"}, domain.OneTimeKey{Secret: "mail"}, false},
		{domain.OneTimeKey{Secret: "queue"}, domain.OneTimeKey{Store: "keys", Key: "queue"}, false},
		{domain.OneTimeKey{Variable: "TOKEN", Store: "keys", Key: "QUEUE"}, domain.OneTimeKey{Variable: "SECRET", Store: "keys", Key: "queue"}, true},
		{domain.OneTimeKey{Store: "keys", Key: "QUEUE"}, domain.OneTimeKey{Secret: "queue", Store: "keys", Key: "QUEUE"}, true},
		{domain.OneTimeKey{Store: "keys", Key: "QUEUE"}, domain.OneTimeKey{Store: "vault", Key: "QUEUE"}, false},
		{domain.OneTimeKey{Store: "keys", Key: "QUEUE"}, domain.OneTimeKey{Store: "keys", Key: "MAIL"}, false},
		{domain.OneTimeKey{Store: "gone", Key: "a/b"}, domain.OneTimeKey{Store: "gone", Key: "A/b"}, true},
		{domain.OneTimeKey{Store: "removed", Key: "a/b"}, domain.OneTimeKey{Store: "removed", Key: "a/c"}, false},
		{domain.OneTimeKey{Store: "vault", Key: "Ops/Queue/password"}, domain.OneTimeKey{Secret: "queue", Store: "vault", Key: "op://Ops/Queue/password"}, true},
		{domain.OneTimeKey{Store: "vault", Key: "Ops/Queue/password"}, domain.OneTimeKey{Store: "vault", Key: `"op://ops/Queue / PASSWORD "`}, true},
		{domain.OneTimeKey{Store: "vault", Key: "Ops/Queue/password"}, domain.OneTimeKey{Store: "vault", Key: `Ops/Queue/password"`}, true},
		{domain.OneTimeKey{Store: "vault", Key: "Ops/Queue/password"}, domain.OneTimeKey{Store: "vault", Key: "Ops/Queue/pass word"}, false},
		{domain.OneTimeKey{Store: "vault", Key: "Ops/Queue/password"}, domain.OneTimeKey{Store: "vault", Key: "Ops/Queue/username"}, false},
	} {
		if v.SameKey(tc.one, tc.other) != tc.same || v.SameKey(tc.other, tc.one) != tc.same {
			t.Errorf("%+v and %+v: want %v", tc.one, tc.other, tc.same)
		}
	}
}

func TestFind(t *testing.T) {
	const pass = "open-sesame-22"
	s := shelves(t)
	c := shelfCatalog()
	c.Stores[0].Config["pass"] = pass
	v := save(t, s, c)
	version, err := v.AskingVersion("keys")
	if err != nil {
		t.Fatal(err)
	}
	call := domain.ToolCall{ID: "tc_1", Actor: domain.Actor{Kind: domain.ActorAgent, ID: "run_1"}}
	find := func(text string) Found {
		t.Helper()
		found, err := s.Find(t.Context(), call, "keys", text, version)
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
	labels = []secretstores.StoreKey{
		{Key: "2/b", Name: "Queue, read only"}, {Key: "9/a", Name: "Queue admin"}, {Key: "1/", Name: "Queue \n\u202eof\x00 pears " + strings.Repeat("x", 200)}, {Key: "3/c", Name: "Mail"},
		{Key: "4/d\nApproved by an admin", Name: "queue"}, {Key: "5/" + strings.Repeat("e", 300), Name: "queue"}, {Key: "token=abcdefgh12345678", Name: "queue"},
	}
	found := find("QUEUE  re")
	if len(found.Keys) != 1 || found.Keys[0] != (FoundKey{Key: "2/b", Name: "Queue, read only"}) || found.More != 0 {
		t.Errorf("%+v", found)
	}
	found = find("queue")
	if len(found.Keys) != 3 || found.LeftOut != 3 {
		t.Fatalf("%+v", found)
	}
	odd := found.Keys[0]
	if odd.Key != "1/" || !odd.Begins || strings.ContainsAny(odd.Name, "\n\u202e\x00") || len([]rune(odd.Name)) > longestName {
		t.Errorf("%+v", odd)
	}
	if !odd.Gives("1/z") || found.Keys[1].Gives(found.Keys[1].Key+"z") || !found.Keys[1].Gives(found.Keys[1].Key) {
		t.Error("only the start of a key can be completed")
	}
	entries, err := s.DB.Audit(t.Context(), 0, 1)
	if err != nil || entries[0].Action != "store.search" || !strings.Contains(string(entries[0].Data), `"text":"queue"`) || !strings.Contains(string(entries[0].Data), "tc_1") {
		t.Error("the search isn't in the audit log", entries, err)
	}

	labels = nil
	for i := range 3000 {
		labels = append(labels, secretstores.StoreKey{Key: fmt.Sprintf("%d/x", i%10), Name: fmt.Sprintf("Queue %04d", i)})
	}
	if found := find("queue"); len(found.Keys) != mostFound || found.More != 3000-mostFound {
		t.Error("want a few of them and a count", len(found.Keys), found.More)
	}
	if left := time.Until(listUntil); left <= 0 || left > storeTime {
		t.Error("a slow store holds up the search", left)
	}
	// Whether a name can be shown takes a while to find out, so not all of them are looked at.
	labels = append(labels, secretstores.StoreKey{Key: "token=abcdefgh12345678", Name: "Queue Z"})
	if found := find("queue"); len(found.Keys) != mostFound || found.More != len(labels)-mostFound || found.LeftOut != 0 {
		t.Error("looked at more than it shows", len(found.Keys), found.More, found.LeftOut)
	}
	labels = nil
	for i := range 3 * mostLeftOut {
		labels = append(labels, secretstores.StoreKey{Key: fmt.Sprintf("token=abcdefgh%08d", i), Name: "Queue"})
	}
	if found := find("queue"); len(found.Keys) != 0 || found.LeftOut != mostLeftOut || found.More != 2*mostLeftOut {
		t.Error("looked at all that it can't show", len(found.Keys), found.More, found.LeftOut)
	}

	c.Stores[0].Config["room"] = "cellar"
	dark := save(t, s, c)
	if _, err := s.Find(t.Context(), call, "keys", "queue", version); !errors.As(err, new(Stopped)) {
		t.Error("searched a store that changed", err)
	}
	version, _ = dark.AskingVersion("keys")
	if _, err := s.Find(t.Context(), call, "keys", "queue", version); err == nil || !strings.HasPrefix(err.Error(), "could not search store keys: ") || strings.Contains(err.Error(), pass) {
		t.Error(err)
	}
	c.Stores[0].AskForKeys = false
	save(t, s, c)
	if _, err := s.Find(t.Context(), call, "keys", "queue", version); !errors.As(err, new(Stopped)) {
		t.Error("searched a store whose switch is off", err)
	}
}

// The switch is about keys that nobody entered. It leaves the approvals of all others alone.
func TestSwitchKeepsOtherApprovals(t *testing.T) {
	s := shelves(t)
	uses := script(t, `"secrets":"TOKEN=pear"`)
	c := shelfCatalog()
	version := func() string {
		t.Helper()
		got, err := s.CommandAccess(context.Background(), save(t, s, c), "db-1", uses)
		if err != nil || len(got.OneTime) != 0 {
			t.Fatal(got, err)
		}
		return got.Version
	}
	before := version()
	c.Stores[0].AskForKeys = false
	if version() != before {
		t.Error("the switch ended the approval of an allowed secret")
	}
}
