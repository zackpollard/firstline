package watchdog

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/version"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "watch.yaml")
	must(t, os.WriteFile(path, []byte(`core: https://firstline.example.org
token: watchdog-token
after: 90s
pagingAfter: 4m
channels:
  - kind: webhook
    url: https://example.org/pages
`), 0600))
	vars := map[string]string{"FIRSTLINE_WATCHDOG_CORE": "https://firstline.example.org", "FIRSTLINE_WATCH_TOKEN": "test", "FIRSTLINE_WATCHDOG_NTFY": "https://example.org/topic"}
	lookup := func(key string) (string, bool) { v, ok := vars[key]; return v, ok }
	cfg, err := load([]string{"--config", path}, lookup)
	must(t, err)
	if cfg.After != 90*time.Second || cfg.PagingAfter != 4*time.Minute || cfg.Channels[0].Kind != "webhook" {
		t.Fatal(cfg)
	}
	cfg, err = load(nil, lookup)
	must(t, err)
	if cfg.Token != "test" || cfg.After != 3*time.Minute || cfg.PagingAfter != 5*time.Minute {
		t.Fatal(cfg)
	}
	vars["FIRSTLINE_WATCHDOG_AFTER"] = "0s"
	if _, err := load(nil, lookup); err == nil {
		t.Fatal("accepted invalid duration")
	}
	must(t, os.WriteFile(path, []byte("unknown: secret"), 0600))
	if _, err := load([]string{"--config", path}, lookup); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	health().ServeHTTP(w, httptest.NewRequest("GET", "/healthz", nil))
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
}

func TestPollingAndRestart(t *testing.T) {
	for _, tc := range []struct {
		name, report string
		delay        time.Duration
	}{
		{"leader", `{"ok":false,"leader":{"held":false},"paging":"ok"}`, 3 * time.Minute},
		{"paging", `{"ok":false,"leader":{"held":true},"paging":"failing"}`, 5 * time.Minute},
		{"loop", `{"ok":false,"leader":{"held":true},"paging":"ok","loops":{"publish":{"failures":1,"lastError":"private details"}}}`, 3 * time.Minute},
		{"late monitors", `{"ok":false,"leader":{"held":true},"paging":"ok","loops":{},"monitors":"late"}`, 3 * time.Minute},
		{"invalid", "invalid", 3 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var good atomic.Bool
			var pages, recoveries, pings atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/watch":
					if r.UserAgent() != "Firstline-Watchdog/"+version.Version {
						t.Error(r.UserAgent())
					}
					if r.Header.Get("Authorization") != "Bearer private-token" {
						t.Error("missing bearer")
					}
					if good.Load() {
						io.WriteString(w, `{"ok":true,"leader":{"held":true},"loops":{},"paging":"ok"}`)
					} else {
						w.WriteHeader(503)
						io.WriteString(w, tc.report)
					}
				case "/ping":
					if r.Header.Get("Authorization") != "" {
						t.Error("leaked token")
					}
					pings.Add(1)
				case "/page":
					b, _ := io.ReadAll(r.Body)
					if strings.Contains(string(b), "private") {
						t.Error("leaked details")
					}
					var msg struct{ Recovered bool }
					if err := json.Unmarshal(b, &msg); err != nil {
						t.Error(err)
					}
					if msg.Recovered {
						recoveries.Add(1)
					} else {
						pages.Add(1)
					}
				default:
					t.Error(r.URL)
				}
			}))
			defer srv.Close()
			clk := clock.NewFake(time.Unix(100000, 0))
			cfg := defaults()
			cfg.Core = srv.URL
			cfg.Token = "private-token"
			cfg.Ping = srv.URL + "/ping"
			cfg.State = filepath.Join(t.TempDir(), "state")
			cfg.Channels = []channel{{Kind: "webhook", URL: srv.URL + "/page"}}
			tick := func() { t.Helper(); open(cfg, clk, nil).tick(t.Context()) }
			tick()
			clk.Advance(tc.delay - time.Second)
			tick()
			if pages.Load() != 0 || pings.Load() != 0 {
				t.Fatal("paged or pinged too early")
			}
			clk.Advance(time.Second)
			tick()
			tick()
			if pages.Load() != 1 {
				t.Fatal("double or missing page")
			}
			data, err := os.ReadFile(cfg.State)
			must(t, err)
			info, err := os.Stat(cfg.State)
			must(t, err)
			if info.Mode().Perm() != 0600 || strings.Contains(string(data), "private") {
				t.Fatal("unsafe state")
			}
			clk.Advance(cfg.Repeat)
			tick()
			good.Store(true)
			tick()
			tick()
			if pages.Load() != 2 || recoveries.Load() != 1 || pings.Load() != 2 {
				t.Fatal(pages.Load(), recoveries.Load(), pings.Load())
			}
		})
	}
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func reply(body string) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}
}

func TestProviderAcknowledgement(t *testing.T) {
	clk := clock.NewFake(time.Unix(200000, 0))
	cfg := defaults()
	cfg.State = filepath.Join(t.TempDir(), "state")
	cfg.Channels = []channel{{Kind: "telegram", Token: "bot", ChatID: "123"}, {Kind: "pushover", Token: "push", User: "user"}, {Kind: "ntfy", URL: "https://example.org/topic", Token: "ntfy-secret"}}
	for _, by := range []string{"telegram", "pushover"} {
		t.Run(by, func(t *testing.T) {
			cfg.State = filepath.Join(t.TempDir(), "state")
			var sent, cancelled, acknowledged int
			var button string
			client := transport(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case "/botbot/sendMessage":
					body, _ := io.ReadAll(r.Body)
					if _, data, ok := strings.Cut(string(body), `"callback_data":"`); ok {
						button, _, _ = strings.Cut(data, `"`)
					}
					sent++
					return reply(`{"ok":true}`), nil
				case "/botbot/getUpdates":
					if by == "telegram" {
						return reply(fmt.Sprintf(`{"ok":true,"result":[{"update_id":2,"callback_query":{"id":"id","data":"%s","message":{"chat":{"id":123}}}}]}`, button)), nil
					}
					return reply(`{"ok":true,"result":[]}`), nil
				case "/botbot/answerCallbackQuery":
					acknowledged++
				case "/1/messages.json":
					sent++
					if r.FormValue("priority") == "2" {
						return reply(`{"status":1,"receipt":"abc"}`), nil
					}
					return reply(`{"status":1}`), nil
				case "/1/receipts/abc.json":
					if by == "pushover" {
						acknowledged++
						return reply(`{"acknowledged":1}`), nil
					}
				case "/1/receipts/abc/cancel.json":
					cancelled++
				case "/topic":
					if r.Header.Get("Authorization") != "Bearer ntfy-secret" {
						t.Error("ntfy token")
					}
					if loud := r.Header.Get("Priority") == "5"; loud != (sent < 3) {
						t.Error("a problem has to be as loud as ntfy gets, and only that:", sent, r.Header.Get("Priority"))
					}
					sent++
				default:
					t.Fatal(r.URL)
				}
				return reply("{}"), nil
			})
			step := func(good bool) {
				w := open(cfg, clk, nil)
				w.client.Transport = client
				issues := map[string]time.Time{}
				if !good {
					issues["problem"] = clk.Now().Add(-time.Hour)
				}
				w.reconcile(t.Context(), issues)
			}
			step(false)
			clk.Advance(cfg.Repeat)
			step(false)
			clk.Advance(cfg.Repeat)
			step(false)
			if sent != 3 || acknowledged != 1 || by == "telegram" && cancelled != 1 {
				t.Fatal(sent, acknowledged, cancelled)
			}
			step(true)
			if sent != 6 {
				t.Fatal("missing recovery")
			}
		})
	}
}

type mailbox struct{ message core.Mail }

func (m *mailbox) Enabled() bool                               { return true }
func (m *mailbox) Send(_ context.Context, msg core.Mail) error { m.message = msg; return nil }
func TestUnreachableAndTimeout(t *testing.T) {
	for _, failure := range []error{context.DeadlineExceeded, io.ErrUnexpectedEOF} {
		clk := clock.NewFake(time.Unix(200000, 0))
		cfg := defaults()
		cfg.Core = "https://example.org"
		cfg.State = filepath.Join(t.TempDir(), "state")
		cfg.Channels = []channel{{Kind: "email", To: "admin@example.org"}}
		w := open(cfg, clk, nil)
		m := &mailbox{}
		w.mail = m
		w.client.Transport = transport(func(r *http.Request) (*http.Response, error) { return nil, failure })
		w.tick(t.Context())
		clk.Advance(cfg.After)
		w.tick(t.Context())
		if m.message.To != "admin@example.org" || !strings.Contains(m.message.Text, "not responding") {
			t.Fatal(m.message)
		}
	}
}

func TestPartialDeliveryAndTransientRecovery(t *testing.T) {
	clk := clock.NewFake(time.Unix(300000, 0))
	cfg := defaults()
	cfg.State = filepath.Join(t.TempDir(), "state")
	cfg.Channels = []channel{{Kind: "webhook", URL: "https://example.org/a"}, {Kind: "webhook", URL: "https://example.org/b"}}
	attempts := map[string]int{}
	poll := func(problem string) {
		w := open(cfg, clk, nil)
		w.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
			key := r.URL.Path
			attempts[key]++
			resp := reply("{}")
			if key == "/b" && attempts[key] == 1 {
				resp.StatusCode = 503
			}
			return resp, nil
		})
		issues := map[string]time.Time{}
		if problem != "" {
			issues[problem] = clk.Now()
		}
		w.reconcile(t.Context(), issues)
	}
	poll("offline")
	clk.Advance(time.Minute)
	poll("")
	clk.Advance(3 * time.Minute)
	poll("offline")
	if len(attempts) != 0 {
		t.Fatal("combined separate failures")
	}
	clk.Advance(cfg.After)
	poll("offline")
	poll("offline")
	if attempts["/a"] != 1 || attempts["/b"] != 1 {
		t.Fatal(attempts)
	}
	clk.Advance(cfg.Interval)
	poll("offline")
	if attempts["/a"] != 1 || attempts["/b"] != 2 {
		t.Fatal(attempts)
	}
	poll("")
	poll("")
	if attempts["/a"] != 2 || attempts["/b"] != 3 {
		t.Fatal(attempts)
	}
}

func TestTelegramIgnoresOldOrUnrelatedAcknowledgements(t *testing.T) {
	cfg := defaults()
	cfg.State = filepath.Join(t.TempDir(), "state")
	w := open(cfg, clock.NewFake(time.Unix(200000, 0)), nil)
	w.state.Outage = "current"
	d := &delivery{}
	w.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/answerCallbackQuery") {
			return reply(`{}`), nil
		}
		return reply(fmt.Sprintf(`{"result":[{"update_id":5,"callback_query":{"id":"a","data":"old","message":{"chat":{"id":123}}}},{"update_id":6,"callback_query":{"id":"b","data":%q,"message":{"chat":{"id":456}}}}]}`, w.button(d))), nil
	})
	if w.acknowledged(t.Context(), channel{Kind: "telegram", Token: "bot", ChatID: "123"}, d) || d.Offset != 7 {
		t.Fatal(d)
	}
}

func TestCommandAndExample(t *testing.T) {
	doc, err := os.ReadFile("README.md")
	must(t, err)
	_, yaml, ok := strings.Cut(string(doc), "```yaml\n")
	if !ok {
		t.Fatal("missing YAML example")
	}
	yaml, _, _ = strings.Cut(yaml, "```")
	path := filepath.Join(t.TempDir(), "watchdog.yaml")
	must(t, os.WriteFile(path, []byte(yaml), 0600))
	cfg, err := load([]string{"--config", path}, func(string) (string, bool) { return "", false })
	must(t, err)
	if len(cfg.Channels) != 5 || cfg.SMTP.Host != "smtp.example.org" {
		t.Fatal("example missing channels")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/watch" {
			t.Error(r.URL)
		}
		cancel()
	}))
	defer srv.Close()
	vars := map[string]string{"FIRSTLINE_WATCHDOG_CORE": srv.URL, "FIRSTLINE_WATCHDOG_TOKEN": "token", "FIRSTLINE_WATCHDOG_STATE": filepath.Join(t.TempDir(), "state"), "FIRSTLINE_WATCHDOG_LISTEN": "127.0.0.1:0", "FIRSTLINE_WATCHDOG_WEBHOOK": srv.URL + "/pages"}
	must(t, Main(ctx, nil, func(k string) (string, bool) { v, ok := vars[k]; return v, ok }, nil))
}
