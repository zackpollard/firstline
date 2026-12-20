package channels

import (
	"context"
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // Twilio requires HMAC-SHA1.
	"encoding/base64"
	"encoding/xml"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

type Twilio struct {
	Client                         *http.Client
	Account, Token, From, To, Hook string
	Voice                          bool
}

func xmlText(text string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(text)) // a Builder never fails
	return b.String()
}

func (t Twilio) Send(ctx context.Context, m Message) (Result, error) {
	data := url.Values{"From": {t.From}, "To": {t.To}}
	resource := "Messages"
	if t.Voice {
		resource = "Calls"
		title := xmlText(headline(m.Title))
		say := "<Say>" + title + ". " + title + ".</Say>"
		if m.AckURL != "" {
			say = `<Gather numDigits="1" method="POST" action="` + xmlText(t.Hook) + `">` + say + "<Say>Press 1 to acknowledge.</Say></Gather>"
		}
		data.Set("Twiml", "<Response>"+say+"</Response>")
	} else {
		data.Set("Body", m.fit(1600, characters, Message.linked))
	}
	endpoint := "https://api.twilio.com/2010-04-01/Accounts/" + url.PathEscape(t.Account) + "/" + resource + ".json"
	var reply struct{ SID string }
	if err := request(ctx, t.Client, http.MethodPost, endpoint, form, []byte(data.Encode()), map[string]string{"Authorization": basic(t.Account, t.Token)}, &reply); err != nil {
		return Result{}, err
	}
	if reply.SID == "" {
		return Result{}, errInvalidReply
	}
	return Result{Ref: reply.SID}, nil
}

func (t Twilio) ValidSignature(values url.Values, signature string) bool {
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
