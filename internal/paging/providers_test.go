package paging

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

type localProvider struct{ target *url.URL }

func (l localProvider) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	r.Host = r.URL.Host
	r.URL.Scheme, r.URL.Host = l.target.Scheme, l.target.Host
	return http.DefaultTransport.RoundTrip(r)
}

func (f *fixture) route(handler http.HandlerFunc) {
	server := httptest.NewServer(handler)
	f.t.Cleanup(server.Close)
	dest, err := url.Parse(server.URL)
	must(f.t, err)
	client := &http.Client{Transport: localProvider{dest}}
	f.s.admin, f.s.public = client, client
}

func TestPushoverLifecycle(t *testing.T) {
	for _, mode := range []string{"resolve", "poll", "during send", "exhausted", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			each(t, func(f *fixture) {
				t := f.t
				f.channel(f.u, domain.ChannelPushover, `{"token":"app","user":"key","device":"phone"}`)
				f.policy(1, f.u)
				p := f.request(false)
				var sends, polls, cancels atomic.Int32
				f.route(func(w http.ResponseWriter, r *http.Request) {
					if r.Host != "api.pushover.net" {
						t.Error(r.Host)
					}
					switch r.URL.Path {
					case "/1/messages.json":
						sends.Add(1)
						r.ParseForm()
						d := f.latest().Deliveries[0]
						want := url.Values{"token": {"app"}, "user": {"key"}, "title": {p.Title}, "message": {p.Body + "\nhttps://firstline.example/app/incidents/1"}, "device": {"phone"}, "url": {"https://firstline.example/ack/" + f.s.token(d.ID)}, "url_title": {"Acknowledge"}, "priority": {"2"}, "retry": {"60"}, "expire": {"3600"}}
						if r.Method != "POST" || !reflect.DeepEqual(r.PostForm, want) {
							t.Error(r.PostForm)
						}
						if mode == "during send" {
							if _, err := f.s.Ack(f.ctx, p.ID, f.u.ID, "console"); err != nil {
								t.Error(err)
							}
						}
						fmt.Fprint(w, `{"status":1,"receipt":"rcpt"}`)
					case "/1/receipts/rcpt.json":
						polls.Add(1)
						if r.Method != "GET" || r.URL.RawQuery != "token=app" {
							t.Error(r.URL)
						}
						fmt.Fprint(w, `{"status":1,"acknowledged":1}`)
					case "/1/receipts/rcpt/cancel.json":
						if r.Method != "POST" || r.FormValue("token") != "app" {
							t.Error(r.URL)
						}
						if cancels.Add(1) == 1 {
							w.WriteHeader(503)
							return
						}
						fmt.Fprint(w, `{"status":1}`)
					default:
						t.Error(r.URL)
						w.WriteHeader(404)
					}
				})
				next := f.tick()
				if next.After(f.clk.Now().Add(10 * time.Second)) {
					t.Fatal(next)
				}
				if f.latest().Deliveries[0].ProviderRef != "rcpt" {
					t.Fatal("lost receipt")
				}
				switch mode {
				case "resolve":
					f.i.Status = domain.IncidentResolved
					must(t, f.db.UpdateIncident(f.ctx, &f.i))
				case "cancel":
					must(t, f.s.CancelForIncident(f.ctx, f.i.ID, "No longer needed"))
				case "exhausted":
					f.clk.Advance(time.Minute)
				}
				f.tick()
				client := f.s.admin
				f.restart()
				f.s.admin = client
				f.tick()
				f.tick()
				q := f.latest()
				if cancels.Load() != 2 || sends.Load() != 1 || q.Deliveries[0].ProviderRef != "" {
					t.Fatal("cancellation did not survive a restart", q, cancels.Load())
				}
				if mode == "resolve" || mode == "cancel" {
					if q.Status != domain.PageCancelled || polls.Load() != 0 {
						t.Fatal(q)
					}
				} else if q.Status != domain.PageAcked || q.Deliveries[0].Status != domain.DeliveryAcked {
					t.Fatal(q)
				}
				if mode == "during send" && polls.Load() != 0 {
					t.Fatal("polled an acknowledged page")
				}
			})
		})
	}
}

func TestTelegramSharedBot(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.channel(f.u, domain.ChannelTelegram, `{"botToken":"123:bot","chatId":"-42"}`)
		f.channel(f.u, domain.ChannelTelegram, `{"botToken":"123:bot","chatId":"12"}`)
		p := f.request(false)
		var mu sync.Mutex
		var token string
		var offsets []int
		var sent, answers, edits int
		f.route(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			if r.Host != "api.telegram.org" || r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" {
				t.Error(r.Host, r.Method, r.Header)
			}
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
				return
			}
			check := func(want string) {
				raw, _ := json.Marshal(body)
				if string(raw) != want {
					t.Errorf("got %s want %s", raw, want)
				}
			}
			switch r.URL.Path {
			case "/bot123:bot/sendMessage":
				sent++
				chat := body["chat_id"].(string)
				buttons := body["reply_markup"].(map[string]any)["inline_keyboard"].([]any)
				data := buttons[0].([]any)[0].(map[string]any)["callback_data"].(string)
				if chat == "-42" {
					token = data
				}
				if len(data) > 64 || body["text"] != p.Title+"\n"+p.Body+"\nhttps://firstline.example/app/incidents/1" {
					t.Error(body)
				}
				fmt.Fprint(w, `{"ok":true,"result":{"message_id":7}}`)
			case "/bot123:bot/getUpdates":
				offset := int(body["offset"].(float64))
				check(fmt.Sprintf(`{"allowed_updates":["callback_query"],"offset":%d,"timeout":0}`, offset))
				offsets = append(offsets, offset)
				chat := 12
				if offset == 42 {
					chat = -42
				}
				fmt.Fprintf(w, `{"ok":true,"result":[{"update_id":%d,"callback_query":{"id":"press","data":%q,"message":{"message_id":7,"text":"Photos","chat":{"id":%d}}}}]}`, 41+len(offsets)-1, token, chat)
			case "/bot123:bot/answerCallbackQuery":
				answers++
				check(`{"callback_query_id":"press","text":"Acknowledged"}`)
				fmt.Fprint(w, `{"ok":true,"result":true}`)
			case "/bot123:bot/editMessageText":
				edits++
				check(`{"chat_id":"-42","link_preview_options":{"is_disabled":true},"message_id":7,"text":"Photos\nAcknowledged"}`)
				fmt.Fprint(w, `{"ok":true,"result":true}`)
			default:
				t.Error(r.URL)
				w.WriteHeader(404)
			}
		})
		f.tick()
		f.tick()
		if f.latest().Status != domain.PageActive {
			t.Fatal("accepted another chat")
		}
		client := f.s.admin
		f.restart()
		f.s.admin = client
		f.tick()
		f.tick()
		mu.Lock()
		defer mu.Unlock()
		if f.latest().Status != domain.PageAcked || sent != 2 || answers != 1 || edits != 1 || !slices.Equal(offsets, []int{0, 42}) {
			t.Fatal(sent, answers, edits, offsets)
		}
		cursor, exists, err := f.db.Cursor(f.ctx, "telegram:"+id.Hash("123:bot"))
		must(t, err)
		if !exists || cursor.Seq != 43 {
			t.Fatal(cursor)
		}
	})
}

func TestTwilio(t *testing.T) {
	for _, kind := range []domain.ChannelKind{domain.ChannelTwilioSMS, domain.ChannelTwilioVoice} {
		t.Run(string(kind), func(t *testing.T) {
			each(t, func(f *fixture) {
				t := f.t
				f.channel(f.u, kind, `{"accountSid":"ACtest","authToken":"secret","from":"+12025550001","to":"+12025550002"}`)
				p := f.request(false)
				f.route(func(w http.ResponseWriter, r *http.Request) {
					user, pass, _ := r.BasicAuth()
					if user != "ACtest" || pass != "secret" || r.Method != "POST" || r.Host != "api.twilio.com" {
						t.Error(r.Host)
					}
					r.ParseForm()
					data := url.Values{"From": {"+12025550001"}, "To": {"+12025550002"}}
					token := f.s.token(f.latest().Deliveries[0].ID)
					resource := "Messages"
					if kind == domain.ChannelTwilioVoice {
						resource = "Calls"
						data.Set("Twiml", `<Response><Gather numDigits="1" method="POST" action="https://firstline.example/hooks/twilio_voice/`+token+`"><Say>Photos is down. Photos is down.</Say><Say>Press 1 to acknowledge.</Say></Gather></Response>`)
					} else {
						data.Set("Body", p.Title+"\n"+p.Body+"\nhttps://firstline.example/app/incidents/1\nAcknowledge: https://firstline.example/ack/"+token)
					}
					if !reflect.DeepEqual(r.PostForm, data) || r.URL.Path != "/2010-04-01/Accounts/ACtest/"+resource+".json" {
						t.Error(r.PostForm, r.URL)
					}
					fmt.Fprint(w, `{"sid":"sid"}`)
				})
				f.tick()
				token := f.s.token(f.latest().Deliveries[0].ID)
				path := "/hooks/" + string(kind) + "/" + token
				callback := func(host string, values url.Values) int {
					req := httptest.NewRequest("POST", path, strings.NewReader(values.Encode()))
					req.Host = "proxy.internal"
					req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
					data := host + path
					for _, k := range slices.Sorted(maps.Keys(values)) {
						data += k + values.Get(k)
					}
					h := hmac.New(sha1.New, []byte("secret"))
					h.Write([]byte(data))
					req.Header.Set("X-Twilio-Signature", base64.StdEncoding.EncodeToString(h.Sum(nil)))
					w := httptest.NewRecorder()
					f.s.HookHandler().ServeHTTP(w, req)
					return w.Code
				}
				fields := url.Values{"Digits": {"1"}, "From": {"+12025550002"}, "To": {"+12025550001"}, "Body": {"ACK"}}
				if callback("https://proxy.internal", fields) != 403 {
					t.Fatal("trusted proxy host")
				}
				fields.Set("Digits", "2")
				fields.Set("Body", "no")
				if callback("https://firstline.example", fields) != 200 || f.latest().Status != domain.PageActive {
					t.Fatal("wrong response acknowledged")
				}
				fields.Set("Digits", "1")
				fields.Set("Body", "ACK")
				if callback("https://firstline.example", fields) != 200 || f.latest().Status != domain.PageAcked {
					t.Fatal("not acknowledged")
				}
			})
		})
	}
}
