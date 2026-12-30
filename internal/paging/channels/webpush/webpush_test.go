package webpush

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	push "github.com/SherClockHolmes/webpush-go"

	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/paging/channels/webpush/pushtest"
)

type to struct{ *url.URL }

func (to to) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.URL.Scheme, r.URL.Host = to.Scheme, to.Host
	return http.DefaultTransport.RoundTrip(r)
}

// send returns what the phone gets, and the request that brought it.
func send(t *testing.T, endpoint string, m channels.Message) (message string, sent *http.Request) {
	t.Helper()
	phone := pushtest.New()
	var body []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		sent = r
		w.WriteHeader(http.StatusCreated)
	}))
	defer server.Close()
	address, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	private, public, err := push.GenerateVAPIDKeys()
	if err != nil {
		t.Fatal(err)
	}
	sub, err := subscription(phone.Subscription(endpoint))
	if err != nil {
		t.Fatal(err)
	}
	ch := Channel{Client: &http.Client{Transport: to{address}}, Subscription: sub, Subscriber: "https://firstline.example.com", Private: private, Public: public}
	if _, err := ch.Send(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	if len(body) != Sealed {
		t.Errorf("its length says something: %d", len(body))
	}
	plain, err := phone.Open(body)
	if err != nil {
		t.Fatal(err)
	}
	return string(plain), sent
}

var message = channels.Message{
	Title: "Photos is down", Body: "A person is needed.", URL: "https://firstline.example.com/app/incidents/9",
	AckURL: "https://firstline.example.com/ack/abc", ArrivedURL: "https://firstline.example.com/ack/abc/arrived",
	SentAt: time.Date(2026, 12, 24, 3, 0, 0, 0, time.UTC), Urgent: true,
}

func TestMessage(t *testing.T) {
	const want = `{"v":1,"title":"Photos is down","body":"A person is needed.","url":"https://firstline.example.com/app/incidents/9","ackUrl":"https://firstline.example.com/ack/abc","arrivedUrl":"https://firstline.example.com/ack/abc/arrived","sentAt":"2026-12-24T03:00:00Z","urgent":true,"loud":true,"final":false}`
	got, r := send(t, "https://push.example.com/sub", message)
	if got != want || r.Header.Get("Urgency") != "high" || r.Header.Get("TTL") != "3600" {
		t.Error(got, r.Header)
	}
	page := message
	page.Urgent = false
	if got, r := send(t, "https://push.example.com/sub", page); !strings.Contains(got, `"urgent":false,"loud":true`) || r.Header.Get("Urgency") != "high" {
		t.Error("only what can wait is quieter", got)
	}
	page.CanWait = true
	if got, r := send(t, "https://push.example.com/sub", page); !strings.Contains(got, `"urgent":false,"loud":false`) || r.Header.Get("Urgency") != "high" {
		t.Error("a quieter page has to reach a phone that sleeps all the same", got)
	}
	word := channels.Message{Title: "Sign in again soon", CanWait: true, Final: true}
	if got, r := send(t, "https://push.example.com/sub", word); got != `{"v":1,"title":"Sign in again soon","url":"","urgent":false,"loud":false,"final":true}` || r.Header.Get("Urgency") != "" {
		t.Error("this doesn't have to wake a phone", got)
	}
}

// What doesn't fit is cut from the body. The links and the marks always arrive.
func TestLongMessage(t *testing.T) {
	for _, endpoint := range []string{"https://push.example.com/sub", "https://web.push.apple.com/sub"} {
		m := message
		m.Reports = true
		m.Title, m.Body = strings.Repeat("é🙂 ", 200), strings.Repeat("rm -rf \"/tmp/🙂\" && ", 1000)
		got, _ := send(t, endpoint, m)
		var v struct {
			page
			Notification struct{ Data page }
		}
		if err := json.Unmarshal([]byte(got), &v); err != nil {
			t.Fatal(err)
		}
		if v.AckURL+v.Notification.Data.AckURL != m.AckURL || !v.Loud && !v.Notification.Data.Loud {
			t.Error(got)
		}
	}
}

// Safari on an iPhone shows this form itself when the service worker doesn't.
func TestDeclaredMessage(t *testing.T) {
	const apple = "https://web.push.apple.com/abc"
	known := message
	known.Reports = true
	const want = `{"web_push":8030,"mutable":true,"notification":{"title":"Photos is down","body":"A person is needed.","navigate":"https://firstline.example.com/app/incidents/9","data":{"v":1,"url":"https://firstline.example.com/app/incidents/9","ackUrl":"https://firstline.example.com/ack/abc","arrivedUrl":"https://firstline.example.com/ack/abc/arrived","sentAt":"2026-12-24T03:00:00Z","urgent":true,"loud":true,"final":false}}}`
	if got, _ := send(t, apple, known); got != want {
		t.Error(got)
	}
	// The worker of an older Firstline would show that something happened and not what.
	if got, _ := send(t, apple, message); strings.Contains(got, "web_push") || !strings.Contains(got, `"title":"Photos is down"`) {
		t.Error("nobody knows that this browser can read it", got)
	}
	if got, _ := send(t, "https://push.apple.com.example.com/abc", known); strings.Contains(got, "web_push") {
		t.Error("that isn't Safari", got)
	}
	test := channels.Message{Title: "Firstline test", Final: true, Reports: true}
	if got, _ := send(t, apple, test); !strings.Contains(got, `"navigate":"https://firstline.example.com/app/"`) {
		t.Error("Safari drops a message that leads nowhere", got)
	}
}

// What's switched off here gets no more pages, so it takes the word of whoever knows.
func TestAddressThatIsGone(t *testing.T) {
	for _, tc := range []struct {
		endpoint string
		status   int
		gone     bool
	}{
		{"https://fcm.googleapis.com/fcm/send/x", 404, true},
		{"https://updates.push.services.mozilla.com/wpush/v2/x", 404, true},
		{"https://web.push.apple.com/x", 410, true},
		{"https://push.example.com/p/x", 410, true},
		{"https://push.example.com/p/x", 404, false}, // a proxy, while the server behind it restarts
		{"https://push.example.com/p/x", 403, false},
		{"https://fcm.googleapis.com/fcm/send/x", 403, false},
	} {
		sub, err := subscription(pushtest.New().Subscription(tc.endpoint))
		if err != nil {
			t.Fatal(err)
		}
		private, public, err := push.GenerateVAPIDKeys()
		if err != nil {
			t.Fatal(err)
		}
		client := &http.Client{Transport: answers(tc.status)}
		_, err = Channel{Client: client, Subscription: sub, Subscriber: "https://firstline.example.com", Private: private, Public: public}.Send(t.Context(), message)
		if errors.Is(err, channels.ErrExpired) != tc.gone || !channels.Refused(err) {
			t.Errorf("%d from %s: %v", tc.status, tc.endpoint, err)
		}
	}
}

type answers int

func (a answers) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: int(a), Body: http.NoBody}, nil
}
