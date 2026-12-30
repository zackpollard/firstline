package paging

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/paging/channels/webpush/pushtest"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// phone is a phone with the app, and the push service that brings it messages.
type phone struct {
	f *fixture
	pushtest.Phone
	service *httptest.Server
	key     string

	mu     sync.Mutex
	status int
	got    []map[string]any
	at     []string // where each of them went
}

func (f *fixture) phone() *phone {
	p := &phone{f: f, Phone: pushtest.New(), status: http.StatusCreated}
	// Its push service is on this computer, where a phone can't send Firstline unless that's allowed.
	near := outbound.Options{Timeout: 10 * time.Second, SkipTLSVerify: true}
	f.s.admin = outbound.Client(near)
	near.PublicOnly, near.Allow = true, []string{"127.0.0.1"}
	f.s.public = outbound.Client(near)
	p.service = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		plain, err := p.Open(body)
		p.mu.Lock()
		defer p.mu.Unlock()
		var m map[string]any
		if err != nil || json.Unmarshal(plain, &m) != nil {
			f.t.Error("the phone can't read this", err, string(plain))
		}
		if p.status == http.StatusCreated {
			p.got, p.at = append(p.got, m), append(p.at, r.URL.Path)
		}
		w.WriteHeader(p.status)
	}))
	f.t.Cleanup(p.service.Close)
	return p
}

func (p *phone) answers(status int) { p.mu.Lock(); defer p.mu.Unlock(); p.status = status }

func (p *phone) subscription(path string) json.RawMessage {
	return p.Subscription(p.service.URL + path)
}

// last is the newest message that arrived.
func (p *phone) last() map[string]any {
	p.f.t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.got) == 0 {
		p.f.t.Fatal("nothing arrived")
	}
	return p.got[len(p.got)-1]
}

func (p *phone) count() int { p.mu.Lock(); defer p.mu.Unlock(); return len(p.got) }

// ask sends what an app sends, and returns the answer.
func (p *phone) ask(method, path, body string, status int) map[string]any {
	p.f.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if p.key != "" {
		r.Header.Set("Authorization", "Bearer "+p.key)
	}
	w := httptest.NewRecorder()
	p.f.s.DeviceHandler().ServeHTTP(w, r)
	var v map[string]any
	if w.Code != status || json.Unmarshal(w.Body.Bytes(), &v) != nil || w.Header().Get("Cache-Control") != "no-store" {
		p.f.t.Fatalf("%s %s: got %d and want %d: %s", method, path, w.Code, status, w.Body)
	}
	return v
}

func (p *phone) code(u domain.User) string {
	p.f.t.Helper()
	made, err := p.f.s.Channels().StartPairing(p.f.ctx, u.ID)
	must(p.f.t, err)
	link, err := url.Parse(made.Link)
	must(p.f.t, err)
	if q := link.Query(); link.Scheme+"://"+link.Host != "firstline://pair" || q.Get("v") != "1" || q.Get("server") != "https://firstline.example" || !made.ExpiresAt.Equal(p.f.clk.Now().Add(10*time.Minute)) {
		p.f.t.Fatal(made)
	}
	return link.Query().Get("code")
}

func (p *phone) request(code, path string) string {
	return fmt.Sprintf(`{"v":7,"code":%q,"name":" Ada's\nPixel ","platform":"android","version":"1.0","later":{"a":1},"subscription":%s}`, code, p.subscription(path))
}

// pair makes the phone a channel of this person.
func (p *phone) pair(u domain.User) domain.Channel {
	p.f.t.Helper()
	answer := p.ask("POST", "/device/pair", p.request(p.code(u), "/first"), 201)
	p.key = answer["key"].(string)
	list, err := p.f.s.Channels().ForUser(p.f.ctx, u.ID)
	must(p.f.t, err)
	return list[len(list)-1]
}

// says posts to an address from a message.
func (p *phone) says(address any, status int) map[string]any {
	p.f.t.Helper()
	r := httptest.NewRequest("POST", strings.TrimPrefix(address.(string), "https://firstline.example"), nil)
	r.Header.Set("Accept", "application/json")
	w := httptest.NewRecorder()
	p.f.s.AckHandler().ServeHTTP(w, r)
	if w.Code != status {
		p.f.t.Fatalf("got %d and want %d: %s", w.Code, status, w.Body)
	}
	var v map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &v)
	return v
}

func TestPageToAnIPhone(t *testing.T) {
	each(t, func(f *fixture) {
		p := f.phone()
		body := strings.Replace(p.request(p.code(f.u), "/iphone"), `"android"`, `"ios"`, 1)
		p.key = p.ask("POST", "/device/pair", body, 201)["key"].(string)
		f.request(true)
		f.tick()
		p.says(p.last()["arrivedUrl"], 204)
		list, err := f.s.Channels().ForUser(f.ctx, f.u.ID)
		must(f.t, err)
		if len(list) != 1 || list[0].Device.Platform != "ios" || list[0].Device.ArrivedAt == nil {
			f.t.Fatal(list)
		}
	})
}

func TestPairing(t *testing.T) {
	each(t, func(f *fixture) {
		t, p, grace := f.t, f.phone(), f.user("Grace", domain.RoleViewer)
		if server := p.ask("GET", "/device/server", "", 200); server["v"] != 1.0 || len(server["pushKey"].(string)) != 87 {
			t.Fatal(server)
		}
		code := p.code(grace)
		answer := p.ask("POST", "/device/pair", p.request(code, "/first"), 201)
		if answer["name"] != "Ada's Pixel" || answer["owner"] != "Grace" || answer["enabled"] != true || answer["endpointHash"] != id.Hash(p.service.URL+"/first") {
			t.Fatal(answer)
		}
		p.key = answer["key"].(string)
		// The channel is Grace's, because she showed the code.
		if list, err := f.s.Channels().ForUser(f.ctx, f.u.ID); err != nil || len(list) != 0 {
			t.Fatal(list, err)
		}
		list, err := f.s.Channels().ForUser(f.ctx, grace.ID)
		must(t, err)
		if len(list) != 1 || list[0].Kind != "webpush" || !list[0].Enabled || list[0].Device.Platform != "android" || list[0].Device.Version != "1.0" || list[0].Device.ArrivedAt != nil {
			t.Fatalf("%+v", list)
		}
		d, err := f.db.Device(f.ctx, list[0].ID)
		must(t, err)
		if *d.KeyHash != id.Hash(p.key) || d.Speaks != 7 {
			t.Fatalf("%+v", d)
		}

		if again := p.ask("POST", "/device/pair", p.request(code, "/other"), 403); again["error"] != "code" || again["message"] == "" {
			t.Fatal("a code works twice", again)
		}
		late := p.code(grace)
		f.clk.Advance(10 * time.Minute)
		p.ask("POST", "/device/pair", p.request(late, "/other"), 403)
		if n, err := f.db.PrunePairings(f.ctx, f.clk.Now()); n != 1 || err != nil {
			t.Fatal("the old code stays", n, err)
		}
		for _, body := range []string{"", "[]", `{"code":"x"}`, strings.Replace(p.request(p.code(grace), "/first"), "p256dh", "p", 1)} {
			if v := p.ask("POST", "/device/pair", body, 400); v["error"] != "invalid" {
				t.Fatal(v)
			}
		}
		code = p.code(grace)
		grace.Disabled = true
		must(t, f.db.PutUser(f.ctx, &grace))
		p.ask("POST", "/device/pair", p.request(code, "/other"), 403)
		if v := p.ask("GET", "/device/channel", "", 200); v["enabled"] != false {
			t.Fatal("no page goes to somebody whose account is off", v)
		}
	})
}

// Whoever has the key of an admin's phone is no admin. Firstline would ask anything on its own network for them,
// and tell them what it said.
func TestPushAddressOnAPrivateNetwork(t *testing.T) {
	each(t, func(f *fixture) {
		p := f.phone()
		f.s.public = New(f.s.d).public
		p.pair(f.u)
		if v := p.ask("POST", "/device/test", "", 502); !strings.Contains(v["message"].(string), "private network") || p.count() != 0 {
			f.t.Fatal(v)
		}
		f.request(true)
		f.tick()
		if d := f.latest().Deliveries; len(d) != 1 || !strings.Contains(d[0].Error, "private network") || p.count() != 0 {
			f.t.Fatal("a page goes where the test may not", d)
		}
		for _, body := range []string{p.request(p.code(f.u), "/x"), fmt.Sprintf(`{"subscription":%s}`, p.subscription("/x"))} {
			method, path := "PUT", "/device/channel"
			if strings.Contains(body, "pair_") {
				method, path = "POST", "/device/pair"
			}
			if v := p.ask(method, path, strings.Replace(body, "https://", "http://", 1), 400); !strings.Contains(v["message"].(string), "https://") {
				f.t.Fatal(v)
			}
		}
		// Somebody who's signed in as an admin may do that, as with any other channel.
		ch, err := f.s.Channels().Create(f.ctx, domain.UserActor(f.u.ID), domain.Channel{UserID: f.u.ID, Kind: kindPush, Name: "Browser", Enabled: true}, p.subscription("/browser"))
		must(f.t, err)
		must(f.t, f.s.Channels().Test(f.ctx, ch.ID))
	})
}

func TestPairingNeedsHTTPS(t *testing.T) {
	each(t, func(f *fixture) {
		for address, fine := range map[string]bool{"http://firstline.example": false, "http://localhost:8080": true} {
			f.s.d.PublicURL, _ = url.Parse(address)
			if made, err := f.s.Channels().StartPairing(f.ctx, f.u.ID); (err == nil) != fine {
				f.t.Error(address, made, err)
			}
		}
	})
}

// The answer to the first try can get lost.
func TestPairingTheSamePhoneAgain(t *testing.T) {
	each(t, func(f *fixture) {
		t, p := f.t, f.phone()
		ch := p.pair(f.u)
		first := p.key
		f.clk.Advance(time.Minute)
		if again := p.pair(f.u); again.ID != ch.ID || p.key == first {
			t.Fatal("two channels would page this phone twice")
		}
		p.ask("GET", "/device/channel", "", 200)
		p.key = first
		if v := p.ask("GET", "/device/channel", "", 401); v["error"] != "unpaired" {
			t.Fatal("the lost key still works", v)
		}
	})
}

func TestTestReachesThePhone(t *testing.T) {
	each(t, func(f *fixture) {
		t, p := f.t, f.phone()
		ch := p.pair(f.u)
		p.ask("POST", "/device/test", "", 200)
		m := p.last()
		if m["title"] != "Firstline test" || m["final"] != true || m["ackUrl"] != nil {
			t.Fatal(m)
		}
		for range 2 {
			p.says(m["arrivedUrl"], 204)
		}
		if list, err := f.s.Channels().ForUser(f.ctx, f.u.ID); err != nil || list[0].Device.ArrivedAt == nil || list[0].Device.Platform != "android" {
			t.Fatal(list, err)
		}
		// That address says nothing about another channel.
		other := f.email(f.u)
		p.says(strings.Replace(m["arrivedUrl"].(string), ch.ID, other.ID, 1), 404)
		if d, err := f.db.Device(f.ctx, other.ID); err != nil || d.ArrivedAt != nil {
			t.Fatal(d, err)
		}
		for _, address := range []string{"/ack/test/arrived", "/ack/test./arrived", "/ack/test.x/arrived", "/ack/test." + ch.ID + "/arrived", "/ack/test." + ch.ID + ".x.y/arrived"} {
			p.says(address, 404)
		}
		// A phone shows the same message once, and this has to be another one.
		p.ask("POST", "/device/test", "", 200)
		if p.last()["arrivedUrl"] == m["arrivedUrl"] {
			t.Fatal("the second test looks like the first one again")
		}
		p.answers(500)
		if v := p.ask("POST", "/device/test", "", 502); v["error"] != "push" || v["message"] != "The test didn't go out: the provider returned HTTP 500." {
			t.Fatal(v)
		}
		for range testLimit {
			f.s.asked.Allow(f.clk.Now(), "test "+ch.ID, testLimit)
		}
		p.ask("POST", "/device/test", "", 429)
	})
}

func TestDeviceKey(t *testing.T) {
	each(t, func(f *fixture) {
		t, p := f.t, f.phone()
		kept := f.email(f.u)
		ch := p.pair(f.u)
		key := p.key
		for _, bad := range []string{"", "dev_x", ch.ID, id.Hash(key)} {
			p.key = bad
			for _, call := range [][2]string{{"GET", "/device/channel"}, {"PUT", "/device/channel"}, {"DELETE", "/device/channel"}, {"POST", "/device/test"}} {
				p.ask(call[0], call[1], "{}", 401)
			}
		}
		p.key = "dev_guess"
		for f.s.asked.Allow(f.clk.Now(), "192.0.2.1:1234", guessLimit) { //nolint:revive // only counts
		}
		if v := p.ask("GET", "/device/channel", "", 429); v["error"] != "too_many" {
			t.Fatal(v)
		}
		// Guessing doesn't lock out a phone in the same network.
		p.key = key
		f.request(true)
		f.tick()
		if v := p.ask("DELETE", "/device/channel", "", 409); v["error"] != "conflict" {
			t.Fatal(v)
		}
		f.ack(f.latest(), f.u)
		p.ask("DELETE", "/device/channel", "", 200)
		list, err := f.s.Channels().ForUser(f.ctx, f.u.ID)
		must(t, err)
		if len(list) != 1 || list[0].ID != kept.ID {
			t.Fatal("it can only remove itself", list)
		}
		f.clk.Advance(time.Minute)
		p.ask("GET", "/device/channel", "", 401)
	})
}

func TestNewPushAddress(t *testing.T) {
	each(t, func(f *fixture) {
		t, p := f.t, f.phone()
		ch := p.pair(f.u)
		move := func(path string) map[string]any {
			return p.ask("PUT", "/device/channel", fmt.Sprintf(`{"v":1,"version":"1.1","subscription":%s}`, p.subscription(path)), 200)
		}
		f.request(true)
		f.tick()
		if v := move("/second"); v["endpointHash"] != id.Hash(p.service.URL+"/second") {
			t.Fatal("a page that waits for an answer keeps the phone from saying where it is", v)
		}
		p.ask("POST", "/device/test", "", 200)
		if p.at[len(p.at)-1] != "/second" {
			t.Fatal(p.at)
		}
		if v := p.ask("PUT", "/device/channel", `{"subscription":{"endpoint":"ftp://example.com"}}`, 400); v["error"] != "invalid" {
			t.Fatal(v)
		}
		p.answers(410)
		p.ask("POST", "/device/test", "", 502)
		if v := p.ask("GET", "/device/channel", "", 200); v["enabled"] != false || v["problem"] == "" {
			t.Fatal(v)
		}
		p.answers(201)
		if v := move("/third"); v["enabled"] != true || v["problem"] != "" {
			t.Fatal("the phone is back, and gets no pages", v)
		}
		// The owner's own switch stays as it is, also when the address goes afterwards, and whoever has the phone
		// can bring that about.
		p.answers(410)
		p.ask("POST", "/device/test", "", 502)
		for _, on := range []bool{true, false} {
			ch.Enabled = on
			_, err := f.s.Channels().Update(f.ctx, domain.System, ch, nil)
			must(t, err)
		}
		if v := move("/fourth"); v["enabled"] != false {
			t.Fatal(v)
		}
		p.ask("POST", "/device/test", "", 502)
		if v := move("/fifth"); v["enabled"] != false {
			t.Fatal("a phone that its owner switched off switches itself on", v)
		}
		p.answers(201)
		// Somebody gives the channel to another browser. The phone has no say in it any more.
		f.ack(f.latest(), f.u)
		_, err := f.s.Channels().Update(f.ctx, domain.System, ch, pushtest.New().Subscription("https://push.example.com/browser"))
		must(t, err)
		p.ask("GET", "/device/channel", "", 401)
	})
}

// Every new address is in the audit log, and tells every open console to look again.
func TestTooManyPushAddresses(t *testing.T) {
	each(t, func(f *fixture) {
		p := f.phone()
		p.pair(f.u)
		move := func(n, status int) map[string]any {
			return p.ask("PUT", "/device/channel", fmt.Sprintf(`{"subscription":%s}`, p.subscription(fmt.Sprint("/", n))), status)
		}
		for n := range moveLimit {
			move(n, 200)
		}
		if v := move(moveLimit, 429); v["error"] != "too_many" {
			f.t.Fatal(v)
		}
		move(moveLimit-1, 200) // which is where it is
		f.clk.Advance(time.Hour)
		move(moveLimit, 200)
	})
}

func TestLinkOfSomebodyWhoseAccountIsOff(t *testing.T) {
	each(t, func(f *fixture) {
		t, p, grace := f.t, f.phone(), f.user("Grace", domain.RoleAdmin)
		p.pair(grace)
		f.policy(1, grace)
		f.request(false)
		f.tick()
		m := p.last()
		grace.Disabled = true
		must(t, f.db.PutUser(f.ctx, &grace))
		for _, method := range []string{"GET", "POST"} {
			for _, accept := range []string{"application/json", "text/html"} {
				r := httptest.NewRequest(method, strings.TrimPrefix(m["ackUrl"].(string), "https://firstline.example"), nil)
				r.Header.Set("Accept", accept)
				w := httptest.NewRecorder()
				f.s.AckHandler().ServeHTTP(w, r)
				if w.Code != 404 || strings.Contains(w.Body.String(), "Photos") {
					t.Error(method, accept, w.Code, w.Body)
				}
			}
		}
	})
}

func TestAcknowledgingFromAnApp(t *testing.T) {
	each(t, func(f *fixture) {
		t, p, grace := f.t, f.phone(), f.user("Grace", domain.RoleAdmin)
		p.pair(grace)
		f.policy(1, grace)
		f.request(false)
		f.tick()
		m := p.last()
		if m["v"] != 1.0 || m["title"] != "Photos is down" || m["url"] != "https://firstline.example/app/incidents/1" || m["arrivedUrl"] != m["ackUrl"].(string)+"/arrived" || m["sentAt"] != f.clk.Now().Format(time.RFC3339) || m["loud"] != true || m["final"] != false {
			t.Fatal(m)
		}
		look := func(status int) map[string]any {
			r := httptest.NewRequest("GET", strings.TrimPrefix(m["ackUrl"].(string), "https://firstline.example"), nil)
			r.Header.Set("Accept", "application/json")
			w := httptest.NewRecorder()
			f.s.AckHandler().ServeHTTP(w, r)
			var v map[string]any
			if json.Unmarshal(w.Body.Bytes(), &v) != nil || w.Code != status {
				t.Fatal(w.Code, w.Body)
			}
			return v
		}
		if v := look(200); v["status"] != "waiting" || v["by"] != nil || v["url"] != m["url"] {
			t.Fatal(v)
		}
		if f.latest().Status != domain.PageActive {
			t.Fatal("looking acknowledges")
		}
		f.ack(f.latest(), f.u)
		for range 2 {
			if v := p.says(m["ackUrl"], 200); v["status"] != "acknowledged" || v["by"] != "Ada" {
				t.Fatal(v)
			}
		}
		f.request(false)
		if v := p.says(m["ackUrl"], 410); v["error"] != "ended" || v["message"] == "" {
			t.Fatal(v)
		}
		if v := look(410); v["error"] != "ended" {
			t.Fatal(v)
		}
		if v := p.says("/ack/nonsense", 404); v["error"] != "unknown" {
			t.Fatal(v)
		}
		p.says("/ack/nonsense/arrived", 404)
	})
}

// Whoever upgrades with a page on its way and "This device" switched on notices nothing: the old link
// works, and the old service worker can read what it gets.
func TestDevicesFromBeforeTheUpgrade(t *testing.T) {
	at := fmt.Sprint(storetest.Start.Add(-30 * time.Second).UnixMilli())
	storetest.UpgradedSQL(t, 11, strings.ReplaceAll(`
 INSERT INTO users(id,email,name,role,created_at,updated_at) VALUES('usr_1','ada@example.org','Ada','admin',NOW,NOW),('usr_2','grace@example.org','Grace','admin',NOW,NOW);
 INSERT INTO channels(id,user_id,kind,name,config_enc,created_at,updated_at) VALUES('chn_1','usr_1','webpush','Phone','later',NOW,NOW),('chn_2','usr_2','webpush','Phone','later',NOW,NOW);
 INSERT INTO escalation_policies(id,slug,name,is_default,steps,repeat,created_at,updated_at) VALUES('esc_1','main','Main',TRUE,'[{"targets":[{"kind":"user","id":"usr_1"}],"waitMinutes":5},{"targets":[{"kind":"user","id":"usr_2"}],"waitMinutes":5}]',2,NOW,NOW);
 INSERT INTO incidents(id,number,title,status,severity,opened_at,active_since,updated_at) VALUES('inc_1',1,'Photos is down','investigating','minor',NOW,NOW,NOW);
 INSERT INTO pages(id,incident_id,policy_id,urgency,status,title,body,reasons,rounds_left,created_at,updated_at) VALUES('pag_1','inc_1','esc_1','urgent','active','Photos is down','A person is needed.','[]',2,NOW,NOW);
 INSERT INTO page_deliveries(id,page_id,user_id,channel_id,channel_kind,step,round,status,attempts,ack_hash,created_at,sent_at) VALUES('dlv_1','pag_1','usr_1','chn_1','webpush',0,0,'sent',1,'old',NOW,NOW);`,
		"NOW", at), func(t *testing.T, db *store.Store, clk *clock.Fake, raw *sql.DB) {
		f := open(t, db, clk, nil)
		f.i.ID = "inc_1"
		ada, grace := f.phone(), f.phone()
		for channel, p := range map[string]*phone{"chn_1": ada, "chn_2": grace} {
			config := f.s.d.Box.Seal("channel/"+channel, string(p.subscription("/old")))
			_, err := raw.ExecContext(t.Context(), "UPDATE channels SET config_enc='"+config+"' WHERE id='"+channel+"'")
			must(t, err)
		}
		token := f.s.token("dlv_1")
		_, err := raw.ExecContext(t.Context(), "UPDATE page_deliveries SET ack_hash='"+id.Hash(token)+"'")
		must(t, err)
		f.tick()
		f.clk.Advance(4 * time.Minute)
		f.tick()
		if grace.count() != 0 {
			t.Fatal("a phone that never said anything can't be silent")
		}
		f.clk.Advance(time.Minute)
		f.tick()
		if m := grace.last(); m["title"] != "Photos is down" || m["body"] != "A person is needed to help with this incident." || m["ackUrl"] == nil || m["urgent"] != true {
			t.Fatal("the service worker that's still there can't read this", m)
		}
		if v := ada.says("/ack/"+token, 200); v["status"] != "acknowledged" {
			t.Fatal(v)
		}
	})
}

// slow is a request whose body only comes after something else has happened.
type slow struct {
	io.Reader
	before func()
}

func (s *slow) Read(b []byte) (int, error) {
	if s.before != nil {
		s.before()
		s.before = nil
	}
	return s.Reader.Read(b)
}

// late sends a change whose body comes after before.
func (p *phone) late(body string, before func()) int {
	r := httptest.NewRequest("PUT", "/device/channel", &slow{strings.NewReader(body), before})
	r.Header.Set("Authorization", "Bearer "+p.key)
	w := httptest.NewRecorder()
	p.f.s.DeviceHandler().ServeHTTP(w, r)
	return w.Code
}

func TestAKeyThatIsReplacedMeanwhileStaysReplaced(t *testing.T) {
	each(t, func(f *fixture) {
		p := f.phone()
		ch := p.pair(f.u)
		if code := p.late(fmt.Sprintf(`{"subscription":%s}`, p.subscription("/thief")), func() {
			_, err := f.s.Channels().Update(f.ctx, domain.System, ch, pushtest.New().Subscription("https://push.example.com/browser"))
			must(t, err)
		}); code != http.StatusUnauthorized {
			t.Error("a phone whose channel leads elsewhere now got", code)
		}
		d, err := f.db.Device(f.ctx, ch.ID)
		must(t, err)
		if to := f.s.Channels().leadsTo(f.saved(ch)); d.KeyHash != nil || to != "https://push.example.com/browser" {
			t.Error("its key counts again, and its pages go to", to)
		}
		must(t, f.s.Channels().Delete(f.ctx, domain.System, ch.ID))

		p.pair(f.u)
		old := p.key
		var fresh string
		if code := p.late(`{"version":"2"}`, func() { p.pair(f.u); fresh, p.key = p.key, old }); code != http.StatusUnauthorized {
			t.Error("the key from before got", code)
		}
		p.key = fresh
		p.ask("GET", "/device/channel", "", 200)
	})
}

func TestAnAddressFromBeforeGetsNoRights(t *testing.T) {
	each(t, func(f *fixture) {
		p := f.phone()
		f.s.public = New(f.s.d).public // this computer isn't on the list
		ch := f.saved(p.pair(f.u))
		must(t, f.s.Channels().Delete(f.ctx, domain.System, ch.ID))
		failed, err := f.s.Channels().send(f.ctx, ch, test, nil)
		must(t, err)
		if failed == nil || !strings.Contains(failed.Error(), "private network") || p.count() != 0 {
			t.Error("a phone that was just deleted made Firstline send into its network:", failed)
		}
	})
}

// away is a store of secrets that can't be reached at times.
type away struct {
	core.Secrets
	now bool
}

func (s *away) Ensure(ctx context.Context, name string, make func() (string, error)) (string, error) {
	if s.now {
		return "", errors.New("the database is away")
	}
	return s.Secrets.Ensure(ctx, name, make)
}

func TestACodeIsOnlyUsedUpByAnAnswer(t *testing.T) {
	each(t, func(f *fixture) {
		p, s := f.phone(), &away{Secrets: f.s.d.Secrets, now: true}
		f.s.d.Secrets = s
		body := p.request(p.code(f.u), "/first")
		p.ask("POST", "/device/pair", body, 500)
		if list, err := f.s.Channels().ForUser(f.ctx, f.u.ID); err != nil || len(list) != 0 {
			t.Fatal("it left a channel whose key nobody has", list, err)
		}
		s.now = false
		p.ask("POST", "/device/pair", body, 201)
	})
}

func TestACodeThatWasTakenBack(t *testing.T) {
	each(t, func(f *fixture) {
		p, grace := f.phone(), f.user("Grace", domain.RoleAdmin)
		first, hers := p.code(f.u), p.code(grace)
		second := p.code(f.u)
		p.ask("POST", "/device/pair", p.request(first, "/first"), 403) // there's a newer one
		must(t, f.s.Channels().CancelPairing(f.ctx, f.u.ID))
		p.ask("POST", "/device/pair", p.request(second, "/first"), 403)
		p.ask("POST", "/device/pair", p.request(hers, "/first"), 201)
	})
}
