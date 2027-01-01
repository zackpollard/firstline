package channels

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/integration"
)

type (
	Mailer = core.Mailer
	Mail   = core.Mail
)

// Setup is what a channel may use. Everything but the runtime needs a capability, and is
// empty without it.
type Setup struct {
	Pacer *Pacer
	integration.Runtime
	// Mailer comes with "smtp".
	Mailer Mailer
	// Hook is the address for the provider's answers to one page. It comes with "callback".
	Hook string
	// The keys that browsers know this server by come with "subscription".
	Private, Public, Subscriber string
}

// Definition is one kind of channel. Its capabilities are:
//
//	ack           a page can be acknowledged from the message itself
//	receipt       the channel is a Receipt
//	updates       the channel is an Inbox
//	callback      the channel is a Callback
//	repeat        the provider repeats a page by itself until Cancel stops it
//	smtp          it sends mail, and its condition says what to do without a server
//	subscription  the settings come from a browser, which the console sets up
//	chat          the channel is a Chat, in at least one of the ways to connect it
type Definition struct {
	integration.Info
	// Example is a configuration that passes Validate, with "private-value" for each secret.
	Example string
	// Others are an example of each other way to connect it.
	Others []string
	// Build makes a channel from settings that passed Info.Check and Check.
	Build func(Setup, map[string]string) Channel
	// Check is for rules that the fields can't express.
	Check func(map[string]string) error
	// Decode replaces Build and Check for settings that aren't a flat list of fields.
	Decode func(json.RawMessage) (func(Setup) Channel, error)
	// Watch lets the watchdog use the channel too.
	Watch Watchdog
	// CallbackName is who signs a callback, for people.
	CallbackName string
	// Repeat is how long the provider repeats a page by itself.
	Repeat time.Duration
	// Cancel gets the token and the reference from the result of Send. The channel and its
	// settings may be gone by then.
	Cancel func(ctx context.Context, client integration.HTTP, token, ref string) error
	// Longest is the most bytes a request about one page may have, where the provider has a
	// limit. The contract tests then send it a page that's far too long.
	Longest int
}

func (d Definition) Validate(raw json.RawMessage) error {
	if d.Decode != nil {
		_, err := d.Decode(raw)
		return err
	}
	var cfg map[string]string
	if json.Unmarshal(raw, &cfg) != nil || cfg == nil {
		return integration.Invalid("config", "use an object of channel settings")
	}
	if field, reason := d.Info.Check(cfg); reason != "" {
		return integration.Invalid(field, "%s", reason)
	}
	if d.Check != nil {
		return d.Check(cfg)
	}
	return nil
}

func (d Definition) Open(s Setup, raw json.RawMessage) (Channel, error) {
	if d.Decode != nil {
		build, err := d.Decode(raw)
		if err != nil {
			return nil, err
		}
		return build(s), nil
	}
	var cfg map[string]string
	if json.Unmarshal(raw, &cfg) != nil || cfg == nil {
		return nil, errors.New("invalid stored channel settings")
	}
	for _, f := range d.Fields {
		if cfg[f.Name] == "" && f.Default != "" {
			cfg[f.Name] = f.Default
		}
	}
	return d.Build(s, cfg), nil
}

// Secrets are the credentials in stored settings, whatever their shape is.
func (d Definition) Secrets(raw json.RawMessage) []string {
	var cfg map[string]any
	_ = json.Unmarshal(raw, &cfg) // what isn't an object holds none
	values := map[string]string{}
	for _, f := range d.Fields {
		at := cfg[f.Name]
		if at == nil {
			// A browser nests what the form calls keys.auth.
			at = cfg
			for name := range strings.SplitSeq(f.Name, ".") {
				inner, _ := at.(map[string]any)
				at = inner[name]
			}
		}
		values[f.Name], _ = at.(string)
	}
	return d.Info.Secrets(values)
}

// SecretURL is Check for a field that holds an address with a credential in it.
func SecretURL(name string) func(map[string]string) error {
	return func(cfg map[string]string) error {
		if !integration.Endpoint(cfg[name]) {
			return integration.Invalid(name, "use an HTTP or HTTPS address without credentials")
		}
		return nil
	}
}

// Providers holds every kind of channel. internal/providers fills it.
var Providers integration.Registry[Definition]

func Register(d Definition) {
	if why := d.problem(); why != "" {
		panic("invalid channel: " + d.Kind + ": " + why)
	}
	Providers.Register(d.Info, d)
}

// Examples are one of each way to connect it.
func (d Definition) Examples() []string { return append([]string{d.Example}, d.Others...) }

func (d Definition) problem() string {
	switch {
	case (d.Build == nil) == (d.Decode == nil):
		return "it needs either Build or Decode"
	case d.Has("repeat") != (d.Cancel != nil && d.Repeat > 0):
		return "repeat needs both Cancel and Repeat"
	case d.Has("callback") != (d.CallbackName != ""):
		return "callback needs CallbackName"
	}
	for _, example := range d.Examples() {
		if err := d.Validate([]byte(example)); err != nil {
			return "its example isn't valid: " + err.Error()
		}
	}
	if len(d.Examples()) != max(1, len(d.Display.Ways)) {
		return "it needs an example of each way to connect it"
	}
	return ""
}

// Receipt is a channel that can be asked whether a page was acknowledged.
type Receipt interface {
	Poll(ctx context.Context, ref string) (acknowledged bool, err error)
}

type Update struct {
	ID                                            int64
	MessageID, CallbackID, Token, Recipient, Text string
}

// Inbox is a channel whose account collects answers to every message it sent.
type Inbox interface {
	// Account tells accounts apart, for example by its token. Only a hash of it is stored.
	Account() string
	// CursorLifetime is how long the provider's numbering of updates stays valid, or 0 for ever.
	CursorLifetime() time.Duration
	Matches(Update) bool
	Updates(context.Context, int64) ([]Update, error)
	Answer(context.Context, Update, string) error
	Confirm(context.Context, Update) error
}

// Callback is a channel whose provider calls Firstline back.
type Callback interface {
	Callback(http.Header, url.Values) (valid, ack bool)
	// Reply answers it. moved says where a merged incident went.
	Reply(accepted, obsolete bool, moved string) string
}

// The watchdog has a different wire format and no incident or signed link.
type Watchdog struct {
	// Order is the place among the channels that variables set up, like the one in Info.
	Order int
	// Env are the variables that set the channel up without a file. The first one switches it on.
	Env []WatchEnv
	// Check says what's missing, as the end of "it needs …".
	Check func(WatchConfig) string
	// Acts is like Check, for a channel whose pages can have buttons that run something. It
	// has to know who pressed one.
	Acts   func(WatchConfig) string
	Send   func(context.Context, WatchMessage) (string, error)
	Poll   func(context.Context, WatchMessage, *WatchState) bool
	Cancel func(context.Context, WatchMessage, string) bool
}

// WatchEnv is a variable, without FIRSTLINE_WATCHDOG_ in front, and the setting it holds.
type WatchEnv struct {
	Name string
	Into func(*WatchConfig) *string
}

type WatchConfig struct {
	URL, Token, User, ChatID, To string
	SMTPReady                    bool
}

type WatchMessage struct {
	Setup
	WatchConfig
	// Button acknowledges the page. It's empty in a message that isn't one.
	Outage, Button, Text string
	// Actions are more buttons. In Poll, they're the ones that still count.
	Actions   []WatchAction
	Recovered bool
	Repeat    time.Duration
}

// WatchAction is a button that runs something of the operator's.
type WatchAction struct {
	Name, Data string
	Answer     string // for whoever presses it
}

// WatchPress is a press on one, by somebody who may.
type WatchPress struct{ Data, By string }

type WatchState struct {
	Offset  int64
	Receipt string
	Next    time.Time
	// Pressed is set by Poll, which then returns. The rest is read the next time.
	Pressed *WatchPress
}

const WatchExpiry = 3 * time.Hour

// WatchURL is Check for a channel that only needs an address.
func WatchURL(c WatchConfig) string {
	if !integration.Endpoint(c.URL) {
		return "an HTTP or HTTPS url without a user or fragment"
	}
	return ""
}
