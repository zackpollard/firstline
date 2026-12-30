package relay

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	push "github.com/SherClockHolmes/webpush-go"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/config"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/paging/channels/webpush"
	"github.com/zackpollard/firstline/internal/paging/channels/webpush/pushtest"
	"github.com/zackpollard/firstline/internal/relay/appletest"
)

const origin = "https://push.example.com"

var settings = map[string]string{
	"FIRSTLINE_RELAY_URL": origin, "FIRSTLINE_RELAY_SECRET": strings.Repeat("s", 32),
	"FIRSTLINE_RELAY_APP": appletest.App, "FIRSTLINE_RELAY_APPLE_TEAM": appletest.Team, "FIRSTLINE_RELAY_APPLE_KEY_ID": appletest.KeyID,
}

type rig struct {
	t     *testing.T
	apple *appletest.Apple
	relay *Relay
	clk   *clock.Fake
	log   bytes.Buffer
}

func start(t *testing.T, change map[string]string) *rig {
	t.Helper()
	// webpush-go signs with the real time.
	r := &rig{t: t, apple: appletest.New(), clk: clock.NewFake(time.Now())}
	t.Cleanup(r.apple.Close)
	r.apple.Now = r.clk.Now
	cfg, err := config.LoadRelay(func(name string) (string, bool) {
		if v, ok := change[name]; ok {
			return v, true
		}
		if name == "FIRSTLINE_RELAY_APPLE_KEY" {
			return r.apple.Key, true
		}
		v, ok := settings[name]
		return v, ok
	})
	if err != nil {
		t.Fatal(err)
	}
	r.relay, err = open(cfg, r.clk, slog.New(slog.NewTextHandler(&r.log, nil)))
	if err != nil {
		t.Fatal(err)
	}
	r.relay.apple.client, r.relay.apple.production, r.relay.apple.sandbox = r.apple.Client(), r.apple.URL, "https://127.0.0.1:1"
	return r
}

func (r *rig) do(q *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r.relay.Handler().ServeHTTP(w, q)
	return w
}

// RoundTrip lets a server reach the relay without a network.
func (r *rig) RoundTrip(q *http.Request) (*http.Response, error) {
	if !strings.HasPrefix(q.URL.String(), origin+"/") {
		return nil, errors.New("that isn't the relay")
	}
	return r.do(q).Result(), nil
}

func (r *rig) register(body string, status int) map[string]any {
	r.t.Helper()
	w := r.do(httptest.NewRequest("POST", "/register", strings.NewReader(body)))
	var v map[string]any
	if w.Code != status || json.Unmarshal(w.Body.Bytes(), &v) != nil {
		r.t.Fatalf("got %d and want %d: %s", w.Code, status, w.Body)
	}
	return v
}

// iphone is a phone that's paired with a server of its own.
type iphone struct {
	r *rig
	pushtest.Phone
	token, endpoint, private, public string
}

func (r *rig) iphone(token string, critical bool) *iphone {
	r.t.Helper()
	private, public, err := push.GenerateVAPIDKeys()
	if err != nil {
		r.t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{"v": 1, "token": token, "key": public, "critical": critical, "later": true})
	v := r.register(string(b), 201)
	return &iphone{r, pushtest.New(), token, v["endpoint"].(string), private, public}
}

// page sends the way a Firstline server does.
func (p *iphone) page(m channels.Message) error { return p.send(p.r.t.Context(), m) }

func (p *iphone) send(ctx context.Context, m channels.Message) error {
	p.r.t.Helper()
	ch, err := webpush.Definition().Decode(p.Subscription(p.endpoint))
	if err != nil {
		p.r.t.Fatal(err)
	}
	setup := channels.Setup{Private: p.private, Public: p.public, Subscriber: "https://firstline.example.com",
		Runtime: integration.NewRuntime(&http.Client{Transport: p.r}, p.r.clk, slog.Default())}
	_, err = ch(setup).Send(ctx, m)
	return err
}

type aps struct {
	APS struct {
		Alert   struct{ Title, Body string }
		Mutable int    `json:"mutable-content"`
		Level   string `json:"interruption-level"`
		Sound   any
	} `json:"aps"`
	Firstline struct {
		V      int
		Sealed string
	}
}

func (r *rig) last() (n appletest.Notification, v aps) {
	r.t.Helper()
	got := r.apple.Got()
	if len(got) == 0 {
		r.t.Fatal("Apple got nothing:", r.log.String())
	}
	n = got[len(got)-1]
	if err := json.Unmarshal(n.Payload, &v); err != nil {
		r.t.Fatal(err)
	}
	return n, v
}

const token = "ab12cd34ab12cd34ab12cd34ab12cd34ab12cd34ab12cd34ab12cd34ab12cd34"

var page = channels.Message{Title: "Photos is down", Body: strings.Repeat("The disk is full. ", 400), URL: "https://firstline.example.com/app/incidents/9", AckURL: "https://firstline.example.com/ack/abc", Urgent: true}

// A page goes from the server through the relay and Apple to the phone, and only the phone can read it.
func TestPage(t *testing.T) {
	for _, critical := range []bool{false, true} {
		r := start(t, nil)
		p := r.iphone(strings.ToUpper(token), critical)
		if err := p.page(page); err != nil {
			t.Fatal(err, r.log.String())
		}
		n, v := r.last()
		level, sound := "time-sensitive", any("page.caf")
		if critical {
			level, sound = "critical", map[string]any{"critical": 1.0, "name": "page.caf", "volume": 1.0}
		}
		want, _ := json.Marshal(sound)
		if got, _ := json.Marshal(v.APS.Sound); v.APS.Level != level || !bytes.Equal(got, want) || v.APS.Mutable != 1 || v.APS.Alert.Title != "Firstline needs you" {
			t.Errorf("%s", n.Payload)
		}
		if n.Token != token || n.Header.Get("apns-priority") != "10" {
			t.Error(n.Token, n.Header)
		}
		sealed, err := base64.RawURLEncoding.DecodeString(v.Firstline.Sealed)
		if err != nil {
			t.Fatal(err)
		}
		plain, err := p.Open(sealed)
		if err != nil || !strings.Contains(string(plain), "The disk is full.") {
			t.Fatal(err, string(plain))
		}
		for _, secret := range []string{"Photos", "disk", "firstline.example.com"} {
			if strings.Contains(string(n.Payload), secret) || strings.Contains(r.log.String(), secret) {
				t.Error("Apple or the log sees", secret)
			}
		}
	}
}

// What isn't urgent may not be played through silent mode, even on a phone that would allow it.
func TestOrdinaryMessageIsNotCritical(t *testing.T) {
	r := start(t, nil)
	if err := r.iphone(token, true).page(channels.Message{Title: "Sign in to Firstline again soon", CanWait: true, Final: true}); err != nil {
		t.Fatal(err)
	}
	if _, v := r.last(); v.APS.Level != "time-sensitive" || v.APS.Sound != "page.caf" {
		t.Errorf("%+v", v)
	}
}

func TestOnlyThePairedServerGetsThrough(t *testing.T) {
	r := start(t, nil)
	p, other := r.iphone(token, true), r.iphone(token, true)
	stranger := *p
	stranger.private, stranger.public = other.private, other.public
	copied := *p // it knows the public key, which every push service sees
	copied.private = other.private
	invented := *p
	invented.endpoint = origin + "/p/v1.aGVsbG8gd29ybGQsIGhvdyBhcmUgeW91IHRvZGF5"
	elsewhere := start(t, map[string]string{"FIRSTLINE_RELAY_SECRET": strings.Repeat("t", 32)}).iphone(token, true)
	elsewhere.r = r
	for name, bad := range map[string]*iphone{"another server": &stranger, "a copied key": &copied, "an invented address": &invented, "another relay's address": elsewhere} {
		err := bad.page(page)
		if status, ok := errors.AsType[channels.StatusError](err); !ok || status != 403 {
			t.Error(name, "gets", err)
		}
		if errors.Is(err, channels.ErrExpired) {
			t.Error(name, "makes the server give up the phone")
		}
	}
	if n := len(r.apple.Got()); n != 0 {
		t.Fatal("Apple got", n)
	}
	if err := p.page(page); err != nil {
		t.Fatal(err)
	}
	// A signature is only good for this relay, and for a day.
	var header string
	keep := &http.Client{Transport: roundTrip(func(q *http.Request) (*http.Response, error) {
		header = q.Header.Get("Authorization")
		return &http.Response{StatusCode: 201, Body: http.NoBody}, nil
	})}
	send := func(endpoint string) int {
		p.r.t.Helper()
		_, err := push.SendNotification([]byte("x"), &push.Subscription{Endpoint: endpoint, Keys: keys(t, p)}, &push.Options{HTTPClient: keep, Subscriber: "https://firstline.example.com", VAPIDPublicKey: p.public, VAPIDPrivateKey: p.private})
		if err != nil {
			t.Fatal(err)
		}
		q := httptest.NewRequest("POST", p.endpoint, strings.NewReader("sealed"))
		q.Header.Set("Authorization", header)
		q.Header.Set("TTL", "60")
		q.Header.Set("Content-Encoding", "aes128gcm")
		return r.do(q).Code
	}
	if got := send("https://fcm.googleapis.com/fcm/send/x"); got != 403 {
		t.Error("a signature for another push service works:", got)
	}
	if got := send(p.endpoint); got != 201 {
		t.Error(got)
	}
	// It's valid for another 12 hours, which is 25 hours seen from 13 hours ago.
	for from, problem := range map[time.Duration]string{-13 * time.Hour: "is good for longer than a day", 13 * time.Hour: "has expired and still works"} {
		r.clk.Advance(from)
		q := httptest.NewRequest("POST", p.endpoint, nil)
		q.Header.Set("Authorization", header)
		if got := r.do(q).Code; got != 403 {
			t.Error("a signature", problem, got)
		}
		r.clk.Advance(-from)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(q *http.Request) (*http.Response, error) { return f(q) }

func keys(t *testing.T, p *iphone) push.Keys {
	t.Helper()
	var sub push.Subscription
	if err := json.Unmarshal(p.Subscription("https://push.example.com"), &sub); err != nil {
		t.Fatal(err)
	}
	return sub.Keys
}

func TestLimits(t *testing.T) {
	r := start(t, nil)
	p := r.iphone(token, false)
	ordinary := channels.Message{Title: "Sign in to Firstline again soon", CanWait: true, Final: true}
	for range ordinaryADay {
		if err := p.page(ordinary); err != nil {
			t.Fatal(err)
		}
	}
	// A new address is the same phone.
	b, _ := json.Marshal(map[string]any{"token": token, "key": p.public})
	p.endpoint = r.register(string(b), 201)["endpoint"].(string)
	err := p.page(ordinary)
	if wait := channels.RetryAfter(err, r.clk.Now()); wait <= 0 || wait > 24*time.Hour+time.Second {
		t.Fatal("no limit, or no word of when it ends:", err, wait)
	}
	for range urgentADay - 1 {
		r.relay.today.Allow(r.clk.Now(), "urgent "+id.Hash(token+p.public), urgentADay)
	}
	if err := p.page(page); err != nil {
		t.Fatal("the ordinary ones took the place of a page:", err)
	}
	if err := p.page(page); channels.RetryAfter(err, r.clk.Now()) == 0 {
		t.Fatal("no end to urgent ones:", err)
	}
	if err := r.iphone(token, false).page(ordinary); err != nil {
		t.Fatal("another server took its place:", err)
	}
	r.clk.Advance(24 * time.Hour)
	for n := range registrations + 1 {
		w := r.do(httptest.NewRequest("POST", "/register", strings.NewReader("{}")))
		if limited := w.Code == 429; limited != (n == registrations) || limited && w.Header().Get("Retry-After") == "" {
			t.Fatal(n, w.Code, w.Header())
		}
	}
}

// What Apple says about a phone reaches the server as a push service would say it, and what it says
// about the relay doesn't make a server give up its phones.
func TestAppleRefuses(t *testing.T) {
	r := start(t, nil)
	p := r.iphone(token, false)
	for n, tc := range []struct {
		status  int
		reason  string
		want    int
		expired bool
		healthy bool
	}{
		{410, "Unregistered", 410, true, true},
		{410, "ExpiredToken", 410, true, true},
		{400, "BadDeviceToken", 410, true, true},
		{400, "DeviceTokenNotForTopic", 403, false, true},
		{413, "PayloadTooLarge", 413, false, true},
		{429, "TooManyRequests", 429, false, true},
		{429, "TooManyProviderTokenUpdates", 502, false, false},
		{403, "InvalidProviderToken", 502, false, false},
		{403, "ExpiredProviderToken", 502, false, false},
		{400, "BadTopic", 502, false, false},
		{500, "InternalServerError", 503, false, true},
		{503, "ServiceUnavailable", 503, false, true},
	} {
		r.apple.Says(tc.status, tc.reason)
		r.relay.health = health{}
		// Each has a phone of its own, because Apple isn't asked twice about a wrong token.
		err := r.iphone(fmt.Sprintf("%064x", n+1), false).page(page)
		got := 0
		if status, ok := errors.AsType[channels.StatusError](err); ok {
			got = int(status)
		}
		if tc.expired != errors.Is(err, channels.ErrExpired) || !tc.expired && got != tc.want {
			t.Errorf("%s becomes %v", tc.reason, err)
		}
		if ok, _, _ := r.relay.health.state(r.clk.Now()); ok != tc.healthy {
			t.Errorf("after %s the relay is healthy: %t", tc.reason, ok)
		}
	}
	r.apple.Says(200, "")
	// Apple's sandbox is another place, which nobody can reach here.
	b, _ := json.Marshal(map[string]any{"token": token, "key": p.public, "sandbox": true})
	developer := *p
	developer.endpoint = r.register(string(b), 201)["endpoint"].(string)
	if status, _ := errors.AsType[channels.StatusError](developer.page(page)); status != 503 {
		t.Error("a build from Xcode went to the App Store's side:", status)
	}
	r.apple.Close()
	if status, _ := errors.AsType[channels.StatusError](p.page(page)); status != 503 {
		t.Error("without Apple the server hears", status)
	}
	if said := r.log.String(); strings.Contains(said, token) || strings.Contains(said, p.endpoint[len(origin)+10:]) || !strings.Contains(said, "InvalidProviderToken") {
		t.Error("the log has too much or too little:", said)
	}
}

func TestBadRequests(t *testing.T) {
	r := start(t, nil)
	p := r.iphone(token, false)
	good, _ := json.Marshal(map[string]any{"token": token, "key": p.public})
	r.register(string(good), 201)
	for _, bad := range []string{"", "[]", strings.Replace(string(good), token, "zz", 1), strings.Replace(string(good), token, token[:10], 1), strings.Replace(string(good), token, "../../x", 1), strings.Replace(string(good), p.public, "AAAA", 1)} {
		if v := r.register(bad, 400); v["error"] != "invalid" || v["message"] == "" {
			t.Error(bad, v)
		}
	}
	signed := func(body string, change func(http.Header)) int {
		var code int
		_, err := push.SendNotification(nil, &push.Subscription{Endpoint: p.endpoint, Keys: keys(t, p)}, &push.Options{
			HTTPClient: &http.Client{Transport: roundTrip(func(q *http.Request) (*http.Response, error) {
				q.Body, q.ContentLength = io.NopCloser(strings.NewReader(body)), int64(len(body))
				change(q.Header)
				res := r.do(q).Result()
				code = res.StatusCode
				return res, nil
			})}, Subscriber: "https://firstline.example.com", TTL: 60, VAPIDPublicKey: p.public, VAPIDPrivateKey: p.private})
		if err != nil {
			t.Fatal(err)
		}
		return code
	}
	for _, tc := range []struct {
		want   int
		size   int
		change func(http.Header)
	}{
		{201, webpush.Sealed, func(http.Header) {}},
		{413, 3000, func(http.Header) {}},
		{413, 5000, func(http.Header) {}},
		{400, 100, func(h http.Header) { h.Del("TTL") }},
		{400, 100, func(h http.Header) { h.Set("TTL", "-1") }},
		{400, 100, func(h http.Header) { h.Set("Content-Encoding", "aesgcm") }},
		{403, 100, func(h http.Header) { h.Del("Authorization") }},
		{403, 100, func(h http.Header) {
			h.Set("Authorization", strings.Replace(h.Get("Authorization"), "vapid", "bearer", 1))
		}},
	} {
		if got := signed(strings.Repeat("x", tc.size), tc.change); got != tc.want {
			t.Errorf("%d bytes: got %d and want %d", tc.size, got, tc.want)
		}
	}
	if w := r.do(httptest.NewRequest("GET", p.endpoint, nil)); w.Code != 405 {
		t.Error(w.Code)
	}
}

func TestSignInToApple(t *testing.T) {
	r := start(t, nil)
	p := r.iphone(token, false)
	for range 9 {
		if err := p.page(page); err != nil {
			t.Fatal(err, r.log.String())
		}
		r.clk.Advance(10 * time.Minute)
	}
	if n := r.apple.Tokens(); n != 3 {
		t.Error("in 80 minutes it signed in", n, "times")
	}
	// The machine's clock was two hours fast, and somebody put it right.
	r.clk.Set(r.clk.Now().Add(-2 * time.Hour))
	if err := p.page(page); err != nil {
		t.Error("after the clock was put back:", err)
	}
}

func TestHealth(t *testing.T) {
	r := start(t, nil)
	healthy := func(want bool, when string) {
		t.Helper()
		w := r.do(httptest.NewRequest("GET", "/healthz", nil))
		var v map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || v["ok"] != want || (w.Code == 200) != want {
			t.Fatal(when, w.Code, w.Body)
		}
	}
	r.relay.ask(t.Context())
	healthy(true, "Apple knows no such phone, but the relay")
	if len(r.apple.Got()) != 0 {
		t.Fatal("a phone got the question")
	}
	// Somebody revokes the key. Nobody pages, so the relay has to find out itself.
	r.apple.Says(403, "InvalidProviderToken")
	good := r.relay.apple.team
	r.relay.apple.team, r.relay.apple.token = "revoked", ""
	r.relay.ask(t.Context())
	healthy(true, "it asked a moment ago")
	r.clk.Advance(time.Hour)
	r.relay.ask(t.Context())
	healthy(false, "with a revoked key")
	r.apple.Says(0, "")
	r.relay.apple.team, r.relay.apple.token = good, ""
	r.clk.Advance(5 * time.Minute)
	r.relay.ask(t.Context())
	healthy(true, "with a key that works again")

	r.apple.Close()
	r.clk.Advance(time.Hour)
	r.relay.ask(t.Context())
	healthy(true, "one lost connection is no problem yet")
	r.clk.Advance(patience)
	r.relay.ask(t.Context())
	healthy(false, "without Apple")
}

// Apple hangs up on a relay that goes on asking for phones that don't exist, and everybody's pages go over
// the same connection. Anybody can register a token that they made up.
func TestTokensThatNoPhoneHas(t *testing.T) {
	r := start(t, nil)
	asked := 0
	real := r.relay.apple.client.Transport
	r.relay.apple.client = &http.Client{Transport: roundTrip(func(q *http.Request) (*http.Response, error) {
		asked++
		return real.RoundTrip(q)
	})}
	for range 3 { // a new address or another server doesn't make it a phone
		p := r.iphone(strings.Repeat("00", 32), false)
		for range 5 {
			if err := p.page(page); !errors.Is(err, channels.ErrExpired) {
				t.Fatal(err)
			}
		}
	}
	if asked != 1 {
		t.Error("Apple was asked", asked, "times")
	}
	// One that's only wrong in the sandbox can be a good one in production.
	r.relay.apple.sandbox = r.apple.URL
	r.apple.Says(400, badToken)
	p := r.iphone(token, false)
	good := p.endpoint
	b, _ := json.Marshal(map[string]any{"token": token, "key": p.public, "sandbox": true})
	p.endpoint = r.register(string(b), 201)["endpoint"].(string)
	if err := p.page(page); !errors.Is(err, channels.ErrExpired) {
		t.Fatal(err)
	}
	r.apple.Says(0, "")
	p.endpoint = good
	if err := p.page(page); err != nil {
		t.Error(err)
	}
	// An app that was removed can come back with the same token, and Apple doesn't mind being asked about it.
	r.apple.Says(410, "Unregistered")
	_ = p.page(page)
	r.apple.Says(0, "")
	if err := p.page(page); err != nil {
		t.Error(err)
	}
}

// Apple's key may be for production alone. Anybody can send something to the sandbox all the same.
func TestHealthIsAboutProduction(t *testing.T) {
	r := start(t, nil)
	r.relay.apple.sandbox = r.apple.URL
	p := r.iphone(token, false)
	production := p.endpoint
	b, _ := json.Marshal(map[string]any{"token": token, "key": p.public, "sandbox": true})
	sandbox := r.register(string(b), 201)["endpoint"].(string)
	send := func(endpoint string, status int, reason string, healthy bool) {
		t.Helper()
		p.endpoint = endpoint
		r.apple.Says(status, reason)
		_ = p.page(page)
		if ok, problem, _ := r.relay.health.state(r.clk.Now()); ok != healthy {
			t.Errorf("after %d %s: %t %s", status, reason, ok, problem)
		}
	}
	send(sandbox, 403, "BadEnvironmentKeyIdInToken", true)
	send(production, 403, "InvalidProviderToken", false)
	send(sandbox, 200, "", false)
	send(production, 200, "", true)
}

// The server waits as long as the relay does, and began before it.
func TestAppleHangs(t *testing.T) {
	r := start(t, nil)
	// Whoever hangs up at once doesn't make it look as if Apple didn't answer, and the page still goes out.
	hungUp, hangUp := context.WithCancel(t.Context())
	hangUp()
	_ = r.iphone(token, false).send(hungUp, page)
	if _, problem, _ := r.relay.health.state(r.clk.Now()); problem != "" || len(r.apple.Got()) != 1 {
		t.Error(problem, len(r.apple.Got()))
	}
	stop := make(chan struct{})
	hang := httptest.NewTLSServer(http.HandlerFunc(func(_ http.ResponseWriter, q *http.Request) {
		select {
		case <-stop:
		case <-q.Context().Done():
		}
	}))
	t.Cleanup(func() { close(stop); hang.Close() })
	r.relay.apple.production, r.relay.apple.client = hang.URL, hang.Client()
	r.relay.apple.client.Timeout = 200 * time.Millisecond
	p := r.iphone(token, false)
	gone, done := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer done()
	for n := range 2 {
		_ = p.send(gone, page)
		if ok, problem, _ := r.relay.health.state(r.clk.Now()); ok != (n == 0) || problem == "" {
			t.Error("message", n, ok, problem)
		}
		r.clk.Advance(patience)
	}
	if server := 10 * time.Second; server-answers < time.Second {
		t.Error("a server hangs up before it hears what's wrong")
	}
}

func TestSettings(t *testing.T) {
	apple := appletest.New()
	defer apple.Close()
	full := map[string]string{"FIRSTLINE_RELAY_APPLE_KEY": apple.Key}
	for name, value := range settings {
		full[name] = value
	}
	load := func(name, value string) error {
		_, err := config.LoadRelay(func(n string) (string, bool) {
			if n == name {
				return value, true
			}
			v, ok := full[n]
			return v, ok
		})
		return err
	}
	if err := load("", ""); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string][]string{"FIRSTLINE_RELAY_URL": {"", "http://push.example.com", "https://push.example.com/x"}, "FIRSTLINE_RELAY_SECRET": {"", "short"}, "FIRSTLINE_RELAY_APP": {""}, "FIRSTLINE_RELAY_APPLE_TEAM": {""}, "FIRSTLINE_RELAY_APPLE_KEY_ID": {""}, "FIRSTLINE_RELAY_APPLE_KEY": {""}} {
		for _, value := range bad {
			if err := load(name, value); err == nil || !strings.Contains(err.Error(), name) || value != "" && strings.Contains(err.Error(), value) {
				t.Errorf("%s=%q: %v", name, value, err)
			}
		}
	}
	if _, err := readKey("supersecret"); err == nil || strings.Contains(err.Error(), "supersecret") {
		t.Error(err)
	}
	if err := Main(t.Context(), []string{"x"}, nil, slog.Default()); err == nil {
		t.Error("it takes arguments")
	}
}
