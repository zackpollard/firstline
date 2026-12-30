package exchange

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/appreport"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/outbound/outboundtest"
	"github.com/zackpollard/firstline/internal/redact"
)

// reportRequest makes a request that reads an app report from the test server.
func reportRequest(url string, rules appreport.Rules) Request {
	return Request{
		Method: "GET", URL: url,
		Read: &rules,
	}
}

var testRules = appreport.Rules{ID: []string{"id"}, Text: []string{"message"}}

func TestSendReportReadsProblems(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"id":"1","message":"Disk full"},{"id":"2","message":"Cert soon"}]`)
	}))
	defer server.Close()
	res, err := reportRequest(server.URL, testRules).SendReport(t.Context(), nil, outbound.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Problem != "" {
		t.Fatalf("problem: %s", res.Problem)
	}
	if res.Report == nil || len(res.Report.Problems) != 2 {
		t.Fatalf("report: %+v", res.Report)
	}
	if res.Report.Problems[0].Text != "Disk full" || res.Report.Problems[1].Text != "Cert soon" {
		t.Errorf("problems: %+v", res.Report.Problems)
	}
	if len(res.Report.Problems[0].Key) != 16 {
		t.Errorf("key: %q", res.Report.Problems[0].Key)
	}
}

// Rule 2: a 2xx answer is read, or whatever expectStatus lists. Any other code is a Problem.
func TestSendReportStatusCodes(t *testing.T) {
	for _, tc := range []struct {
		name         string
		status       int
		expectStatus []string
		wantProblem  string
		wantReport   bool
	}{
		{"200 default", 200, nil, "", true},
		{"299 default", 299, nil, "", true},
		{"300 default refused", 300, nil, "it answered HTTP 300", false},
		{"400 default refused", 400, nil, "it answered HTTP 400", false},
		{"401 named", 401, nil, "it answered HTTP 401", false},
		{"400 allowed", 400, []string{"200-299", "400"}, "", true},
		{"400 exact", 400, []string{"400"}, "", true},
		{"401 not in list", 401, []string{"200-299", "400"}, "it answered HTTP 401", false},
		{"200 in list", 200, []string{"400"}, "it answered HTTP 200", false},
		{"500 refused", 500, nil, "it answered HTTP 500", false},
		{"503 refused", 503, nil, "it answered HTTP 503", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprint(w, `[{"id":"1","message":"Disk full"}]`)
			}))
			defer server.Close()
			r := reportRequest(server.URL, testRules)
			r.ExpectStatus = tc.expectStatus
			res, err := r.SendReport(t.Context(), nil, outbound.Options{})
			if err != nil {
				t.Fatal(err)
			}
			if res.Problem != tc.wantProblem {
				t.Errorf("problem %q, want %q", res.Problem, tc.wantProblem)
			}
			if (res.Report != nil) != tc.wantReport {
				t.Errorf("report nil=%v, want report=%v", res.Report == nil, tc.wantReport)
			}
		})
	}
}

// Rule 2: an answer over 1 MiB is a Problem; exactly 1 MiB is read.
func TestSendReportAnswerSize(t *testing.T) {
	for _, tc := range []struct {
		name        string
		size        int
		wantProblem string
	}{
		{"just under 1 MiB", 1<<20 - 1, ""},
		{"exactly 1 MiB", 1 << 20, ""},
		{"one over 1 MiB", 1<<20 + 1, "its answer is larger than 1 MB"},
		{"well over", 2 << 20, "its answer is larger than 1 MB"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Pad a valid JSON answer to the wanted size with a long text field.
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				base := `{"id":"1","message":"` + strings.Repeat("x", tc.size) + `"}`
				// Trim to exactly the wanted size, keeping the JSON valid by cutting the padding.
				if len(base) > tc.size {
					pad := tc.size - len(`{"id":"1","message":""}`)
					base = `{"id":"1","message":"` + strings.Repeat("x", pad) + `"}`
				}
				fmt.Fprint(w, base)
			}))
			defer server.Close()
			res, err := reportRequest(server.URL, testRules).SendReport(t.Context(), nil, outbound.Options{})
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantProblem != "" {
				if res.Problem != tc.wantProblem {
					t.Errorf("problem %q, want %q", res.Problem, tc.wantProblem)
				}
				return
			}
			// Under the limit the answer must be read; it may fail to parse if the padding
			// broke the JSON, but it must not be a size problem.
			if res.Problem == "its answer is larger than 1 MB" {
				t.Errorf("size problem at %d bytes", tc.size)
			}
		})
	}
}

// Rule 3: no answer says what happened, as the web check does.
func TestSendReportNoAnswer(t *testing.T) {
	t.Run("timeout", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(5 * time.Second)
		}))
		defer server.Close()
		r := reportRequest(server.URL, testRules)
		r.TimeoutSeconds = 1
		res, err := r.SendReport(t.Context(), nil, outbound.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if res.Problem != "it didn't answer within 1 seconds" {
			t.Errorf("problem %q", res.Problem)
		}
	})
	t.Run("connection refused", func(t *testing.T) {
		// A port that nothing listens on.
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := listener.Addr().String()
		listener.Close()
		r := reportRequest("http://"+addr, testRules)
		r.TimeoutSeconds = 5
		res, err := r.SendReport(t.Context(), nil, outbound.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if res.Problem != "it refused the connection" {
			t.Errorf("problem %q", res.Problem)
		}
	})
	t.Run("name not found", func(t *testing.T) {
		r := reportRequest("http://nonexistent.invalid.example", testRules)
		r.TimeoutSeconds = 5
		res, err := r.SendReport(t.Context(), nil, outbound.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if res.Problem != "its name wasn't found" {
			t.Errorf("problem %q", res.Problem)
		}
	})
}

// Rule 5: secrets are masked in the body before it's read, and once more in every text
// and link after decoding. A text that still has one is dropped; such a link is left out.
// The key mustn't change because of masking.
func TestSendReportMasksSecrets(t *testing.T) {
	const secret = "hunter2hunter2"
	values := map[string]string{"key": secret}
	exact := redact.Spellings(secret)

	t.Run("secret in text is masked", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `[{"id":"1","message":"disk full, key is %s"}]`, secret)
		}))
		defer server.Close()
		r := reportRequest(server.URL, testRules)
		r.Headers = map[string]string{"X-Key": "{{secret.key}}"}
		r.Secrets = []string{"key"}
		res, err := r.SendReport(t.Context(), values, outbound.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if res.Report == nil || len(res.Report.Problems) != 1 {
			t.Fatalf("report: %+v", res.Report)
		}
		text := res.Report.Problems[0].Text
		if strings.Contains(text, secret) {
			t.Errorf("secret leaked in text: %q", text)
		}
		if !strings.Contains(text, "[redacted]") {
			t.Errorf("no mask in text: %q", text)
		}
	})

	t.Run("secret escaped in JSON is masked after decoding", func(t *testing.T) {
		// The secret written with JSON \u escapes, which decode to the secret itself.
		escaped := strings.ReplaceAll(secret, "h", `\u0068`)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `[{"id":"1","message":"key is %s"}]`, escaped)
		}))
		defer server.Close()
		r := reportRequest(server.URL, testRules)
		r.Headers = map[string]string{"X-Key": "{{secret.key}}"}
		r.Secrets = []string{"key"}
		res, err := r.SendReport(t.Context(), values, outbound.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if res.Report == nil || len(res.Report.Problems) != 1 {
			t.Fatalf("report: %+v", res.Report)
		}
		if strings.Contains(res.Report.Problems[0].Text, secret) {
			t.Errorf("secret leaked after decoding: %q", res.Report.Problems[0].Text)
		}
	})

	t.Run("secret in link is masked", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `[{"id":"1","message":"Disk full","link":"https://example.org/?key=%s"}]`, secret)
		}))
		defer server.Close()
		rules := appreport.Rules{ID: []string{"id"}, Text: []string{"message"}, Link: "link"}
		r := reportRequest(server.URL, rules)
		r.Headers = map[string]string{"X-Key": "{{secret.key}}"}
		r.Secrets = []string{"key"}
		res, err := r.SendReport(t.Context(), values, outbound.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if res.Report == nil || len(res.Report.Problems) != 1 {
			t.Fatalf("report: %+v", res.Report)
		}
		link := res.Report.Problems[0].Link
		if strings.Contains(link, secret) {
			t.Errorf("secret leaked in link: %q", link)
		}
	})

	t.Run("clean link is kept", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `[{"id":"1","message":"Disk full","link":"https://example.org/plain"}]`)
		}))
		defer server.Close()
		rules := appreport.Rules{ID: []string{"id"}, Text: []string{"message"}, Link: "link"}
		r := reportRequest(server.URL, rules)
		r.Headers = map[string]string{"X-Key": "{{secret.key}}"}
		r.Secrets = []string{"key"}
		res, err := r.SendReport(t.Context(), values, outbound.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if res.Report == nil || len(res.Report.Problems) != 1 {
			t.Fatalf("report: %+v", res.Report)
		}
		if res.Report.Problems[0].Link != "https://example.org/plain" {
			t.Errorf("clean link lost: %q", res.Report.Problems[0].Link)
		}
	})

	t.Run("key is the same with and without masking", func(t *testing.T) {
		// The same answer read with and without secrets must give the same key.
		body := `[{"id":"1","message":"Disk full"}]`
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, body)
		}))
		defer server.Close()
		r := reportRequest(server.URL, testRules)
		r.Headers = map[string]string{"X-Key": "{{secret.key}}"}
		r.Secrets = []string{"key"}
		with, err := r.SendReport(t.Context(), values, outbound.Options{})
		if err != nil {
			t.Fatal(err)
		}
		without, err := reportRequest(server.URL, testRules).SendReport(t.Context(), nil, outbound.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if with.Report == nil || without.Report == nil {
			t.Fatal("no report")
		}
		if with.Report.Problems[0].Key != without.Report.Problems[0].Key {
			t.Errorf("key changed: %q vs %q", with.Report.Problems[0].Key, without.Report.Problems[0].Key)
		}
	})

	t.Run("key from masked text is stable", func(t *testing.T) {
		// When the text itself is the identity (no ID fields), masking must not change
		// the key between the server and a runner: both mask the body before reading.
		body := fmt.Sprintf(`[{"message":"key is %s"}]`, secret)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, body)
		}))
		defer server.Close()
		rules := appreport.Rules{Text: []string{"message"}}
		r := reportRequest(server.URL, rules)
		r.Headers = map[string]string{"X-Key": "{{secret.key}}"}
		r.Secrets = []string{"key"}
		res, err := r.SendReport(t.Context(), values, outbound.Options{})
		if err != nil {
			t.Fatal(err)
		}
		// Reading the same body with the same masking must give the same key.
		res2, err := r.SendReport(t.Context(), values, outbound.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if res.Report.Problems[0].Key != res2.Report.Problems[0].Key {
			t.Errorf("key not stable: %q vs %q", res.Report.Problems[0].Key, res2.Report.Problems[0].Key)
		}
		// The key is computed from the masked body, so it must equal reading the masked body directly.
		masked := exact.Mask(body)
		direct, err := appreport.Read([]byte(masked), rules, nil)
		if err != nil {
			t.Fatal(err)
		}
		if res.Report.Problems[0].Key != direct.Problems[0].Key {
			t.Errorf("key %q, want %q from masked body", res.Report.Problems[0].Key, direct.Problems[0].Key)
		}
	})
}

// Rule 7: the timeout comes from the request, not the fixed Limit.
func TestSendReportTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
		fmt.Fprint(w, `[]`)
	}))
	defer server.Close()

	// The default Limit is 20 seconds; a request with TimeoutSeconds uses its own.
	r := reportRequest(server.URL, testRules)
	r.TimeoutSeconds = 30
	start := time.Now()
	res, err := r.SendReport(t.Context(), nil, outbound.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Problem != "" {
		t.Fatalf("problem: %s", res.Problem)
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("took too long: %s", time.Since(start))
	}
	if res.LatencyMS <= 0 {
		t.Errorf("latency: %d", res.LatencyMS)
	}
}

// An unreadable answer is a Problem with the words of the read.
func TestSendReportUnreadableAnswer(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{"not json", `not json`, "its answer can't be read: the answer isn't valid json"},
		{"data after", `[] []`, "its answer can't be read: the answer has data after the json value"},
		{"scalar answer", `42`, "its answer can't be read: the answer isn't an array or an object"},
		{"entry not object", `{"a":1}`, "its answer can't be read: an entry in the list isn't an object or a string"},
		{"path missing", `{"a":1}`, "its answer can't be read: the path \"list\" isn't in the answer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			rules := testRules
			if tc.name == "path missing" {
				rules.List = "list"
			}
			res, err := reportRequest(server.URL, rules).SendReport(t.Context(), nil, outbound.Options{})
			if err != nil {
				t.Fatal(err)
			}
			if res.Problem != tc.want {
				t.Errorf("problem %q, want %q", res.Problem, tc.want)
			}
		})
	}
}

// The report JSON survives the masking a runner's answer passes through, with credentials
// in its texts. This is the proof rule 5 asks for.
func TestReportJSONSurvivesMasking(t *testing.T) {
	const secret = "hunter2hunter2"
	exact := redact.Spellings(secret)
	report := appreport.Report{
		Problems: []appreport.Problem{
			{Key: "0123456789abcdef", Text: "Disk full", Link: "https://example.org/x"},
			{Key: "fedcba9876543210", Text: "password is " + secret, Link: ""},
			{Key: "aaaabbbbccccdddd", Text: "run --api-key " + secret + " to fix", Link: "https://example.org/?key=" + secret},
			// Each of these ends like the start of a credential. Masked as one text,
			// it swallows the quotes after it: the JSON breaks, or a problem goes missing.
			{Key: "bbbbccccddddeeee", Text: "Wrong password:"},
			{Key: "ccccddddeeeeffff", Text: "Missing api_key="},
			{Key: "ddddffff00001111", Text: "bad token:"},
			{Key: "eeeeffff00001111", Text: "token='"},
			{Key: "ffff00001111aaaa", Text: `password: ab"cd`},
			{Key: "00001111aaaa2222", Text: "-----BEGIN PRIVATE KEY-----"},
		},
		LeftOut: 3,
		Unread:  1,
	}
	raw, err := json.Marshal(ReportAnswer{Report: &report, LatencyMS: 42})
	if err != nil {
		t.Fatal(err)
	}
	// The path a runner's answer takes: fitReport masks each value by itself, then the
	// call's exact mask and Sanitize's Secrets, on the runner and again on the hub, then
	// StoredText as a whole.
	out, err := redact.JSON(raw)
	if err != nil {
		t.Fatalf("masking each value: %v", err)
	}
	for range 2 {
		out = exact.Mask(out)
		out = redact.Secrets(strings.ToValidUTF8(out, "�"))
	}
	out = redact.StoredText(out)

	var back ReportAnswer
	if err := json.Unmarshal([]byte(out), &back); err != nil {
		t.Fatalf("not valid JSON after masking: %v\n%s", err, out)
	}
	if back.Report == nil || len(back.Report.Problems) != len(report.Problems) {
		t.Fatalf("report: %+v", back.Report)
	}
	for i, p := range back.Report.Problems {
		want := report.Problems[i]
		if p.Key != want.Key {
			t.Errorf("problem %d key %q, want %q", i, p.Key, want.Key)
		}
		if strings.Contains(p.Text, secret) || strings.Contains(p.Link, secret) {
			t.Errorf("problem %d leaked the secret: %+v", i, p)
		}
		if want.Link == "https://example.org/x" && p.Link != want.Link {
			t.Errorf("problem %d lost its clean link: %q", i, p.Link)
		}
	}
	if back.Report.LeftOut != 3 || back.Report.Unread != 1 {
		t.Errorf("counts: %+v", back.Report)
	}
	if back.LatencyMS != 42 {
		t.Errorf("latency: %d", back.LatencyMS)
	}
	if strings.Contains(out, secret) {
		t.Errorf("secret in output: %s", out)
	}
}

// Rule 7: a wait that somebody cancelled, as when the runner stops, is not the app's
// fault. It comes back as an error, so the caller says nobody could ask, never as a
// problem that blames the app for not answering in time.
func TestSendReportACancelledWaitIsNotTheAppsFault(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(time.Second)
		fmt.Fprint(w, `[]`)
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := reportRequest(server.URL, testRules)
	r.TimeoutSeconds = 30
	go func() { time.Sleep(300 * time.Millisecond); cancel() }()
	res, err := r.SendReport(ctx, nil, outbound.Options{})
	if err == nil {
		t.Fatalf("no error; the app is blamed: %q", res.Problem)
	}
	if res.Problem != "" {
		t.Errorf("problem %q, want empty", res.Problem)
	}
}

// A wait that the caller's own deadline ended is not the app's fault either, whenever it
// comes: any end of the caller's context that isn't the app's own timer is ErrWaitEnded,
// not words that blame the app for not answering in time.
func TestSendReportTheCallersDeadlineIsNotTheAppsFault(t *testing.T) {
	for _, headers := range []bool{false, true} {
		name := "before the headers"
		if headers {
			name = "after the headers"
		}
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if headers {
					w.WriteHeader(http.StatusOK)
					w.(http.Flusher).Flush()
				}
				time.Sleep(2 * time.Second)
				fmt.Fprint(w, `[]`)
			}))
			defer server.Close()
			// The caller's deadline comes long before the app's own time is up.
			ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
			defer cancel()
			r := reportRequest(server.URL, testRules)
			r.TimeoutSeconds = 30
			res, err := r.SendReport(ctx, nil, outbound.Options{})
			if !errors.Is(err, ErrWaitEnded) {
				t.Errorf("got error %v and problem %q, want ErrWaitEnded", err, res.Problem)
			}
			if res.Problem != "" {
				t.Errorf("problem %q, want empty", res.Problem)
			}
		})
	}
}

// A wait that the caller cancelled after the headers came is not the app's fault either:
// no answer arrived, and the wait didn't end because the app's time was up.
func TestSendReportACancelAfterTheHeadersIsNotTheAppsFault(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush() // the headers go out
		time.Sleep(2 * time.Second)
		fmt.Fprint(w, `[]`)
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := reportRequest(server.URL, testRules)
	r.TimeoutSeconds = 30
	go func() { time.Sleep(300 * time.Millisecond); cancel() }()
	res, err := r.SendReport(ctx, nil, outbound.Options{})
	if !errors.Is(err, ErrWaitEnded) {
		t.Errorf("got error %v and problem %q, want ErrWaitEnded", err, res.Problem)
	}
	if res.Problem != "" {
		t.Errorf("problem %q, want empty", res.Problem)
	}
}

// The problem is masked with the same exact spellings as the report, exactly: a read
// error that quotes a path holding a secret comes out with the secret masked.
func TestSendReportMasksTheProblemExactly(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[]`)
	}))
	defer server.Close()
	const secret = "pencilcactus934"
	rules := testRules
	rules.List = "data." + secret // the path quotes the secret when it isn't in the answer
	r := reportRequest(server.URL, rules)
	res, err := r.SendReport(t.Context(), map[string]string{"key": secret}, outbound.Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := `its answer can't be read: the path "data.[redacted]" isn't in the answer`
	if res.Problem != want {
		t.Errorf("problem %q, want exactly %q", res.Problem, want)
	}
}

// Rule 7: a name that leads to a local address is not the app's fault either. As in Send,
// it comes back as an error, so the caller says nobody could ask.
func TestSendReportALocalNameIsNotTheAppsFault(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[]`)
	}))
	defer server.Close()
	_, port, _ := strings.Cut(server.Listener.Addr().String(), ":")
	outboundtest.Names(t, map[string]string{"loop.example": "127.0.0.1"})
	r := reportRequest("http://loop.example:"+port, testRules)
	res, err := r.SendReport(t.Context(), nil, outbound.Options{NoLocalNames: true})
	if !errors.Is(err, outbound.ErrLocal) {
		t.Errorf("got error %v and problem %q, want ErrLocal", err, res.Problem)
	}
}

// Rule 7: an app that sends its headers and then stalls didn't answer within its time,
// and the time it took includes the body, not only the headers.
func TestSendReportHeadersThenNothing(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush() // the headers go out
		time.Sleep(2 * time.Second)
		fmt.Fprint(w, `[]`)
	}))
	defer server.Close()
	r := reportRequest(server.URL, testRules)
	r.TimeoutSeconds = 1
	res, err := r.SendReport(t.Context(), nil, outbound.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Problem != "it didn't answer within 1 seconds" {
		t.Errorf("problem %q, want the timeout's words", res.Problem)
	}
	if res.LatencyMS < 900 {
		t.Errorf("latency %d ms doesn't include the body's wait", res.LatencyMS)
	}
}

// Masking happens on each decoded value, not on the raw body: a secret that is a
// number in the answer, that names a field, that an only compares or that is written
// with three levels of escapes must neither break the answer nor leave a part of
// itself behind.
func TestSendReportMasksValuesAfterDecoding(t *testing.T) {
	t.Run("a secret that is a number in the answer", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `[{"account":1029384756,"message":"Disk full"}]`)
		}))
		defer server.Close()
		r := reportRequest(server.URL, appreport.Rules{Text: []string{"account", "message"}})
		res, err := r.SendReport(t.Context(), map[string]string{"key": "1029384756:pencilcactus934"}, outbound.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if res.Problem != "" {
			t.Fatalf("a secret that is a number broke the answer: %q", res.Problem)
		}
		if res.Report == nil || len(res.Report.Problems) != 1 {
			t.Fatalf("report: %+v", res.Report)
		}
		text := res.Report.Problems[0].Text
		if strings.Contains(text, "1029384756") || strings.Contains(text, "pencilcactus934") {
			t.Errorf("part of the secret in the text: %q", text)
		}
		if !strings.Contains(text, "[redacted]") {
			t.Errorf("no mask in the text: %q", text)
		}
	})

	t.Run("a secret that names the list", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `{"monitoring":[{"message":"Disk full"}]}`)
		}))
		defer server.Close()
		r := reportRequest(server.URL, appreport.Rules{List: "monitoring", Text: []string{"message"}})
		res, err := r.SendReport(t.Context(), map[string]string{"key": "monitoring:pencilcactus934"}, outbound.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if res.Problem != "" {
			t.Fatalf("a secret that names the list broke the answer: %q", res.Problem)
		}
		if res.Report == nil || len(res.Report.Problems) != 1 || res.Report.Problems[0].Text != "Disk full" {
			t.Errorf("report: %+v", res.Report)
		}
	})

	t.Run("the values only compares stay as they are", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `[{"type":"warnings","message":"Disk full"}]`)
		}))
		defer server.Close()
		rules := appreport.Rules{Only: map[string][]string{"type": {"warnings"}}, Text: []string{"message"}}
		r := reportRequest(server.URL, rules)
		res, err := r.SendReport(t.Context(), map[string]string{"key": "warnings:pencilcactus934"}, outbound.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if res.Problem != "" {
			t.Fatalf("problem: %q", res.Problem)
		}
		if res.Report == nil || len(res.Report.Problems) != 1 {
			t.Errorf("the value only compares was masked away: %+v", res.Report)
		}
	})

	t.Run("three levels of escapes after token=", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `[{"message":"token=Xk9\\u0026amp;mQ2vL8pRt5Zw"}]`)
		}))
		defer server.Close()
		r := reportRequest(server.URL, appreport.Rules{Text: []string{"message"}})
		res, err := r.SendReport(t.Context(), map[string]string{"key": "Xk9&mQ2vL8pRt5Zw"}, outbound.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if res.Problem != "" {
			t.Fatalf("problem: %q", res.Problem)
		}
		if res.Report == nil || len(res.Report.Problems) != 1 {
			t.Fatalf("report: %+v", res.Report)
		}
		text := res.Report.Problems[0].Text
		for _, part := range []string{"Xk9", "u0026", "mQ2vL8pRt5Zw"} {
			if strings.Contains(text, part) {
				t.Errorf("part of the secret in the text: %q", text)
			}
		}
		if !strings.Contains(text, "[redacted]") {
			t.Errorf("no mask in the text: %q", text)
		}
	})

	t.Run("three levels of escapes across the cut", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `[{"message":"%sXk9\\u0026amp;mQ2vL8pRt5Zw"}]`, strings.Repeat("x", 490))
		}))
		defer server.Close()
		r := reportRequest(server.URL, appreport.Rules{Text: []string{"message"}})
		res, err := r.SendReport(t.Context(), map[string]string{"key": "Xk9&mQ2vL8pRt5Zw"}, outbound.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if res.Problem != "" {
			t.Fatalf("problem: %q", res.Problem)
		}
		if res.Report == nil || len(res.Report.Problems) != 1 {
			t.Fatalf("report: %+v", res.Report)
		}
		text := res.Report.Problems[0].Text
		for _, part := range []string{"Xk9", "u0026", "mQ2vL8pRt5Zw"} {
			if strings.Contains(text, part) {
				t.Errorf("part of the secret past the cut: %q", text)
			}
		}
	})

	t.Run("the key is the same from the server and a runner", func(t *testing.T) {
		const secret = "Xk9&mQ2vL8pRt5Zw"
		body := `[{"id":"1","message":"token=Xk9\\u0026amp;mQ2vL8pRt5Zw"}]`
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, body)
		}))
		defer server.Close()
		rules := appreport.Rules{ID: []string{"id"}, Text: []string{"message"}}
		r := reportRequest(server.URL, rules)
		res, err := r.SendReport(t.Context(), map[string]string{"key": secret}, outbound.Options{})
		if err != nil {
			t.Fatal(err)
		}
		// A runner reads the same body with the same mask, so the key must be the same,
		// and no part of the secret may be in the hash's input either.
		direct, err := appreport.Read([]byte(body), rules, redact.Spellings(secret).Mask)
		if err != nil {
			t.Fatal(err)
		}
		if res.Report == nil || len(res.Report.Problems) != 1 || len(direct.Problems) != 1 {
			t.Fatalf("reports: %+v and %+v", res.Report, direct)
		}
		if res.Report.Problems[0].Key != direct.Problems[0].Key {
			t.Errorf("key %q from the server, %q from a runner", res.Report.Problems[0].Key, direct.Problems[0].Key)
		}
	})
}

// The latency is never more than the timeout: the timer can be noticed a millisecond
// late, and the server refuses a report whose latency is more than the app's whole
// time, which made a real timeout of 300 seconds unreadable one time in four.
func TestSendReportLatencyNeverExceedsTheTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(3 * time.Second)
		fmt.Fprint(w, `[]`)
	}))
	defer server.Close()
	// The timer is noticed a millisecond late often enough that one run proves
	// nothing; every run must stay within the timeout.
	for i := 0; i < 12; i++ {
		r := reportRequest(server.URL, testRules)
		r.TimeoutSeconds = 1
		res, err := r.SendReport(t.Context(), nil, outbound.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if res.Problem != "it didn't answer within 1 seconds" {
			t.Fatalf("run %d: problem %q", i, res.Problem)
		}
		if res.LatencyMS > 1000 {
			t.Errorf("run %d: latency %d ms, more than the 1000 ms timeout", i, res.LatencyMS)
		}
	}
}

// A broken HTTP answer must not put the app's words, secret and all, into the problem.
func TestSendReportBrokenHTTPKeepsTheSecretOut(t *testing.T) {
	const secret = "hunter2hunter2"
	values := map[string]string{"key": secret}

	// A raw TCP server that answers with broken HTTP quoting the secret back.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				buf := make([]byte, 4096)
				_, _ = conn.Read(buf) // the request; its answer is broken on purpose
				// A malformed status line that quotes the secret: Go's client errors on it.
				fmt.Fprintf(conn, "HTTP/1.1 %s NOPE\r\n\r\n", secret)
			}()
		}
	}()

	r := reportRequest("http://"+listener.Addr().String(), testRules)
	r.Headers = map[string]string{"X-Key": "{{secret.key}}"}
	r.Secrets = []string{"key"}
	res, err := r.SendReport(t.Context(), values, outbound.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Problem == "" {
		t.Fatal("no problem for a broken answer")
	}
	if strings.Contains(res.Problem, secret) {
		t.Errorf("secret in problem: %q", res.Problem)
	}
	// The problem is a fixed sentence, not the Go error that quotes what the app sent.
	if strings.Contains(res.Problem, "broken") || strings.Contains(res.Problem, "HTTP/1.1") {
		t.Errorf("problem quotes the app's answer: %q", res.Problem)
	}
}
