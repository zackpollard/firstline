package paging

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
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

	"github.com/zackpollard/firstline/internal/core"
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
	for _, mode := range []string{"resolve", "poll", "during send", "exhausted", "cancel", "answered"} {
		t.Run(mode, func(t *testing.T) {
			each(t, func(f *fixture) {
				t := f.t
				f.channel(f.u, "pushover", `{"token":"app","user":"key","device":"phone"}`)
				f.policy(1, f.u)
				var question domain.Question
				if mode == "answered" {
					question = f.askQuestion()
				} else {
					f.request(false)
				}
				p := f.latest()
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
				case "answered":
					must(t, f.db.AnswerQuestion(f.ctx, question.ID, "Yes", f.u.ID))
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
				if mode == "resolve" || mode == "cancel" || mode == "answered" {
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
		f.channel(f.u, "telegram", `{"botToken":"123:bot","chatId":"-42"}`)
		f.channel(f.u, "telegram", `{"botToken":"123:bot","chatId":"12"}`)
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
			case "/bot123:bot/sendRichMessage":
				sent++
				chat := body["chat_id"].(string)
				buttons := body["reply_markup"].(map[string]any)["inline_keyboard"].([]any)
				data := buttons[0].([]any)[0].(map[string]any)["callback_data"].(string)
				if chat == "-42" {
					token = data
				}
				missing := slices.ContainsFunc(strings.Split(p.Body, "\n"), func(line string) bool { return !strings.Contains(fmt.Sprint(body["rich_message"]), line) })
				if len(data) > 64 || missing || !strings.Contains(fmt.Sprint(body["reply_markup"]), "/app/incidents/1") {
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
	for _, kind := range []domain.ChannelKind{"twilio_sms", "twilio_voice"} {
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
					if kind == "twilio_voice" {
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
				var reply string
				callback := func(host string, values url.Values) int {
					w := f.twilioCallback(host, path, values)
					reply = w.Body.String()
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
				f.i.Status = domain.IncidentResolved
				must(t, f.db.UpdateIncident(f.ctx, &f.i))
				want := "<Response/>"
				if kind == "twilio_voice" {
					want = "<Response><Say>This did not count. The page has ended. Check the incident room.</Say></Response>"
				}
				if callback("https://firstline.example", fields) != 200 || reply != want {
					t.Fatal(reply)
				}
				f.i.Status = domain.IncidentInvestigating
				must(t, f.db.UpdateIncident(f.ctx, &f.i))
				k := f.keeper()
				next, err := f.s.Page(f.ctx, domain.System, core.PageRequest{IncidentID: k.ID, Kind: domain.ReasonRequested, Text: "Check the disk."})
				must(t, err)
				f.mergeInto(k)
				if callback("https://firstline.example", fields) != 200 || !strings.Contains(reply, "Merged into #2. https://firstline.example/app/incidents/2") {
					t.Fatal(reply)
				}
				page, err := f.db.LatestPage(f.ctx, k.ID)
				must(t, err)
				if page.ID != next.ID || !page.Status.Live() {
					t.Fatal(page)
				}
			})
		})
	}
}

// Pushover asks for no more than one look at a receipt every five seconds, and
// every timeline entry wakes the tick.
func TestPollingKeepsPace(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.channel(f.u, "pushover", `{"token":"app","user":"key"}`)
		var polls []time.Time
		f.route(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/1/receipts/rcpt.json" {
				polls = append(polls, f.clk.Now())
			}
			fmt.Fprint(w, `{"status":1,"receipt":"rcpt"}`)
		})
		f.request(false)
		next := f.tick()
		for n := range 120 {
			now := f.clk.Advance(500 * time.Millisecond)
			if n%3 == 0 || !now.Before(next) {
				next = f.tick()
			}
		}
		for n := 1; n < len(polls); n++ {
			if gap := polls[n].Sub(polls[n-1]); gap < 5*time.Second || gap > 10*time.Second {
				t.Fatalf("looked %s after the last time (%d looks in a minute)", gap, len(polls))
			}
		}
		if len(polls) < 6 {
			t.Fatal("looked only", len(polls), "times in a minute")
		}
	})
}

// Pushover blocks an address that keeps sending requests it refuses, and then
// nobody's page gets through.
func TestRefusedCancelIsNotRepeated(t *testing.T) {
	for _, mode := range []string{"refused", "expired"} {
		t.Run(mode, func(t *testing.T) {
			each(t, func(f *fixture) {
				t := f.t
				f.channel(f.u, "pushover", `{"token":"app","user":"key"}`)
				var cancels atomic.Int32
				f.route(func(w http.ResponseWriter, r *http.Request) {
					if strings.HasSuffix(r.URL.Path, "/cancel.json") {
						cancels.Add(1)
						w.WriteHeader(map[string]int{"refused": 400, "expired": 503}[mode])
						return
					}
					fmt.Fprint(w, `{"status":1,"receipt":"rcpt"}`)
				})
				p := f.request(false)
				f.tick()
				f.ack(*p, f.u)
				f.tick()
				ref := func() string {
					q, err := f.db.Page(f.ctx, p.ID)
					must(t, err)
					return q.Deliveries[0].ProviderRef
				}
				if mode == "expired" {
					if ref() == "" {
						t.Fatal("gave up after one outage")
					}
					f.clk.Advance(time.Hour)
					f.tick()
				}
				before := cancels.Load()
				for range 5 {
					f.clk.Advance(10 * time.Second)
					f.tick()
				}
				if cancels.Load() != before || ref() != "" {
					t.Fatalf("still asking after %d tries", cancels.Load())
				}
			})
		})
	}
}

// After the token is replaced, Pushover refuses to say anything about old receipts.
func TestRefusedReceiptIsNotPolled(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.channel(f.u, "pushover", `{"token":"app","user":"key"}`)
		var polls atomic.Int32
		f.route(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/1/receipts/") {
				polls.Add(1)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			fmt.Fprint(w, `{"status":1,"receipt":"rcpt"}`)
		})
		f.request(false)
		f.tick()
		for range 6 {
			f.clk.Advance(10 * time.Second)
			f.tick()
		}
		if polls.Load() != 1 {
			t.Fatal("repeated a refused request", polls.Load(), "times")
		}
	})
}

// Ada acknowledges the second page. Her phone must stop repeating the first.
func TestReplacedPageStopsRepeating(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.channel(f.u, "pushover", `{"token":"app","user":"key"}`)
		f.policy(1, f.u)
		var sends int
		live := map[string]bool{}
		polled := map[string]int{}
		f.route(func(w http.ResponseWriter, r *http.Request) {
			ref := strings.TrimSuffix(strings.Split(strings.TrimPrefix(r.URL.Path, "/1/receipts/"), "/")[0], ".json")
			switch {
			case r.URL.Path == "/1/messages.json":
				sends++
				ref = fmt.Sprint("rcpt", sends)
				live[ref] = true
			case strings.HasSuffix(r.URL.Path, "/cancel.json"):
				delete(live, ref)
			default:
				polled[ref]++
			}
			fmt.Fprintf(w, `{"status":1,"receipt":%q}`, ref)
		})
		f.request(false)
		f.tick()
		f.clk.Advance(time.Minute)
		f.tick()
		f.clk.Advance(30 * time.Minute)
		f.tick()
		if sends != 2 {
			t.Fatal(sends)
		}
		before := polled["rcpt1"]
		f.clk.Advance(10 * time.Second)
		f.tick()
		if polled["rcpt1"] != before || polled["rcpt2"] == 0 {
			t.Fatal("still polling a page that was replaced", polled)
		}
		f.ack(f.latest(), f.u)
		f.tick()
		if len(live) != 0 {
			t.Fatal("still repeating after the acknowledgement", live)
		}
	})
}

type telegramBot struct {
	updates []string // "id token"
	answers []string
	sent    []string
}

// serve behaves as Telegram documents: an update below the offset is forgotten.
func (b *telegramBot) serve(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		switch r.URL.Path {
		case "/bot123:bot/getUpdates":
			var out []string
			for _, u := range b.updates {
				var id int
				var data string
				fmt.Sscan(u, &id, &data)
				if id >= int(body["offset"].(float64)) {
					out = append(out, fmt.Sprintf(`{"update_id":%d,"callback_query":{"id":"press%d","data":%q,"message":{"message_id":7,"text":"Photos","chat":{"id":12}}}}`, id, id, data))
				}
			}
			b.updates = slices.DeleteFunc(b.updates, func(u string) bool {
				var id int
				fmt.Sscan(u, &id)
				return id < int(body["offset"].(float64))
			})
			fmt.Fprintf(w, `{"ok":true,"result":[%s]}`, strings.Join(out, ","))
		case "/bot123:bot/answerCallbackQuery":
			b.answers = append(b.answers, body["callback_query_id"].(string)+" "+body["text"].(string))
			fmt.Fprint(w, `{"ok":true,"result":true}`)
		case "/bot123:bot/sendRichMessage":
			b.sent = append(b.sent, fmt.Sprint(body["rich_message"]))
			fmt.Fprint(w, `{"ok":true,"result":{"message_id":7}}`)
		default:
			fmt.Fprint(w, `{"ok":true,"result":true}`)
		}
	}
}

// Telegram numbers updates from a new random place after a week without any,
// which for a pager is every quiet week.
func TestTelegramPressAfterQuietWeek(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.channel(f.u, "telegram", `{"botToken":"123:bot","chatId":"12"}`)
		bot := &telegramBot{}
		f.route(bot.serve(t))
		for n, updates := range [][]int{{900}, {5, 6}} {
			f.clk.Advance(time.Duration(n*8*24) * time.Hour)
			bot.updates = nil // none is kept for more than a day
			f.i.ActiveSince = f.clk.Now()
			must(t, f.db.UpdateIncident(f.ctx, &f.i))
			p := f.request(false)
			f.tick()
			for m, update := range updates {
				token := f.s.token(f.latest().Deliveries[0].ID)
				if m < len(updates)-1 {
					token = "someone-elses-button"
				}
				bot.updates = append(bot.updates, fmt.Sprint(update, " ", token))
				f.clk.Advance(10 * time.Second)
				f.tick()
			}
			if q := f.latest(); q.ID != p.ID || q.Status != domain.PageAcked {
				t.Fatalf("lost the button press of page %d: %+v", n+1, q)
			}
		}
	})
}

// A press that doesn't count must say so, or the person goes back to sleep.
func TestTelegramAnswersStalePress(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.channel(f.u, "telegram", `{"botToken":"123:bot","chatId":"12"}`)
		f.policy(1, f.u)
		bot := &telegramBot{}
		f.route(bot.serve(t))
		f.request(false)
		f.tick()
		stale := f.s.token(f.latest().Deliveries[0].ID)
		f.clk.Advance(time.Minute)
		f.tick()
		f.clk.Advance(30 * time.Minute)
		f.tick()
		bot.updates = append(bot.updates, "41 "+stale)
		f.clk.Advance(10 * time.Second)
		f.tick()
		if q := f.latest(); q.Status != domain.PageActive || len(bot.answers) != 1 || !strings.HasPrefix(bot.answers[0], "press41 ") || strings.Contains(bot.answers[0], "Acknowledged") {
			t.Fatal(q.Status, bot.answers)
		}
	})
}

func TestTwilioVoiceStalePress(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.channel(f.u, "twilio_voice", `{"accountSid":"ACtest","authToken":"secret","from":"+12025550001","to":"+12025550002"}`)
		f.route(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"sid":"sid"}`) })
		f.request(false)
		f.tick()
		path := "/hooks/twilio_voice/" + f.s.token(f.latest().Deliveries[0].ID)
		must(t, f.s.CancelForIncident(f.ctx, f.i.ID, "No longer needed"))
		h := hmac.New(sha1.New, []byte("secret"))
		h.Write([]byte("https://firstline.example" + path + "Digits1"))
		req := httptest.NewRequest("POST", path, strings.NewReader("Digits=1"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Twilio-Signature", base64.StdEncoding.EncodeToString(h.Sum(nil)))
		w := httptest.NewRecorder()
		f.s.HookHandler().ServeHTTP(w, req)
		// Twilio reads anything but TwiML out as "an application error has occurred".
		if w.Code != 200 || !strings.Contains(w.Body.String(), "<Say>") || strings.Contains(w.Body.String(), "Acknowledged") {
			t.Fatal(w.Code, w.Body)
		}
	})
}

func TestRefusalPagesNextPersonImmediately(t *testing.T) {
	for _, status := range []int{400, 401, 410, 200} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			each(t, func(f *fixture) {
				next := f.user("Grace", domain.RoleResponder)
				f.policy(1, f.u, next)
				f.channel(f.u, "pushover", `{"token":"app","user":"key"}`)
				f.email(next)
				f.route(func(w http.ResponseWriter, r *http.Request) {
					w.WriteHeader(status)
					fmt.Fprint(w, `{"status":0,"errors":["invalid token secret"]}`)
				})
				f.request(false)
				f.tick()
				p := f.latest()
				d := p.Deliveries[0]
				if d.Status != domain.DeliveryFailed || d.Attempts != 1 || d.NextAttemptAt != nil || strings.Contains(d.Error, "secret") || p.Step != 1 || f.out.count() != 1 {
					f.t.Fatal(p)
				}
			})
		})
	}
}

func TestTemporaryProviderFailures(t *testing.T) {
	for _, tc := range []struct {
		code    int
		after   string
		seconds int
	}{
		{408, "", 5}, {425, "", 5}, {503, "", 5}, {429, "bad", 5}, {429, "30", 30}, {429, "300", 60}, {429, "Sun, 20 Dec 2026 12:00:42 GMT", 42},
	} {
		t.Run(fmt.Sprint(tc), func(t *testing.T) {
			each(t, func(f *fixture) {
				f.policy(1, f.u)
				f.channel(f.u, "ntfy", `{"topic":"pages"}`)
				var calls atomic.Int32
				f.route(func(w http.ResponseWriter, r *http.Request) {
					if calls.Add(1) == 1 {
						w.Header().Set("Retry-After", tc.after)
						w.WriteHeader(tc.code)
					}
				})
				f.request(false)
				f.tick()
				d := f.latest().Deliveries[0]
				if d.Status != domain.DeliveryPending || !d.NextAttemptAt.Equal(f.clk.Now().Add(time.Duration(tc.seconds)*time.Second)) {
					f.t.Fatal(d)
				}
				f.clk.Set(*d.NextAttemptAt)
				f.tick()
				if f.latest().Deliveries[0].Status != domain.DeliverySent {
					f.t.Fatal("did not retry")
				}
			})
		})
	}
}

func TestRateLimitDoesNotHoldBackTheNextPerson(t *testing.T) {
	each(t, func(f *fixture) {
		next := f.user("Grace", domain.RoleResponder)
		f.policy(1, f.u, next)
		f.channel(f.u, "ntfy", `{"topic":"pages"}`)
		f.email(next)
		f.route(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "3600")
			w.WriteHeader(http.StatusTooManyRequests)
		})
		f.request(false)
		start := f.clk.Now()
		due := f.tick()
		for f.out.count() == 0 {
			f.clk.Set(due)
			due = f.tick()
		}
		// The step's wait, then the retries that were still to come.
		if late := f.clk.Now().Sub(start); late > 90*time.Second {
			f.t.Fatalf("the next person was paged after %s, with a wait of a minute", late)
		}
	})
}

func TestLiveChannelProtectedUntilAcknowledged(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		c := f.channel(f.u, "pushover", `{"token":"original","user":"key"}`)
		var cancelled atomic.Bool
		f.route(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "cancel.json") && r.FormValue("token") == "original" {
				cancelled.Store(true)
			}
			fmt.Fprint(w, `{"status":1,"receipt":"ref"}`)
		})
		p := f.request(false)
		f.tick()
		check := func(err error) {
			t.Helper()
			if !errors.Is(err, domain.ErrConflict) || !strings.Contains(strings.ToLower(err.Error()), "acknowledge") {
				t.Fatalf("missing acknowledgement instruction: %v", err)
			}
		}
		channels := f.s.Channels()
		check(channels.Delete(f.ctx, domain.System, c.ID))
		check(f.db.DeleteUser(f.ctx, f.u.ID))
		replace := func() error {
			_, err := channels.Update(f.ctx, domain.System, c, []byte(`{"token":"replacement","user":"key"}`))
			return err
		}
		check(replace())
		c.Name = "New phone"
		_, err := channels.Update(f.ctx, domain.System, c, nil)
		must(t, err)
		f.ack(*p, f.u)
		must(t, replace())
		must(t, channels.Delete(f.ctx, domain.System, c.ID))
		if err := f.db.DeleteUser(f.ctx, f.u.ID); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("deleted the pending receipt: %v", err)
		}
		f.tick()
		if !cancelled.Load() || f.latest().Deliveries[0].CancelTokenEnc != "" {
			t.Fatal("did not cancel with the original token and discard it")
		}
		must(t, f.db.DeleteUser(f.ctx, f.u.ID))
	})
}

func (f *fixture) twilioCallback(host, path string, values url.Values) *httptest.ResponseRecorder {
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
	return w
}

func TestMergeReplacesSentSMS(t *testing.T) {
	for _, mode := range []string{"request", "major", "critical"} {
		t.Run(mode, func(t *testing.T) {
			each(t, func(f *fixture) {
				t := f.t
				var sent []string
				f.s.d.ResponderReady = nil // so major pages too
				f.channel(f.u, "twilio_sms", `{"accountSid":"ACtest","authToken":"secret","from":"+12025550001","to":"+12025550002"}`)
				f.route(func(w http.ResponseWriter, r *http.Request) {
					r.ParseForm()
					sent = append(sent, r.PostForm.Get("Body"))
					fmt.Fprint(w, `{"sid":"sid"}`)
				})
				k := f.keeper()
				old, err := f.s.Page(f.ctx, domain.System, core.PageRequest{IncidentID: k.ID, Kind: domain.ReasonRequested, Text: "Please look"})
				must(t, err)
				f.tick()
				list, err := f.db.PageDeliveries(f.ctx, old.ID)
				must(t, err)
				f.clk.Advance(5 * time.Second)
				want := "Check the host."
				if mode == "request" {
					f.request(false)
				} else {
					want = "The incident is " + mode + "."
					f.i.Severity = domain.Severity(mode)
					must(t, f.db.UpdateIncident(f.ctx, &f.i))
					f.tick()
				}
				before := len(sent)
				f.mergeInto(k)
				f.tick()
				path := "/hooks/twilio_sms/" + f.s.token(list[0].ID)
				ack := url.Values{"From": {"+12025550002"}, "To": {"+12025550001"}, "Body": {"ACK"}}
				if w := f.twilioCallback("https://firstline.example", path, ack); w.Code != 200 || w.Body.String() != "<Response/>" {
					t.Fatal(w.Code, w.Body)
				}
				p, err := f.db.LatestPage(f.ctx, k.ID)
				must(t, err)
				if !p.Status.Live() || p.ID == old.ID || len(sent) != before+1 || !strings.Contains(sent[before], "Please look") || !strings.Contains(sent[before], want) {
					t.Fatal(p, sent)
				}
				f.ack(p, f.u)
				f.tick()
				if len(sent) != before+1 {
					t.Fatal(sent)
				}
			})
		})
	}
}
