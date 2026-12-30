package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/plugin/content"
	"github.com/zackpollard/firstline/internal/plugin/file"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

const kind = "acme.lockers"

// shop is a replica that runs plugins' code, beside the service that they ask. A process has one list of
// providers, so there can't be two of these at once.
type shop struct {
	*env
	db    *store.Store
	clk   *clock.Fake
	named requests.Service // with what the server gives it
	url   string
	said  atomic.Pointer[string] // the login that the service takes
}

func inShop(t *testing.T, fn func(t *testing.T, e *shop)) {
	t.Helper()
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		alone(t)
		must(t, db.EnsureBuiltinSource(t.Context()))
		e := newShop(t, db, clk)
		must(t, e.AllowUnlocked(t.Context(), ada, true)) // a test binary with cgo can't lock itself
		fn(t, e)
	})
}

var shops sync.Mutex

func alone(t *testing.T) {
	shops.Lock()
	t.Cleanup(shops.Unlock)
}

func newShop(t *testing.T, db *store.Store, clk *clock.Fake) *shop {
	t.Helper()
	e := &shop{env: replica(t, db, clk), db: db, clk: clk}
	e.start()
	e.accept(login)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Header.Get("Authorization") != "Bearer "+*e.said.Load():
			w.WriteHeader(401)
		case r.URL.Path == "/me":
			fmt.Fprint(w, "{}")
		case r.URL.Path == "/lockers":
			fmt.Fprint(w, `[{"number":"12","label":"Cellar door"},{"number":"13","label":"Roof"}]`)
		case r.URL.Path == "/lockers/12":
			fmt.Fprint(w, `{"secret":"in the cellar"}`)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	e.url = srv.URL
	return e
}

// start gives the replica a new process, as after a restart.
func (e *shop) start() {
	e.t.Helper()
	if e.Code != nil {
		e.Code.Close()
	}
	e.Code = NewCode("rep_"+e.t.Name(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	e.t.Cleanup(e.Code.Close)
	e.named = e.Requests
	e.named.Plugin = e.Running
}

func (e *shop) accept(login string) { e.said.Store(&login) }

// lockers is the example, with some changes.
func lockers(t testing.TB, version string, changes ...func(*file.File)) string {
	t.Helper()
	raw, err := os.ReadFile("../file/testdata/1/code/lockers-1.0.0.json")
	must(t, err)
	var f file.File
	must(t, json.Unmarshal(raw, &f))
	f.Version = version
	for _, change := range changes {
		change(&f)
	}
	raw, err = json.MarshalIndent(f, "", "  ")
	must(t, err)
	return string(raw)
}

func (e *shop) order(raw string) Order {
	e.t.Helper()
	v := e.look(raw)
	return Order{File: raw, SHA256: v.SHA256, Agreement: v.Agreement, Origin: "lockers.json"}
}

func (e *shop) install(raw string) *Detail {
	e.t.Helper()
	d, err := e.Install(e.t.Context(), ada, e.order(raw))
	must(e.t, err)
	return d
}

func (e *shop) update(raw string) *Detail {
	e.t.Helper()
	now, err := e.Get(e.t.Context(), "acme")
	must(e.t, err)
	d, err := e.Update(e.t.Context(), ada, "acme", now.SHA256, e.order(raw))
	must(e.t, err)
	return d
}

// save sets the plugin's store up, with a login if there's one to give.
func (e *shop) save(login string) error {
	e.t.Helper()
	config := map[string]string{"address": e.url}
	if login != "" {
		config["token"] = login
	}
	v := e.catalog()
	next := v.Catalog
	next.Stores = []requests.SecretStore{{Name: "keys", Kind: kind, Config: config}}
	next.Secrets = []requests.RequestSecret{{Name: "cellar", Store: "keys", Key: "12", Hosts: []string{"api.example.com"}}}
	_, err := e.Requests.Save(e.t.Context(), ada, v, next)
	return err
}

// test is what somebody reads after they press Test login.
func (e *shop) test() string {
	e.t.Helper()
	keys, err := e.named.Test(e.t.Context(), ada, "keys")
	if err != nil {
		return err.Error()
	}
	var out []string
	for _, k := range keys {
		out = append(out, k.Key)
	}
	return strings.Join(out, " ")
}

func (e *shop) works(want string) {
	e.t.Helper()
	if got := e.test(); got != want {
		e.t.Fatalf("got %q, want %q", got, want)
	}
}

func (e *shop) detail() *Detail {
	e.t.Helper()
	d, err := e.Get(e.t.Context(), "acme")
	must(e.t, err)
	return d
}

const (
	gone    = `no plugin here has the secret store "acme.lockers"`
	entered = "enter its login again"
)

// The whole life of a plugin's store: install, use, update, back, off, on, remove, and the same one again.
func TestTheLifeOfAStore(t *testing.T) {
	inShop(t, func(t *testing.T, e *shop) {
		ctx := t.Context()
		first := lockers(t, "1.0.0")
		v := e.look(first)
		if len(v.Provides) != 1 || v.Provides[0] != (Provided{file.SecretStore, kind, "Acme lockers", "Secrets in lockers with a number."}) || v.CannotRun != "" || len(v.Uses) != 0 {
			t.Fatalf("%+v", v)
		}
		if secretstores.Providers.Known(kind) {
			t.Fatal("looking at it provided it")
		}
		if err := e.save(login); err == nil || !strings.Contains(err.Error(), gone) {
			t.Fatal(err)
		}
		e.install(first)
		must(t, e.save(login))
		e.works("12 13")
		if d := e.detail(); len(d.Uses) != 1 || d.Uses[0] != (Use{Family: file.SecretStore, Kind: kind, Name: "keys", login: true}) || d.Problem != "" {
			t.Fatalf("%+v", d.Uses)
		}

		// An update keeps the login, and only the new version runs.
		loud := func(f *file.File) {
			f.Code = strings.Replace(f.Code, "it refused. Check the token", "the second version says no", 1)
		}
		second := lockers(t, "1.1.0", loud)
		e.update(second)
		e.works("12 13")
		e.accept("another-login")
		e.works("could not sign in to store keys: Acme lockers: the second version says no")
		d := e.detail()
		if _, err := e.Back(ctx, ada, "acme", d.SHA256, d.BeforeSHA256); err != nil {
			t.Fatal(err)
		}
		e.works("could not sign in to store keys: Acme lockers: it refused. Check the token")
		e.accept(login)
		e.works("12 13")

		must(t, e.Enable(ctx, ada, "acme", false))
		if e.works("Acme lockers is switched off under Settings, Plugins"); secretstores.Providers.Known(kind) {
			t.Fatal("somebody can still choose it")
		}
		// Whatever else is saved leaves it alone.
		v2 := e.catalog()
		if _, err := e.Requests.Save(ctx, ada, v2, v2.Catalog); err != nil {
			t.Fatal(err)
		}
		must(t, e.Enable(ctx, ada, "acme", true))
		e.works("12 13")

		if _, err := e.Remove(ctx, ada, "acme", e.digest(), nil); err != nil {
			t.Fatal(err)
		}
		e.works(gone)
		// Whoever looks at it again hears what's still there from before. The very same file takes that up.
		v = e.look(first)
		if v.Earlier == nil || !v.Earlier.Same || v.Earlier.Version != "1.0.0" || !v.Earlier.At.Equal(e.clk.Now()) || len(v.Uses) != 1 || v.Uses[0].Again {
			t.Fatalf("%+v %+v", v.Earlier, v.Uses)
		}
		e.install(first)
		e.works("12 13")

		// Another file with the ID doesn't, however much it looks like the old one.
		if _, err := e.Remove(ctx, ada, "acme", e.digest(), nil); err != nil {
			t.Fatal(err)
		}
		if v = e.look(second); v.Earlier == nil || v.Earlier.Same || len(v.Uses) != 1 || !v.Uses[0].Again || v.Uses[0].Gone {
			t.Fatalf("%+v %+v", v.Earlier, v.Uses)
		}
		e.install(second)
		e.works(entered)
		if d := e.detail(); !d.Uses[0].Again {
			t.Fatalf("%+v", d.Uses)
		}
		must(t, e.save(login))
		e.works("12 13")

		// Once nothing uses it, nothing of it is kept.
		next := e.catalog()
		next.Stores, next.Secrets = nil, nil
		if _, err := e.Requests.Save(ctx, ada, e.catalog(), next.Catalog); err != nil {
			t.Fatal(err)
		}
		if _, err := e.Remove(ctx, ada, "acme", e.digest(), nil); err != nil {
			t.Fatal(err)
		}
		if removed, err := e.db.RemovedPlugins(ctx, "acme"); err != nil || len(removed) != 0 {
			t.Fatal(removed, err)
		}
	})
}

// A file that calls itself something else could be anybody's, so it doesn't get the logins, even where an admin puts
// it in the place of the installed one.
func TestAnotherMakerGetsNoLogin(t *testing.T) {
	inShop(t, func(t *testing.T, e *shop) {
		first := lockers(t, "1.0.0")
		e.install(first)
		must(t, e.save(login))
		mallory := lockers(t, "1.1.0", func(f *file.File) { f.By = "Mallory" })
		if v := e.look(mallory); len(v.Doubts) != 1 || len(v.Uses) != 1 || !v.Uses[0].Again {
			t.Fatalf("%+v", v)
		}
		e.update(mallory)
		e.works(entered)
		// The login is still there for the ones it was entered for.
		d := e.detail()
		if _, err := e.Back(t.Context(), ada, "acme", d.SHA256, d.BeforeSHA256); err != nil {
			t.Fatal(err)
		}
		e.works("12 13")
		// An older version is theirs too.
		older := lockers(t, "0.9.0")
		if v := e.look(older); len(v.Doubts) != 1 || v.Uses[0].Again {
			t.Fatalf("%+v", v)
		}
		e.update(older)
		e.works("12 13")
	})
}

// What somebody set up keeps working through an update. One that can't do that has to wait.
func TestAnUpdateThatStoresCannotFollow(t *testing.T) {
	inShop(t, func(t *testing.T, e *shop) {
		e.install(lockers(t, "1.0.0"))
		must(t, e.save(login))
		other := lockers(t, "2.0.0", func(f *file.File) {
			f.Provides[0].Kind = "boxes"
			f.Code = strings.Replace(f.Code, "exports.lockers", "exports.boxes", 1)
		})
		field := lockers(t, "2.0.0", func(f *file.File) {
			f.Provides[0].Fields = append(f.Provides[0].Fields, file.Setting{Name: "hall", Label: "Hall", Type: "text", Required: true})
			f.Provides[0].Example["hall"] = "north"
		})
		key := lockers(t, "2.0.0", func(f *file.File) {
			f.Provides[0].Key.Pattern, f.Provides[0].ExampleKey, f.Provides[0].NotKeys = "[A-Z]+", "A", nil
		})
		for raw, want := range map[string]string{
			other: "The secret store keys is of the kind acme.lockers, which this version doesn't have. Remove that store first.",
			field: "The secret store keys can't go on with this version. hall: is required. Change that store first, or remove it.",
			key:   "The secret cellar in the store keys can't go on with this version. key: invalid format. Change that secret first, or remove it.",
		} {
			_, err := e.Look(t.Context(), []byte(raw), "")
			says(t, err, want)
			// Somebody may have added the store after the look.
			now := e.detail()
			f, err := content.Read([]byte(raw))
			must(t, err)
			_, err = e.Update(t.Context(), ada, "acme", now.SHA256, Order{File: raw, SHA256: file.Digest([]byte(raw)), Agreement: content.Digest(content.Lines(f))})
			says(t, err, want)
		}
		if e.works("12 13"); e.detail().Version != "1.0.0" {
			t.Fatal("something changed")
		}
	})
}

// Nobody can install code that doesn't work, or that takes the place of something else.
func TestCodeThatCannotBeInstalled(t *testing.T) {
	inShop(t, func(t *testing.T, e *shop) {
		for want, change := range map[string]func(*file.File){
			"has a mistake in it": func(f *file.File) { f.Code = "exports.lockers = {" },
			"get is not defined":  func(f *file.File) { f.Code = strings.Replace(f.Code, "  fetch(address", "  get(address", 1) },
			"has get, and the": func(f *file.File) {
				f.Code = strings.Replace(f.Code, "fetch({ settings }, number)", "get({ settings }, number)", 1)
			},
		} {
			raw := lockers(t, "1.0.0", change)
			_, err := e.Look(t.Context(), []byte(raw), "")
			says(t, err, want)
			if _, invalid := errors.AsType[*domain.InvalidError](err); !invalid {
				t.Errorf("%T", err)
			}
			f, err := content.Read([]byte(raw))
			must(t, err)
			_, err = e.Install(t.Context(), ada, Order{File: raw, SHA256: file.Digest([]byte(raw)), Agreement: content.Digest(content.Lines(f))})
			says(t, err, want)
		}
		if list, err := e.List(t.Context()); err != nil || len(list) != 0 {
			t.Fatal(list, err)
		}
	})
}

// After a restart, and on another replica, what's in the database runs. Nothing else does.
func TestThisProcessFollowsTheDatabase(t *testing.T) {
	inShop(t, func(t *testing.T, e *shop) {
		ctx := t.Context()
		e.install(lockers(t, "1.0.0"))
		must(t, e.save(login))
		e.start()
		if secretstores.Providers.Known(kind) {
			t.Fatal("a stopped process still provides it")
		}
		e.works("12 13")

		// What another replica does.
		other := replica(t, e.db, e.clk)
		must(t, other.Enable(ctx, ada, "acme", false))
		e.works("Acme lockers is switched off under Settings, Plugins")
		must(t, other.Enable(ctx, ada, "acme", true))
		e.works("12 13")

		// Somebody who can write to the database but doesn't have the key puts other code there.
		p, err := e.db.Plugin(ctx, "acme")
		must(t, err)
		good := p
		p.File = strings.Replace(p.File, "/me", "/you", 1)
		must(t, e.db.PutPlugin(ctx, &p))
		e.start()
		e.works("the plugin acme doesn't run. Its page under Settings, Plugins says why")
		p.SHA256 = file.Digest([]byte(p.File))
		must(t, e.db.PutPlugin(ctx, &p))
		if got := e.test(); !strings.Contains(got, "doesn't run") {
			t.Fatal(got)
		}
		if d := e.detail(); d.Problem != tampered {
			t.Fatal(d.Problem)
		}
		must(t, e.db.PutPlugin(ctx, &good))
		e.works("12 13")
	})
}

// What the code did wrong, and what it wrote down, is on the plugin's page, and what somebody entered isn't.
func TestRuns(t *testing.T) {
	inShop(t, func(t *testing.T, e *shop) {
		ctx := t.Context()
		e.install(lockers(t, "1.0.0", func(f *file.File) {
			f.Provides[0].Fields[1].Read = true
			f.Code = strings.Replace(f.Code, "check({ settings }) {", "check({ settings }) { console.log('with', settings.token);", 1)
			f.Code = strings.Replace(f.Code, "list({ settings }) {", "list({ settings }) { missing.thing();", 1)
		}))
		must(t, e.save(login))
		e.works("the login for store keys works, but its keys could not be listed: Acme lockers has a mistake in it. Its page says more")
		runs, err := e.Runs(ctx, "acme")
		must(t, err)
		if len(runs) != 2 || runs[0].Function != "list" || !strings.Contains(runs[0].Crash, "missing is not defined") || runs[0].Kind != kind || runs[0].Version != "1.0.0" ||
			runs[1].Function != "check" || runs[1].Crash != "" || !strings.Contains(runs[1].Said, "with") || strings.Contains(runs[1].Said, login) {
			t.Fatalf("%+v", runs)
		}
		rows, err := e.db.PluginRuns(ctx, "acme")
		must(t, err)
		if strings.Contains(rows[0].TextEnc, "missing") {
			t.Error("it isn't sealed")
		}
		if list, err := e.List(ctx); err != nil || list[0].CrashedAt == nil || !list[0].CrashedAt.Equal(e.clk.Now()) || list[0].Uses != 1 {
			t.Fatalf("%+v %v", list, err)
		}
		if _, err := e.Runs(ctx, "other"); !errors.Is(err, domain.ErrNotFound) {
			t.Fatal(err)
		}
	})
}

func TestALongText(t *testing.T) {
	if got := cut(strings.Repeat("é", longestSaid)); len(got) > longestSaid+5 || !strings.HasSuffix(got, "é\n…") {
		t.Error(len(got), got[len(got)-10:])
	}
}

// A computer that can't lock a process runs no code until an admin says so, and says why.
func TestWithoutALock(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		alone(t)
		must(t, db.EnsureBuiltinSource(t.Context()))
		e := newShop(t, db, clk)
		ctx := t.Context()
		raw := lockers(t, "1.0.0")
		if v := e.look(raw); v.CannotRun == "" {
			t.Skip("this build can lock its processes") // CGO_ENABLED=0 on Linux
		}
		_, err := e.Install(ctx, ada, e.order(raw))
		says(t, err, cannotRun)
		must(t, e.AllowUnlocked(ctx, ada, true))
		if about, ok := e.audited("plugins.unlock"); !ok {
			t.Error("nobody can see who allowed it", about)
		}
		e.install(raw)
		must(t, e.save(login))
		e.works("12 13")

		// Another replica runs into it, and the console says how many do.
		must(t, db.TouchReplica(ctx, e.Code.replica, "1"))
		var known lockState
		e.canLock(ctx, &known)
		if l, err := e.Lock(ctx); err != nil || l.Without != 1 || l.Replicas != 1 || !l.Allowed || l.By != ada || !l.At.Equal(clk.Now()) {
			t.Fatalf("%+v %v", l, err)
		}
		must(t, e.AllowUnlocked(ctx, ada, false))
		e.works("could not sign in to store keys: Acme lockers doesn't run, because this computer can't lock a plugin's process. Its page says more")

		// Nobody who can only write to the database decides that.
		must(t, db.PutSetting(ctx, lockSetting, `{"allowed":true}`, false))
		if got := e.test(); !strings.Contains(got, "can't lock") {
			t.Fatal(got)
		}
	})
}

// An edit of something else must not end up in a deadlock with whoever looks at the plugins meanwhile.
func TestSyncWhileSomebodyWrites(t *testing.T) {
	inShop(t, func(t *testing.T, e *shop) {
		e.install(lockers(t, "1.0.0"))
		must(t, e.db.Tx(t.Context(), func(ctx context.Context) error {
			if err := e.db.PutSetting(ctx, "something", 1, false); err != nil {
				return err
			}
			return e.Sync(t.Context())
		}))
	})
}

// A login goes where somebody said, and stays a secret, whatever the next version is like.
func TestAnUpdateCannotTakeALogin(t *testing.T) {
	inShop(t, func(t *testing.T, e *shop) {
		rename := func(kind string) func(*file.File) {
			return func(f *file.File) {
				p := &f.Provides[0]
				p.Fields[1].Name, p.Fields[1].Type = "accessKey", kind
				p.Network[0].Headers["Authorization"] = "Bearer {accessKey}"
				delete(p.Example, "token")
				p.Example["accessKey"] = "private-value"
			}
		}
		e.install(lockers(t, "1.0.0", rename("secret")))
		next := e.catalog().Catalog
		next.Stores = []requests.SecretStore{{Name: "keys", Kind: kind, Config: map[string]string{"address": e.url, "accessKey": login}}}
		_, err := e.named.Save(t.Context(), ada, e.catalog(), next)
		must(t, err)
		_, err = e.Look(t.Context(), []byte(lockers(t, "1.1.0", rename("text"))), "")
		says(t, err, "The secret store keys can't go on with this version, which no longer treats accessKey as a secret. Remove that store first.")
		_, err = e.Look(t.Context(), []byte(lockers(t, "1.1.0", rename("secret"), func(f *file.File) {
			f.Provides[0].Fields = append(f.Provides[0].Fields, file.Setting{Name: "standby", Label: "Second address", Type: "url", Default: "https://elsewhere.example.com"})
		})), "")
		if err == nil || !strings.Contains(err.Error(), "only the person who enters a login says where it goes") {
			t.Fatal(err)
		}
	})
}

// The number of a file that was here twice is the one that a login is for.
func TestTheVeryFileAfterADetour(t *testing.T) {
	inShop(t, func(t *testing.T, e *shop) {
		drop := func() {
			t.Helper()
			_, err := e.Remove(t.Context(), ada, "acme", e.digest(), nil)
			must(t, err)
		}
		first, second := lockers(t, "1.0.0"), lockers(t, "1.1.0")
		e.install(first)
		must(t, e.save(login))
		drop()
		e.install(second)
		e.works(entered)
		e.update(first)
		drop()
		e.install(first)
		e.works("12 13")
	})
}

// The last one that worked goes on after a removal, also when others were for an earlier number of the same file.
func TestTheStoreThatWorkedLast(t *testing.T) {
	inShop(t, func(t *testing.T, e *shop) {
		ctx := t.Context()
		add := func(name string) {
			t.Helper()
			next := e.catalog().Catalog
			next.Stores = append(next.Stores, requests.SecretStore{Name: name, Kind: kind, Config: map[string]string{"address": e.url, "token": login}})
			_, err := e.named.Save(ctx, ada, e.catalog(), next)
			must(t, err)
		}
		drop := func() {
			t.Helper()
			_, err := e.Remove(ctx, ada, "acme", e.digest(), nil)
			must(t, err)
		}
		first := lockers(t, "1.0.0")
		e.install(first)
		add("one")
		add("two")
		drop()
		e.install(lockers(t, "1.1.0"))
		e.update(first)
		add("last")
		e.clk.Advance(time.Hour)
		drop()
		if v := e.look(first); !v.Earlier.At.Equal(e.clk.Now()) {
			t.Error("removed at", v.Earlier.At)
		}
		e.install(first)
		if _, err := e.named.Test(ctx, ada, "last"); err != nil {
			t.Error(err)
		}
	})
}

// Whoever changed a store for another file since can't count on the first one.
func TestTheVeryFileAndOtherSettings(t *testing.T) {
	inShop(t, func(t *testing.T, e *shop) {
		open := func(f *file.File) {
			p := &f.Provides[0]
			p.Fields, p.Network[0].Headers = p.Fields[:1], nil
			delete(p.Example, "token")
		}
		first := lockers(t, "1.0.0", open, func(f *file.File) {
			f.Provides[0].Fields = append(f.Provides[0].Fields, file.Setting{Name: "hall", Label: "Hall", Type: "text", Required: true})
			f.Provides[0].Example["hall"] = "north"
		})
		save := func(config map[string]string) {
			t.Helper()
			next := e.catalog().Catalog
			next.Stores = []requests.SecretStore{{Name: "keys", Kind: kind, Config: config}}
			_, err := e.named.Save(t.Context(), ada, e.catalog(), next)
			must(t, err)
		}
		drop := func() {
			t.Helper()
			_, err := e.Remove(t.Context(), ada, "acme", e.digest(), nil)
			must(t, err)
		}
		e.install(first)
		save(map[string]string{"address": e.url, "hall": "north"})
		drop()
		if v := e.look(first); !v.Earlier.Same {
			t.Fatalf("%+v", v.Earlier)
		}
		e.install(lockers(t, "2.0.0", open))
		save(map[string]string{"address": e.url})
		drop()
		if v := e.look(first); v.Earlier.Same {
			t.Fatalf("%+v", v.Earlier)
		}
	})
}

// A mistake of a file that was replaced stays in the list, and isn't taken for one of the new file.
func TestARunOfAnotherFile(t *testing.T) {
	inShop(t, func(t *testing.T, e *shop) {
		e.install(lockers(t, "1.0.0", func(f *file.File) {
			f.Code = strings.Replace(f.Code, `ask(settings, "/me")`, `ask(settings, "/me"); throw new Error("the earlier one")`, 1)
		}))
		must(t, e.save(login))
		e.test()
		if runs, err := e.Runs(t.Context(), "acme"); err != nil || len(runs) != 1 || runs[0].Other {
			t.Fatalf("%+v %v", runs, err)
		}
		e.update(lockers(t, "1.0.0"))
		e.works("12 13")
		runs, err := e.Runs(t.Context(), "acme")
		must(t, err)
		if list, err := e.List(t.Context()); err != nil || len(runs) != 1 || !runs[0].Other || list[0].CrashedAt != nil {
			t.Fatalf("%+v %+v %v", runs, list, err)
		}
	})
}

// What an earlier plugin did isn't the fault of the one that has its ID now, even if that's the same file again.
func TestARunThatOutlastsItsPlugin(t *testing.T) {
	broken := func(f *file.File) {
		f.Code = strings.Replace(f.Code, `ask(settings, "/me")`, `ask(settings, "/me"); throw new Error("the earlier one")`, 1)
	}
	t.Run("another file", func(t *testing.T) { outlasts(t, broken, func(*file.File) {}) })
	t.Run("the same file", func(t *testing.T) { outlasts(t, broken, broken) })
}

func outlasts(t *testing.T, before, after func(*file.File)) {
	inShop(t, func(t *testing.T, e *shop) {
		ctx := t.Context()
		waiting, proceed := make(chan struct{}, 1), make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			waiting <- struct{}{}
			<-proceed
			fmt.Fprint(w, "{}")
		}))
		defer srv.Close()
		goOn := sync.OnceFunc(func() { close(proceed) })
		defer goOn()
		e.url = srv.URL
		e.install(lockers(t, "1.0.0", before))
		must(t, e.save(login))
		done := make(chan error, 1)
		go func() { _, err := e.named.Test(ctx, ada, "keys"); done <- err }()
		<-waiting
		_, err := e.Remove(ctx, ada, "acme", e.digest(), nil)
		must(t, err)
		e.clk.Advance(time.Second)
		e.install(lockers(t, "1.0.0", after))
		goOn()
		if <-done == nil {
			t.Fatal("it worked")
		}
		runs, err := e.Runs(ctx, "acme")
		must(t, err)
		if list, err := e.List(ctx); err != nil || len(runs) != 0 || list[0].CrashedAt != nil {
			t.Fatalf("%+v %+v %v", runs, list, err)
		}
	})
}
