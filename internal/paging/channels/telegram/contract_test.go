package telegram_test

import (
	"encoding/json"
	"html"
	"io"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/chat/chattest"
	"github.com/zackpollard/firstline/internal/paging/channels/channelstest"
	"github.com/zackpollard/firstline/internal/paging/channels/telegram"
)

// phone is Telegram for the contract: the Bot API, and two people with the app.
type phone struct {
	mu       sync.Mutex
	next     int64
	posts    []channelstest.Post
	data     map[string]string // the value of each button that can be pressed, by its post and label
	threads  map[int64]bool
	presses  map[string]string // who pressed, by the ID of the press
	told     map[string][]string
	updates  []object
	news     chan struct{}
	status   int
	requests int
}

func newPhone() channelstest.App {
	return &phone{next: 100, data: map[string]string{}, threads: map[int64]bool{}, presses: map[string]string{}, told: map[string][]string{}, news: make(chan struct{}, 100)}
}

func (p *phone) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	method := path.Base(r.URL.Path)
	refuse := func(code int, why string) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(object{"ok": false, "error_code": code, "description": why, "parameters": object{"retry_after": 45}})
	}
	answer := func(result any) { _ = json.NewEncoder(w).Encode(object{"ok": true, "result": result}) }
	raw, _ := io.ReadAll(r.Body)
	var in struct {
		Offset  int64  `json:"offset"`
		Chat    any    `json:"chat_id"`
		ID      int64  `json:"message_id"`
		Thread  int64  `json:"message_thread_id"`
		Quiet   bool   `json:"disable_notification"`
		Press   string `json:"callback_query_id"`
		Text    string
		Rich    object `json:"rich_message"`
		Markup  object `json:"reply_markup"`
		Replies struct {
			ID int64 `json:"message_id"`
		} `json:"reply_parameters"`
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
		if err := json.Unmarshal(raw, &in); err != nil {
			refuse(400, "Bad Request: can't parse JSON")
			return
		}
	} else {
		in.Quiet = true
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.requests++
	if p.status != 0 {
		refuse(p.status, http.StatusText(p.status)+" for bot"+r.URL.Path)
		return
	}
	chat, _ := in.Chat.(string)
	at := slices.IndexFunc(p.posts, func(m channelstest.Post) bool { return m.ID == text(in.ID) })
	switch method {
	case "getUpdates":
		for waited := time.After(50 * time.Second); ; {
			p.updates = slices.DeleteFunc(p.updates, func(u object) bool { return u["update_id"].(int64) < in.Offset })
			if len(p.updates) > 0 {
				answer(p.updates)
				return
			}
			p.mu.Unlock()
			over := false
			select {
			case <-p.news:
			case <-waited:
				over = true
			case <-r.Context().Done():
				over = true
			}
			p.mu.Lock()
			if over {
				answer([]object{})
				return
			}
		}
	case "getMe":
		answer(object{"id": 1, "username": "firstline_example_bot"})
	case "getForumTopicIconStickers":
		answer([]object{})
	case "answerCallbackQuery":
		who := p.presses[in.Press]
		p.told[who] = append(p.told[who], in.Text)
		answer(true)
	case "createForumTopic":
		p.next++
		p.threads[p.next] = true
		answer(object{"message_thread_id": p.next})
	case "sendMessage", "sendRichMessage", "editMessageText", "sendDocument":
		m := channelstest.Post{Room: chat, Reply: text(in.Replies.ID), Loud: !in.Quiet && method != "editMessageText"}
		switch {
		case method == "editMessageText" && at < 0:
			refuse(400, "Bad Request: message to edit not found")
			return
		case in.Thread != 0 && !p.threads[in.Thread]:
			refuse(400, "Bad Request: message thread not found")
			return
		}
		if in.Rich != nil {
			m.Text, m.Code = reads(in.Rich["blocks"])
			if in.Rich["skip_entity_detection"] != true {
				m.Mentions = []string{"whoever is named"}
			}
		} else {
			m.Text = html.UnescapeString(strings.NewReplacer("<pre>", "", "</pre>", "").Replace(in.Text))
		}
		if at >= 0 {
			old := p.posts[at]
			m.ID, m.Thread, m.Reply, m.Loud = old.ID, old.Thread, old.Reply, old.Loud // an edit is silent
		} else {
			p.next++
			m.ID, m.Thread = text(p.next), text(in.Thread)
		}
		rows, _ := in.Markup["inline_keyboard"].([]any)
		for _, row := range rows {
			for _, b := range row.([]any) {
				b := b.(object)
				label, link := b["text"].(string), ""
				if v, ok := b["url"].(string); ok {
					link = v
				}
				value, pressable := b["callback_data"].(string)
				m.Buttons = append(m.Buttons, channelstest.Button{Label: label, URL: link, Dead: b["disabled"] != nil})
				if key := m.ID + "\x00" + label; pressable {
					p.data[key] = value
				} else {
					delete(p.data, key)
				}
			}
		}
		if at >= 0 {
			p.posts[at] = m
		} else {
			p.posts = append(p.posts, m)
		}
		answer(object{"message_id": number(m.ID)})
	default:
		answer(true)
	}
}

func text(id int64) string {
	if id == 0 {
		return ""
	}
	return strconv.FormatInt(id, 10)
}

// reads is what rich blocks say, and what's in those with code.
func reads(v any) (text string, code []string) {
	var b strings.Builder
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			b.WriteString(v)
		case []any:
			for _, part := range v {
				walk(part)
			}
		case object:
			if v["type"] == "pre" {
				code = append(code, v["text"].(string))
				return
			}
			for _, key := range []string{"summary", "text", "cells", "items", "blocks", "credit"} {
				walk(v[key])
			}
			if v["type"] != "bold" && v["type"] != "code" && v["type"] != "date_time" {
				b.WriteString("\n")
			}
		}
	}
	walk(v)
	return b.String(), code
}

func (p *phone) People() (string, string) { return sam, alex }

func (p *phone) Posts() []channelstest.Post {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.posts)
}

func (p *phone) Told(account string) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.told[account])
}

func (p *phone) update(kind string, v object) {
	p.next++
	p.updates = append(p.updates, object{"update_id": p.next, kind: v})
	p.news <- struct{}{}
}

func (p *phone) Press(account, message, label, _ string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	value, ok := p.data[message+"\x00"+label]
	at := slices.IndexFunc(p.posts, func(m channelstest.Post) bool { return m.ID == message })
	if !ok || at < 0 {
		return false
	}
	id := text(p.next)
	p.presses[id] = account
	on := object{"message_id": number(message), "chat": object{"id": number(p.posts[at].Room)}}
	if thread := p.posts[at].Thread; thread != "" {
		on["message_thread_id"] = number(thread)
	}
	p.update("callback_query", object{"id": id, "from": object{"id": number(account)}, "data": value, "message": on})
	return true
}

func (p *phone) Say(s channelstest.Said) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.next++
	m := object{"message_id": p.next, "from": object{"id": number(s.Account)}, "chat": object{"id": number(s.Room)}, "text": s.Text}
	if s.Thread != "" {
		m["message_thread_id"] = number(s.Thread)
	}
	if s.Reply != "" {
		m["reply_to_message"] = object{"message_id": number(s.Reply)}
	}
	if s.ToBot {
		m["reply_to_message"] = object{"message_id": 1, "from": object{"id": 1, "is_bot": true}}
	}
	if s.Forwarded {
		m["forward_origin"] = object{"type": "hidden_user"}
	}
	p.update("message", m)
}

// Telegram keeps what it couldn't deliver, so there's no line to lose and nothing comes twice.
func (*phone) Again()           {}
func (*phone) Unconfirmed() int { return 0 }
func (*phone) Lines() int       { return 0 }
func (*phone) Drop()            {}
func (*phone) Renew()           {}

func (p *phone) Fail(status int) { p.mu.Lock(); defer p.mu.Unlock(); p.status = status }
func (p *phone) Requests() int   { p.mu.Lock(); defer p.mu.Unlock(); return p.requests }

func (p *phone) Remove(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.posts = slices.DeleteFunc(p.posts, func(m channelstest.Post) bool { return m.ID == id })
}

func (p *phone) RemoveThread(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.threads, number(id))
	p.posts = slices.DeleteFunc(p.posts, func(m channelstest.Post) bool { return m.Thread == id })
	return true
}

func TestContract(t *testing.T) {
	for _, problem := range channelstest.ChatProblems(t, telegram.Definition(), `{"botToken":"1:private-value","chatId":"-42","approve":"true"}`, newPhone) {
		t.Error(problem)
	}
}

func TestIncident(t *testing.T) {
	chattest.Night(t, telegram.Definition(), map[string]string{"botToken": "1:private-value", "chatId": "-42", "approve": "true"}, newPhone)
}

func TestSuggestedRule(t *testing.T) {
	chattest.Rule(t, telegram.Definition(), map[string]string{"botToken": "1:private-value", "chatId": "-42", "approve": "true"}, newPhone)
}
