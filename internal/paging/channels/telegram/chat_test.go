package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

type redirect struct{ server *httptest.Server }

func (f redirect) Do(req *http.Request) (*http.Response, error) {
	req.URL.Scheme = "http"
	req.URL.Host = f.server.Listener.Addr().String()
	return f.server.Client().Do(req)
}

var tags = regexp.MustCompile(`</?(code|pre|blockquote( expandable)?)>|<tg-time unix="[0-9]+">|</tg-time>`)

func validate(t *testing.T, raw []byte) {
	t.Helper()
	var body struct {
		Text   string
		Parse  string `json:"parse_mode"`
		Markup struct {
			Rows [][]object `json:"inline_keyboard"`
		} `json:"reply_markup"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Error(err)
		return
	}
	var wire object
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	if rich, ok := wire["rich_message"].(object); ok {
		validateRich(t, rich, wire["draft_id"] != nil)
		if wire["text"] != nil || wire["parse_mode"] != nil {
			t.Error("mixed formats")
		}
	}
	if to, ok := wire["reply_parameters"].(object); ok && to["allow_sending_without_reply"] != true {
		t.Error("it wouldn't arrive once the message it replies to is deleted")
	}
	if loud := wire["disable_notification"] == false; loud && !slices.ContainsFunc([]string{`"Acknowledge"`, `"Deny"`, `"Other answer"`, "Firstline test"}, func(s string) bool { return strings.Contains(string(raw), s) }) {
		t.Error("only a page and what stands in for one make a sound", string(raw))
	}
	text := body.Text
	if body.Parse == "HTML" {
		text = tags.ReplaceAllString(text, "")
		if strings.ContainsAny(text, "<>") {
			t.Error("unescaped markup")
		}
		text = html.UnescapeString(text)
	}
	if utf8.RuneCountInString(text) > 4096 {
		t.Error("message exceeds limit")
	}
	for _, row := range body.Markup.Rows {
		if len(row) < 1 || len(row) > 8 {
			t.Error("row size")
		}
		for _, b := range row {
			delete(b, "style")
			data, callback := b["callback_data"].(string)
			if link, ok := b["url"].(string); ok {
				if u, err := url.Parse(link); err != nil || !strings.ContainsAny(u.Hostname(), ".:") {
					t.Error("Telegram refuses a button with this address: " + link)
				}
			}
			if c, ok := b["copy_text"].(object); ok {
				n := utf8.RuneCountInString(c["text"].(string))
				if n < 1 || n > 256 {
					t.Error("copy size")
				}
			}
			if len(b) != 2 || b["text"] == "" || callback && (len(data) == 0 || len(data) > 64) || !callback && b["url"] == nil && b["copy_text"] == nil && b["disabled"] == nil {
				t.Error("invalid button", b)
			}
		}
	}
}

// validateChat holds a request to the types in the reference: these methods take a chat's
// ID as an integer, while the others take a string too.
func validateChat(t *testing.T, method string, raw []byte) {
	t.Helper()
	switch method {
	case "sendRichMessageDraft", "sendMessageDraft", "setChatMenuButton":
		var body struct {
			Chat any `json:"chat_id"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Error(err)
		}
		if _, ok := body.Chat.(float64); !ok {
			t.Errorf("%s needs an integer for the chat, not %#v", method, body.Chat)
		}
	}
}

// TestMessages sends one of each kind. TestNight has what the real ones say.
func TestMessages(t *testing.T) {
	ctx := t.Context()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Error(err)
			}
			if r.FormValue("disable_notification") != "true" {
				t.Error("loud file")
			}
			if to := r.FormValue("reply_parameters"); to != `{"message_id":87,"allow_sending_without_reply":true}` {
				t.Error(to)
			}
		} else {
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
			}
			validate(t, raw)
			validateChat(t, filepath.Base(r.URL.Path), raw)
		}
		if filepath.Base(r.URL.Path) == "getUpdates" {
			fmt.Fprint(w, `{"ok":true,"result":[{"update_id":1,"message":{"message_id":17,"from":{"id":12345},"chat":{"id":12345},"text":"/start test"}},{"update_id":2,"callback_query":{"id":"press","from":{"id":999},"data":"test","message":{"message_id":87,"chat":{"id":-12},"from":{"id":12345,"is_bot":true}}}},{"update_id":3,"message":{"message_id":18,"from":{"id":12345},"chat":{"id":12345},"message_thread_id":45,"reply_to_message":{"message_id":87},"photo":[{}]}}]}`)
			return
		}
		if filepath.Base(r.URL.Path) == "getForumTopicIconStickers" {
			fmt.Fprint(w, `{"ok":true,"result":[]}`)
			return
		}
		fmt.Fprint(w, `{"ok":true,"result":{"message_id":87,"message_thread_id":45}}`)
	}))
	defer server.Close()
	bot := Channel{Client: redirect{server}, ChatID: "12345", Token: "fake"}
	updates, err := bot.Read(ctx, 1)
	if err != nil || len(updates) != 3 || updates[0].Text != "/start test" || updates[1].Account != "999" || updates[1].Recipient != "-12" || updates[1].MessageID != "87" || !updates[2].Attachment || updates[2].Reply != "87" || updates[2].Thread != "45" {
		t.Fatal(updates, err)
	}
	if err := bot.Answer(ctx, updates[1].Update, "You aren’t linked to this chat."); err != nil {
		t.Fatal(err)
	}
	if _, err := bot.Send(ctx, channels.Message{Title: "Photos is down", Body: "Uploads are failing.", Since: time.Unix(1797912000, 0), State: channels.State{Severity: "critical"}, URL: "https://example.invalid/app/incidents/143", Button: "sample"}); err != nil {
		t.Fatal(err)
	}
	at := time.Unix(1797912000, 0)
	list := channels.Block{Kind: "list", Children: []channels.Block{{Spans: []channels.Span{{At: at, Text: " Uploads started failing"}, {Text: "photos", Code: true}}}}}
	buttons := []channels.Button{{Label: "Yes", Value: "yes", Style: "success"}, {Label: "Open", URL: "https://example.invalid"}, {Label: "Copy", Copy: "status photos", Row: 1}, {Label: "Approved by Sam", Done: true, Row: 1}}
	for label, p := range map[string]channels.ChatPost{
		"page":     {Kind: "ack", Message: "86", Title: "Photos is down", Since: at, Text: "Uploads are failing.\nPlease look.", Buttons: []channels.Button{{Label: "Open", URL: "https://t.me/sample_bot/45"}}},
		"card":     {Kind: "card", Title: "Photos is down", State: channels.State{Severity: "critical", Description: "Critical"}, Since: at, Facts: []channels.Fact{{Label: "Affected", Value: "Photos", At: at}}, Body: []channels.Block{{Kind: "heading", Text: "Next"}, {Kind: "fold", Summary: "Recent steps", Children: []channels.Block{list}}}, Buttons: buttons},
		"merged":   {Kind: "card", Message: "87", Text: "Merged into #143", Link: "https://example.invalid/app/incidents/143"},
		"edit":     {Kind: "card", Message: "87", State: channels.State{Status: "resolved"}, Title: "Photos is down", Buttons: buttons},
		"topic":    {Kind: "topic", Title: "Photos is down"},
		"pin":      {Kind: "pin", Message: "87"},
		"unpin":    {Kind: "unpin", Message: "87"},
		"reaction": {Kind: "reaction", Message: "87"},
		"draft":    {Kind: "draft", Message: "143", Thread: "45", Thinking: "Reading the log"},
		"prompt":   {Kind: "prompt", Text: "Which service should I check next?", Reply: "87"},
		"approval": {Kind: "approval", Title: "Restart photos?", Code: "docker_restart", Body: []channels.Block{{Kind: "quote", Credit: "Sam", Text: "It hangs."}, {Kind: "diff", Language: "diff", Summary: "config", Text: "-a\n+b"}}, Buttons: buttons},
		"file":     {Kind: "detail", File: "output", Reply: "87"},
		"hostile":  {Kind: "card", Title: "</code><a href='x'>@admin</a>", Text: strings.Repeat("🦊<&>", 4000)},
	} {
		if _, err := bot.Write(ctx, p); err != nil {
			t.Fatal(label, err)
		}
	}
	if err := bot.UpdateTopic(ctx, "45", "Photos is down", "resolved"); err != nil {
		t.Fatal(err)
	}
	if err := bot.Configure(ctx, "https://example.invalid/app", true); err != nil {
		t.Fatal(err)
	}
}

func TestFolds(t *testing.T) {
	at, inside := time.Unix(1797912000, 0), []channels.Block{{Text: "x"}}
	for want, b := range map[string]channels.Block{
		`{"blocks":[{"text":["x"],"type":"paragraph"}],"summary":"Output","type":"details"}`:                                                                                                     {Summary: "Output"},
		`{"blocks":[{"text":["x"],"type":"paragraph"}],"is_open":true,"summary":{"date_time_format":"dt","text":"22 Dec 04:00 UTC","type":"date_time","unix_time":1797912000},"type":"details"}`: {At: at, Open: true},
		`{"blocks":[{"text":["x"],"type":"paragraph"}],"summary":["Since ",{"date_time_format":"dt","text":"22 Dec 04:00 UTC","type":"date_time","unix_time":1797912000}],"type":"details"}`:     {Summary: "Since", At: at},
	} {
		b.Kind, b.Children = "fold", inside
		if raw, err := json.Marshal(richBlock(b)); err != nil || string(raw) != want {
			t.Errorf("got %s, want %s", raw, want)
		}
	}
}

func TestFailure(t *testing.T) {
	for _, status := range []int{0, 400, 401, 403, 409, 429} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if status == 0 {
				_, _ = io.Copy(io.Discard, r.Body)
				<-r.Context().Done()
				return
			}
			w.WriteHeader(status)
			fmt.Fprintf(w, `{"ok":false,"error_code":%d,"parameters":{"retry_after":33}}`, status)
		}))
		bot := Channel{Client: redirect{server}, ChatID: "12345", Token: "fake"}
		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		_, err := bot.Read(ctx, 0)
		cancel()
		server.Close()
		if err == nil || status != 0 && !errors.Is(err, channels.StatusError(status)) {
			t.Fatal(status, err)
		}
		if status == 429 && channels.RetryAfter(err, time.Now()) != 33*time.Second {
			t.Fatal(err)
		}
	}
}

// Check the decoded wire independently of the encoder's budget.
func validateRich(t *testing.T, r object, draft bool) {
	t.Helper()
	if len(r) != 2 || r["skip_entity_detection"] != true || r["blocks"] == nil {
		t.Fatal("unsafe rich message")
	}
	n, size := 0, 0
	var check func(any, int)
	check = func(v any, depth int) {
		switch x := v.(type) {
		case string:
			size += utf8.RuneCountInString(x)
		case []any:
			for _, child := range x {
				check(child, depth)
			}
		case object:
			switch x["type"] {
			case "bold", "code", "date_time", "url":
				depth++
			case "thinking", "heading", "list", "details", "pre", "paragraph", "table", "blockquote":
				n++
				depth++
				if x["type"] == "thinking" && !draft {
					t.Error("thinking outside draft")
				}
			case nil:
				if x["blocks"] != nil {
					n++
					depth++
				}
			default:
				t.Errorf("unexpected entity %v", x["type"])
			}
			if depth > 16 {
				t.Error("too deeply nested")
			}
			if rows, ok := x["cells"].([]any); ok {
				n += len(rows)
				for _, row := range rows {
					if len(row.([]any)) > 20 {
						t.Error("too many columns")
					}
				}
			}
			for _, k := range []string{"blocks", "items", "cells", "summary", "credit", "text"} {
				check(x[k], depth)
			}
		}
	}
	check(r["blocks"], 0)
	if n == 0 || n > 500 || size > 32768 {
		t.Errorf("got %d blocks, %d characters", n, size)
	}
}
func TestRichBoundaries(t *testing.T) {
	hostile := "</pre> [x](https://example.invalid) @person /start <tg-button> **bold**"
	p := channels.ChatPost{Kind: "approval", Title: hostile, Code: hostile, Text: hostile, State: channels.State{Description: hostile}, Facts: []channels.Fact{{Label: hostile, Value: hostile}}, Body: []channels.Block{{Kind: "quote", Credit: hostile, Text: hostile}, {Kind: "fold", Summary: hostile, Children: []channels.Block{{Kind: "code", Text: hostile}}}}}
	run := func() {
		method, data := (Channel{}).payload(p, false)
		if method != "sendRichMessage" {
			t.Fatal(method)
		}
		raw, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		validate(t, raw)
		if data["reply_markup"] != nil {
			t.Fatal("unexpected action")
		}
	}
	run()
	p.Code = strings.Repeat("x", 32769)
	p.Buttons = []channels.Button{{Label: "Approve", Value: "allow"}}
	run()
	p.Code = ""
	p.Body = make([]channels.Block, 501)
	for i := range p.Body {
		p.Body[i].Text = "x"
	}
	run()
	b := channels.Block{Text: "x"}
	for range 17 {
		b = channels.Block{Kind: "fold", Summary: "details", Children: []channels.Block{b}}
	}
	p.Body = []channels.Block{b}
	run()
}
func TestFormatRefusal(t *testing.T) {
	var rich, plain int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		validate(t, raw)
		if filepath.Base(r.URL.Path) == "sendRichMessage" {
			rich++
			w.WriteHeader(400)
			fmt.Fprint(w, `{"error_code":400,"description":"RICH_MESSAGES_NOT_ALLOWED"}`)
			return
		}
		plain++
		fmt.Fprint(w, `{"ok":true,"result":{"message_id":2}}`)
	}))
	defer server.Close()
	bot := Channel{Client: redirect{server}, Token: strings.TrimPrefix(server.URL, "http://"), ChatID: "42"}
	for _, chat := range []string{"42", "42", "43"} {
		bot.ChatID = chat
		if _, err := bot.Write(t.Context(), channels.ChatPost{Kind: "text", Text: "<unsafe>"}); err != nil {
			t.Fatal(err)
		}
	}
	if rich != 2 || plain != 3 {
		t.Fatal(rich, plain)
	}
}

// A refusal to a file, which isn't sent as JSON, counts like any other.
func TestRateLimitHoldsTheChat(t *testing.T) {
	limited, asked := true, map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked[filepath.Base(r.URL.Path)]++
		if limited {
			w.WriteHeader(429)
			fmt.Fprint(w, `{"ok":false,"error_code":429,"parameters":{"retry_after":33}}`)
			return
		}
		fmt.Fprint(w, `{"ok":true,"result":{"message_id":87}}`)
	}))
	defer server.Close()
	now := time.Now()
	bot := Channel{Client: redirect{server}, ChatID: "12345", Token: "limited", pacer: &channels.Pacer{}, now: func() time.Time { return now }}
	write := func(p channels.ChatPost) error {
		_, err := bot.Write(t.Context(), p)
		return err
	}
	if err := write(channels.ChatPost{Kind: "detail", File: "output"}); channels.RetryAfter(err, now) != 33*time.Second {
		t.Fatal("the file's refusal lost its time", err)
	}
	for _, p := range []channels.ChatPost{{Kind: "card", Text: "Update"}, {Kind: "pin", Message: "1"}, {Kind: "reaction", Message: "1"}} {
		if err := write(p); !errors.Is(err, channels.StatusError(429)) {
			t.Fatal(p.Kind, err)
		}
	}
	if err := bot.Answer(t.Context(), channels.Update{CallbackID: "press"}, "Acknowledged"); err == nil {
		t.Fatal("the press wasn't answered")
	}
	if len(asked) != 2 || asked["sendDocument"] != 1 || asked["answerCallbackQuery"] != 1 {
		t.Fatal("asked again before the wait was over", asked)
	}
	limited, now = false, now.Add(34*time.Second)
	if err := write(channels.ChatPost{Kind: "card", Text: "Update"}); err != nil {
		t.Fatal(err)
	}
}

// Telegram counts topics by themselves. A chat that had enough of them can still be asked something.
func TestALimitOnTopicsDoesNotHoldUpAMessage(t *testing.T) {
	limited, topics := true, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "ForumTopic") {
			topics++
			if limited {
				w.WriteHeader(429)
				fmt.Fprint(w, `{"ok":false,"error_code":429,"parameters":{"retry_after":600}}`)
				return
			}
		}
		if strings.HasSuffix(r.URL.Path, "Stickers") {
			fmt.Fprint(w, `{"ok":true,"result":[]}`)
			return
		}
		fmt.Fprint(w, `{"ok":true,"result":{"message_id":87,"message_thread_id":45}}`)
	}))
	defer server.Close()
	now := time.Now()
	for name, ask := range map[string]func(Channel) error{
		"a new one": func(bot Channel) error {
			return write(t.Context(), bot, channels.ChatPost{Kind: "topic", Title: "Photos is down"})
		},
		"a new name": func(bot Channel) error { return bot.UpdateTopic(t.Context(), "45", "Photos is down", "resolved") },
	} {
		limited, topics = true, 0
		bot := Channel{Client: redirect{server}, ChatID: "12345", Token: "limited", pacer: &channels.Pacer{}, now: func() time.Time { return now }}
		for range 2 {
			if err := ask(bot); channels.RetryAfter(err, now) != 10*time.Minute {
				t.Error(name, err)
			}
		}
		if topics != 1 {
			t.Error(name, "was asked for again before the wait was over")
		}
		if err := write(t.Context(), bot, channels.ChatPost{Kind: "approval", Text: "Restart photos?"}); err != nil {
			t.Error("a question waits for", name, err)
		}
		limited, now = false, now.Add(11*time.Minute)
		if err := ask(bot); err != nil {
			t.Error(name, err)
		}
	}
}

// Nothing that a chat needs may hold up a page: a topic, a pin or the bot's own name can each reach
// a limit of its own.
func TestALimitOnTheChatDoesNotHoldUpAPage(t *testing.T) {
	for limited, use := range map[string]func(context.Context, Channel) error{
		"sendRichMessage": func(ctx context.Context, bot Channel) error {
			return write(ctx, bot, channels.ChatPost{Kind: "card", Text: "Update"})
		},
		"editMessageText": func(ctx context.Context, bot Channel) error {
			return write(ctx, bot, channels.ChatPost{Kind: "card", Message: "1", Text: "Update"})
		},
		"createForumTopic": func(ctx context.Context, bot Channel) error {
			return write(ctx, bot, channels.ChatPost{Kind: "topic", Title: "Photos is down"})
		},
		"pinChatMessage": func(ctx context.Context, bot Channel) error {
			return write(ctx, bot, channels.ChatPost{Kind: "pin", Message: "1"})
		},
		"setMessageReaction": func(ctx context.Context, bot Channel) error {
			return write(ctx, bot, channels.ChatPost{Kind: "reaction", Message: "1"})
		},
		"editForumTopic": func(ctx context.Context, bot Channel) error {
			return bot.UpdateTopic(ctx, "45", "Photos is down", "resolved")
		},
		"getForumTopicIconStickers": func(ctx context.Context, bot Channel) error {
			return bot.UpdateTopic(ctx, "45", "Photos is down", "resolved")
		},
		"getMyName": func(ctx context.Context, bot Channel) error {
			return bot.Configure(ctx, "https://example.invalid/app", true)
		},
		"setMyCommands": func(ctx context.Context, bot Channel) error {
			return bot.Configure(ctx, "https://example.invalid/app", true)
		},
	} {
		t.Run(limited, func(t *testing.T) {
			on, asked := true, map[string]int{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				method := filepath.Base(r.URL.Path)
				asked[method]++
				if on && method == limited {
					w.WriteHeader(429)
					fmt.Fprint(w, `{"ok":false,"error_code":429,"parameters":{"retry_after":3600}}`)
					return
				}
				if method == "getForumTopicIconStickers" {
					fmt.Fprint(w, `{"ok":true,"result":[]}`)
					return
				}
				fmt.Fprint(w, `{"ok":true,"result":{"message_id":87,"message_thread_id":45}}`)
			}))
			defer server.Close()
			now := time.Now()
			bot := Channel{Client: redirect{server}, ChatID: "12345", Token: "limited", pacer: &channels.Pacer{}, now: func() time.Time { return now }}
			for range 2 {
				if err := use(t.Context(), bot); !errors.Is(err, channels.StatusError(429)) {
					t.Fatal(err)
				}
			}
			if asked[limited] != 1 {
				t.Fatal("it asked again before the wait was over", asked)
			}
			on = false
			now = now.Add(5 * time.Second) // its turn comes
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if _, err := bot.Send(ctx, channels.Message{Title: "Photos is down", Body: "Uploads are failing.", Button: "sample"}); err != nil {
				t.Fatal("the page didn't go out", err)
			}
		})
	}
}

func write(ctx context.Context, bot Channel, p channels.ChatPost) error {
	_, err := bot.Write(ctx, p)
	return err
}

// A page's own limit counts for it, and for everything that matters less.
func TestALimitOnAPage(t *testing.T) {
	asked := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked++
		w.WriteHeader(429)
		fmt.Fprint(w, `{"ok":false,"error_code":429,"parameters":{"retry_after":33}}`)
	}))
	defer server.Close()
	bot := Channel{Client: redirect{server}, ChatID: "12345", Token: "limited", pacer: &channels.Pacer{}, now: time.Now}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for _, kind := range []string{"page", "page", "notice", "card"} {
		if err := write(ctx, bot, channels.ChatPost{Kind: kind, Text: "Photos is down"}); !errors.Is(err, channels.StatusError(429)) {
			t.Fatal(kind, err)
		}
	}
	if asked != 1 {
		t.Fatal("each try can make the wait longer", asked)
	}
}

// Telegram refuses a message with a button whose address has no dot in its host, which is how
// people run this at home, and what it's called before anybody has set an address.
func TestAnAddressWithoutADot(t *testing.T) {
	for address, linked := range map[string]bool{"http://localhost:8080": false, "https://firstline": false, "http://192.0.2.7:8080": true, "http://[2001:db8::1]:8080": true, "https://firstline.example": true} {
		var body string
		methods := map[string]int{}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			validate(t, raw)
			body = string(raw)
			methods[filepath.Base(r.URL.Path)]++
			fmt.Fprint(w, `{"ok":true,"result":{"message_id":87}}`)
		}))
		bot := Channel{Client: redirect{server}, ChatID: "12345", Token: "fake"}
		for name, err := range map[string]error{
			"a page": func() error {
				_, err := bot.Send(t.Context(), channels.Message{Title: "Photos is down", Body: "Uploads are failing.", URL: address + "/app/incidents/143", Button: "sample"})
				return err
			}(),
			"a card": write(t.Context(), bot, channels.ChatPost{Kind: "card", Title: "Photos is down", Buttons: []channels.Button{{Label: "Acknowledge", Value: "take"}, {Label: "Open", URL: address + "/app/incidents/143"}}}),
		} {
			if err != nil || !strings.Contains(body, `"callback_data"`) || strings.Contains(body, `"url":"`+address) != linked || strings.Contains(body, `Open: `+address+`/app/incidents/143`) == linked {
				t.Error(name, address, err, body)
			}
		}
		if err := bot.Configure(t.Context(), address+"/app", true); err != nil || (methods["setChatMenuButton"] == 1) != (linked && strings.HasPrefix(address, "https:")) {
			t.Error(address, methods, err)
		}
		server.Close()
	}
}

// Whatever Telegram has against a page, somebody has to be told.
func TestARefusedPageIsSentAsPlainAsPossible(t *testing.T) {
	var last string
	sent := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		validate(t, raw)
		last = string(raw)
		sent++
		if strings.Contains(last, `"url"`) || filepath.Base(r.URL.Path) == "sendRichMessage" {
			w.WriteHeader(400)
			fmt.Fprint(w, `{"ok":false,"error_code":400,"description":"Bad Request: something new"}`)
			return
		}
		fmt.Fprint(w, `{"ok":true,"result":{"message_id":87}}`)
	}))
	defer server.Close()
	bot := Channel{Client: redirect{server}, ChatID: "12345", Token: "fake"}
	result, err := bot.Send(t.Context(), channels.Message{Title: "Photos is down", Body: "Uploads are failing.", URL: "https://firstline.example/app/incidents/143", Button: "sample"})
	if err != nil || result.Ref != "87" || sent != 2 || !strings.Contains(last, `"callback_data":"sample"`) || !strings.Contains(last, "Uploads are failing.") || !strings.Contains(last, "Open: https://firstline.example/app/incidents/143") {
		t.Fatal(result, err, sent, last)
	}
	if bot.FormatProblem() != "" {
		t.Fatal("one refused page says nothing about the others")
	}
}

// A shutdown that comes while Telegram takes a post doesn't leave a message nobody knows about.
func TestAPostIsSeenThrough(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		cancel()
		time.Sleep(50 * time.Millisecond)
		fmt.Fprint(w, `{"ok":true,"result":{"message_id":87,"message_thread_id":45}}`)
	}))
	defer server.Close()
	bot := Channel{Client: redirect{server}, ChatID: "12345", Token: "fake"}
	for _, kind := range []string{"approval", "topic"} {
		if id, err := bot.Write(ctx, channels.ChatPost{Kind: kind, Title: "Restart photos?"}); id == "" || err != nil {
			t.Fatal(kind, id, err)
		}
	}
}

// What the chat service needs to know about a message besides its text.
func TestWhoAMessageIsForAndFrom(t *testing.T) {
	named := true
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if filepath.Base(r.URL.Path) == "getMe" {
			if !named {
				w.WriteHeader(502)
				return
			}
			fmt.Fprint(w, `{"ok":true,"result":{"username":"Firstline_example_bot"}}`)
			return
		}
		const from = `"from":{"id":7},"chat":{"id":-12}`
		fmt.Fprint(w, `{"ok":true,"result":[
			{"update_id":1,"message":{"message_id":1,`+from+`,"text":"/status@firstline_example_bot now"}},
			{"update_id":2,"message":{"message_id":2,`+from+`,"text":"/status@another_bot"}},
			{"update_id":3,"message":{"message_id":3,`+from+`,"text":"/var/log@2 is full"}},
			{"update_id":4,"message":{"message_id":4,`+from+`,"text":"Delete it","forward_origin":{"type":"hidden_user","sender_user_name":"Somebody"}}},
			{"update_id":5,"message":{"message_id":5,`+from+`,"text":"Yes","reply_to_message":{"message_id":90,"from":{"id":123,"is_bot":true}}}},
			{"update_id":6,"message":{"message_id":6,`+from+`,"text":"Yes","reply_to_message":{"message_id":91,"from":{"id":124,"is_bot":true}}}},
			{"update_id":7,"message":{"message_id":7,`+from+`,"text":"Dinner?","message_thread_id":45,"reply_to_message":{"message_id":45,"from":{"id":123,"is_bot":true}}}}]}`)
	}))
	defer server.Close()
	bot := Channel{Client: redirect{server}, ChatID: "-12", Token: "123:fake"}
	list, err := bot.Read(t.Context(), 0)
	if err != nil || len(list) != 7 {
		t.Fatal(list, err)
	}
	for n, want := range []struct {
		text             string
		forwarded, toBot bool
	}{{"/status@firstline_example_bot now", false, false}, {"", false, false}, {"/var/log@2 is full", false, false}, {"Delete it", true, false}, {"Yes", false, true}, {"Yes", false, false}, {"Dinner?", false, false}} {
		if u := list[n]; u.ID != int64(n+1) || u.Text != want.text || u.Forwarded != want.forwarded || u.ToBot != want.toBot {
			t.Errorf("got %+v, want %+v", u, want)
		}
	}
	named = false
	if list, err = bot.Read(t.Context(), 0); err != nil || list[0].Text == "" {
		t.Fatal("a command was lost because the bot couldn't ask its own name", err)
	}
}

func TestReadStopsWithLeadership(t *testing.T) {
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Timeout int }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Timeout != 50 {
			t.Error(body, err)
		}
		close(started)
		<-r.Context().Done()
	}))
	defer server.Close()
	bot := Channel{Client: redirect{server}, Token: "fake"}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := bot.Read(ctx, 0); done <- err }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancelled poll succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("poll still active")
	}
}

func TestGuidance(t *testing.T) {
	for reason, want := range map[string]string{"message thread not found": "topic was deleted", "not enough rights": "permission", "bot was blocked": "Unblock", "can't parse entities": "format"} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(400)
			fmt.Fprintf(w, `{"error_code":400,"description":%q}`, reason)
		}))
		bot := Channel{Client: redirect{server}, Token: "fake"}
		_, err := bot.Write(t.Context(), channels.ChatPost{Kind: "notice", Text: "Example"})
		server.Close()
		if !errors.Is(err, channels.StatusError(400)) || !strings.Contains(err.Error(), want) {
			t.Fatal(reason, err)
		}
		if errors.Is(err, channels.ErrNoThread) != strings.Contains(reason, "thread") {
			t.Fatal("a deleted topic must be told apart", reason, err)
		}
	}
}

// Another replica may have made the same edit just before it lost the lead.
func TestAnEditThatChangesNothing(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		fmt.Fprint(w, `{"ok":false,"error_code":400,"description":"Bad Request: message is not modified: specified new message content and reply markup are exactly the same as a current content and reply markup of the message"}`)
	}))
	defer server.Close()
	bot := Channel{Client: redirect{server}, Token: "fake", ChatID: "12345"}
	if n, err := bot.Write(t.Context(), channels.ChatPost{Kind: "card", Message: "87", Title: "Photos is down"}); n != "87" || err != nil {
		t.Fatal(n, err)
	}
}

// Whoever tests a channel wants to hear what a page sounds like.
func TestATestMakesASound(t *testing.T) {
	quiet := true
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		validate(t, raw)
		var body struct {
			Quiet bool `json:"disable_notification"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Error(err)
		}
		quiet = body.Quiet
		fmt.Fprint(w, `{"ok":true,"result":{"message_id":2}}`)
	}))
	defer server.Close()
	bot := Channel{Client: redirect{server}, Token: "fake", ChatID: "12345"}
	if _, err := bot.Send(t.Context(), channels.Message{Title: "Firstline test", Body: "This channel can receive pages.", Final: true}); err != nil || quiet {
		t.Fatal("nobody hears it", err)
	}
}

func TestKeyboardLimits(t *testing.T) {
	p := channels.ChatPost{Kind: "text", Text: "Example"}
	for range 9 {
		p.Buttons = append(p.Buttons, channels.Button{Label: "Choice", Value: strings.Repeat("a", 64)})
	}
	p.Buttons = append(p.Buttons, channels.Button{Label: "Too long", Value: strings.Repeat("é", 33)}, channels.Button{Label: "Copy", Copy: strings.Repeat("x", 256)}, channels.Button{Label: "Too long", Copy: strings.Repeat("x", 257)})
	_, data := (Channel{}).payload(p, false)
	rows := data["reply_markup"].(object)["inline_keyboard"].([][]object)
	if len(rows) != 2 || len(rows[0]) != 8 || len(rows[1]) != 2 || rows[1][1]["copy_text"] == nil {
		t.Fatal(rows)
	}
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	validate(t, raw)
}

func TestSwitches(t *testing.T) {
	for config, want := range map[string]channels.Preferences{
		`{}`:                       {Topics: true},
		`{"topics":"false"}`:       {},
		`{"everyIncident":"true"}`: {Topics: true, EveryIncident: true},
		`{"approve":"true"}`:       {Topics: true, Approvals: true},
	} {
		var cfg map[string]string
		if err := json.Unmarshal([]byte(config), &cfg); err != nil {
			t.Fatal(err)
		}
		if got := Definition().Build(channels.Setup{Runtime: integration.NewRuntime(http.DefaultClient, nil, nil)}, cfg).(channels.Chat).Preferences(); got != want {
			t.Fatal(config, got)
		}
	}
}
