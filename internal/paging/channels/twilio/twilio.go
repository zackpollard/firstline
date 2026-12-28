// Package twilio pages people by text message or phone call.
package twilio

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // Twilio requires HMAC-SHA1.
	"encoding/base64"
	"encoding/xml"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

type Channel struct {
	Client                         integration.HTTP
	Account, Token, From, To, Hook string
	Voice                          bool
}

func xmlText(text string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(text)) // a Builder never fails
	return b.String()
}

func (t Channel) Send(ctx context.Context, m channels.Message) (channels.Result, error) {
	data := url.Values{"From": {t.From}, "To": {t.To}}
	resource := "Messages"
	if t.Voice {
		resource = "Calls"
		text := m.Title
		if m.Asks != "" {
			text = channels.Headline(text) + ". " + m.Asks
		}
		text = xmlText(channels.Headline(text))
		say := "<Say>" + text + ". " + text + ".</Say>"
		if m.AckURL != "" {
			say = `<Gather numDigits="1" method="POST" action="` + xmlText(t.Hook) + `">` + say + "<Say>Press 1 to acknowledge.</Say></Gather>"
		}
		data.Set("Twiml", "<Response>"+say+"</Response>")
	} else {
		data.Set("Body", m.Fit(1600, channels.Characters, channels.Message.Linked))
	}
	endpoint := "https://api.twilio.com/2010-04-01/Accounts/" + url.PathEscape(t.Account) + "/" + resource + ".json"
	var reply struct{ SID string }
	if err := channels.Request(ctx, t.Client, http.MethodPost, endpoint, channels.Form, []byte(data.Encode()), map[string]string{"Authorization": channels.BasicAuth(t.Account, t.Token)}, &reply); err != nil {
		return channels.Result{}, err
	}
	if reply.SID == "" {
		return channels.Result{}, channels.ErrInvalidReply
	}
	return channels.Result{Ref: reply.SID}, nil
}

func (t Channel) ValidSignature(values url.Values, signature string) bool {
	mac := hmac.New(sha1.New, []byte(t.Token))
	mac.Write([]byte(t.Hook))
	for _, key := range slices.Sorted(maps.Keys(values)) {
		if len(values[key]) != 1 {
			return false
		}
		mac.Write([]byte(key + values.Get(key)))
	}
	expected := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(expected), []byte(signature))
}

func definition(voice bool) channels.Definition {
	return channels.Definition{
		Info: integration.Info{
			Docs: "docs/integrations.md#channels",
			Fields: []integration.Field{
				integration.Required("accountSid", "Account SID", "text"),
				integration.Required("authToken", "Auth token", "secret"),
				integration.Required("from", "From", "phone"),
				integration.Required("to", "To", "phone"),
			},
		},
		CallbackName: "Twilio",
		Example:      `{"accountSid":"AC1","authToken":"private-value","from":"+10000000001","to":"+10000000002"}`,
		Build: func(s channels.Setup, cfg map[string]string) channels.Channel {
			return Channel{Client: s.HTTP(), Voice: voice, Account: cfg["accountSid"], Token: cfg["authToken"], From: cfg["from"], To: cfg["to"], Hook: s.Hook}
		},
		Check: func(cfg map[string]string) error {
			if !account.MatchString(cfg["accountSid"]) {
				return integration.Invalid("accountSid", "use a Twilio account SID")
			}
			return nil
		},
		// A form can need twelve bytes for a character, and Twilio counts characters.
		Longest: 12*1600 + 1024,
	}
}

var account = regexp.MustCompile(`^[a-zA-Z0-9]+$`)

func SMS() channels.Definition {
	d := definition(false)
	d.Kind, d.Name, d.Description = "twilio_sms", "Twilio SMS", "Send a text message."
	d.Capabilities = []integration.Capability{{Name: "callback"}}
	d.Display = integration.Display{Label: "Text message", Icon: "message"}
	return d
}

func Voice() channels.Definition {
	d := definition(true)
	d.Kind, d.Name, d.Description = "twilio_voice", "Twilio Voice", "Call and ask the recipient to press 1."
	d.Capabilities = []integration.Capability{{Name: "ack"}, {Name: "callback"}, {Name: "title"}}
	d.Display = integration.Display{Label: "Phone call", Icon: "phone"}
	return d
}

func (t Channel) Callback(h http.Header, values url.Values) (bool, bool) {
	if !t.ValidSignature(values, h.Get("X-Twilio-Signature")) {
		return false, false
	}
	if t.Voice {
		return true, values.Get("Digits") == "1"
	}
	return true, values.Get("From") == t.To && values.Get("To") == t.From && strings.EqualFold(strings.TrimSpace(values.Get("Body")), "ack")
}

func (t Channel) Reply(ack, late bool, moved string) string {
	if !ack || !t.Voice && moved == "" {
		return "<Response/>"
	}
	if !t.Voice {
		return "<Response><Message>" + xmlText(moved) + "</Message></Response>"
	}
	said := "Acknowledged."
	if late {
		said = cmp.Or(moved, "This did not count. The page has ended. Check the incident room.")
	}
	return "<Response><Say>" + xmlText(said) + "</Say></Response>"
}
