// The parts of the kit that the example doesn't need, for the test of its modules in internal/plugin/kits.
// kit/rust/tests/probe does the same, word for word.
package main

import (
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"sync"
	"time"

	fl "github.com/zackpollard/firstline/kit/go"
)

// store signs in once and keeps the token.
type store struct{}

type session struct {
	Token string `json:"token"`
}

func (store) token(c *fl.Call) (string, error) {
	var s session
	if c.Recall(&s) {
		return s.Token, nil
	}
	err := fl.Fetch(c.Text("server")+"/login", fl.Request{JSON: map[string]string{"user": "a<b"}}).Expect().JSON(&s)
	if err == nil {
		c.Remember(s)
	}
	return s.Token, err
}

func (s store) get(c *fl.Call, path string) *fl.Response {
	token, err := s.token(c)
	if err != nil {
		return &fl.Response{Err: err}
	}
	return fl.Fetch(c.Text("server")+path, fl.Request{Headers: map[string]string{"X-Token": token}}).
		Expect(fl.Or{404: "it isn't there", fl.AnyOther: "it's out of order"})
}

func (s store) Check(c *fl.Call) error { return s.get(c, "/me").Err }

func (s store) List(*fl.Call) ([]fl.StoreKey, error) { return nil, nil }

func (s store) Fetch(c *fl.Call, key string) (string, error) { return s.get(c, "/secrets/"+key).Text() }

type ring struct{}

func (ring) Send(c *fl.Call, p fl.Page) (fl.Sent, error) {
	r := fl.Fetch(c.Text("server")+"/ring", fl.Request{
		JSON:     map[string]any{"text": p.Text, "id": p.ID, "loud": p.Urgent && !p.Final, "ack": p.AckURL, "year": p.Since.Year()},
		Delivers: fl.Holds(map[string]any{"code": 0, "at": map[string]any{"desk": "north"}}),
	})
	var out struct{ ID string }
	err := r.Expect().JSON(&out)
	return fl.Sent{Ref: out.ID}, err
}

type mail struct{}

func (mail) Parse(_ *fl.Call, m fl.Message) ([]fl.Signal, error) {
	text := string(m.Body)
	switch text {
	case "nothing":
		return nil, nil
	case "alive":
		return []fl.Signal{{Heartbeat: true}}, nil
	case "":
		return nil, fl.Say("the message is empty")
	}
	return []fl.Signal{{
		Key: m.Headers["x-key"], State: "firing", Name: "Door", Summary: text, URL: "https://example.com/door",
		Labels: map[string]string{"floor": "2"}, ChangedAt: time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC),
		Impact: "degraded", Payload: text, SecretKey: true,
	}, {Key: "b", State: "ok"}}, nil
}

type door struct {
	Name string `json:"name"`
}

func main() {}

func init() {
	fl.ProvideSecretStore("store", store{})
	fl.ProvideChannel("ring", ring{})
	fl.ProvideSource("mail", mail{})
	fl.ProvideTools("doors", func(c *fl.Call) error { return fl.Fetch(c.Text("server") + "/me").Expect().Err }, map[string]fl.Tool{
		"open": fl.Taking(func(_ *fl.Call, d door) (any, error) { return map[string]string{"opened": d.Name}, nil }),
		"text": func(*fl.Call, json.RawMessage) (any, error) { return "just <text>", nil },
		"none": func(*fl.Call, json.RawMessage) (any, error) { return nil, nil },
		"settings": func(c *fl.Call, _ json.RawMessage) (any, error) {
			return []any{c.Number("floor"), c.Bool("loud"), c.Text("empty"), c.Number("empty"), c.Bool("empty")}, nil
		},
		"typo":   func(c *fl.Call, _ json.RawMessage) (any, error) { return c.Text("sever"), nil },
		"unread": func(c *fl.Call, _ json.RawMessage) (any, error) { return c.Text("token"), nil },
		"type":   func(c *fl.Call, _ json.RawMessage) (any, error) { return c.Text("floor"), nil },
		"log": func(*fl.Call, json.RawMessage) (any, error) {
			fl.Log("a line")
			fl.Log("and another")
			return "", nil
		},
		"long": fl.Taking(func(_ *fl.Call, where string) (any, error) {
			text := "a" + strings.Repeat("🚪", 300_000)
			switch where {
			case "log":
				fl.Log(text)
				return "ok", nil
			case "problem":
				return nil, fl.Say("%s", text)
			default:
				return nil, errors.New(text)
			}
		}),
		"together": func(c *fl.Call, _ json.RawMessage) (any, error) {
			server := c.Text("server")
			if fl.Fetch(server+"/away").Err == nil {
				return nil, errors.New("it answered")
			}
			var wg sync.WaitGroup
			for _, name := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
				wg.Add(1)
				go func() {
					defer wg.Done()
					fl.Log(name)
					r := fl.Fetch(server + "/" + name)
					if r.Err != nil || len(r.Body) != 1<<20 || r.Body[0] != name[0] {
						panic("wrong answer for " + name)
					}
				}()
			}
			wg.Wait()
			return "ok", nil
		},
		"broken": func(*fl.Call, json.RawMessage) (any, error) { return nil, errors.New("the hinge is broken") },
		"invalid": func(*fl.Call, json.RawMessage) (any, error) {
			return nil, &fl.Problem{Kind: fl.Invalid, Field: "server", Text: "there's no door"}
		},
		"later": func(*fl.Call, json.RawMessage) (any, error) {
			return nil, &fl.Problem{Kind: fl.Status, Code: 429, After: 1500 * time.Millisecond, Text: "it's busy"}
		},
		"mismatch": func(*fl.Call, json.RawMessage) (any, error) {
			return nil, &fl.Problem{Kind: fl.Status, Text: "it's busy"}
		},
		"pretend": func(*fl.Call, json.RawMessage) (any, error) {
			return nil, &fl.Problem{Kind: fl.Timeout, Text: "it took too long"}
		},
		"away": func(c *fl.Call, _ json.RawMessage) (any, error) { return nil, fl.Fetch(c.Text("server") + "/away").Err },
		"elsewhere": func(*fl.Call, json.RawMessage) (any, error) {
			_ = fl.Fetch("https://example.org/")
			return "it went on", nil
		},
		"empty": func(*fl.Call, json.RawMessage) (any, error) {
			fl.Log("")
			return nil, fl.Fetch("").Err
		},
		"html": func(c *fl.Call, _ json.RawMessage) (any, error) {
			return nil, fl.Fetch(c.Text("server") + "/html").Expect().JSON(&door{})
		},
		"shape": func(c *fl.Call, _ json.RawMessage) (any, error) {
			return nil, fl.Fetch(c.Text("server") + "/list").Expect().JSON(&door{})
		},
		"echo": func(c *fl.Call, _ json.RawMessage) (any, error) {
			body := make([]byte, 256)
			for i := range body {
				body[i] = byte(i)
			}
			r := fl.Fetch(c.Text("server")+"/echo", fl.Request{Method: "PUT", Body: body, Headers: map[string]string{"X-Way": "up"}})
			return []any{r.Status, len(r.Body), r.Header("X-Method"), r.Header("X-Way"), r.Body[255], r.Cookies, r.After.Seconds()}, r.Err
		},
		"form": func(c *fl.Call, _ json.RawMessage) (any, error) {
			return fl.Fetch(c.Text("server")+"/echo", fl.Request{Body: []byte(url.Values{"a b": {"ä&=/"}}.Encode()), Headers: map[string]string{"content-type": "application/x-www-form-urlencoded"}}).Text()
		},
		"hold": func(*fl.Call, json.RawMessage) (any, error) {
			var held [][]byte
			for range 45 {
				held = append(held, make([]byte, 1<<20))
				for range 5 {
					held[0] = make([]byte, 1<<20) // and the last one is garbage
				}
			}
			return len(held), nil
		},
		"large": func(*fl.Call, json.RawMessage) (any, error) { return strings.Repeat("<", 1<<20), nil },
	})
}
