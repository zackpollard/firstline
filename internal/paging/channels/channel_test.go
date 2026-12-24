package channels_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/paging/channels/discord"
	"github.com/zackpollard/firstline/internal/paging/channels/email"
	"github.com/zackpollard/firstline/internal/paging/channels/ntfy"
	"github.com/zackpollard/firstline/internal/paging/channels/slack"
	"github.com/zackpollard/firstline/internal/paging/channels/telegram"
	"github.com/zackpollard/firstline/internal/paging/channels/webhook"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

var message = channels.Message{Title: "Photos is down", Body: "A person is needed.", URL: "https://firstline.example/app/incidents/9", AckURL: "https://firstline.example/ack/abc", Urgent: true}

func TestNtfy(t *testing.T) {
	for _, auth := range []string{"", "Bearer token", "Basic dXNlcjpwYXNz"} {
		t.Run(auth, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				if r.Method != "POST" || r.URL.Path != "/push/topic" || string(b) != "A person is needed.\n"+message.URL {
					t.Error(r.Method, r.URL, string(b))
				}
				for k, v := range map[string]string{"Content-Type": "text/plain; charset=utf-8", "Title": message.Title, "Priority": "5", "Actions": "http, Acknowledge, " + message.AckURL + ", method=POST, clear=true", "Click": message.URL, "Authorization": auth} {
					if r.Header.Get(k) != v {
						t.Error(k, r.Header.Get(k))
					}
				}
			}))
			defer server.Close()
			n := ntfy.Channel{Client: outbound.Client(outbound.Options{}), Server: server.URL + "/push/", Topic: "topic"}
			if strings.HasPrefix(auth, "Bearer") {
				n.Token = "token"
			} else if auth != "" {
				n.Username, n.Password = "user", "pass"
			}
			if _, err := n.Send(t.Context(), message); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestWebhookBodies(t *testing.T) {
	clk := clock.NewFake(storetest.Start)
	linked := "Photos is down\nA person is needed.\n" + message.URL + "\nAcknowledge: " + message.AckURL
	for _, kind := range []string{"webhook", "discord", "slack"} {
		t.Run(kind, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Path != "/incoming" || r.Header.Get("Content-Type") != "application/json" {
					t.Error(r.URL, r.Header)
				}
				raw, _ := io.ReadAll(r.Body)
				var want any
				switch kind {
				case "webhook":
					want = map[string]any{"title": message.Title, "body": message.Body, "url": message.URL, "ackUrl": message.AckURL, "urgent": true, "final": false}
					stamp := strconv.FormatInt(clk.Now().Unix(), 10)
					mac := hmac.New(sha256.New, []byte("signing-key"))
					fmt.Fprintf(mac, "%s.%s", stamp, raw)
					if r.Header.Get("X-Firstline-Timestamp") != stamp || r.Header.Get("X-Firstline-Signature") != "sha256="+hex.EncodeToString(mac.Sum(nil)) {
						t.Error("signature mismatch")
					}
				case "discord":
					want = map[string]any{"content": linked, "allowed_mentions": map[string]any{"parse": []any{}}}
				case "slack":
					want = map[string]any{"text": linked, "mrkdwn": false, "unfurl_links": false, "unfurl_media": false}
				}
				var got any
				if json.Unmarshal(raw, &got) != nil || !reflect.DeepEqual(want, got) {
					t.Errorf("got %s", raw)
				}
			}))
			defer server.Close()
			client := outbound.Client(outbound.Options{})
			endpoint := server.URL + "/incoming"
			ch := map[string]channels.Channel{"webhook": webhook.Channel{Client: client, Clock: clk, URL: endpoint, Secret: "signing-key"}, "discord": discord.Channel{Client: client, URL: endpoint}, "slack": slack.Channel{Client: client, URL: endpoint}}[kind]
			if _, err := ch.Send(t.Context(), message); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Discord hides what's between two ||, swallows pairs of * and _, and more. Whoever approves a
// script there has to see the one that will run.
func TestAScriptOnDiscord(t *testing.T) {
	var got string
	client := &http.Client{Transport: answers(func(r *http.Request) {
		var v struct{ Content string }
		if err := json.NewDecoder(r.Body).Decode(&v); err != nil {
			t.Error(err)
		}
		got = v.Content
	})}
	send := func(m channels.Message) string {
		t.Helper()
		if _, err := (discord.Channel{Client: client, URL: "https://discord.com/api/webhooks/1/a"}).Send(t.Context(), m); err != nil {
			t.Fatal(err)
		}
		return got
	}
	script := []string{
		"│ test -f /srv/a || rm -rf /srv/b || true", "│ rm /srv/*.lock /srv/*.pid", "│ echo __one__ ~~two~~ `three` # > <@1> [a](https://b.example)",
		"│ ", "│ cat <<'X'", "│ ```", "│ `````", "│ X",
	}
	m := message
	m.Title = "Approve `run_command` on *atlas* || now"
	m.Body = "run_command on web_1 (dangerous)\nRun once with /bin/sh -c\n" + strings.Join(script, "\n") + "\nExpected: a_b and c_d\nThe responder's claim, not checked: `x` || y ```\nhttps://firstline.example/i/a_b_c"
	parts := strings.Split(send(m), "```")
	if len(parts) != 3 {
		t.Fatalf("%d parts instead of one block with the script:\n%s", len(parts), got)
	}
	if shown := strings.ReplaceAll(parts[1], "\u200b", ""); shown != "\n"+strings.Join(script, "\n")+"\n" {
		t.Errorf("the script reads\n%s", shown)
	}
	for _, text := range []string{parts[0], parts[2]} {
		for line := range strings.SplitSeq(text, "\n") {
			if _, link, ok := strings.Cut(line, "https://"); ok {
				if strings.Contains(link, `\`) {
					t.Errorf("the link is broken: %s", line)
				}
				continue
			}
			if bare := regexp.MustCompile(`(^|[^\\])[*_~|` + "`" + `<>#]`).FindString(line); bare != "" {
				t.Errorf("Discord could take %q for Markdown: %s", bare, line)
			}
		}
	}
	if !strings.Contains(got, m.AckURL) || !strings.Contains(got, m.URL) {
		t.Error("a link is missing:", got)
	}

	// A long one is cut inside its block, and what follows is still readable.
	m.Body = "Run once with /bin/sh -c\n" + strings.Repeat("│ rm /srv/*.lock || true\n", 200) + "Expected: ok"
	parts = strings.Split(send(m), "```")
	if len(parts) != 3 || channels.Characters(got) > 2000 || !strings.Contains(parts[2], "Shortened") || !strings.Contains(parts[2], m.AckURL) || strings.Contains(parts[1], "Shortened") {
		t.Errorf("%d characters: %s", channels.Characters(got), got)
	}

	// Everything else stays as it was.
	m.Body = "Photos is *down* || slow_here"
	if want := "Approve `run_command` on *atlas* || now\n" + m.Body; !strings.HasPrefix(send(m), want) {
		t.Error(got)
	}
}

type answers func(*http.Request)

func (f answers) RoundTrip(r *http.Request) (*http.Response, error) {
	f(r)
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("{}")), Header: http.Header{}}, nil
}

type mailbox struct {
	mail core.Mail
	err  error
}

func (b *mailbox) Enabled() bool                             { return true }
func (b *mailbox) Send(_ context.Context, m core.Mail) error { b.mail = m; return b.err }
func TestEmail(t *testing.T) {
	box := &mailbox{}
	m := message
	m.Title = "<Photos>"
	m.Body = "A & B"
	if _, err := (email.Channel{Mailer: box, To: "user@example.org"}).Send(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	want := core.Mail{To: "user@example.org", Subject: m.Title, Text: "<Photos>\nA & B\n" + m.URL + "\nAcknowledge: " + m.AckURL, HTML: `<h1>&lt;Photos&gt;</h1><pre>A &amp; B</pre><p><a href="` + m.URL + `">Open incident room</a></p><p><a href="` + m.AckURL + `">Acknowledge</a></p>`}
	if !reflect.DeepEqual(want, box.mail) {
		t.Fatal(box.mail)
	}
}

func TestNoRedirectOrErrorLeak(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("followed a cross-origin redirect") }))
	defer other.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, other.URL+"/credential", http.StatusTemporaryRedirect)
			return
		}
		http.Error(w, "credential", http.StatusForbidden)
	}))
	defer origin.Close()
	for _, path := range []string{"/redirect", "/credential"} {
		_, err := (discord.Channel{Client: outbound.Client(outbound.Options{}), URL: origin.URL + path}).Send(t.Context(), message)
		if err == nil || strings.Contains(err.Error(), "credential") || path == "/credential" && !strings.Contains(err.Error(), "403") {
			t.Fatal(err)
		}
	}
}

func TestProviderRefusals(t *testing.T) {
	for _, code := range []int{450, 550} {
		box := &mailbox{err: &textproto.Error{Code: code, Msg: "private"}}
		_, err := (email.Channel{Mailer: box, To: "user@example.org"}).Send(t.Context(), message)
		if err == nil || channels.Refused(err) != (code == 550) || strings.Contains(err.Error(), "private") {
			t.Fatal(code, err)
		}
	}
	client := local(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"ok":false,"error_code":401}`)
	})
	if _, err := (telegram.Channel{Client: client}).Send(t.Context(), message); !channels.Refused(err) {
		t.Fatal(err)
	}
	push := browser(t)
	push.Client = local(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusGone)
	})
	if _, err := push.Send(t.Context(), message); !channels.Refused(err) {
		t.Fatal(err)
	}
}
