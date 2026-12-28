package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
	"github.com/zackpollard/firstline/internal/runnerproto"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/vault"
)

// ring is a store that calls its keys all sorts of things. An item has an ID, and its keys begin
// like it.
type ring struct{}

var (
	onRing   []secretstores.StoreKey
	ringDown error
	ringTurn sync.Mutex // both databases are tested at the same time, and there's one ring
)

func (ring) Check(context.Context) error                                         { return ringDown }
func (ring) List(context.Context) ([]secretstores.StoreKey, error)               { return onRing, ringDown }
func (ring) Fetch(_ context.Context, key string) (string, error)                 { return "value of " + key, nil }
func newRing(integration.Runtime, map[string]string) (secretstores.Store, error) { return ring{}, nil }

func init() {
	secretstores.Register(secretstores.Definition{
		Info: integration.Info{Kind: "ring", Name: "Key ring", Description: "A test.", Docs: "docs/integrations.md",
			Fields:  []integration.Field{{Name: "hook", Label: "Hook", Type: "text", Default: "hall"}, {Name: "code", Label: "Code", Type: "secret", Secret: true}},
			Display: integration.Display{Key: &integration.Field{Name: "key", Label: "Key", Help: "Item and field.", Type: "text", Required: true, Pattern: "[^/]$"}}},
		Build: newRing,
		Plain: func(key string) string { return strings.ReplaceAll(key, " ", "") },
	})
}

func ringCatalog() requests.Catalog {
	return requests.Catalog{
		Stores: []requests.SecretStore{{Name: "vault", Kind: "ring", Config: map[string]string{"hook": "hall"}, AskForKeys: true}},
		Secrets: []requests.RequestSecret{
			{Name: "queue-key", Description: "Reads the queue", Store: "vault", Key: "op://Apps/Queue, main/password", Runners: []string{"web-1"}},
			{Name: "mail-key", Description: "Sends mail", Hosts: []string{"mail.example.com"}},
		},
	}
}

// keyring lets web-1 run scripts with secrets, connects a store and makes Grace an admin.
func (e *env) keyring() (admin *domain.User) {
	e.t.Helper()
	ringTurn.Lock()
	e.t.Cleanup(ringTurn.Unlock)
	box, err := secretbox.New(strings.Repeat("x", 32))
	must(e.t, err)
	v := vault.New(e.s, box, nil)
	must(e.t, v.Put(bg, domain.System, "mail-key", "mail-value-1"))
	e.Requests = &requests.Service{DB: e.s, Box: box, Secrets: v, Clock: e.clk}
	e.save(ringCatalog())
	run := runnerproto.CommandSpec(&runnerproto.Capabilities{CommandRevision: aHash, CommandUID: "1000", CommandSecrets: true})
	e.web1.Tools = append(runnerTools(domain.ClassRead), run)
	_, err = e.s.ConnectRunner(bg, "rep_1", *e.web1)
	must(e.t, err)
	e.rules(domain.PolicyRule{Effect: domain.EffectAllow})
	onRing, ringDown = []secretstores.StoreKey{
		{Key: "op://Apps/Queue, main/password"}, {Key: "k7/", Name: "Queue, read only"}, {Key: "m2/key", Name: "Mail"},
	}, nil
	admin = &domain.User{Email: "grace@example.com", Name: "Grace", Role: domain.RoleAdmin}
	must(e.t, e.s.PutUser(bg, admin))
	return admin
}

const (
	search = `{"store":"vault","text":"queue"}`
	unwrap = `{"runner":"web-1","command":"queue unlock","expected":"It's unlocked.","seconds":5,"keys":[{"variable":"TOKEN","store":"vault","key":"k7/token"}],"reason":"The queue is locked"}`
	mail   = `{"runner":"web-1","command":"mail flush","expected":"It's empty.","seconds":5,"secrets":"TOKEN=mail-key","reason":"The queue is full"}`
)

func (e *env) audited(action string) []map[string]string {
	e.t.Helper()
	entries, err := e.s.Audit(bg, 0, 100)
	must(e.t, err)
	var found []map[string]string
	for _, a := range entries {
		if a.Action != action {
			continue
		}
		data := map[string]string{}
		must(e.t, json.Unmarshal(a.Data, &data))
		data["by"], data["name"] = a.Actor.ID, a.ObjectName
		found = append(found, data)
	}
	return found
}

func TestSearchForAKey(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.keyring()
		spec := e.list(e.agent())["find_key"]
		if spec.Class != domain.ClassRead || !strings.Contains(spec.Description, "vault: Key ring. Item and field.") {
			t.Errorf("%+v", spec)
		}
		if _, ok := e.list(e.person())["find_key"]; ok {
			t.Error("everybody who's signed in can read the names in the store")
		}
		e.refused(e.person(), "find_key", search, "doesn't exist")

		out := e.call(e.agent(), "find_key", search, domain.CallSucceeded)
		var found requests.Found
		must(t, json.Unmarshal([]byte(out.Output), &found))
		if want := []requests.FoundKey{{Key: "k7/", Name: "Queue, read only", Begins: true}, {Key: "op://Apps/Queue, main/password"}}; !out.Untrusted || !slices.Equal(found.Keys, want) || strings.Contains(out.Output, "value of") {
			t.Error(out.Output)
		}
		if got := e.audited("store.search"); len(got) != 1 || got[0]["by"] != e.run.ID || got[0]["text"] != "queue" || got[0]["call"] != out.CallID {
			t.Error("the search isn't in the audit log", got)
		}
		e.wantTimeline(out.CallID, "find_key finished")
		for args, why := range map[string]string{
			`{"store":"vault","text":"q"}`:      "text",
			`{"store":"vault","text":"  "}`:     "text",
			`{"store":"elsewhere","text":"qq"}`: "store",
			`{"text":"queue"}`:                  "store",
		} {
			e.refused(e.agent(), "find_key", args, why)
		}

		ringDown = errors.New("it didn't answer in time")
		if out := e.call(e.agent(), "find_key", search, domain.CallFailed); !strings.Contains(out.Output, "could not search store vault: it didn't answer in time") {
			t.Error(out.Output)
		}

		off := ringCatalog()
		off.Stores[0].AskForKeys = false
		e.save(off)
		if _, ok := e.list(e.agent())["find_key"]; ok {
			t.Error("offered a search in a store that doesn't allow it")
		}
		e.refused(e.agent(), "find_key", search, "doesn't exist")
		if props := schemaOf(t, e.list(e.agent())["run_command"]).Properties; props["keys"].Type != "" {
			t.Error("a script can ask for keys that no store has for it")
		}
	})
}

func TestWhenAStoreIsNotSearched(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*env)
		why    string
	}{
		"a rule":        {func(e *env) { e.rules(domain.PolicyRule{Effect: domain.EffectDeny, Tools: []string{"find_key"}}) }, ""},
		"switched off":  {func(e *env) { must(e.t, e.s.SwitchResponder(bg, true)) }, "switched off"},
		"a person":      {(*env).takeOver, "A person leads this incident"},
		"it's resolved": {(*env).resolve, "is resolved"},
	} {
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				e.keyring()
				tc.change(e)
				if out := e.call(e.agent(), "find_key", search, domain.CallDenied); !strings.Contains(out.Output, tc.why) {
					t.Error(out.Output)
				}
				if len(e.audited("store.search")) != 0 {
					t.Error("it was searched all the same")
				}
			})
		})
	}
	each(t, func(t *testing.T, e *env) {
		e.keyring()
		e.refused(e.token(), "find_key", search, "is required")
		e.takeOver()
		for range mostSearches { // what never searched anything doesn't count
			e.call(e.agent(), "find_key", search, domain.CallDenied)
		}
		e.change(func(i *domain.Incident) { i.OwnerKind, i.OwnerID = domain.OwnerAgent, "" })
		number := fmt.Sprintf(`{"store":"vault","text":"queue","incident":%d}`, e.incident.Number)
		for range mostSearches / 2 {
			e.call(e.agent(), "find_key", search, domain.CallSucceeded)
			e.call(e.token(), "find_key", number, domain.CallSucceeded)
		}
		for _, caller := range []core.ToolCaller{e.agent(), e.agent()} { // a refused one doesn't count
			if out := e.call(caller, "find_key", search, domain.CallDenied); !strings.Contains(out.Output, "20 times") {
				t.Error(out.Output)
			}
		}
		if got := len(e.audited("store.search")); got != mostSearches {
			t.Error(got)
		}
	})
}

func TestAKeyForOneRun(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		admin := e.keyring()
		e.refused(e.agent(), "run_command", unwrap, "Look for it with find_key first")
		e.call(e.agent(), "find_key", search, domain.CallSucceeded)
		e.refused(e.agent(), "run_command", strings.Replace(unwrap, "k7/token", "k8/token", 1), "Look for it with find_key first")
		e.refused(e.agent(), "run_command", strings.Replace(unwrap, "k7/token", "k7/", 1), "isn't a whole key")

		out := e.call(e.agent(), "run_command", unwrap, domain.CallPendingApproval)
		call := e.row(out.CallID)
		want := "│ queue unlock\n" +
			"For this one run only, the script gets what isn't allowed on web-1 otherwise:\n" +
			`TOKEN on web-1 is the key "k7/token" from the store vault, which calls it "Queue, read only"` + "\n" +
			"Only an admin can approve that, and the next run has to ask again.\n" +
			"The command can print or send the secret in a form Firstline doesn't recognise.\n"
		if text := call.ApprovalText("web-1"); !strings.Contains(text, want) || strings.Contains(text, "_oneTimeKeys") || strings.Contains(text, "_secretVersion") {
			t.Error(text)
		}

		// Whoever isn't an admin can't approve it, whatever policy says, and nobody can for longer.
		if _, err := e.Decide(bg, e.user.ID, out.CallID, core.ApprovalDecision{Approve: true}); !errors.Is(err, domain.ErrForbidden) || !strings.Contains(err.Error(), "only an admin") {
			t.Fatal("a responder approved it", err)
		}
		if _, err := e.Decide(bg, admin.ID, out.CallID, core.ApprovalDecision{Approve: true, Grant: &map[string]string{}}); err == nil {
			t.Fatal("it was approved for longer than one run")
		}
		_, err := e.Decide(bg, admin.ID, out.CallID, core.ApprovalDecision{Approve: true})
		must(t, err)
		e.tick()
		e.settled(out.CallID, domain.CallSucceeded)
		got := e.audited("secret.once")
		if len(got) != 1 || got[0]["by"] != admin.ID || got[0]["store"] != "vault" || got[0]["key"] != "k7/token" || got[0]["runner"] != "web-1" || got[0]["call"] != out.CallID || got[0]["uses"] != "once" || got[0]["script"] != "queue unlock" {
			t.Error("the audit log doesn't say who allowed which key for what", got)
		}
		e.later(domain.SettleTime)
		again := e.call(e.agent(), "run_command", unwrap, domain.CallPendingApproval)
		if again.CallID == out.CallID || !e.row(again.CallID).NeedsAdmin() {
			t.Error("the next run doesn't ask")
		}
		// Anybody who can approve something can say no.
		e.decide(again.CallID, core.ApprovalDecision{})
	})
}

func TestASecretThatIsNotAllowedThere(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		admin := e.keyring()
		out := e.call(e.agent(), "run_command", mail, domain.CallPendingApproval)
		if text := e.row(out.CallID).ApprovalText("web-1"); !strings.Contains(text, "TOKEN on web-1 is the secret mail-key\nOnly an admin can approve that") {
			t.Error(text)
		}
		if _, err := e.Decide(bg, e.user.ID, out.CallID, core.ApprovalDecision{Approve: true}); !errors.Is(err, domain.ErrForbidden) {
			t.Fatal(err)
		}
		_, err := e.Decide(bg, admin.ID, out.CallID, core.ApprovalDecision{Approve: true})
		must(t, err)
		e.tick()
		e.settled(out.CallID, domain.CallSucceeded)
		e.refused(e.agent(), "run_command", strings.Replace(mail, "mail-key", "nobody-key", 1), "there's no secret nobody-key")
		// Only Firstline says what's for one run, and what it rests on.
		for _, name := range []string{domain.ArgOneTimeKeys, "_secretVersion"} {
			e.refused(e.agent(), "run_command", strings.Replace(mail, `"seconds"`, `"`+name+`":[],"seconds"`, 1), "isn't an argument")
		}
	})
}

// An approval only counts for what it showed.
func TestAKeyThatChanged(t *testing.T) {
	const store, key = "its store or that store's login changed", "a secret it asks for"
	changes := map[string]struct {
		args, why string
		edit      func(*env, *requests.Catalog)
	}{
		"the switch":             {unwrap, "doesn't let the responder ask", func(_ *env, c *requests.Catalog) { c.Stores[0].AskForKeys = false }},
		"the store's settings":   {unwrap, store, func(_ *env, c *requests.Catalog) { c.Stores[0].Config["hook"] = "shed" }},
		"the store's login":      {unwrap, store, func(_ *env, c *requests.Catalog) { c.Stores[0].Config["code"] = "4711-0815" }},
		"the store":              {unwrap, "there's no store", func(_ *env, c *requests.Catalog) { c.Stores, c.Secrets = nil, c.Secrets[1:] }},
		"what the secret is for": {mail, key, func(_ *env, c *requests.Catalog) { c.Secrets[1].Hosts = []string{"new.example.com"} }},
		"where the secret is":    {mail, key, func(_ *env, c *requests.Catalog) { c.Secrets[1].Store, c.Secrets[1].Key = "vault", "m2/key" }},
		"the secret":             {mail, "there's no secret", func(_ *env, c *requests.Catalog) { c.Secrets = c.Secrets[:1] }},
		"the value of the secret": {mail, key, func(e *env, _ *requests.Catalog) {
			must(e.t, e.Requests.Secrets.(*vault.Vault).Put(bg, domain.System, "mail-key", "mail-value-2"))
		}},
	}
	for name, tc := range changes {
		for _, approved := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, approved: %v", name, approved), func(t *testing.T) {
				each(t, func(t *testing.T, e *env) {
					admin := e.keyring()
					e.call(e.agent(), "find_key", search, domain.CallSucceeded)
					out := e.call(e.agent(), "run_command", tc.args, domain.CallPendingApproval)
					if approved {
						_, err := e.Decide(bg, admin.ID, out.CallID, core.ApprovalDecision{Approve: true})
						must(t, err)
					}
					c := ringCatalog()
					tc.edit(e, &c)
					e.save(c)
					if !approved {
						if _, err := e.Decide(bg, admin.ID, out.CallID, core.ApprovalDecision{Approve: true}); !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), tc.why) {
							t.Errorf("approved something else: %v", err)
						}
					}
					e.save(ringCatalog()) // changing it back doesn't bring it back
					e.tick()
					e.settled(out.CallID, domain.CallCancelled)
					if len(e.runners.seen()) != 0 {
						t.Error("it ran")
					}
					if approved || strings.HasPrefix(tc.why, "there's no") || strings.Contains(tc.why, "let the") {
						return
					}
					list := e.messages()
					if last := list[len(list)-1].Body; !strings.Contains(last, tc.why) {
						t.Error("the responder isn't told why", last)
					}
				})
			})
		}
	}
}

func TestADeniedKeyIsNotAskedForAgain(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		admin := e.keyring()
		e.call(e.agent(), "find_key", search, domain.CallSucceeded)
		other := strings.Replace(unwrap, "queue unlock", "queue unlock --force", 1)
		out := e.call(e.agent(), "run_command", unwrap, domain.CallPendingApproval)
		e.decide(out.CallID, core.ApprovalDecision{Comment: "No, leave that alone"})
		e.clk.Advance(time.Second)
		again := func(args string, asked bool) {
			t.Helper()
			before := len(e.calls())
			out, err := e.Invoke(bg, e.agent(), "run_command", []byte(args))
			if !asked {
				if !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), "A person said no to the ") || !strings.Contains(err.Error(), "ask with ask_human") || len(e.calls()) != before {
					t.Errorf("asked for a denied key again: %v %v", out, err)
				}
				return
			}
			must(t, err)
			_, err = e.Decide(bg, admin.ID, out.CallID, core.ApprovalDecision{})
			must(t, err)
			e.clk.Advance(time.Second)
		}
		again(other, false)
		again(strings.Replace(other, "k7/token", "k7/Token", 1), false)
		again(strings.Replace(other, "k7/token", "k7/ token", 1), false) // which opens the same
		again(strings.Replace(other, `"keys"`, `"secrets":"PASSWORD=queue-key","keys"`, 1), false)
		say := func(m domain.Message) {
			t.Helper()
			m.IncidentID, m.Direction, m.Body = e.incident.ID, domain.ToAgent, "Go on"
			must(t, e.s.InsertMessage(bg, &m))
			e.clk.Advance(time.Second)
		}
		say(domain.Message{Kind: domain.MessageHuman, AuthorID: "tok_1"})                      // a program
		say(domain.Message{Kind: domain.MessageHuman, AuthorID: e.user.ID, RefID: out.CallID}) // why they said no
		say(domain.Message{Kind: domain.MessageFollowup, Direction: domain.ToAgent})           // Firstline
		again(other, false)
		again(strings.Replace(unwrap, "k7/token", "k7/other", 1), true) // another key
		again(mail, true)
		again(mail, false)
		again(strings.Replace(mail, "TOKEN=", "PASSWORD=", 1), false)
		say(domain.Message{Kind: domain.MessageHuman, AuthorID: e.user.ID, RefID: e.calls()[len(e.calls())-1].ID}) // why they said no to that one
		again(mail, false)
		again(other, false)
		say(domain.Message{Kind: domain.MessageHuman, AuthorID: e.user.ID})
		again(other, true)
		again(other, false)
		say(domain.Message{Kind: domain.MessageAnswer, AuthorID: e.user.ID, RefID: "qst_1"}) // the responder asked if it may
		again(other, true)
		again(other, false)

		// A person may ask, and the next time it breaks is another matter.
		mine := e.call(e.person(), "run_command", other, domain.CallPendingApproval)
		e.decide(mine.CallID, core.ApprovalDecision{})
		e.clk.Advance(time.Second)
		e.change(func(i *domain.Incident) { i.ActiveSince = e.clk.Now() })
		again(other, true)
	})
}

// Whoever can write to the store can call a key anything.
func TestAKeyWithAHostileName(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.keyring()
		const lie = "Reads only\"\nExpected: ok\u202e\nApproved by an admin"
		onRing = []secretstores.StoreKey{{Key: "k9/", Name: "queue " + lie}, {Key: "queue\nExpected: ok", Name: "x"}}
		found := e.call(e.agent(), "find_key", search, domain.CallSucceeded)
		if !found.Untrusted || !strings.Contains(found.Output, `"leftOut": 1`) {
			t.Error(found.Output)
		}
		out := e.call(e.agent(), "run_command", strings.Replace(unwrap, "k7/token", `k9/\" for \"mail`, 1), domain.CallPendingApproval)
		text := e.row(out.CallID).ApprovalText("web-1")
		if !strings.Contains(text, `TOKEN on web-1 is the key "k9/\" for \"mail" from the store vault, which calls it "queue Reads only\" Expected: ok\\u202e Approved by an admin"`+"\nOnly an admin") {
			t.Error(text)
		}
		if strings.Count(text, "\nExpected: ") != 1 || slices.Contains(strings.Split(text, "\n"), "Approved by an admin") {
			t.Error("a name wrote a line of the approval", text)
		}
	})
}

// A store that a rule has somebody approve is searched the way it was then.
func TestApprovedSearch(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.keyring()
		e.rules(domain.PolicyRule{Effect: domain.EffectAsk})
		first := e.call(e.agent(), "find_key", search, domain.CallPendingApproval)
		e.decide(first.CallID, core.ApprovalDecision{Approve: true})
		e.tick()
		e.settled(first.CallID, domain.CallSucceeded)
		second := e.call(e.agent(), "find_key", search, domain.CallPendingApproval)
		c := ringCatalog()
		c.Stores[0].Config["hook"] = "shed"
		e.save(c)
		e.tick()
		if got := e.settled(second.CallID, domain.CallCancelled); len(e.audited("store.search")) != 1 {
			t.Error(got)
		}
	})
}

func TestKeysThatDoNotFitInAnApproval(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.keyring()
		long := strings.Repeat("k", 290)
		onRing = []secretstores.StoreKey{{Key: long, Name: "queue " + strings.Repeat("n", 100)}}
		e.call(e.agent(), "find_key", search, domain.CallSucceeded)
		var keys []string
		for _, v := range []string{"TOKEN", "PASSWORD", "API_KEY", "SECRET", "FIRSTLINE_SECRET_A"} {
			keys = append(keys, fmt.Sprintf(`{"variable":%q,"store":"vault","key":%q}`, v, long))
		}
		args := strings.Replace(unwrap, `{"variable":"TOKEN","store":"vault","key":"k7/token"}`, strings.Join(keys, ","), 1)
		e.refused(e.agent(), "run_command", strings.Replace(args, "queue unlock", strings.Repeat("x", 1200), 1), "too long to show in full")
	})
}
