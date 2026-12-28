package runner

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/outbound/outboundtest"
	"github.com/zackpollard/firstline/internal/requests/exchange"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

var milliseconds = regexp.MustCompile(`in \d+ ms`)

const requestKey = "pencil+cactus/934"

func send(t *testing.T, h host, r exchange.Request, values map[string]string) runnerproto.Result {
	t.Helper()
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), secureSession{}, true), 5*time.Second)
	defer cancel()
	return h.execute(ctx, runnerproto.Call{ID: "request", Tool: runnerproto.RequestTool, Class: domain.ClassRead, Args: raw, Values: values}, time.Now())
}

func TestRequest(t *testing.T) {
	var calls atomic.Int32
	raw := func(w http.ResponseWriter, head string) (net.Conn, *bufio.ReadWriter) {
		conn, b, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return nil, nil
		}
		fmt.Fprint(b, head)
		_ = b.Flush()
		return conn, b
	}
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if key := r.Header.Get("X-Key"); key != "" && key != requestKey {
			t.Error("wrong key")
		}
		switch r.URL.EscapedPath() {
		case "/jobs/a%2Fb":
			fmt.Fprint(w, `{"items":[{"size":42},{"size":88},{"size":90}],"drop":"private"}`)
		case "/echo":
			for _, s := range []string{requestKey, url.QueryEscape(requestKey), base64.StdEncoding.EncodeToString([]byte("user:" + requestKey))} {
				w.Header().Add("X-Echo", s)
			}
			w.WriteHeader(http.StatusForbidden)
			quoted, _ := json.Marshal(map[string]string{"error": "key " + requestKey + " is wrong", requestKey: "x", "twice": fmt.Sprintf("%q", requestKey), "url": url.QueryEscape(requestKey), "path": url.PathEscape(requestKey)})
			_, _ = w.Write(quoted)
		case "/large":
			fmt.Fprint(w, strings.Repeat("x", 1<<20+1))
		case "/away":
			http.Redirect(w, r, "/jobs/a%2Fb", http.StatusFound)
		case "/broken":
			fmt.Fprint(w, `{"items":`)
		case "/switch":
			conn, _ := raw(w, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: chat\r\n\r\n")
			t.Cleanup(func() { _ = conn.Close() })
		case "/cut":
			conn, _ := raw(w, "HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\nhalf")
			_ = conn.Close()
		case "/gone":
			conn, _ := raw(w, "")
			_ = conn.Close()
		default:
			t.Error("unexpected request", r.URL)
		}
	}))
	defer app.Close()
	h := testHost(t, "requests: ['"+app.URL+"']")
	fields := exchange.Answer{Limit: 2, Fields: []exchange.AnswerField{{Name: "count", Path: "items.*.size"}, {Name: "age", Path: "age"}}}
	text := exchange.Answer{Text: true}
	echoed := exchange.Answer{Fields: []exchange.AnswerField{{Name: "error", Path: "error"}, {Name: "twice", Path: "twice"}, {Name: "url", Path: "url"}, {Name: "path", Path: "path"}}}
	for name, tc := range map[string]struct {
		path   string
		answer exchange.Answer
		want   string
		failed bool
	}{
		"status only":      {"/jobs/{job}", exchange.Answer{}, "HTTP 200 in # ms", false},
		"fields":           {"/jobs/{job}", fields, "HTTP 200 in # ms\n{\"count\":[42,88]}\nOther fields left out.\nNo match for age", false},
		"text":             {"/broken", text, "HTTP 200 in # ms\n{\"items\":", false},
		"echo in text":     {"/echo", text, "[redacted]", true},
		"echo in fields":   {"/echo", echoed, "[redacted]", true},
		"too large":        {"/large", text, "HTTP 200 in # ms\nThe answer was too large to show.", false},
		"redirect":         {"/away", exchange.Answer{}, "HTTP 302 in # ms", false},
		"broken JSON":      {"/broken", fields, "HTTP 200 in # ms\nThe answer wasn't valid JSON.", false},
		"another protocol": {"/switch", text, "HTTP 101 in # ms\nThe app switched to another protocol, so there's no answer to read.", true},
		"answer cut short": {"/cut", text, "HTTP 200 in # ms\nThe answer was lost. Check before repeating the request.", true},
		"connection went":  {"/gone", text, exchange.ErrLost.Error(), true},
	} {
		calls.Store(0)
		r := exchange.Request{Method: "GET", URL: app.URL + tc.path, Headers: map[string]string{"X-Key": "{{secret.key}}"}, Args: map[string]string{"job": "a/b"}, Secrets: []string{"key"}, Answer: tc.answer}
		got := send(t, h, r, map[string]string{"key": requestKey})
		out := milliseconds.ReplaceAllString(got.Output, "in # ms")
		right := out == tc.want
		if tc.want == "[redacted]" {
			right = strings.Contains(out, tc.want)
		}
		if got.IsError != tc.failed || !right || calls.Load() != 1 {
			t.Errorf("%s: %v %q, sent %d times", name, got.IsError, out, calls.Load())
		}
		for _, s := range []string{requestKey, url.QueryEscape(requestKey), "pencil", "cactus", "private"} {
			if strings.Contains(got.Output, s) {
				t.Errorf("%s: %q got out in %q", name, s, got.Output)
			}
		}
	}
}

// An app that never answers may still have done what it was asked.
func TestRequestWithoutAnswer(t *testing.T) {
	held := make(chan struct{})
	app := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-held }))
	defer app.Close()
	defer close(held)
	e := enrolledClient(t)
	put(t, e.host.configFile, "requests: ['"+app.URL+"']")
	args, _ := json.Marshal(exchange.Request{Method: "POST", URL: app.URL})
	call := runnerproto.Call{ID: "slow", Tool: runnerproto.RequestTool, Class: domain.ClassOperate, Args: args, Deadline: e.clk.Now().Add(200 * time.Millisecond)}
	call.Sign(e.core, e.state.ID)
	e.start(t.Context(), call, nil)
	e.workers.Wait()
	if got := e.state.Pending["slow"]; !got.IsError || strings.Contains(got.Output, runnerproto.DidNotRun) || strings.HasPrefix(got.Output, exchange.Answered) {
		t.Fatal(got)
	}
}

// What was signed is what's sent, and only once. Somebody in between can't change where it goes,
// what it says, what comes back or which secrets go with it.
func TestRequestIsSigned(t *testing.T) {
	var got atomic.Int32
	app := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got.Add(1)
		if r.Header.Get("X-Key") != requestKey {
			t.Error("another key")
		}
	}))
	defer app.Close()
	e := enrolledClient(t)
	put(t, e.host.configFile, "requests: ['"+app.URL+"']")
	ctx := context.WithValue(t.Context(), secureSession{}, true)
	r := exchange.Request{Method: "POST", URL: app.URL + "/{job}", Headers: map[string]string{"X-Key": "{{secret.key}}"}, Body: `{"a":"b"}`, Args: map[string]string{"job": "one"}, Secrets: []string{"key"}, Answer: exchange.Answer{Fields: []exchange.AnswerField{{Name: "state", Path: "state"}}}}
	args := func(change func(*exchange.Request)) []byte {
		next := r
		change(&next)
		raw, err := json.Marshal(next)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	call := runnerproto.Call{ID: "signed", Tool: runnerproto.RequestTool, Class: domain.ClassPlatform, Args: args(func(*exchange.Request) {}), Values: map[string]string{"key": requestKey}, Deadline: e.clk.Now().Add(time.Minute)}
	call.Sign(e.core, e.state.ID)
	for name, change := range map[string]func(*runnerproto.Call){
		"method":  func(c *runnerproto.Call) { c.Args = args(func(r *exchange.Request) { r.Method = "DELETE" }) },
		"address": func(c *runnerproto.Call) { c.Args = args(func(r *exchange.Request) { r.URL += "/all" }) },
		"headers": func(c *runnerproto.Call) { c.Args = args(func(r *exchange.Request) { r.Headers = nil }) },
		"body":    func(c *runnerproto.Call) { c.Args = args(func(r *exchange.Request) { r.Body = `{"a":"c"}` }) },
		"argument": func(c *runnerproto.Call) {
			c.Args = args(func(r *exchange.Request) { r.Args = map[string]string{"job": "two"} })
		},
		"answer": func(c *runnerproto.Call) {
			c.Args = args(func(r *exchange.Request) { r.Answer = exchange.Answer{Text: true} })
		},
		"value":     func(c *runnerproto.Call) { c.Values = map[string]string{"key": "another-key-934"} },
		"no value":  func(c *runnerproto.Call) { c.Values = nil },
		"more time": func(c *runnerproto.Call) { c.Deadline = c.Deadline.Add(time.Hour) },
		"call ID":   func(c *runnerproto.Call) { c.ID = "again" },
	} {
		forged := call
		change(&forged)
		e.start(ctx, forged, nil)
		e.workers.Wait()
		if got.Load() != 0 || len(e.state.pending()) != 0 {
			t.Fatalf("took a call with another %s", name)
		}
	}
	for range 2 {
		e.start(ctx, call, nil)
		e.workers.Wait()
	}
	if got.Load() != 1 || e.state.Pending["signed"].IsError {
		t.Fatal("sent", got.Load(), "times:", e.state.Pending)
	}
	if strings.Contains(e.log.String(), "cactus") {
		t.Fatal("logged a secret")
	}
}

func TestRefusedRequests(t *testing.T) {
	var calls atomic.Int32
	app := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer app.Close()
	_, port, _ := strings.Cut(app.Listener.Addr().String(), ":")
	outboundtest.Names(t, map[string]string{"loop.example": "127.0.0.1", "link.example": "169.254.169.254", "six.example": "::1"})
	listed := "requests: ['" + app.URL + "', 'http://loop.example:" + port + "', 'http://six.example:" + port + "', 'http://link.example:" + port + "']"
	h := testHost(t, listed)
	get := func(address string) exchange.Request { return exchange.Request{Method: "GET", URL: address} }
	check := func(name string, got runnerproto.Result, want string) {
		t.Helper()
		if !got.IsError || !strings.HasPrefix(got.Output, runnerproto.DidNotRun+", because ") || !strings.Contains(got.Output, want) || calls.Load() != 0 {
			t.Errorf("%s: %q, sent %d times", name, got.Output, calls.Load())
		}
	}
	for _, address := range []string{
		"http://127.0.0.1:1", "http://127.0.0.1", "https://127.0.0.1:" + port, "http://localhost:" + port, "http://127.0.0.2:" + port,
		"http://169.254.169.254/latest", "http://[::1]:" + port, "http://[::ffff:127.0.0.1]:" + port, "http://other.example:" + port,
	} {
		check(address, send(t, h, get(address), nil), "isn't under requests in this host's runner.yaml")
	}
	for _, name := range []string{"loop.example", "six.example", "link.example"} {
		check(name, send(t, h, get("http://"+name+":"+port), nil), "loopback, link-local or cloud metadata")
	}
	keyed := get(app.URL)
	keyed.Headers = map[string]string{"X-Key": "{{secret.key}}"}
	check("a secret nobody named", send(t, h, keyed, map[string]string{"key": requestKey}), "aren't the ones")
	keyed.Secrets = []string{"key"}
	check("a secret without a value", send(t, h, keyed, nil), "missing")
	check("a value too many", send(t, h, keyed, map[string]string{"key": requestKey, "other": requestKey}), "aren't the ones")
	raw, _ := json.Marshal(keyed)
	call := runnerproto.Call{ID: "request", Tool: runnerproto.RequestTool, Args: raw, Values: map[string]string{"key": requestKey}}
	check("a secret over plain HTTP", h.execute(t.Context(), call, time.Now()), "HTTPS or loopback")
	call = runnerproto.Call{ID: "request", Tool: runnerproto.RequestTool, Args: []byte(`{"method":"GET","url":"` + app.URL + `","proxy":"x"}`)}
	check("something new", h.execute(t.Context(), call, time.Now()), "too old")
	for _, yaml := range []string{"", "tools: {enable: ['*']}", listed + "\ntools: {disable: ['http_*']}", listed + "\ntools: {enable: [http_request], disable: [http_request]}"} {
		put(t, h.configFile, yaml)
		check(yaml, send(t, h, get(app.URL), nil), "isn't under requests")
	}
	put(t, h.configFile, "request: []")
	check("a broken configuration", send(t, h, get(app.URL), nil), "configuration is invalid")
	put(t, h.configFile, listed)
	if got := send(t, h, get(app.URL), nil); got.IsError || calls.Load() != 1 {
		t.Fatal(got)
	}
}

func TestListedRequests(t *testing.T) {
	h := testHost(t, "requests: ['http://App:8080', 'https://status.internal:443', 'http://127.0.0.1']\ntools: {enable: ['*']}")
	v, err := h.capabilities(false)
	if err != nil || strings.Join(v.Requests, " ") != "http://app:8080 https://status.internal http://127.0.0.1" {
		t.Fatal(v, err)
	}
	if h.available(config{Requests: []string{"http://app:8080"}}, runnerproto.RequestTool) || strings.Contains(strings.Join(v.Tools, " "), runnerproto.RequestTool) {
		t.Fatal("offered as a tool")
	}
	put(t, h.configFile, "")
	if v, err = h.capabilities(false); err != nil || v.Requests == nil || len(v.Requests) != 0 {
		t.Fatal("a runner that lists none has to say so", v, err)
	}
	if err := os.WriteFile(h.configFile, []byte("requests: ["+strings.Repeat("'http://app', ", runnerproto.MaxRequests+1)+"]"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfig(h.configFile); err == nil {
		t.Fatal("took more than the server does")
	}
	for _, bad := range []string{"app:8080", "http://*.internal", "http://app/path", "http://app/", "http://app?x", "https://user:word@app", "ftp://app", "http://app:0", "*"} {
		put(t, h.configFile, "requests: ['"+bad+"']")
		if _, err := loadConfig(h.configFile); err == nil || !strings.Contains(err.Error(), "requests:") {
			t.Errorf("%s: %v", bad, err)
		}
	}
}
