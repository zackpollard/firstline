package requests

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/requests/exchange"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/vault"
)

func TestStoreAndRequest(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, _ *clock.Fake) {
		const planted = "planted+9229/abc"
		const login = "never-return-login"
		ctx := t.Context()
		var logins atomic.Int32
		fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/auth/universal-auth/login":
				b, _ := io.ReadAll(r.Body)
				if !strings.Contains(string(b), login) {
					t.Error("login")
				}
				logins.Add(1)
				fmt.Fprint(w, `{"accessToken":"temporary"}`)
			case "/api/v4/secrets":
				fmt.Fprint(w, `{"secrets":[{"secretKey":"QUEUE"}]}`)
			case "/api/v4/secrets/QUEUE", "/api/v4/secrets/TENANT":
				if r.Header.Get("Authorization") != "Bearer temporary" || r.URL.Query().Get("secretPath") != "/jobs" {
					t.Error("scope")
				}
				fmt.Fprintf(w, `{"secret":{"secretValue":%q}}`, planted)
			case "/jobs/a/b":
				b, _ := io.ReadAll(r.Body)
				if r.URL.EscapedPath() != "/jobs/a%2Fb" || r.URL.Query().Get("q") != "a/b" || r.Header.Get("X-Key") != planted || !strings.Contains(string(b), planted) || !strings.Contains(string(b), "9007199254740993") {
					t.Error("wrong request")
				}
				w.Header().Set("Location", "/no")
				w.WriteHeader(307)
				fmt.Fprintf(w, `{"items":[{"size":42},{"size":88}],"echo":{"%s":"%s"},"drop":"private"}`, planted, planted)
			default:
				t.Error("unexpected request", r.URL)
			}
		}))
		defer fake.Close()
		box, _ := secretbox.New(strings.Repeat("x", 32))
		s := Service{DB: db, Box: box}
		cfg := Catalog{Stores: []SecretStore{{Name: "keys", Kind: "infisical", Config: map[string]string{"address": fake.URL, "projectId": "sample", "environment": "test", "folder": "jobs", "clientId": "id", "clientSecret": login}}}, Secrets: []RequestSecret{{Name: "queue", Store: "keys", Key: "QUEUE", Hosts: []string{fake.Listener.Addr().String()}}, {Name: "tenant", Store: "keys", Key: "TENANT", Hosts: []string{fake.Listener.Addr().String()}}}, Requests: []Request{{Name: "jobs", Method: "POST", Class: domain.ClassRead, Description: "Queue length", URL: fake.URL + "/jobs/{job}?q={job}", Args: map[string]Argument{"job": {Description: "Job", Pattern: "a/b"}}, Headers: map[string]string{"X-Key": "{{secret.queue}}", "X-Tenant": "{{secret.tenant}}"}, Body: `{"key":"{{secret.queue}}","job":"{job}","id":9007199254740993}`, Answer: Answer{Limit: 1, Fields: []AnswerField{{Name: "count", Path: "items.*.size"}, {Name: "nested", Path: "echo"}, {Name: "missing", Path: "other"}}}}}}
		saved, err := s.Save(ctx, domain.System, Settings{}, cfg)
		if err != nil {
			t.Fatal(err)
		}
		old, err := s.Load(ctx)
		if err != nil {
			t.Fatal(err)
		}
		edit := func(name, value string) Catalog {
			next := saved
			st := saved.Stores[0]
			st.Config = maps.Clone(st.Config)
			st.Config[name] = value
			next.Stores = []SecretStore{st}
			return next
		}
		for _, next := range []Catalog{edit("address", "https://different.example"), edit("clientId", "only half"), edit("projectId", ""), edit("typo", "x"), edit("address", "ftp://app.example")} {
			if _, err := s.Save(ctx, domain.System, old, next); err == nil {
				t.Fatal("accepted", next.Stores)
			}
		}
		if v, err := s.Save(ctx, domain.System, old, edit("environment", "other")); err != nil || v.Stores[0].Config["environment"] != "other" {
			t.Fatal("lost the login", err)
		}
		if saved, err = s.Save(ctx, domain.System, old, saved); err != nil {
			t.Fatal(err)
		}
		found, err := s.Test(ctx, domain.System, "keys")
		if err != nil || !slices.Equal(found, []secretstores.StoreKey{{Key: "QUEUE"}}) {
			t.Fatal(err, found)
		}
		logins.Store(0)
		out, err := s.Try(ctx, domain.System, "call", "jobs", saved.Revision, map[string]string{"job": "a/b"})
		if err != nil || !strings.Contains(out.Output, "HTTP 307") || !strings.Contains(out.Output, "42") || strings.Contains(out.Output, "88]") || strings.Contains(out.Output, "private") || strings.Join(out.Missing, ",") != "missing" {
			t.Fatal(out, err)
		}
		if n := logins.Load(); n != 1 {
			t.Error("signed in more than once for one request:", n)
		}
		raw, _, _ := db.Setting(ctx, setting)
		audit, _ := db.Audit(ctx, 0, 100)
		data, _ := json.Marshal([]any{raw, saved, out, audit})
		if strings.Contains(string(data), login) || strings.Contains(string(data), planted) {
			t.Fatal("secret escaped")
		}
		if _, err = s.Try(ctx, domain.System, "call", "jobs", saved.Revision, map[string]string{"job": "a/b/c"}); err == nil {
			t.Fatal("partial match")
		}
	})
}

func TestFixedDestination(t *testing.T) {
	v := Settings{Catalog: Catalog{Secrets: []RequestSecret{{Name: "key", Hosts: []string{"app.example"}}}}}
	r := Request{Name: "jobs", Class: domain.ClassRead, Description: "Read", Method: "GET", URL: "https://app.example/{job}", Headers: map[string]string{"Authorization": "Bearer {{secret.key}}"}, Args: map[string]Argument{"job": {Description: "Job", Pattern: ".+"}}}
	args := map[string]string{"job": "a/b?c&d"}
	if preview, err := v.Preview(r, args); err != nil || !strings.Contains(preview, "a%2Fb%3Fc&d") {
		t.Fatal(preview, err)
	}
	for _, address := range []string{"http://{job}/", "http://app.example:8888/{job}", "https://app.example/{{secret.key}}", "https://app.example/a{job}", "https://app.example/?{job}=1", "https://name@app.example/", "https://other.example/{job}"} {
		bad := r
		bad.URL = address
		if _, err := v.Preview(bad, args); err == nil {
			t.Error(address)
		}
	}
	for _, headers := range []map[string]string{{"Host": "other.example"}, {"content-length": "5"}, {"Transfer-Encoding": "gzip"}, {"Trailer": "X-Sum"}, {"X": "{{secret.key}} {job}"}, {"{job}": "admin"}} {
		bad := r
		bad.Headers = headers
		if _, err := v.Preview(bad, args); err == nil {
			t.Error(headers)
		}
	}
}

func TestMaskedBeforeShortening(t *testing.T) {
	const key = "pencil-cactus-934"
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Error", key)
		fmt.Fprint(w, "\xff"+strings.Repeat("a", 4086)+key[:6])
		w.(http.Flusher).Flush()
		fmt.Fprint(w, key[6:]+"\xfe")
	}))
	defer app.Close()
	v := Settings{}
	r := Request{Name: "text", Description: "Read", Class: "read", Method: "GET", URL: app.URL, Answer: Answer{Text: true}}
	out, err := send(t, v, r, nil, map[string]string{"secret": key})
	if err != nil || strings.Contains(out.Output, "pencil") || !strings.Contains(out.Output, "[red") {
		t.Fatal("cut through a credential", err)
	}
}

func TestBasicAndUntrustedResponse(t *testing.T) {
	const raw = "long-user:long-password"
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u+":"+p != raw {
			t.Error("wrong basic auth")
		}
		conn, b, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		fmt.Fprintf(b, "HTTP/1.1 302 %s\r\nLocation: %%zz%s\r\nContent-Length: 0\r\n\r\n", raw, raw)
		_ = b.Flush()
	}))
	defer app.Close()
	v := Settings{Catalog: Catalog{Secrets: []RequestSecret{{Name: "login", Hosts: []string{app.Listener.Addr().String()}}}}}
	r := Request{Name: "basic", Class: "read", Description: "Check login", Method: "GET", URL: app.URL, Headers: map[string]string{"Authorization": "Basic {{secret.login}}"}}
	out, err := send(t, v, r, nil, map[string]string{"login": raw})
	if err != nil || !strings.HasPrefix(out.Output, "HTTP 302 in ") || strings.Contains(out.Output, "long-") {
		t.Fatal(out, err)
	}
}

func TestLostPostAndShortKey(t *testing.T) {
	var calls atomic.Int32
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_ = conn.Close()
	}))
	defer app.Close()
	db, _ := storetest.New(t)
	key := map[string]string{"test": "short   \t"}
	s := Service{DB: db, Secrets: vault.New(db, nil, key)}
	cfg, err := s.Save(t.Context(), domain.System, Settings{}, Catalog{
		Secrets:  []RequestSecret{{Name: "test", Hosts: []string{app.Listener.Addr().String()}}},
		Requests: []Request{{Name: "send", Method: "POST", Class: "write", Description: "Send once", URL: app.URL, Headers: map[string]string{"X-Key": "{{secret.test}}"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	run := func() error {
		_, err := s.Try(t.Context(), domain.System, "try", "send", cfg.Revision, nil)
		return err
	}
	if err = run(); err == nil || !strings.Contains(err.Error(), "ordinary text") || calls.Load() != 0 {
		t.Fatal(err, calls.Load())
	}
	key["test"] = "long-enough"
	if err = run(); !errors.Is(err, ErrLost) || calls.Load() != 1 {
		t.Fatal(err, calls.Load())
	}
}

// secretsDuring lets something happen while a secret is being read.
type secretsDuring func()

func (during secretsDuring) Secret(context.Context, string) (string, error) {
	during()
	return "pencil-cactus-934", nil
}

func (secretsDuring) Ensure(context.Context, string, func() (string, error)) (string, error) {
	return "", errors.ErrUnsupported
}

func TestTrialOfChangedSettings(t *testing.T) {
	var sent atomic.Int32
	address, host := serve(t, func(http.ResponseWriter, *http.Request) { sent.Add(1) })
	db, _ := storetest.New(t)
	cfg := Catalog{
		Secrets:  []RequestSecret{{Name: "key", Hosts: []string{host}}},
		Requests: []Request{{Name: "jobs", Method: "GET", Class: "read", Description: "Jobs", URL: address, Headers: map[string]string{"X-Key": "{{secret.key}}"}}},
	}
	saved, err := Service{DB: db}.Save(t.Context(), domain.System, Settings{}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	s := Service{DB: db, Secrets: secretsDuring(func() {
		// Another replica, which this one hears nothing from.
		cfg.Secrets = []RequestSecret{{Name: "key", Hosts: []string{host, "new.example"}}}
		if _, err := (Service{DB: db}).Save(t.Context(), domain.System, Settings{}, cfg); err != nil {
			t.Error(err)
		}
	})}
	if _, err := s.Try(t.Context(), domain.System, "try", "jobs", saved.Revision, nil); !errors.Is(err, ErrChanged) || sent.Load() != 0 {
		t.Fatal(err, sent.Load())
	}
	if _, err := s.Try(t.Context(), domain.System, "try", "jobs", saved.Revision, nil); err == nil || sent.Load() != 0 {
		t.Fatal("tried settings nobody has seen", err)
	}
}

// send sends a request the way run does, with these values for its secrets.
func send(t *testing.T, v Settings, r Request, args, values map[string]string) (exchange.Result, error) {
	t.Helper()
	out, _, err := v.plan(r, args)
	if err != nil {
		return exchange.Result{}, err
	}
	return out.Send(t.Context(), values, outbound.Options{})
}

func serve(t *testing.T, answer http.HandlerFunc) (address, host string) {
	t.Helper()
	app := httptest.NewServer(answer)
	t.Cleanup(app.Close)
	return app.URL, app.Listener.Addr().String()
}

func TestHeaderIsTrimmed(t *testing.T) {
	address, host := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-Key"); got != "pencil-cactus-934" {
			t.Errorf("got %q", got)
		}
		fmt.Fprint(w, "refused "+r.Header.Get("X-Key"))
	})
	v := Settings{Catalog: Catalog{Secrets: []RequestSecret{{Name: "key", Hosts: []string{host}}}}}
	r := Request{Name: "text", Description: "Read", Class: "read", Method: "GET", URL: address, Headers: map[string]string{"X-Key": "{{secret.key}}"}, Answer: Answer{Text: true}}
	out, err := send(t, v, r, nil, map[string]string{"key": "\tpencil-cactus-934 \t"})
	if err != nil || !strings.HasSuffix(out.Output, "refused [redacted]") {
		t.Fatal(out, err)
	}
}

func TestProtocolSwitch(t *testing.T) {
	hold := make(chan struct{})
	address, _ := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		conn, b, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		fmt.Fprint(b, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: chat\r\n\r\n")
		_ = b.Flush()
		<-hold
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		r := Request{Name: "text", Description: "Read", Class: "read", Method: "GET", URL: address, Answer: Answer{Text: true}}
		out, err := send(t, Settings{}, r, nil, nil)
		if err != nil || !out.Failed || !strings.HasPrefix(out.Output, "HTTP 101 in ") {
			t.Error(out, err)
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Error("still reading from a connection that stays open")
	}
	close(hold)
	<-done
}

func TestShownAddressIsSent(t *testing.T) {
	var sent string
	address, _ := serve(t, func(_ http.ResponseWriter, r *http.Request) { sent = r.RequestURI })
	for path, want := range map[string]string{
		"/job history/{job}":           "/job%20history/a%2Fb",
		"/jöbs/{job}/log":              "/j%C3%B6bs/a%2Fb/log",
		"/jobs/{job};v=1":              "",
		"/team%2Fapp é/{job}":          "/team%2Fapp%20%C3%A9/a%2Fb",
		"/x|y/{job}?q=a b&é=1&j={job}": "/x%7Cy/a%2Fb?q=a%20b&%C3%A9=1&j=a%2Fb",
	} {
		sent = ""
		r := Request{Name: "jobs", Description: "Read", Class: "read", Method: "GET", URL: address + path, Args: map[string]Argument{"job": {Description: "Job", Pattern: ".*"}}}
		args := map[string]string{"job": "a/b"}
		shown, err := Settings{}.Preview(r, args)
		if want == "" {
			if err == nil {
				t.Error("accepted", path)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, err := send(t, Settings{}, r, args, nil); err != nil {
			t.Fatal(err)
		}
		if line, _, _ := strings.Cut(shown, "\n"); line != "GET "+address+want || sent != want {
			t.Errorf("%s: shown %s, sent %s", path, line, sent)
		}
	}
}

func TestPreviewShowsHeaders(t *testing.T) {
	v := Settings{Catalog: Catalog{Secrets: []RequestSecret{{Name: "key", Hosts: []string{"app.example"}}}}}
	r := Request{Name: "jobs", Class: "operate", Description: "Start", Method: "POST", URL: "https://app.example/jobs", Headers: map[string]string{"x-tenant": "archive", "Authorization": "Bearer {{secret.key}}"}, Body: `{"as":"{{secret.key}}"}`}
	got, err := v.Preview(r, nil)
	want := `POST https://app.example/jobs
Header Authorization: Bearer [secret key]
Header X-Tenant: archive
Send secret key to app.example.
Body: {"as":"[secret key]"}
Return status and duration.`
	if err != nil || got != want {
		t.Fatal(got, err)
	}
}

func TestVersions(t *testing.T) {
	db, _ := storetest.New(t)
	box, _ := secretbox.New(strings.Repeat("x", 32))
	s := Service{DB: db, Box: box}
	base := func() Catalog {
		return Catalog{
			Stores: []SecretStore{
				{Name: "keys", Kind: "infisical", Config: map[string]string{"projectId": "p", "environment": "e", "clientId": "id", "clientSecret": "one"}},
				{Name: "spare", Kind: "infisical", Config: map[string]string{"projectId": "p", "environment": "e", "clientId": "id", "clientSecret": "one"}},
			},
			Secrets: []RequestSecret{{Name: "queue", Store: "keys", Key: "QUEUE", Hosts: []string{"app.example"}}, {Name: "other", Hosts: []string{"app.example"}}},
			Requests: []Request{
				{Name: "jobs", Method: "GET", Class: "read", Description: "Jobs", URL: "https://app.example/", Headers: map[string]string{"X-Key": "{{secret.queue}}"}},
				{Name: "mail", Method: "GET", Class: "read", Description: "Mail", URL: "https://app.example/mail"},
			},
		}
	}
	version := func(edit func(*Catalog)) string {
		t.Helper()
		next := base()
		edit(&next)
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
		return v.Version("jobs")
	}
	before := version(func(*Catalog) {})
	for name, edit := range map[string]func(*Catalog){
		"another request":      func(c *Catalog) { c.Requests[1].URL += "/new" },
		"another secret":       func(c *Catalog) { c.Secrets[1].Hosts = nil },
		"another store":        func(c *Catalog) { c.Stores[1].Config["folder"] = "/new" },
		"a description":        func(c *Catalog) { c.Secrets[0].Description = "Read only" },
		"a new login":          func(c *Catalog) { c.Stores[0].Config["clientSecret"] = "two" },
		"the order":            func(c *Catalog) { c.Secrets[0], c.Secrets[1] = c.Secrets[1], c.Secrets[0] },
		"one request removed":  func(c *Catalog) { c.Requests = c.Requests[:1] },
		"its secret's runners": func(c *Catalog) { c.Secrets[0].Runners = []string{"web-1"} },
	} {
		if version(edit) != before {
			t.Errorf("%s ended its approvals", name)
		}
	}
	for name, edit := range map[string]func(*Catalog){
		"its address":       func(c *Catalog) { c.Requests[0].URL += "all" },
		"its approval":      func(c *Catalog) { c.Requests[0].Ask = "policy" },
		"its secret's host": func(c *Catalog) { c.Secrets[0].Hosts = append(c.Secrets[0].Hosts, "new.example") },
		"its secret's key":  func(c *Catalog) { c.Secrets[0].Key = "OTHER" },
		"its secret's home": func(c *Catalog) { c.Secrets[0].Store = "spare" },
		"its store":         func(c *Catalog) { c.Stores[0].Config["folder"] = "/new" },
	} {
		before := version(func(*Catalog) {})
		if version(edit) == before {
			t.Errorf("%s kept its approvals", name)
		}
		if version(func(*Catalog) {}) == before {
			t.Errorf("%s and back kept its approvals", name)
		}
	}
}

// Taking a secret away from a runner ends the approvals of the scripts that use it there, also
// when it's given back.
func TestCommandVersions(t *testing.T) {
	db, _ := storetest.New(t)
	s := Service{DB: db}
	version := func(runners ...string) (string, error) {
		t.Helper()
		old, err := s.Load(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Save(t.Context(), domain.System, old, Catalog{Secrets: []RequestSecret{{Name: "queue", Runners: runners}}}); err != nil {
			t.Fatal(err)
		}
		v, err := s.Load(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return v.CommandVersion("web-1", "TOKEN=queue")
	}
	before, err := version("web-1")
	if err != nil {
		t.Fatal(err)
	}
	if same, err := version("web-1"); err != nil || same != before {
		t.Error("saving the same again ended the approvals", err)
	}
	if _, err := version("web-2"); err == nil {
		t.Error("another runner's secret can be used")
	}
	if after, err := version("web-1"); err != nil || after == before {
		t.Error("an approval came back with the runner", err)
	}
}
