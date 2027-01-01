package firstline

import (
	"encoding/json"
	"errors"
	"slices"
	"time"
	"unicode/utf8"
)

// SecretStore reads secrets from a place where people keep them. Each call has 10 seconds in all,
// including requests.
type SecretStore interface {
	// Check is for "Test login", and fails if the settings don't work. At least one of its requests has
	// to get a status from 200 to 299.
	Check(*Call) error
	// List returns what there is to choose from, without any value.
	List(*Call) ([]StoreKey, error)
	// Fetch returns the value of one secret. "" means that the store has none or doesn't show it.
	Fetch(c *Call, key string) (string, error)
}

// StoreKey is one secret that a store has.
type StoreKey struct {
	Key  string `json:"key"`            // what somebody enters for the secret, or how the keys in a folder begin
	Name string `json:"name,omitempty"` // what people call it, if the key doesn't say that
}

// ProvideSecretStore adds a store under the kind that the plugin's file gives it.
func ProvideSecretStore(kind string, s SecretStore) {
	provide(kind, map[string]function{
		"check": func(c *Call, _ json.RawMessage) (any, error) { return nil, s.Check(c) },
		"list": func(c *Call, _ json.RawMessage) (any, error) {
			keys, err := s.List(c)
			return append([]StoreKey{}, keys...), err // a list, also when there's nothing in it
		},
		"fetch": taking(func(c *Call, key string) (any, error) {
			value, err := s.Fetch(c, key)
			if err == nil && !utf8.ValidString(value) { // in JSON it would be another secret, without a word
				err = &Problem{Text: "this secret isn't text", ours: true}
			}
			return value, err
		}),
	}, nil)
}

// Channel sends pages. A call has 30 seconds in all, with 20 seconds for the code.
// The request that hands the page over can use the time left in the whole call.
type Channel interface {
	// Send hands over one page. Exactly one of its requests says Delivers.
	Send(*Call, Page) (Sent, error)
}

// Page is one message to one person.
type Page struct {
	ID       string    `json:"id"`       // the same for each attempt at this delivery, and new for every other one
	Title    string    `json:"title"`    // one line, up to 200 characters
	Body     string    `json:"body"`     // the details, as long as they are
	Text     string    `json:"text"`     // all of it with its links. It always fits what the file says under longest
	URL      string    `json:"url"`      // the incident's room
	AckURL   string    `json:"ackUrl"`   // opens a page that acknowledges. "" when there's nothing to acknowledge
	Urgent   bool      `json:"urgent"`   // whether it should wake somebody
	Final    bool      `json:"final"`    // nobody has to respond, as with a test message
	Asks     string    `json:"asks"`     // the action that waits for approval
	Severity string    `json:"severity"` // minor, major or critical, and "" for a test message
	Status   string    `json:"status"`   // triggered, investigating, identified, monitoring or resolved, and "" for a test message
	State    string    `json:"state"`    // the status as people read it
	Since    time.Time `json:"since"`    // when the incident began, and zero for a test message
}

// Sent is what became of a page.
type Sent struct {
	Ref string `json:"ref,omitempty"` // what the service calls the message, for its log
}

// ProvideChannel adds a channel under the kind that the plugin's file gives it.
func ProvideChannel(kind string, ch Channel) {
	provide(kind, map[string]function{"send": taking(func(c *Call, p Page) (any, error) { return ch.Send(c, p) })}, nil)
}

// Source reads the alerts that another tool sends. A call has 2 seconds.
// A source can't send requests and has no settings.
type Source interface {
	// Parse returns what one message says. Nothing means that nothing in it is for Firstline.
	Parse(*Call, Message) ([]Signal, error)
}

// Message is what somebody sent to a source.
type Message struct {
	Headers map[string]string `json:"headers"` // the ones that the plugin's file asks for, in lower case
	Body    []byte            `json:"-"`       // exactly as it arrived, up to 1 MiB
}

// Signal is what one alert says.
type Signal struct {
	Key       string            `json:"key,omitempty"`       // which alert it is, up to 1,024 bytes. Only a heartbeat needs none
	State     string            `json:"state,omitempty"`     // firing, ok or unknown. Only a heartbeat needs none
	Name      string            `json:"name,omitempty"`      // what people call it. The key, if it's left out
	Summary   string            `json:"summary,omitempty"`   // what's wrong, in a sentence
	URL       string            `json:"url,omitempty"`       // where to see more
	Labels    map[string]string `json:"labels,omitempty"`    // anything that check rules can go by
	ChangedAt time.Time         `json:"changedAt,omitzero"`  // when this change happened, not when the alert began
	Impact    string            `json:"impact,omitempty"`    // degraded or none. An outage, if it's left out
	Heartbeat bool              `json:"heartbeat,omitempty"` // it says only that the sender works, and is no alert
	Payload   string            `json:"payload,omitempty"`   // the part of the message that belongs to this alert. All of it, if it's left out
	SecretKey bool              `json:"secretKey,omitempty"` // the key opens something, so Firstline keeps only its hash
}

// ProvideSource adds a source under the kind that the plugin's file gives it.
func ProvideSource(kind string, s Source) {
	provide(kind, map[string]function{"parse": taking(func(c *Call, m Message) (any, error) {
		m.Body = c.body
		signals, err := s.Parse(c, m)
		if c.kept != nil {
			return nil, errors.New("a source can't remember anything")
		}
		return append([]Signal{}, signals...), err
	})}, nil)
}

// Tool is one of the responder's. Its arguments match the schema in the plugin's file, and it returns text
// or anything that JSON has. The responder sees the first 48 KB. A call has 2 minutes, including requests.
type Tool func(c *Call, arguments json.RawMessage) (any, error)

// Taking makes a tool of a function whose arguments are a struct.
func Taking[T any](do func(*Call, T) (any, error)) Tool { return Tool(taking(do)) }

// ProvideTools adds tools by their names in the plugin's file, under the kind that it gives them. Check is
// for "Test", and fails if the settings don't work. The kit checks the names even for "Test".
// Each call has 2 minutes, including requests.
func ProvideTools(kind string, check func(*Call) error, tools map[string]Tool) {
	all := map[string]function{"check": func(c *Call, _ json.RawMessage) (any, error) { return nil, check(c) }}
	names := make([]string, 0, len(tools))
	for name, do := range tools {
		all["tools."+name] = function(do)
		names = append(names, name)
	}
	slices.Sort(names)
	provide(kind, all, names)
}

func taking[T any](do func(*Call, T) (any, error)) function {
	return func(c *Call, raw json.RawMessage) (any, error) {
		var in T
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
		}
		return do(c, in)
	}
}
