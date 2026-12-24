package run

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/outbound/outboundtest"
	"github.com/zackpollard/firstline/internal/plugin/api"
)

// get asks as the code would, without a child between.
func get(t testing.TB, s *Scope, u string) (api.Answer, string, error) {
	t.Helper()
	a, body, err := s.Send(t.Context(), api.Request{Method: http.MethodGet, URL: u}, nil)
	return a, string(body), err
}

func kindOf(a api.Answer) string {
	if a.Problem != nil {
		return a.Problem.Kind
	}
	return ""
}

func mistaken(err error) bool { _, ok := errors.AsType[*api.Crash](err); return ok }

// Every way to write an address either leads to the place that somebody entered, or nowhere.
func TestAddresses(t *testing.T) {
	var other, own atomic.Int64
	o := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { other.Add(1) }))
	defer o.Close()
	scope, s := serving(t, func(http.ResponseWriter, *http.Request) { own.Add(1) })
	outboundtest.Names(t, map[string]string{"other.example.com": "127.0.0.1"})
	a, b := strings.TrimPrefix(s.URL, "http://"), strings.TrimPrefix(o.URL, "http://")
	_, port, _ := strings.Cut(b, ":")
	for _, u := range []string{"http://" + a, "HTTP://" + a + "/upper", "http://" + a + "/?u=//" + b, "http://" + a + "//" + b + "/x"} {
		own.Store(0)
		if _, _, err := get(t, scope, u); err != nil || own.Load() != 1 {
			t.Errorf("%q didn't arrive: %s", u, says(err))
		}
	}
	own.Store(0)
	for _, u := range []string{
		"http://" + b + "/", "http://" + a + "@" + b + "/", "http://" + a + "#@" + b + "/", "http://" + a + "\\@" + b + "/", "http://" + b + "\\@" + a + "/", "http://" + b + "#@" + a, "http://" + b + "?@" + a,
		"http:" + b, "http:/" + b, "//" + b, "http:///" + b, "http://" + a + "%2f@" + b, "http://" + a + "%00@" + b, "http://" + a + "\r\nHost: " + b, "http://" + a + "\t.example", " http://" + a,
		"http://127.0.0.1:" + port, "http://127.0.0.1:0" + port, "http://127.0.0.1.:" + port, "http://127.1:" + port, "http://0x7f000001:" + port, "http://2130706433:" + port, "http://[::ffff:127.0.0.1]:" + port, "http://１２７.0.0.1:" + port, "http://127。0。0。1:" + port,
		"http://localhost:" + port, "http://other.example.com:" + port, "http://%31%32%37.0.0.1:" + port,
		"https://" + a, "ftp://" + a, "file:///etc/passwd", "unix:///var/run/docker.sock", "http+unix://%2Fvar%2Frun%2Fdocker.sock/info", "ws://" + a, "", "http://", ":", "http://[::1", "http://" + a + ":80",
		"http://user@" + a, "http://user:pass@" + a, "http://" + a + "/#x", "http://" + a + "#",
		// Where a server would end up elsewhere than the author's text says.
		"http://" + a + "/../x", "http://" + a + "/a/..", "http://" + a + "/a/%2e%2e/b", "http://" + a + "/a/..%2fb", "http://" + a + "/a/..%5cb", "http://" + a + "/a/..;x/b", "http://" + a + "/./x", "http://" + a + "/a b", "http://" + a + "/ä",
	} {
		if answer, _, err := get(t, scope, u); !mistaken(err) {
			t.Errorf("%q isn't a mistake: %+v %v", u, answer, err)
		}
	}
	if other.Load() > 0 || own.Load() > 0 {
		t.Errorf("%d arrived at the other server and %d at its own", other.Load(), own.Load())
	}
}

func TestReach(t *testing.T) {
	settings := map[string]string{"site": "acme", "address": "https://Home.example.com", "path": "https://home.example.net:8443/api/", "evil": "x.example.org/", "dots": "a.b", "empty": ""}
	for _, c := range []struct {
		reach    Reach
		yes, not []string
	}{
		{Reach{Host: "api.example.com"}, []string{"https://api.example.com", "https://API.example.com:443/x"}, []string{"http://api.example.com", "https://api.example.com:8443", "https://xapi.example.com", "https://a.api.example.com", "https://api.example.com.example.org", "https://api.example.com."}},
		{Reach{Host: "api.example.com:8443"}, []string{"https://api.example.com:8443/"}, []string{"https://api.example.com/"}},
		{Reach{Host: "*.example.com"}, []string{"https://a.example.com", "https://a.b.example.com"}, []string{"https://example.com", "https://.example.com", "https://aexample.com", "http://a.example.com", "http://a.example.com:443", "https://a.example.com:8443"}},
		{Reach{Host: "{site}.example.com"}, []string{"https://acme.example.com"}, []string{"https://other.example.com", "https://{site}.example.com"}},
		{Reach{Host: "*.{site}.example.com"}, []string{"https://a.acme.example.com"}, []string{"https://a.example.com", "https://acme.example.com"}},
		{Reach{Host: "{evil}.example.com"}, nil, []string{"https://x.example.org/.example.com", "https://x.example.org"}},
		{Reach{Host: "{dots}.example.com"}, nil, []string{"https://a.b.example.com"}},
		{Reach{Host: "{empty}.example.com"}, nil, []string{"https://.example.com", "https://example.com"}},
		{Reach{Host: "{unknown}.example.com"}, nil, []string{"https://.example.com", "https://unknown.example.com"}},
		{Reach{Setting: "address"}, []string{"https://home.example.com/x", "https://home.example.com:443"}, []string{"http://home.example.com", "https://home.example.com:444"}},
		{Reach{Setting: "path"}, []string{"https://home.example.net:8443/elsewhere"}, []string{"https://home.example.net/api/"}},
		{Reach{Setting: "empty"}, nil, []string{"https://home.example.com", "http://"}},
		{Reach{}, nil, []string{"https://home.example.com"}},
	} {
		s := &Scope{Network: []Reach{c.reach}, Settings: settings}
		for _, u := range c.yes {
			if _, _, err := s.reach(u); err != nil {
				t.Errorf("%+v doesn't lead to %s", c.reach, u)
			}
		}
		for _, u := range c.not {
			if _, _, err := s.reach(u); err == nil {
				t.Errorf("%+v leads to %s", c.reach, u)
			}
		}
	}
}

// An address in the plugin's file never leads into the private network, whatever its name resolves
// to. The same address that somebody entered may.
func TestAPrivateHost(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("it arrived") }))
	defer s.Close()
	s.Config.ErrorLog = nil
	_, port, _ := strings.Cut(strings.TrimPrefix(s.URL, "https://"), ":")
	outboundtest.Names(t, map[string]string{"api.example.com": "127.0.0.1"})
	scope := &Scope{Entered: http.DefaultTransport, Network: []Reach{{Host: "api.example.com:" + port}, {Host: "*.example.org"}, {Host: "127.0.0.1:" + port}}}
	for _, u := range []string{"https://api.example.com:" + port, "https://127.0.0.1:" + port} {
		if a, _, err := get(t, scope, u); kindOf(a) != api.Private || err != nil {
			t.Errorf("%s: %+v %v", u, a, err)
		}
	}
	if a, _, err := get(t, scope, "https://nobody.example.org"); kindOf(a) != api.Unreachable || err != nil {
		t.Errorf("%+v %v", a, err)
	}
	if r := scope.Report(); r != (Report{}) {
		t.Errorf("%+v, although nothing left", r)
	}
	// What somebody entered goes by the rules of its family.
	scope = &Scope{Entered: outbound.Client(outbound.Options{PublicOnly: true, Once: true}).Transport, Network: []Reach{{Setting: "address"}}, Settings: map[string]string{"address": s.URL}}
	if a, _, err := get(t, scope, s.URL); kindOf(a) != api.Private || err != nil {
		t.Errorf("%+v %v", a, err)
	}
}

// raw is a service that shows each request as it came, and answers with a text of its own.
func raw(t *testing.T, answer string) (*Scope, <-chan string) {
	l, err := net.Listen("tcp", "127.0.0.1:0") //nolint:noctx // a test's own
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	got := make(chan string, 200)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				var b strings.Builder
				r := bufio.NewReader(c)
				for {
					line, err := r.ReadString('\n')
					b.WriteString(line)
					if err != nil || line == "\r\n" {
						break
					}
				}
				got <- b.String()
				fmt.Fprint(c, answer)
				time.Sleep(20 * time.Millisecond)
				c.Close()
			}()
		}
	}()
	u := "http://" + l.Addr().String()
	return &Scope{Entered: entered, Network: []Reach{{Setting: "address"}}, Settings: map[string]string{"address": u, "token": "hunter2-is-secret"}}, got
}

func TestHeaders(t *testing.T) {
	scope, got := raw(t, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok")
	u := scope.Settings["address"]
	for _, h := range []map[string]string{
		{"X-A": "b\r\nX-Injected: 1"}, {"X-A: 1\r\nX-Injected": "b"}, {"X A": "b"}, {"": "b"}, {"X-A": "\x00"}, {"X-Ä": "b"},
		{"Authorization": "mine", "authorization": "mine"}, {"Host": "elsewhere.example.com"}, {"host": "elsewhere.example.com"}, {"Content-Length": "999"},
		{"Transfer-Encoding": "chunked"}, {"Connection": "Authorization, close"}, {"Upgrade": "websocket"}, {"Accept-Encoding": "br"}, {"Proxy-Authorization": "x"}, {"Expect": "100-continue"},
	} {
		if _, _, err := scope.Send(t.Context(), api.Request{Method: "GET", URL: u, Headers: h}, nil); !mistaken(err) {
			t.Errorf("%q: %v", h, err)
		}
	}
	if len(got) > 0 {
		t.Fatal("one arrived", <-got)
	}
	// What the file says wins over the code.
	scope.Network[0].Headers = map[string]string{"Authorization": "Bearer {token}", "X-Site": "home", "X-None": "{none}"}
	if _, _, err := scope.Send(t.Context(), api.Request{Method: "GET", URL: u, Headers: map[string]string{"authorization": "mine", "x-own": "ü"}}, nil); err != nil {
		t.Fatal(says(err))
	}
	req := <-got
	for _, line := range []string{"Authorization: Bearer hunter2-is-secret\r\n", "X-Site: home\r\n", "X-Own: ü\r\n", "Connection: close\r\n"} {
		if !strings.Contains(req, line) {
			t.Errorf("no %q in\n%s", line, req)
		}
	}
	if strings.Contains(req, "mine") || strings.Contains(req, "X-None") {
		t.Error(req)
	}
	scope.Network[0].Basic = "{user}:{token}"
	if _, _, err := get(t, scope, u); err != nil {
		t.Fatal(says(err))
	}
	if req := <-got; !strings.Contains(req, "Authorization: Basic "+base64.StdEncoding.EncodeToString([]byte(":hunter2-is-secret"))) {
		t.Error(req)
	}
	// A token that was copied with the end of its line says which field it is.
	scope.Settings["token"], scope.Network[0].Basic = "abc\n", ""
	a, _, err := get(t, scope, u)
	if err != nil || kindOf(a) != "invalid" || a.Problem.Field != "token" || len(got) > 0 {
		t.Errorf("%+v %v", a, err)
	}
	// Without any login the header isn't there at all.
	scope.Settings["token"] = ""
	if _, _, err := get(t, scope, u); err != nil {
		t.Fatal(says(err))
	}
	if req := <-got; strings.Contains(req, "Authorization") {
		t.Error(req)
	}
}

func TestMethods(t *testing.T) {
	scope, got := raw(t, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
	u := scope.Settings["address"]
	// TRACE shows the login to the code, and CONNECT makes a tunnel.
	for _, m := range []string{"TRACE", "CONNECT", "get", "", "GET / HTTP/1.1\r\nX: y\r\n\r\nGET"} {
		if _, _, err := scope.Send(t.Context(), api.Request{Method: m, URL: u}, nil); !mistaken(err) {
			t.Errorf("%q: %v", m, err)
		}
	}
	for _, m := range api.ValuesOf[api.FetchOptions]("method") {
		if _, _, err := scope.Send(t.Context(), api.Request{Method: m, URL: u}, nil); err != nil {
			t.Error(m, says(err))
		}
		req := <-got
		if !strings.HasPrefix(req, m+" ") || (m == "POST" || m == "PUT" || m == "PATCH") != strings.Contains(req, "Content-Length: 0") {
			t.Error(req)
		}
	}
	if len(got) > 0 {
		t.Error("more arrived than was sent")
	}
}

func TestWhatTheCodeIsntGiven(t *testing.T) {
	const token, short = `hunter2+is/the "secret"`, "abc"
	scope, _ := serving(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Echo", r.Header.Get("Authorization"))
		w.Header().Add("Set-Cookie", "session=a; Expires=Thu, 24 Dec 2026 10:00:00 GMT")
		w.Header().Add("Set-Cookie", "login="+r.Header.Get("Authorization"))
		in, _ := json.Marshal(token)
		fmt.Fprintf(w, "%s %s %s %s %s %s abc", token, in, url.QueryEscape(token), url.PathEscape(token), base64.StdEncoding.EncodeToString([]byte(token)), r.Header.Get("Authorization"))
	})
	scope.Settings["token"], scope.Settings["user"], scope.Hidden = token, "alice", []string{token, short, ""}
	scope.Network[0].Basic = "{user}:{token}"
	a, body, err := get(t, scope, scope.Settings["address"])
	if err != nil {
		t.Fatal(says(err))
	}
	all := body + quoted(a)
	if len(a.Cookies) != 2 || a.Cookies[0] != "session=a; Expires=Thu, 24 Dec 2026 10:00:00 GMT" {
		t.Errorf("%q", a.Cookies)
	}
	for _, bad := range []string{"hunter2", "aHVudGVyM", "YWxpY2U6"} {
		if strings.Contains(all, bad) {
			t.Errorf("%q is in %s", bad, all)
		}
	}
	// Three letters would cut holes into every answer.
	if !strings.HasSuffix(body, " abc") {
		t.Error(body)
	}
}

// A large answer with a login in every line, and one that looks like it might have.
func TestMaskingIsFast(t *testing.T) {
	const token = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaab"
	answer := bytes.Repeat([]byte("a"), api.AnswerSize-1000)
	scope, _ := serving(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(answer) })
	scope.Hidden = []string{token, "another-secret", "and-a-third-one"}
	at := time.Now()
	if _, _, err := get(t, scope, scope.Settings["address"]); err != nil {
		t.Fatal(says(err))
	}
	if took := time.Since(at); took > 10*time.Second { // usually a tenth of one
		t.Errorf("it took %v", took)
	}
}

// Nothing is followed. Another host would get the page, and the 200 of a login page isn't a yes.
func TestRedirects(t *testing.T) {
	var followed atomic.Int64
	scope, _ := serving(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/login" {
			followed.Add(1)
			return
		}
		http.Redirect(w, r, "/login", http.StatusFound)
	})
	for _, through := range []http.RoundTripper{http.DefaultTransport, outbound.Client(outbound.Options{Redirects: true}).Transport} {
		scope := fresh(scope)
		scope.Entered = through
		a, _, err := scope.Send(t.Context(), api.Request{Method: "POST", URL: scope.Settings["address"], Delivers: &api.Yes{}}, nil)
		if err != nil || a.Status != http.StatusFound || a.Headers["location"] != "/login" || followed.Load() > 0 {
			t.Errorf("%+v %v, followed %d", a, err, followed.Load())
		}
		if r := scope.Report(); r.Page != No || r.PageStatus != http.StatusFound || r.Worked {
			t.Errorf("%+v", r)
		}
	}
}

// An answer of 101 takes the connection out of the client's hands, and nothing that follows counts.
func TestAnswersThatMakeNoSense(t *testing.T) {
	for _, answer := range []string{"HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n", "SSH-2.0-OpenSSH_9.9\r\n", "HTTP/1.1 007 Bond\r\n\r\n", ""} {
		scope, _ := raw(t, answer)
		at := time.Now()
		a, _, err := scope.Send(limit(t, time.Second), api.Request{Method: "POST", URL: scope.Settings["address"], Delivers: &api.Yes{}}, []byte("page"))
		if err != nil || kindOf(a) != api.Unreachable || time.Since(at) > 2*time.Second {
			t.Errorf("%.30q: %+v %v after %v", answer, a, err, time.Since(at))
		}
		if r := scope.Report(); r.Page != Unknown {
			t.Errorf("%.30q: %+v", answer, r)
		}
	}
}

// Go repeats a GET by itself when a connection that it kept breaks. That would be a second page.
func TestNothingIsRepeated(t *testing.T) {
	for name, r := range map[string]api.Request{"GET": {Method: "GET"}, "POST": {Method: "POST"}, "with a key": {Method: "POST", Headers: map[string]string{"Idempotency-Key": "1"}}} {
		var got atomic.Int64
		scope, _ := serving(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/ring" {
				got.Add(1)
				panic(http.ErrAbortHandler)
			}
		})
		scope.Entered = http.DefaultTransport.(*http.Transport).Clone() // which keeps connections
		for range 3 {
			if _, _, err := get(t, scope, scope.Settings["address"]+"/before"); err != nil {
				t.Fatal(says(err))
			}
		}
		r.URL, r.Delivers = scope.Settings["address"]+"/ring", &api.Yes{}
		a, _, err := scope.Send(t.Context(), r, nil)
		if err != nil || kindOf(a) != api.Unreachable || got.Load() != 1 || scope.Report().Page != Unknown {
			t.Errorf("%s: it came %d times, %+v %v", name, got.Load(), a, err)
		}
	}
}

func TestLimits(t *testing.T) {
	scope, _ := serving(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/headers":
			for i := range 70 {
				w.Header().Set(fmt.Sprint("X-", i), strings.Repeat("x", 1000))
			}
		case "/large":
			_, _ = w.Write(make([]byte, api.AnswerSize+1))
		case "/endless":
			for b := make([]byte, 1<<20); ; {
				if _, err := w.Write(b); err != nil {
					return
				}
			}
		case "/broken":
			w.Header().Set("Content-Length", "100")
			fmt.Fprint(w, "ok")
			panic(http.ErrAbortHandler)
		case "/most":
			_, _ = w.Write(make([]byte, api.AnswerSize-1000))
		}
	})
	u := scope.Settings["address"]
	for path, want := range map[string]string{"/headers": api.TooLarge, "/large": api.TooLarge, "/endless": api.TooLarge, "/broken": api.Unreachable, "/most": ""} {
		if a, _, err := get(t, fresh(scope), u+path); err != nil || kindOf(a) != want {
			t.Errorf("%s: %+v %v", path, a.Problem, says(err))
		}
	}
	for _, r := range []api.Request{{Headers: map[string]string{"x": strings.Repeat("x", api.RequestHeaders)}}, {URL: strings.Repeat("/x", api.RequestHeaders)}} {
		r.Method, r.URL = "GET", u+r.URL
		if _, _, err := fresh(scope).Send(t.Context(), r, nil); !mistaken(err) {
			t.Errorf("a request of %d bytes went out", len(quoted(r)))
		}
	}
	// All the answers of a call together.
	all := fresh(scope)
	n := 0
	for ; n < 20; n++ {
		if a, _, _ := all.serve(t.Context(), t.Context(), api.Ask{HTTP: &api.Request{Method: "GET", URL: u + "/most"}}, nil); kindOf(a) == api.TooLarge {
			break
		}
	}
	if n != api.AnswersSize/api.AnswerSize {
		t.Errorf("%d of the largest answers fit", n)
	}
	if a, _, err := all.Send(t.Context(), api.Request{Method: "GET", URL: u + "/most"}, nil); err != nil || a.Status != 200 {
		t.Errorf("Firstline's own request after that: %+v %v", a, says(err))
	}
	// And their number, also of those that failed.
	many := fresh(scope)
	ask := func(path string) error {
		_, _, err := many.serve(t.Context(), t.Context(), api.Ask{HTTP: &api.Request{Method: "GET", URL: u + path}}, nil)
		return err
	}
	for i := range api.Requests {
		if err := ask([]string{"", "/broken"}[i%2]); err != nil {
			t.Fatal(i, says(err))
		}
	}
	if err := ask(""); !mistaken(err) {
		t.Error("one more than that went out")
	}
	// Then Firstline sends the page in its plain form, and that isn't the code's request.
	if a, _, err := many.Send(t.Context(), api.Request{Method: "POST", URL: u, Delivers: &api.Yes{}}, []byte("page")); err != nil || a.Status != 200 || many.Report().Page != Yes {
		t.Errorf("the plain form after that: %+v %v, %+v", a, says(err), many.Report())
	}
	if _, _, err := scope.Send(t.Context(), api.Request{Method: "GET", URL: u, Headers: maps.Collect(func(yield func(string, string) bool) {
		for i := range 101 {
			if !yield(fmt.Sprint("x-", i), "") {
				return
			}
		}
	})}, nil); !mistaken(err) {
		t.Error("101 headers went out")
	}
}

// One request has 10 seconds, whatever its call has.
func TestARequestHasItsOwnTime(t *testing.T) {
	t.Parallel()
	scope, _ := serving(t, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	at := time.Now()
	a, _, err := scope.Send(limit(t, 30*time.Second), api.Request{Method: "GET", URL: scope.Settings["address"], Delivers: &api.Yes{}}, nil)
	if took := time.Since(at); err != nil || kindOf(a) != api.Timeout || took < api.RequestTime || took > 2*api.RequestTime {
		t.Errorf("%+v %v after %v", a, err, took)
	}
	if r := scope.Report(); r.Page != Unknown {
		t.Errorf("%+v", r)
	}
}

func TestTime(t *testing.T) {
	scope, _ := serving(t, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	u := scope.Settings["address"]
	at := time.Now()
	a, _, err := scope.Send(limit(t, 200*time.Millisecond), api.Request{Method: "GET", URL: u}, nil)
	if err != nil || kindOf(a) != api.Timeout || time.Since(at) > time.Second {
		t.Errorf("%+v %v after %v", a, err, time.Since(at))
	}
	if r := scope.Report(); r != (Report{}) {
		t.Errorf("%+v", r)
	}
	for value, want := range map[string]int64{"": 0, "120": 120, "-5": 0, "soon": 0, time.Now().Add(time.Minute).UTC().Format(http.TimeFormat): 60, "Wed, 21 Oct 2015 07:28:00 GMT": 0, "99999999999999999999": 86400, "100000": 86400, "-99999999999999999999": 0} {
		if got := after(value); got < want-2 || got > want {
			t.Errorf("Retry-After %q is %d, want %d", value, got, want)
		}
	}
}

// What the report says is what somebody decides by: whether a page goes out again, and whether a call
// may be repeated.
func TestReport(t *testing.T) {
	scope, s := serving(t, func(w http.ResponseWriter, r *http.Request) {
		status, err := strconv.Atoi(r.URL.Path[1:])
		if err != nil {
			panic(http.ErrAbortHandler)
		}
		w.WriteHeader(status)
		fmt.Fprint(w, `{"ok":true,"code":19}`)
	})
	host := strings.TrimPrefix(s.URL, "http://")
	type ask struct {
		method, path string
		yes          *api.Yes
	}
	status, ok, no := &api.Yes{}, &api.Yes{JSON: map[string]any{"ok": true}}, &api.Yes{JSON: map[string]any{"code": 0.0}}
	for name, c := range map[string]struct {
		asks []ask
		want Report
	}{
		"nothing":                   {nil, Report{}},
		"a look":                    {[]ask{{"GET", "/200", nil}}, Report{Last: 200, Worked: true}},
		"a change":                  {[]ask{{"POST", "/200", nil}, {"GET", "/404", nil}}, Report{Last: 404, Worked: true, Changed: host}},
		"a login that's refused":    {[]ask{{"POST", "/401", nil}}, Report{Last: 401}},
		"and one after a change":    {[]ask{{"DELETE", "/200", nil}, {"POST", "/403", nil}}, Report{Last: 403, Worked: true, Changed: host}},
		"a change that failed":      {[]ask{{"PUT", "/500", nil}}, Report{Last: 500, Changed: host}},
		"a page":                    {[]ask{{"POST", "/204", status}}, Report{Page: Yes, PageStatus: 204, Last: 204, Worked: true, Changed: host}},
		"a page by GET":             {[]ask{{"GET", "/200", status}}, Report{Page: Yes, PageStatus: 200, Last: 200, Worked: true}},
		"a page that's refused":     {[]ask{{"POST", "/400", status}}, Report{Page: No, PageStatus: 400, Last: 400, Changed: host}},
		"a 200 that says yes":       {[]ask{{"POST", "/200", ok}}, Report{Page: Yes, PageStatus: 200, Last: 200, Worked: true, Changed: host}},
		"a 200 that says no":        {[]ask{{"POST", "/200", no}}, Report{Page: No, PageStatus: 200, Last: 200, Worked: true, Changed: host}},
		"a 500 that says yes":       {[]ask{{"POST", "/500", ok}}, Report{Page: No, PageStatus: 500, Last: 500, Changed: host}},
		"once more after a no":      {[]ask{{"POST", "/401", status}, {"POST", "/200", status}}, Report{Page: Yes, PageStatus: 200, Last: 200, Worked: true, Changed: host}},
		"something else after that": {[]ask{{"POST", "/200", status}, {"GET", "/500", nil}}, Report{Page: Yes, PageStatus: 200, Last: 500, Worked: true, Changed: host}},
	} {
		s := fresh(scope)
		for _, a := range c.asks {
			if _, _, err := s.Send(t.Context(), api.Request{Method: a.method, URL: scope.Settings["address"] + a.path, Delivers: a.yes}, nil); err != nil {
				t.Fatal(name, says(err))
			}
		}
		if got := s.Report(); got != c.want {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
	// After a yes, and after no answer at all, no second one goes out.
	for _, path := range []string{"/200", "/broken"} {
		s := fresh(scope)
		for i := range 2 {
			_, _, err := s.Send(t.Context(), api.Request{Method: "GET", URL: scope.Settings["address"] + path, Delivers: status}, nil)
			if mistaken(err) != (i == 1) {
				t.Errorf("%s, request %d: %v", path, i, err)
			}
		}
	}
}

func TestHolds(t *testing.T) {
	for _, c := range []struct {
		raw, want string
		yes       bool
	}{
		{`{"ok":true}`, `{"ok":true}`, true},
		{` {"id":"x","ok":true,"more":[1,{"ok":false}]} `, `{"ok":true}`, true},
		{`{"ok":"true"}`, `{"ok":true}`, false},
		{`{"ok":1}`, `{"ok":true}`, false},
		{`{"ok":null}`, `{"ok":true}`, false},
		{`{}`, `{"ok":null}`, false},
		{`{"ok":null}`, `{"ok":null}`, true},
		{`{"code":0.0}`, `{"code":0}`, true},
		{`{"code":[]}`, `{"code":0}`, false},
		{`{"code":{}}`, `{"code":0}`, false},
		{`{"a":{"b":{"c":"d"},"x":1}}`, `{"a":{"b":{"c":"d"}}}`, true},
		{`{"a":{"b":{"c":"e"}}}`, `{"a":{"b":{"c":"d"}}}`, false},
		{`{"a":[{"b":1}]}`, `{"a":{"b":1}}`, false},
		{`{"ok":true,"ok":false}`, `{"ok":true}`, false}, // as most readers have it, the last one counts
		{`{"ok":false,"ok":true}`, `{"ok":true}`, true},
		{`{"ok":true}{"ok":false}`, `{"ok":true}`, false},
		{`{"ok":true} nonsense`, `{"ok":true}`, false},
		{`{"ok":true`, `{"ok":true}`, false},
		{`[{"ok":true}]`, `{"ok":true}`, false},
		{`"ok"`, `{"ok":true}`, false},
		{``, `{"ok":true}`, false},
		{`<html>`, `{"ok":true}`, false},
	} {
		var want map[string]any
		if err := json.Unmarshal([]byte(c.want), &want); err != nil {
			t.Fatal(err)
		}
		if holds([]byte(c.raw), want) != c.yes {
			t.Errorf("%s has %s: want %v", c.raw, c.want, c.yes)
		}
	}
}

// The service and the code can agree on something that's large and deep. The server compares it after
// the call's time is over, so that has to take no time worth mentioning.
func TestHoldsIsFast(t *testing.T) {
	const depth = 4000
	deep := func(inside string) string {
		return strings.Repeat(`{"a":`, depth) + inside + strings.Repeat("}", depth)
	}
	var want map[string]any
	if err := json.Unmarshal([]byte(deep(`{"b":1}`)), &want); err != nil {
		t.Fatal(err)
	}
	filled := `"` + strings.Repeat("x", api.AnswerSize-10*depth) + `"`
	at := time.Now()
	for raw, yes := range map[string]bool{deep(`{"c":` + filled + `,"b":1}`): true, deep(`{"b":` + filled + `}`): false} {
		if holds([]byte(raw), want) != yes {
			t.Errorf("%d bytes hold it: want %v", len(raw), yes)
		}
	}
	if took := time.Since(at); took > 3*time.Second { // usually a fiftieth of one
		t.Errorf("it took %v", took)
	}
}

// Headers are kept while they're read, before anybody can count them. Go's own limit is 10 MB, and
// short ones need many times that in memory.
func TestAnAnswerOfHeaders(t *testing.T) {
	line := []byte("a: b\r\n")
	scope, _ := serving(t, func(w http.ResponseWriter, _ *http.Request) {
		c, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer c.Close()
		fmt.Fprint(c, "HTTP/1.1 200 OK\r\n")
		for many := bytes.Repeat(line, 10_000); ; {
			if _, err := c.Write(many); err != nil {
				return
			}
		}
	})
	var a api.Answer
	var err error
	grew := peak(func() { a, _, err = get(t, scope, scope.Settings["address"]) })
	if err != nil || kindOf(a) != api.TooLarge {
		t.Errorf("%+v %v", a, says(err))
	}
	if grew > 40 {
		t.Errorf("the server took %d MB", grew)
	}
}

// Rows of an uploaded file and pages of a site are only for the families that have them.
func TestRowsAndFile(t *testing.T) {
	var got []byte
	scope, _ := serving(t, func(_ http.ResponseWriter, r *http.Request) { got, _ = io.ReadAll(r.Body) })
	ask := api.Ask{Rows: &api.Rows{Table: "monitor", Columns: []string{"id"}, Limit: 5}}
	if _, _, err := scope.serve(t.Context(), t.Context(), ask, nil); !mistaken(err) {
		t.Error(err)
	}
	file := api.Request{Method: "PUT", URL: scope.Settings["address"], File: "index.html"}
	if _, _, err := scope.Send(t.Context(), file, nil); !mistaken(err) {
		t.Error(err)
	}
	scope.Rows = func(_ context.Context, r api.Rows) (json.RawMessage, error) {
		switch r.Table {
		case "monitor":
			return json.RawMessage(quoted(r)), nil
		case "large":
			return make([]byte, api.AnswerSize+1), nil
		}
		return nil, errors.New("SQL logic error in /var/lib/firstline")
	}
	if _, body, err := scope.serve(t.Context(), t.Context(), ask, nil); err != nil || !strings.Contains(string(body), "monitor") {
		t.Error(string(body), err)
	}
	for table, want := range map[string]string{"large": api.TooLarge, "nobody": "other"} {
		if a, _, err := scope.serve(t.Context(), t.Context(), api.Ask{Rows: &api.Rows{Table: table}}, nil); err != nil || kindOf(a) != want || strings.Contains(a.Problem.Text, "/var") {
			t.Errorf("%s: %+v %v", table, a.Problem, err)
		}
	}
	page := strings.Repeat("<p>", api.RequestBody) // more than code could send itself
	scope.File = func(_ context.Context, path string) (io.ReadCloser, int64, error) {
		if path != "index.html" {
			return nil, 0, errors.New("no")
		}
		return io.NopCloser(strings.NewReader(page)), int64(len(page)), nil
	}
	if a, _, err := scope.Send(t.Context(), file, nil); err != nil || a.Status != 200 || string(got) != page {
		t.Errorf("%+v %v, %d bytes arrived", a, err, len(got))
	}
	file.File = "../secrets"
	if _, _, err := scope.Send(t.Context(), file, nil); !mistaken(err) {
		t.Error(err)
	}
	for _, a := range []api.Ask{{}, {HTTP: &file, Rows: ask.Rows}} {
		if _, _, err := scope.serve(t.Context(), t.Context(), a, nil); !mistaken(err) {
			t.Error(err)
		}
	}
	if _, _, err := (*Scope)(nil).serve(t.Context(), t.Context(), api.Ask{HTTP: &file}, nil); !mistaken(err) {
		t.Error(err)
	}
}
