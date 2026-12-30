package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/store"
)

type post = channels.ChatPost
type button = channels.Button

const (
	keepTime    = 30 * 24 * time.Hour
	confirmTime = time.Minute // for a second press, and for replies that nothing refreshes
)

func action(label, value string) button {
	b := button{Label: label, Value: value}
	switch label {
	case "Approve", "Yes, run it", "Yes, add the rule":
		b.Style = "success"
	case "Resolve", "Deny", "Decline":
		b.Style = "danger"
	case "Take over", "Hand back":
		b.Style = "primary"
	case "Timeline", "Last output":
		b.Row = 1
	}
	return b
}

func hash(v any) string { raw, _ := json.Marshal(v); return id.Hash(string(raw)) }

// fingerprint is what a post says and offers, wherever it stands.
func fingerprint(p post) string {
	p.Message, p.Thread, p.Reply = "", "", ""
	return hash(p)
}

// confirming is the fingerprint of a message that asks for a second press until then.
func confirming(until time.Time) string { return fmt.Sprintf("confirm:%d", until.UnixMilli()) }

func (s *Service) confirms(fingerprint string) bool {
	until, ok := strings.CutPrefix(fingerprint, "confirm:")
	if !ok {
		return false
	}
	n, _ := strconv.ParseInt(until, 10, 64)
	return s.Clock.Now().UnixMilli() < n
}

// turn lets one writer at a time change an approval, a suggested rule or a confirmation in a room. The reader edits
// those while a refresh may still be sending what it saw before. Other posts have one writer.
func (s *Service) turn(r room, item string) (done func()) {
	if !strings.HasPrefix(item, "call:") && !strings.HasPrefix(item, "rule:") && !strings.HasPrefix(item, "confirm:") {
		return func() {}
	}
	lock, _ := s.approvals.LoadOrStore(r.ID, new(sync.Mutex))
	lock.(*sync.Mutex).Lock()
	return lock.(*sync.Mutex).Unlock
}

func (s *Service) console(number int64) string {
	return s.URL.JoinPath("app", "incidents", strconv.FormatInt(number, 10)).String()
}

// errNoCard means that the card an incident's thread hangs from is gone.
var errNoCard = errors.New("the card was deleted")

// publish sends a post about an incident, or edits the old one, and remembers it with its buttons.
func (s *Service) publish(ctx context.Context, r room, incident, item string, p post, old store.ChatPost, ttl time.Duration) error {
	f := r.app.Features()
	if f.Edit && old.Message != "" { // it stays where it is
		p.Message, p.Thread = old.Message, old.Thread
	}
	v := store.ChatPost{Channel: r.ID, Revision: r.rev, Incident: incident, Item: item, Thread: p.Thread, Fingerprint: fingerprint(p)}
	if (p.Kind == "approval" || p.Kind == "confirmation") && ttl == confirmTime {
		v.Fingerprint = confirming(s.Clock.Now().Add(ttl))
	}
	i, err := s.DB.Incident(ctx, incident)
	if err != nil {
		return err
	}
	p.Title, p.Text = redact.StoredText(p.Title), redact.StoredText(p.Text)
	var address string
	if s.URL != nil {
		address = s.console(i.Number)
	}
	if callID, ok := strings.CutPrefix(item, "call:"); ok && address != "" {
		c, err := s.DB.ToolCall(ctx, callID)
		if err != nil {
			return err
		}
		address += c.Place()
	}
	var tokens map[string]string
	if i.MergedInto != nil {
		p.Buttons = nil
	} else if f.Buttons {
		tokens = arm(&p, i, address, ttl)
	} else {
		spell(&p, address)
	}
	if v.Message, err = s.write(ctx, r, p); ttl != confirmTime && p.Message != "" && errors.Is(err, channels.StatusError(400)) { // it can't be edited any more
		if item == "card" && i.Status.Open() && f.Under {
			return errNoCard
		}
		if item == "card" && i.Status.Open() || len(tokens) > 0 {
			p.Message = ""
			v.Message, err = s.write(ctx, r, p)
		} else { // what only says how something ended isn't worth a new message
			s.Log.Warn("Could not edit a chat message", "app", r.name, "item", item)
			v.Message, err = p.Message, nil
		}
	}
	if err != nil {
		return err
	}
	account := r.account
	if p.Kind == "approval" || p.Kind == "confirmation" {
		account = r.member
		if len(r.with) > 0 && ttl != confirmTime { // decide knows which of them may
			account = ""
		}
	}
	return s.keep(ctx, v, account, tokens, ttl)
}

// keep remembers a post that was sent. That outlives a shutdown, because a post nobody knows about
// is sent again.
func (s *Service) keep(ctx context.Context, v store.ChatPost, account string, tokens map[string]string, ttl time.Duration) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return s.DB.SaveChatPost(ctx, v, account, tokens, ttl)
}

// arm gives each button a value that works once, and returns what they stand for by its hash.
func arm(p *post, i domain.Incident, address string, ttl time.Duration) map[string]string {
	tokens := map[string]string{}
	for n, b := range p.Buttons {
		if b.Value != "" {
			p.Buttons[n].Value = id.Token("b_")
			tokens[id.Hash(p.Buttons[n].Value)] = b.Value
		}
	}
	if address != "" && (p.Kind == "card" || p.Kind == "approval" && ttl != confirmTime) {
		open := button{Label: "Open", URL: address}
		if p.Kind == "card" {
			open.Row = 1
		}
		if !i.Status.Open() {
			open.Row = lastRow
		}
		p.Buttons = append(p.Buttons, open)
	}
	return tokens
}

// spell says in the text what an app without buttons can't show.
func spell(p *post, address string) {
	for _, b := range p.Buttons {
		if b.Done {
			p.Text += "\n" + b.Label
		}
	}
	p.Buttons = nil
	if address != "" {
		p.Text += "\n" + address
	}
}
