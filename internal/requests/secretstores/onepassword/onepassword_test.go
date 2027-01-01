package onepassword

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
	"github.com/zackpollard/firstline/internal/requests/secretstores/secretstorestest"
)

const (
	firstline = "aaaaaaaaaaaaaaaaaaaaaaaaaa"
	media     = "bbbbbbbbbbbbbbbbbbbbbbbbbb"
	hidden    = "cccccccccccccccccccccccccc"
	twinA     = "dddddddddddddddddddddddddd"
	twinB     = "eeeeeeeeeeeeeeeeeeeeeeeeee"

	queue    = "q1111111111111111111111111"
	oldQueue = "q2222222222222222222222222"
	retired  = "q3333333333333333333333333"
	slash    = "q4444444444444444444444444"
	key1     = "q5555555555555555555555555"
	key2     = "q6666666666666666666666666"
)

// The answers have the form that 1Password documents for Connect 1.8. Nobody tried a real item,
// because that needs an account.
const queueItem = `{"id":"` + queue + `","title":"Queue","vault":{"id":"` + firstline + `"},"category":"LOGIN","version":3,
"sections":[{"id":"add more"},{"id":"s-read","label":"Read only"},{"id":"s-old","label":"Old"},{"id":"s-one","label":"Twice"},{"id":"s-two","label":"twice"}],
"fields":[
 {"id":"username","type":"STRING","purpose":"USERNAME","label":"username","value":"value-user"},
 {"id":"password","type":"CONCEALED","purpose":"PASSWORD","label":"password","value":"value-password","entropy":115.5},
 {"id":"notesPlain","type":"STRING","purpose":"NOTES","label":"notesPlain"},
 {"id":"f1","section":{"id":"s-old"},"type":"CONCEALED","label":"password","value":"value-old-password"},
 {"id":"f2","section":{"id":"s-read"},"type":"CONCEALED","label":"API token","value":"value-token"},
 {"id":"f3","section":{"id":"s-old"},"type":"CONCEALED","label":"API token","value":"value-old-token"},
 {"id":"f4","section":{"id":"add more"},"type":"STRING","label":"region","value":"value-region"},
 {"id":"f5","section":{"id":"s-read"},"type":"CONCEALED","label":"a/b","value":"value-slash"},
 {"id":"f6","section":{"id":"s-read"},"type":"OTP","label":"one-time password","value":"otpauth://totp/Queue?secret=SEED","totp":"123456"},
 {"id":"f7","section":{"id":"s-one"},"type":"STRING","label":"host","value":"value-host-one"},
 {"id":"f9","type":"STRING","label":"host","value":"value-host"},
 {"id":"f8","section":{"id":"s-two"},"type":"STRING","label":"port","value":"value-port-two"}],
"files":[{"id":"file1","name":"key.pem","size":35,"content_path":"/v1/vaults/x"}]}`

type connect struct {
	token string
	items map[string]string // by vault
	asked []string
}

func newConnect() *connect {
	summary := func(id, title, more string) string {
		return fmt.Sprintf(`{"id":%q,"title":%q,"category":"LOGIN","vault":{"id":%q},"urls":[{"href":"https://queue.example.com"}]%s}`, id, title, firstline, more)
	}
	return &connect{token: "good", items: map[string]string{
		firstline: strings.Join([]string{
			summary(queue, "Queue", ""), summary(oldQueue, "Queue", `,"state":"ARCHIVED"`), summary(retired, "Retired", `,"state":"ARCHIVED"`),
			summary(slash, "Disks/raid", ""), summary(key1, "Key", ""), summary(key2, "KEY", ""),
		}, ","),
		media: "", twinA: "", twinB: "",
	}}
}

func (c *connect) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.asked = append(c.asked, r.URL.Path)
	w.Header().Set("Content-Type", "application/json")
	say := func(status int, format string, args ...any) {
		w.WriteHeader(status)
		fmt.Fprintf(w, `{"status":%d,"message":%q}`, status, fmt.Sprintf(format, args...))
	}
	path, ok := strings.CutPrefix(r.URL.Path, "/v1/vaults")
	if !ok || r.Method != http.MethodGet {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprintln(w, "404 page not found")
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+c.token {
		say(401, "Invalid token signature")
		return
	}
	if path == "" {
		fmt.Fprintf(w, `[{"id":%q,"name":"Firstline","items":5,"type":"USER_CREATED"},{"id":%q,"name":"Home Media"},{"id":%q,"name":"Twin"},{"id":%q,"name":"Twin"}]`, firstline, media, twinA, twinB)
		return
	}
	part := strings.Split(path, "/")[1:]
	list, seen := c.items[part[0]]
	switch {
	case !seen:
		say(403, "vault %s is not in scope", part[0])
	case len(part) == 2 && part[1] == "items":
		fmt.Fprint(w, "["+list+"]")
	case len(part) == 3 && part[2] == queue && part[0] == firstline:
		fmt.Fprint(w, queueItem)
	case len(part) == 3 && part[2] == retired:
		fmt.Fprintf(w, `{"id":%q,"title":"Retired","state":"ARCHIVED","fields":[{"id":"password","label":"password","value":"value-retired"}]}`, retired)
	case len(part) == 3 && strings.Contains(list, part[2]):
		fmt.Fprintf(w, `{"id":%q,"fields":[{"id":"password","label":"password","type":"CONCEALED","value":"value-of-%s"}]}`, part[2], part[2])
	default:
		say(404, "item %s not found", part[len(part)-1])
	}
}

func open(t *testing.T, address, token string) secretstores.Store {
	t.Helper()
	rt := integration.NewRuntime(outbound.Client(outbound.Options{NoRedirects: true, Once: true, Timeout: 5 * time.Second}), clock.System, nil)
	st, err := Definition().Open(rt, map[string]string{"address": address, "token": token})
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func serve(t *testing.T, h http.Handler) string {
	t.Helper()
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	return server.URL
}

// Whatever goes wrong after the first answer is noticed too.
func TestContractWithAService(t *testing.T) {
	for _, problem := range secretstorestest.ServiceProblems(Definition(), secretstorestest.Service{
		New: func() http.Handler { return newConnect() }, Settings: map[string]string{"address": "https://connect.example.invalid", "token": "good"},
		Key: "op://Firstline/Queue/Read only/API token", Value: "value-token",
	}) {
		t.Error(problem)
	}
}

func TestFetch(t *testing.T) {
	st := open(t, serve(t, newConnect()), "good")
	for _, c := range []struct {
		key, value string
		err        error
	}{
		{key: "Firstline/Queue/password", value: "value-password"},
		{key: "op://Firstline/Queue/password", value: "value-password"},
		{key: `"op://Firstline/Queue/Read only/API token"`, value: "value-token"},
		{key: "Firstline/Queue/username", value: "value-user"},
		{key: "firstline/QUEUE/read ONLY/api token", value: "value-token"},
		{key: "Firstline/Queue/s-read/f2", value: "value-token"},
		{key: firstline + "/" + queue + "/f2", value: "value-token"},
		{key: "Firstline/Queue/Old/password", value: "value-old-password"},
		{key: "Firstline/Queue/region", value: "value-region"},
		{key: "Firstline/Queue/add more/region", value: "value-region"},
		{key: "Firstline/Queue/f5", value: "value-slash"},
		{key: "Firstline/Queue/s-two/port", value: "value-port-two"},
		{key: "Firstline/Queue/host", value: "value-host"}, // the other one can be written with its section
		{key: "Firstline/Queue/s-one/host", value: "value-host-one"},
		{key: "Firstline/Queue/notesPlain"}, // it has none, and requests says so
		{key: "Firstline/" + key2 + "/password", value: "value-of-" + key2},

		{key: "Private/Queue/password", err: vaults.none},
		{key: hidden + "/Queue/password", err: vaults.none},
		{key: "Twin/Queue/password", err: vaults.several},
		{key: twinB + "/Queue/password", err: items.none},
		{key: "Firstline/Nope/password", err: items.none},
		{key: "Home Media/Queue/password", err: items.none},
		{key: "Home Media/" + queue + "/password", err: items.none},
		{key: "Firstline/Key/password", err: items.several},
		{key: "Firstline/Retired/password", err: errGone},
		{key: "Firstline/" + retired + "/password", err: errGone},
		{key: "Firstline/Queue/nope", err: fields.none},
		{key: "Firstline/Queue/Old/username", err: fields.none},
		{key: "Firstline/Queue/Nope/password", err: sections.none},
		{key: "Firstline/Queue/Twice/host", err: sections.several},
		{key: "Firstline/Queue/API token", err: fields.several},
		{key: "Firstline/Queue/Read only/one-time password", err: errOTP},
		{key: "Firstline/Queue/f6", err: errOTP},
		{key: "Firstline/Queue/key.pem", err: errFile},
	} {
		if err := Definition().CheckKey(c.key); err != nil {
			t.Errorf("%s: %v", c.key, err)
		}
		if value, err := st.Fetch(t.Context(), c.key); !errors.Is(err, c.err) || value != c.value {
			t.Errorf("%s: %q %v", c.key, value, err)
		}
	}
}

// What the list says works as the beginning of a key, also for names that can't be in one.
func TestList(t *testing.T) {
	c := newConnect()
	st := open(t, serve(t, c), "good")
	if err := st.Check(t.Context()); err != nil {
		t.Fatal(err)
	}
	found, err := st.List(t.Context())
	want := []secretstores.StoreKey{
		{Key: "Firstline/Queue/"},
		{Key: "Firstline/" + slash + "/", Name: "Firstline/Disks/raid"},
		{Key: "Firstline/" + key1 + "/", Name: "Firstline/Key"},
		{Key: "Firstline/" + key2 + "/", Name: "Firstline/KEY"},
	}
	if err != nil || !slices.Equal(found, want) {
		t.Fatalf("%q %v", found, err)
	}
	// An item comes with its values, so none is asked for. The vaults are read once.
	if slices.ContainsFunc(c.asked, func(path string) bool { return strings.Contains(path, "/items/") }) || len(c.asked) != 5 {
		t.Errorf("asked %q", c.asked)
	}
	for _, k := range found {
		if value, err := st.Fetch(t.Context(), k.Key+"password"); err != nil || !strings.HasPrefix(value, "value-") {
			t.Errorf("%s: %q %v", k.Key, value, err)
		}
	}
}

// vault answers with one vault that has these items, and with item for each of them.
func vault(items, item string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch strings.Count(r.URL.Path, "/") {
		case 2:
			fmt.Fprintf(w, `[{"id":%q,"name":"Firstline"}]`, firstline)
		case 4:
			fmt.Fprint(w, "["+items+"]")
		default:
			fmt.Fprint(w, item)
		}
	})
}

// The item is like the database in 1Password's documentation of its item templates, where some
// fields have an ID that reads like a name but isn't the one people see. Somebody added more.
func TestNamesThatTwoThingsGoBy(t *testing.T) {
	st := open(t, serve(t, vault(`{"id":"`+queue+`","title":"Database"}`, `{"id":"`+queue+`","title":"Database",
"sections":[{"id":"add more"},{"id":"s-old","label":"Old"},{"id":"s-new","label":"New"},{"id":"old","label":"Backup"}],
"fields":[
 {"id":"hostname","type":"STRING","label":"server","value":"built-in server"},
 {"id":"options","type":"STRING","label":"connection options","value":"built-in options"},
 {"id":"port","type":"STRING","label":"port","value":"built-in port"},
 {"id":"path","type":"STRING","label":"folder","value":"built-in folder"},
 {"id":"folder","section":{"id":"s-old"},"type":"STRING","label":"old path","value":"old folder"},
 {"id":"username","type":"STRING","purpose":"USERNAME","label":"username","value":"login username"},
 {"id":"saved","type":"STRING","label":"username","value":"another username"},
 {"id":"alias","type":"STRING","label":"twin","value":"one twin"},
 {"id":"twin","type":"STRING","label":"twin","value":"other twin"},
 {"id":"`+key1+`","section":{"id":"add more"},"type":"CONCEALED","label":"options","value":"added options"},
 {"id":"`+key2+`","section":{"id":"add more"},"type":"STRING","label":"port","value":"added port"},
 {"id":"a1","section":{"id":"add more"},"type":"CONCEALED","label":"token","value":"added token"},
 {"id":"a2","section":{"id":"s-old"},"type":"CONCEALED","label":"token","value":"old token"},
 {"id":"a3","section":{"id":"s-old"},"type":"CONCEALED","label":"key","value":"old key"},
 {"id":"a4","section":{"id":"s-new"},"type":"CONCEALED","label":"key","value":"new key"},
 {"id":"a5","section":{"id":"s-new"},"type":"CONCEALED","label":"","value":"without a label"}]}`)), "good")
	for _, c := range []struct {
		key, value string
		err        error
	}{
		{key: "server", value: "built-in server"},
		{key: "hostname", value: "built-in server"}, // nothing else goes by that
		{key: "connection options", value: "built-in options"},
		{key: "options", err: fields.several},
		{key: "Options", err: fields.several},
		{key: "add more/options", value: "added options"},
		{key: key1, value: "added options"},
		{key: "folder", err: fields.several},
		{key: "path", value: "built-in folder"},
		{key: "port", value: "built-in port"}, // the added one can be written with its section
		{key: "add more/port", value: "added port"},
		{key: "username", value: "login username"},
		{key: "twin", err: fields.several},
		{key: "token", value: "added token"},
		{key: "Old/token", err: sections.several},
		{key: "s-old/token", value: "old token"},
		{key: "key", err: fields.several},
		{key: "New/key", value: "new key"},
		// Without a name isn't a name. The first of the blanks is one that CheckKey lets through.
		{key: "\u00a0", err: fields.none},
		{key: "New/\u00a0", err: fields.none},
		{key: "\u00a0/port", err: sections.none},
	} {
		if err := Definition().CheckKey("Firstline/Database/" + c.key); err != nil {
			t.Errorf("%s: %v", c.key, err)
		}
		if value, err := st.Fetch(t.Context(), "Firstline/Database/"+c.key); !errors.Is(err, c.err) || value != c.value {
			t.Errorf("%q: %q %v", c.key, value, err)
		}
	}
	untitled := open(t, serve(t, vault(`{"id":"`+queue+`"}`, queueItem)), "good")
	if value, err := untitled.Fetch(t.Context(), "Firstline/\u00a0/password"); !errors.Is(err, items.none) || value != "" {
		t.Error(value, err)
	}
}

// Fetch takes such a title for an ID, so the list has to have the ID.
func TestTitleThatLooksLikeAnID(t *testing.T) {
	c := newConnect()
	c.items[media] = `{"id":"` + key1 + `","title":"abcdefghijklmnopqrstuvwxyz"}`
	st := open(t, serve(t, c), "good")
	found, err := st.List(t.Context())
	want := secretstores.StoreKey{Key: "Home Media/" + key1 + "/", Name: "Home Media/abcdefghijklmnopqrstuvwxyz"}
	if err != nil || !slices.Contains(found, want) {
		t.Fatalf("%q %v", found, err)
	}
	if value, err := st.Fetch(t.Context(), want.Key+"password"); err != nil || value != "value-of-"+key1 {
		t.Error(value, err)
	}
}

// Somebody took the vault away from the token after the token listed its vaults.
func TestVaultThatIsNotShownAnymore(t *testing.T) {
	c := newConnect()
	delete(c.items, media)
	st := open(t, serve(t, c), "good")
	if value, err := st.Fetch(t.Context(), "Home Media/Queue/password"); !errors.Is(err, vaults.none) || value != "" {
		t.Error(value, err)
	}
	if found, err := st.List(t.Context()); !errors.Is(err, vaults.none) || found != nil {
		t.Error(found, err)
	}
}

func TestToken(t *testing.T) {
	st := open(t, serve(t, newConnect()), "somebody-elses-token")
	if err := st.Check(t.Context()); !errors.Is(err, errToken) {
		t.Error(err)
	}
	if found, err := st.List(t.Context()); !errors.Is(err, errToken) || found != nil {
		t.Error(found, err)
	}
	if value, err := st.Fetch(t.Context(), "Firstline/Queue/password"); !errors.Is(err, errToken) || value != "" {
		t.Error(value, err)
	}
	_, err := Definition().Open(integration.NewRuntime(nil, nil, nil), map[string]string{"address": "https://connect.example.invalid", "token": "ops_never-repeat"})
	if err == nil || !strings.Contains(err.Error(), "service account") || strings.Contains(err.Error(), "never-repeat") {
		t.Error(err)
	}
}

func TestAddresses(t *testing.T) {
	c := newConnect()
	mux := http.NewServeMux()
	mux.Handle("/", c)
	mux.Handle("/tools/connect/", http.StripPrefix("/tools/connect", c))
	address := serve(t, mux)
	for path, want := range map[string]error{"": nil, "/": nil, "/v1": nil, "/v1/": nil, "/tools/connect/": nil, "/tools/connect/v1": nil, "/v2": secretstores.ErrOther} {
		if err := open(t, address+path, "good").Check(t.Context()); !errors.Is(err, want) {
			t.Errorf("%q: %v", path, err)
		}
	}
	for _, bad := range []string{"https://connect.example/#", "https://connect.example/?"} {
		if _, err := Definition().Open(integration.NewRuntime(nil, nil, nil), map[string]string{"address": bad, "token": "t"}); err == nil {
			t.Error("took", bad)
		}
	}
}

// Connect has no pages, so thousands of items come in one answer. A vault that's too large for
// that still works with an item's ID.
func TestLargeVaults(t *testing.T) {
	c := newConnect()
	c.items[media] = `{"id":"i0","title":"Item 0"}`
	for i := range 5000 {
		c.items[media] += fmt.Sprintf(`,{"id":"i%d","title":"Item %d"}`, i+1, i+1)
	}
	address := serve(t, c)
	if value, err := open(t, address, "good").Fetch(t.Context(), "Home Media/Item 5000/password"); err != nil || value != "value-of-i5000" {
		t.Error(value, err)
	}
	c.items[media] += `,{"id":"` + key1 + `","title":"` + strings.Repeat("x", 9<<20) + `"}`
	if value, err := open(t, address, "good").Fetch(t.Context(), "Home Media/Item 5000/password"); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Error(value, err)
	}
	if value, err := open(t, address, "good").Fetch(t.Context(), "Home Media/"+key1+"/password"); err != nil || value != "value-of-"+key1 {
		t.Error(value, err)
	}
}

// Small answers can turn into a lot of memory, and an incident may be going on.
func TestAnswersThatGrow(t *testing.T) {
	many := strings.Repeat("{},", 1<<20) + "{}"
	st := open(t, serve(t, vault(many, `{"fields":[`+many+`]}`)), "good")
	for _, key := range []string{"Firstline/Queue/password", "Firstline/" + queue + "/password"} {
		if value, err := st.Fetch(t.Context(), key); !errors.Is(err, secretstores.ErrLarge) || value != "" {
			t.Errorf("%s: %q %v", key, value, err)
		}
	}
	if found, err := st.List(t.Context()); !errors.Is(err, secretstores.ErrLarge) || found != nil {
		t.Error(len(found), err)
	}
	// Each key in the list has the name of its vault.
	long := open(t, serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/items") {
			fmt.Fprint(w, "["+strings.Repeat(`{"id":"i","title":"Queue"},`, 999)+`{"id":"i","title":"Queue"}]`)
			return
		}
		fmt.Fprintf(w, `[{"id":%q,"name":%q}]`, firstline, strings.Repeat("x", 100_000))
	})), "good")
	if found, err := long.List(t.Context()); !errors.Is(err, secretstores.ErrLarge) || found != nil {
		t.Error(len(found), err)
	}
}

func TestAnswersOfSomethingElse(t *testing.T) {
	for answer, want := range map[string]error{
		`null`:                             nil, // no vault at all
		`[]`:                               nil,
		`{}`:                               secretstores.ErrOther,
		`<html>`:                           secretstores.ErrOther,
		`[{"id":5}]`:                       secretstores.ErrOther,
		`404 {"title":"Not found"}`:        secretstores.ErrOther,
		`404 {"message":"vaults? no"}`:     secretstores.ErrOther,
		`400 {"message":"Invalid filter"}`: errRefused,
	} {
		st := open(t, serve(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			var status int
			if n, _ := fmt.Sscan(answer, &status); n == 1 {
				w.WriteHeader(status)
			}
			fmt.Fprint(w, strings.TrimPrefix(answer, fmt.Sprintf("%d ", status)))
		})), "good")
		if err := st.Check(t.Context()); !errors.Is(err, want) {
			t.Errorf("%s: %v", answer, err)
		}
		if found, err := st.List(t.Context()); !errors.Is(err, want) || len(found) > 0 {
			t.Errorf("%s: %v %v", answer, found, err)
		}
	}
}
