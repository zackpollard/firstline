package channels_test

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"

	push "github.com/SherClockHolmes/webpush-go"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/paging/channels/discord"
	"github.com/zackpollard/firstline/internal/paging/channels/ntfy"
	"github.com/zackpollard/firstline/internal/paging/channels/pushover"
	"github.com/zackpollard/firstline/internal/paging/channels/slack"
	"github.com/zackpollard/firstline/internal/paging/channels/telegram"
	"github.com/zackpollard/firstline/internal/paging/channels/twilio"
	"github.com/zackpollard/firstline/internal/paging/channels/webpush"
)

type redirected struct{ to *url.URL }

func (r redirected) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.URL.Scheme, req.URL.Host = r.to.Scheme, r.to.Host
	return http.DefaultTransport.RoundTrip(req)
}

// local sends every request, whatever its host, to a handler.
func local(t *testing.T, handler http.HandlerFunc) *http.Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	to, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Transport: redirected{to}}
}

// spoken is what a call says. Twilio announces an application error instead when
// the XML is broken.
func spoken(t *testing.T, twiml string) string {
	t.Helper()
	var text strings.Builder
	for dec := xml.NewDecoder(strings.NewReader(twiml)); ; {
		token, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return text.String()
		}
		if err != nil {
			t.Errorf("broken TwiML: %v", err)
			return ""
		}
		if data, ok := token.(xml.CharData); ok {
			text.Write(data)
		}
	}
}

func browser(t *testing.T) webpush.Channel {
	t.Helper()
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	private, public, err := push.GenerateVAPIDKeys()
	if err != nil {
		t.Fatal(err)
	}
	return webpush.Channel{Subscriber: "https://firstline.example", Private: private, Public: public, Subscription: push.Subscription{
		Endpoint: "https://push.example/sub",
		Keys:     push.Keys{Auth: "AAAAAAAAAAAAAAAAAAAAAA", P256dh: base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes())},
	}}
}

// An approval carries every argument of the call, so a page can be longer than
// any provider takes. Each provider here refuses what its documentation says it
// refuses. The page has to get through, with the way to acknowledge it intact.
func TestLongPageGetsThrough(t *testing.T) {
	phone := browser(t)
	for name, unit := range map[string]string{"ascii": "volume ", "wide": "é🙂<&>\"\n"} {
		m := message
		m.Title = strings.TrimSpace(strings.Repeat(unit, 120))
		m.Asks = "Waiting for approval: " + strings.Repeat(unit, 40)
		m.Body = "Approval needed\n" + strings.Repeat(unit, 4000)
		for _, tc := range []struct {
			name  string
			send  func(*http.Client) channels.Channel
			check func(*testing.T, *http.Request, []byte) (text string, ok bool)
			links []string
		}{
			{"pushover", func(c *http.Client) channels.Channel { return pushover.Channel{Client: c} }, func(_ *testing.T, _ *http.Request, b []byte) (string, bool) {
				form, _ := url.ParseQuery(string(b))
				text := form.Get("message")
				return text + form.Get("url"), utf8.RuneCountInString(text) <= 1024 && utf8.RuneCountInString(form.Get("title")) <= 250
			}, []string{m.URL, m.AckURL}},
			{"telegram", func(c *http.Client) channels.Channel { return telegram.Channel{Client: c, Token: "1:a", ChatID: "1"} }, func(_ *testing.T, _ *http.Request, b []byte) (string, bool) {
				var v struct {
					Rich struct{ Blocks []struct{ Text string } } `json:"rich_message"`
				}
				if json.Unmarshal(b, &v) != nil {
					return "", false
				}
				n := 0
				for _, block := range v.Rich.Blocks {
					n += utf8.RuneCountInString(block.Text)
				}
				return string(b), n > 0 && n <= 32768
			}, []string{m.URL}},
			{"discord", func(c *http.Client) channels.Channel {
				return discord.Channel{Client: c, URL: "https://discord.com/api/webhooks/1/a"}
			}, func(_ *testing.T, _ *http.Request, b []byte) (string, bool) {
				var v struct{ Content string }
				_ = json.Unmarshal(b, &v)
				return v.Content, utf8.RuneCountInString(v.Content) <= 2000
			}, []string{m.URL, m.AckURL}},
			{"ntfy", func(c *http.Client) channels.Channel {
				return ntfy.Channel{Client: c, Server: "https://ntfy.sh", Topic: "a"}
			}, func(_ *testing.T, r *http.Request, b []byte) (string, bool) {
				return string(b) + r.Header.Get("Actions"), len(b) <= 4096
			}, []string{m.URL, m.AckURL}},
			{"twilio sms", func(c *http.Client) channels.Channel { return twilio.Channel{Client: c, Account: "AC"} }, func(_ *testing.T, _ *http.Request, b []byte) (string, bool) {
				form, _ := url.ParseQuery(string(b))
				return form.Get("Body"), utf8.RuneCountInString(form.Get("Body")) <= 1600
			}, []string{m.URL, m.AckURL}},
			{"twilio voice", func(c *http.Client) channels.Channel {
				return twilio.Channel{Client: c, Account: "AC", Voice: true, Hook: "https://firstline.example/hooks/twilio_voice/abc"}
			}, func(t *testing.T, _ *http.Request, b []byte) (string, bool) {
				form, _ := url.ParseQuery(string(b))
				return spoken(t, form.Get("Twiml")), utf8.RuneCountInString(form.Get("Twiml")) <= 4000
			}, []string{"Press 1"}},
			{"web push", func(c *http.Client) channels.Channel {
				phone.Client = c
				return phone
			}, func(_ *testing.T, _ *http.Request, b []byte) (string, bool) { return "", len(b) <= 4096 }, nil},
		} {
			t.Run(name+" "+tc.name, func(t *testing.T) {
				var requests int
				client := local(t, func(w http.ResponseWriter, r *http.Request) {
					requests++
					b, _ := io.ReadAll(r.Body)
					text, ok := tc.check(t, r, b)
					if !ok {
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					for _, link := range tc.links {
						if !strings.Contains(text, link) {
							t.Errorf("lost %q", link)
						}
					}
					_, _ = io.WriteString(w, `{"ok":true,"status":1,"receipt":"r","sid":"s","result":{"message_id":7}}`)
				})
				if _, err := tc.send(client).Send(context.Background(), m); err != nil || requests != 1 {
					t.Fatal("the page never arrived:", err)
				}
			})
		}
	}
}

// Alert names come from whoever writes them.
func TestControlCharactersInTitle(t *testing.T) {
	m := message
	m.Title = "disk\x00 full \x1b[31m\x7f\r\n/data"
	client := local(t, func(w http.ResponseWriter, r *http.Request) {
		if title := r.Header.Get("Title"); strings.Contains(r.URL.Path, "topic") && !strings.Contains(title, "/data") {
			t.Errorf("title %q", title)
		}
		_ = r.ParseForm()
		if twiml := r.PostForm.Get("Twiml"); twiml != "" && !strings.Contains(spoken(t, twiml), "/data") {
			t.Error(twiml)
		}
		_, _ = io.WriteString(w, `{"sid":"s"}`)
	})
	for name, ch := range map[string]channels.Channel{"ntfy": ntfy.Channel{Client: client, Server: "https://ntfy.sh", Topic: "topic"}, "voice": twilio.Channel{Client: client, Voice: true}} {
		if _, err := ch.Send(t.Context(), m); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Without wait=true Discord answers 204 even when it drops the message.
func TestDiscordConfirms(t *testing.T) {
	client := local(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("thread_id") != "7" {
			t.Error("lost the thread", r.URL)
		}
		if r.URL.Query().Get("wait") == "true" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	if _, err := (discord.Channel{Client: client, URL: "https://discord.com/api/webhooks/1/a?thread_id=7"}).Send(t.Context(), message); err == nil {
		t.Fatal("counted a message Discord never posted as a page")
	}
}

// Slack reads <!channel> and <url|text> in any text, whatever mrkdwn says.
func TestSlackEscapes(t *testing.T) {
	m := message
	m.Title = "<!channel> load < 5 & rising <https://evil.example|Acknowledge>"
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var v struct{ Text string }
		if json.NewDecoder(r.Body).Decode(&v) != nil || strings.ContainsAny(v.Text, "<>") || !strings.Contains(v.Text, "&lt;!channel&gt; load &lt; 5 &amp; rising") || !strings.Contains(v.Text, m.AckURL) {
			t.Error(v.Text)
		}
	}))
	defer server.Close()
	if _, err := (slack.Channel{Client: outbound.Client(outbound.Options{}), URL: server.URL}).Send(t.Context(), m); err != nil {
		t.Fatal(err)
	}
}

// A phone saving its battery may hold back a push that isn't marked urgent.
func TestWebPushUrgency(t *testing.T) {
	client := local(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Urgency") != "high" {
			t.Errorf("urgency %q", r.Header.Get("Urgency"))
		}
		w.WriteHeader(http.StatusCreated)
	})
	m := message
	m.Urgent = false
	phone := browser(t)
	phone.Client = client
	if _, err := phone.Send(t.Context(), m); err != nil {
		t.Fatal(err)
	}
}
