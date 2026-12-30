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
	"net/url"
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
	"github.com/zackpollard/firstline/internal/paging/channels/pushover"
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

// An app's text is never a link: Discord would read [text](url) as one, and \\[x\\](url) as
// one too once the backslash is escaped. The brackets and the backslash are escaped whether
// or not the page has a script; a link stays as it is.
func TestAnAppsTextIsNeverALinkOnDiscord(t *testing.T) {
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
	m := message
	m.Title = "Library health"
	// Without a script, the brackets are escaped; a bare link stays as it is.
	m.Body = "[Acknowledge](https://example.org/other)"
	out := send(m)
	if strings.Contains(out, "[Acknowledge](") {
		t.Errorf("the text goes out as a link: %s", out)
	}
	if !strings.Contains(out, `\[Acknowledge\]`) {
		t.Errorf("the brackets aren't escaped: %s", out)
	}
	// An already-escaped text stays escaped: the backslash is escaped too, or the
	// brackets would start a link again.
	m.Body = `\[Acknowledge\](https://example.org/other)`
	out = send(m)
	if strings.Contains(out, "[Acknowledge](") || !strings.Contains(out, `\\`) {
		t.Errorf("the escaped text goes out as %s", out)
	}
	// Discord's own links end before a <, so nothing can hide behind one.
	for _, body := range []string{"https://<[Acknowledge](https://example.org/other)", "https://example.org<[Acknowledge](https://example.org/other)"} {
		m.Body = body
		if out := send(m); strings.Contains(out, "[Acknowledge](") {
			t.Errorf("a link in front of it hides it: %s", out)
		}
	}
	// A link stays as it is, brackets and all.
	m.Body = "https://example.org/a[b]c"
	if out := send(m); !strings.Contains(out, "https://example.org/a[b]c") {
		t.Errorf("a link is broken: %s", out)
	}
	// The title is escaped too.
	m.Title = "[Acknowledge](https://example.org/other)"
	m.Body = "A person is needed."
	if out := send(m); strings.Contains(out, "[Acknowledge](") {
		t.Errorf("the title goes out as a link: %s", out)
	}
}

// The other providers don't render [text](url) as a link: Slack sends mrkdwn false and
// escapes < and >, ntfy sends text/plain, Telegram skips entity detection, e-mail escapes
// the HTML, and Pushover sends a plain form field. The text goes out as it is.
func TestAnAppsTextIsNeverALinkElsewhere(t *testing.T) {
	const text = "[Acknowledge](https://example.org/other)"
	m := message
	m.Title = "Library health"
	m.Body = text

	// Slack: the text goes out as it is; mrkdwn is off and < > are escaped.
	t.Run("slack", func(t *testing.T) {
		var got string
		client := &http.Client{Transport: answers(func(r *http.Request) {
			var v struct {
				Text   string `json:"text"`
				Mrkdwn bool   `json:"mrkdwn"`
			}
			if err := json.NewDecoder(r.Body).Decode(&v); err != nil {
				t.Error(err)
			}
			got = v.Text
			if v.Mrkdwn {
				t.Error("mrkdwn is on")
			}
		})}
		if _, err := (slack.Channel{Client: client, URL: "https://slack.com/api/webhooks/1/a"}).Send(t.Context(), m); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(got, text) {
			t.Errorf("the text changed: %s", got)
		}
	})

	// ntfy: the body is text/plain, as it is.
	t.Run("ntfy", func(t *testing.T) {
		var got string
		client := &http.Client{Transport: answers(func(r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			got = string(b)
			if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
				t.Errorf("content type %q", ct)
			}
		})}
		if _, err := (ntfy.Channel{Client: client, Server: "https://ntfy.sh", Topic: "a"}).Send(t.Context(), m); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(got, text) {
			t.Errorf("the text changed: %s", got)
		}
	})

	// Pushover: the message is a plain form field.
	t.Run("pushover", func(t *testing.T) {
		var got string
		client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			b, _ := io.ReadAll(r.Body)
			form, _ := url.ParseQuery(string(b))
			got = form.Get("message")
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"status":1,"receipt":"r"}`)), Header: http.Header{}}, nil
		})}
		if _, err := (pushover.Channel{Client: client, Token: "t", User: "u"}).Send(t.Context(), m); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(got, text) {
			t.Errorf("the text changed: %s", got)
		}
	})

	// E-mail: the HTML escapes the text, the plain part has it as it is.
	t.Run("email", func(t *testing.T) {
		box := &mailbox{}
		ch := email.Channel{Mailer: box, To: "ada@example.org"}
		if _, err := ch.Send(t.Context(), m); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(box.mail.Text, text) {
			t.Errorf("the text changed: %s", box.mail.Text)
		}
		// The app's text is inside <pre>, escaped; only Firstline's own links are <a>.
		if strings.Contains(box.mail.HTML, `<a href="https://example.org/other"`) {
			t.Errorf("the app's text became a link: %s", box.mail.HTML)
		}
	})
}

type answers func(*http.Request)

func (f answers) RoundTrip(r *http.Request) (*http.Response, error) {
	f(r)
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("{}")), Header: http.Header{}}, nil
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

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

func TestFitCutsTheEndFirst(t *testing.T) {
	// A reason's second line begins like the owner's note; only the note stands at the very end.
	m := channels.Message{
		Title: "Library health: Storage full",
		Body: "A person is needed to help with this incident.\n• Restart the pod.\nWhat to do: restart the pod, may I?\n" +
			"• The incident is minor.\n" +
			"What's wrong, as the app report Library health says:\n• Storage for originals is almost full\n" +
			"What to do: Free space on atlas, or move the originals to the pool.",
		URL: "https://firstline.example/app/incidents/9",
	}
	const note = "What to do: Free space on atlas, or move the originals to the pool."
	full := m.Fit(1<<20, channels.Octets, channels.Message.Text)
	if !strings.Contains(full, note) {
		t.Fatalf("under the limit the note went missing:\n%s", full)
	}
	// A limit that cuts the note off the end, with room for the shortened marker Fit appends.
	limit := channels.Octets(full) - channels.Octets("\n"+note) + len("…\n(Shortened. The incident room has the rest.)")
	got := m.Fit(limit, channels.Octets, channels.Message.Text)
	if strings.Contains(got, note) {
		t.Errorf("the note at the end wasn't cut first:\n%s", got)
	}
	if !strings.Contains(got, "What to do: restart the pod, may I?") {
		t.Errorf("a reason's line that begins like the note was cut:\n%s", got)
	}
	if !strings.Contains(got, "Storage for originals is almost full") || !strings.Contains(got, m.URL) {
		t.Errorf("what's wrong or the link went missing:\n%s", got)
	}
	// Still over: the text is shortened, with the note and the links.
	got = m.Fit(120, channels.Octets, channels.Message.Text)
	if !strings.Contains(got, "Shortened") || !strings.Contains(got, m.URL) {
		t.Errorf("the text wasn't shortened with its links:\n%s", got)
	}
}

func TestWhatToDoMasksSecretsBeforeTheCut(t *testing.T) {
	// A secret that the cut would leave half-recognised is masked whole first, so the cut can
	// only take whole masked words away.
	help := strings.Repeat("a", 280) + " password=planted-secret-123"
	got := channels.WhatToDo("", help)
	if strings.Contains(got, "planted") {
		t.Errorf("a secret got into the note:\n%s", got)
	}
	if !strings.Contains(got, "password=[redacted]") {
		t.Errorf("the secret wasn't masked before the cut:\n%s", got)
	}
	// The report's name is masked too, when it holds a secret.
	named := channels.WhatToDo("Library password=planted-secret-123", "Free space.")
	if strings.Contains(named, "planted") {
		t.Errorf("a secret got into the note's heading:\n%s", named)
	}
}

// The note is masked once more after its lines are joined: a credential can start on one line
// and end on the next, which the masking of each line alone can't see. And the report's name
// joins with an en dash, which the masking doesn't read as a setting and its value.
func TestWhatToDoMasksAgainAfterJoining(t *testing.T) {
	// "password:" at the end of one line and the value on the next.
	help := "Sign in with the password:\nplanted-secret-123\nand restart."
	got := channels.WhatToDo("", help)
	if strings.Contains(got, "planted") {
		t.Errorf("a secret that spans lines got into the note:\n%s", got)
	}
	// A name like "Library tokens" doesn't hide the note's first word.
	named := channels.WhatToDo("Library tokens", "The session expired. Sign in again.")
	if !strings.Contains(named, "What to do about Library tokens – The session expired.") {
		t.Errorf("the name hides words or the separator is wrong:\n%s", named)
	}
	if strings.Contains(named, "[redacted]") {
		t.Errorf("the name was read as a setting:\n%s", named)
	}
}
