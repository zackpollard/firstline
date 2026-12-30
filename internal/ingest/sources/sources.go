// Package sources is what an alert source is made of. Every kind has a package of its own
// below this one, and internal/providers lists them.
package sources

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/integration"
)

// Signal is what a source says about one check. ExternalKey has to stay the same for the
// same thing, and a Heartbeat only shows that the source works.
type Signal = domain.Signal

const (
	Firing  = domain.CheckFiring
	OK      = domain.CheckOK
	Unknown = domain.CheckUnknown

	// A signal without an impact counts as an outage.
	Degraded = domain.ImpactDegraded
	NoImpact = domain.ImpactNone
)

// ByHash is for a tool whose IDs open something, such as the address that a job reports to. A
// check then goes by the hash of its ID, and neither its name nor the stored message has the ID.
func ByHash(sig Signal, message []byte) Signal {
	secret := sig.ExternalKey
	if !domain.IsUUID(secret) {
		return sig
	}
	sig.ExternalKey = id.Hash(secret)
	if sig.Name == "" || sig.Name == secret {
		sig.Name = domain.UnnamedJob(sig.ExternalKey)
	}
	sig.Payload = strings.ReplaceAll(string(message), secret, "[redacted]")
	return sig
}

// Request is a message to a source.
type Request struct {
	// Body is UTF-8 without null bytes, trimmed and at most 1 MiB. For a source with the
	// "query" capability it can also be what followed the question mark.
	Body []byte
	// Header has only what the definition asks for.
	Header http.Header
	// Config is the source's own, as a JSON object.
	Config json.RawMessage
}

// Definition is one kind of alert source. Its capabilities are:
//
//	query    a message can come in the address instead of the body
//	mapping  the settings say where things are in the message, and which words mean trouble.
//	         The console has a form for these settings only, and tries them on a message, so
//	         the fields have to be the ones of the webhook source.
type Definition struct {
	integration.Info
	// Parse reads a message. It can run twice for one, so it must not have effects of its own.
	// Errors from integration.Invalid go to the sender and to the log. They may name a field
	// and must not repeat what's in it. Any other error is only said to be one.
	Parse func(context.Context, Request) ([]Signal, error)
	// Headers are the headers that Parse needs. It sees no others.
	Headers []string
	// Validate checks the settings, which are {} when there are none. The database waits for it.
	Validate func(json.RawMessage) error
	// Example is a real message, which Parse has to read with empty settings.
	Example []byte
}

// Providers holds every kind of source. internal/providers fills it.
var Providers integration.Registry[Definition]

func Register(d Definition) {
	if d.Parse == nil || len(d.Example) == 0 {
		panic("invalid source: " + d.Kind + ": it needs Parse and an example")
	}
	if len(d.Fields) > 0 && !d.Has("mapping") {
		panic("invalid source: " + d.Kind + ": nobody could enter its settings without the mapping capability")
	}
	for _, name := range d.Headers {
		if slices.Contains([]string{"Authorization", "Cookie"}, http.CanonicalHeaderKey(name)) {
			panic("invalid source: " + d.Kind + ": " + name + " isn't meant for it")
		}
	}
	Providers.Register(d.Info, d)
}
