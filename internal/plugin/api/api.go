// Package api is what a plugin's code is given, what it can use and what it may answer. Authors
// build on all of it: within one format there are only additions, so its types are of its own and
// never the internal ones, whose names change.
//
// The tables here are read by the engine, and the reference in the docs and the types for an
// author's editor are made from them.
package api

import (
	"reflect"
	"slices"
	"time"
)

// Format is the version of all this, as a plugin's file names it.
const Format = 1

// since is the release that first takes code. 0.15 takes plugins without any, so it's a later one, and
// whoever releases it looks whether this is still right. Something that comes later says so itself.
const since = "0.23"

// What one call may use. These can go up within a format, never down.
const (
	Requests       = 100
	RequestTime    = 10 * time.Second
	RequestBody    = 2 << 20
	RequestHeaders = 64 << 10 // names and values, with the address
	HeaderCount    = 100      // of a request
	AnswerSize     = 2 << 20  // headers included
	AnswerHeaders  = 64 << 10
	AnswersSize    = 16 << 20        // all of a call's together
	Calculating    = 2 * time.Second // of a processor, between two requests
	ReturnSize     = 2 << 20         // of JSON
	ReturnEntries  = 5000
	StateSize      = 64 << 10
	LogSize        = 64 << 10
	MessageSize    = 1 << 20  // what a source is given
	KeySize        = 1024     // of an alert, in bytes
	ModuleSize     = 20 << 20 // unpacked
	ModuleMemory   = 64 << 20 // for one call
)

// Family is one kind of thing that a plugin can provide.
type Family struct {
	Name  string
	Since string
	Doc   string
	// Time is the longest a call takes, waiting included.
	Time time.Duration
	// Code is how much of that the code gets. The request that hands a page over may use all of it.
	Code time.Duration
	// Requests says whether the code can use fetch, and State whether it can keep something. For a
	// family without them the engine refuses both, whatever its caller hands in.
	Requests, State bool
	// Functions are the ones that it has to have. Any other name is a mistake, so that a later
	// release can give it a meaning.
	Functions []Function
	// Tools is what each function under "tools" is like. The plugin's file names them.
	Tools *Function
}

// Function is one that Firstline calls, always with a Context first.
type Function struct {
	Name  string
	Since string
	Doc   string
	// In is what it's given and Out what it returns, or nil.
	In, Out *Value
	// Secret says that it looks up a secret, so what the code says about a good answer can hold that.
	Secret bool `json:",omitempty"`
}

// Value is something that a function is given or returns.
type Value struct {
	Type string // as TypeScript writes it
	Doc  string
}

func value[T any](doc string) *Value { return &Value{typeName(reflect.TypeFor[T]()), doc} }

// Families are the ones that code can be written for. Until a release takes a family for the first
// time, it's a draft.
var Families = []Family{
	{
		Name: "secretStore", Since: since, Time: 10 * time.Second, Code: 10 * time.Second, Requests: true, State: true,
		Doc: "Reads secrets from a place where people keep them.",
		Functions: []Function{
			{Name: "check", Since: since, Doc: `For "Test login". It throws if the settings don't work. At least one of its requests has to get a 2xx.`},
			{Name: "list", Since: since, Doc: "Returns what there is to choose from, without any value.",
				Out: value[[]StoreKey]("An empty list is fine.")},
			{Name: "fetch", Since: since, Secret: true, Doc: "Returns the value of one secret.",
				In:  value[string]("The key, which matches the pattern in the plugin's file."),
				Out: value[string](`The value. "" means that the store has none or doesn't show it. For bytes that aren't text, throw a problem.`)},
		},
	},
	{
		Name: "source", Since: since, Time: 2 * time.Second, Code: 2 * time.Second,
		Doc: "Reads the alerts that another tool sends. It can't send requests, and has no settings.",
		Functions: []Function{
			{Name: "parse", Since: since, Doc: "Returns what one message says.",
				In:  value[Message](""),
				Out: value[[]Signal]("An empty list means that nothing in the message is for Firstline.")},
		},
	},
	{
		Name: "channel", Since: since, Time: 30 * time.Second, Code: 20 * time.Second, Requests: true, State: true,
		Doc: "Sends pages.",
		Functions: []Function{
			{Name: "send", Since: since, Doc: "Hands over one page. Exactly one of its requests says `delivers`.",
				In: value[Page](""), Out: value[Sent]("{} if there's nothing to say.")},
		},
	},
	{
		Name: "tools", Since: since, Time: 2 * time.Minute, Code: 2 * time.Minute, Requests: true, State: true,
		Doc: "Gives the responder tools.",
		Functions: []Function{
			{Name: "check", Since: since, Doc: `For "Test". It throws if the settings don't work.`},
		},
		Tools: &Function{Since: since, Doc: "One tool from the plugin's file.",
			In:  value[Arguments]("The arguments, which match the tool's schema."),
			Out: value[any]("Text, or anything that JSON has. The responder sees the first 48 KB.")},
	},
}

// context is the first argument of every function.
var context = Object{Name: "Context", Keys: []Key{
	{Name: "settings", Type: "any", Required: true, Since: since, Doc: "What somebody entered: text, a number, or true and false, by the type of the field. An empty one is undefined. A name that no field has throws, and so does a secret without `read: true`. It can't be changed."},
	{Name: "state", Type: "Record<string, any>", Since: since, Doc: "What the code put into it earlier, for a sign-in token. It can be old or empty at any call. Change the object itself, as in `state.token = …`: another one in a variable of the same name is lost. Plain JSON, up to 64 KB. A source has none."},
}}

// FamilyOf returns the family of that name, or nil.
func FamilyOf(name string) *Family {
	for i := range Families {
		if Families[i].Name == name {
			return &Families[i]
		}
	}
	return nil
}

// Secret reports whether a function looks up a secret.
func (f *Family) Secret(function string) bool {
	return slices.ContainsFunc(f.Functions, func(v Function) bool { return v.Name == function && v.Secret })
}

// StoreKey is one secret that a store has.
type StoreKey struct {
	Key  string `json:"key" doc:"What somebody enters for the secret, or how the keys in a folder begin."`
	Name string `json:"name,omitempty" doc:"What people call it, if the key doesn't say that."`
}

// Message is what somebody sent to a source.
type Message struct {
	Headers map[string]string `json:"headers" doc:"The headers that the plugin's file asks for, in lower case."`
	Body    string            `json:"body" doc:"Exactly as it arrived. Up to 1 MiB."`
}

// Signal is what one alert says.
type Signal struct {
	Key       string    `json:"key,omitempty" doc:"Which alert it is. The same key again is the same alert. Up to 1,024 bytes. Only a heartbeat needs none."`
	State     string    `json:"state,omitempty" values:"firing,ok,unknown" doc:"Only a heartbeat needs none."`
	Name      string    `json:"name,omitempty" doc:"What people call it. The key, if it's left out."`
	Summary   string    `json:"summary,omitempty" doc:"What's wrong, in a sentence."`
	URL       string    `json:"url,omitempty" doc:"Where to see more."`
	Labels    Labels    `json:"labels,omitempty" type:"Record<string, string | number | boolean>" doc:"Anything that check rules can go by."`
	ChangedAt time.Time `json:"changedAt,omitzero" doc:"When this change happened, not when the alert began. One that's older than the last is ignored."`
	Impact    string    `json:"impact,omitempty" values:"degraded,none" doc:"An outage, if it's left out."`
	Heartbeat bool      `json:"heartbeat,omitempty" doc:"It says only that the sender works, and is no alert."`
	Payload   string    `json:"payload,omitempty" doc:"The part of the message that belongs to this alert. All of it, if it's left out."`
	SecretKey bool      `json:"secretKey,omitempty" doc:"The key opens something, so Firstline keeps only its hash."`
}

// Labels are texts. Numbers, true and false become one.
type Labels map[string]string

// Page is one message to one person.
type Page struct {
	ID       string    `json:"id" doc:"The same for each attempt at this delivery, and new for every other one. Good for a transaction ID."`
	Title    string    `json:"title" doc:"One line, up to 200 characters."`
	Body     string    `json:"body" doc:"The details, as long as they are."`
	Text     string    `json:"text" doc:"All of it with its links. It always fits what the plugin's file says under longest."`
	URL      string    `json:"url" doc:"The incident's room."`
	AckURL   string    `json:"ackUrl,omitempty" doc:"Opens a page that acknowledges. Left out when there's nothing to acknowledge."`
	Urgent   bool      `json:"urgent" doc:"Whether it should wake somebody."`
	Final    bool      `json:"final" doc:"Nobody has to respond, as with a test message."`
	Asks     string    `json:"asks,omitempty" doc:"The action that waits for approval."`
	Severity string    `json:"severity" values:"minor,major,critical," doc:"\"\" for a test message."`
	Status   string    `json:"status" values:"triggered,investigating,identified,monitoring,resolved," doc:"\"\" for a test message."`
	State    string    `json:"state" doc:"The status as people read it."`
	Since    time.Time `json:"since,omitzero" doc:"When the incident began. Left out for a test message."`
}

// Sent is what became of a page.
type Sent struct {
	Ref string `json:"ref,omitempty" doc:"What the service calls the message, for its log."`
}

// Arguments are whatever a tool's schema says.
type Arguments map[string]any
