// Package importers is what a tool that people take their monitors over from is made of. Every
// kind has a package of its own below this one, and internal/providers lists them.
package importers

import (
	"context"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/integration"
)

type (
	Monitor = domain.Monitor
	Config  = domain.MonitorConfig
)

const (
	Heartbeat = domain.MonitorHeartbeat
	HTTP      = domain.MonitorHTTP
	TCP       = domain.MonitorTCP
	DNS       = domain.MonitorDNS
	Ping      = domain.MonitorPing
)

// File is the capability of an importer that reads an uploaded file.
const File = "file"

// Definition is one kind of tool. When its alerts can come in too, its Kind is that of the
// source, because the new monitors take their component from the source's checks.
type Definition struct {
	integration.Info
	// Read returns everything the tool watches, with what can't come in. It changes nothing
	// there. An error comes from integration.Invalid, and says in fixed words what's wrong with
	// one of the settings, or with "file".
	Read func(context.Context, Request) ([]Proposal, error)
	// Example is complete settings, with "private-value" in each secret.
	Example map[string]string
}

type Request struct {
	integration.Runtime
	// Settings passed Info.Check, with the defaults filled in. They're used once and not kept.
	Settings map[string]string
	// File is the path of the uploaded file. It can hold anything, and is gone afterwards.
	File string
}

// Proposal is one thing the tool watches, as a monitor. The rest of Firstline makes sure that
// its name is free and its settings are valid.
type Proposal struct {
	// Key is what the tool calls it in its alerts.
	Key string
	// Address is the UUID that its job reports to, if the job can go on using that.
	Address string
	// Labels are its tags. Check rules can match them.
	Labels  map[string]string
	Monitor Monitor
	// Changed says what will be different, a sentence each. Name a credential that stays
	// behind, and never show it.
	Changed []string
	// Refused is why it can't come in. Only the monitor's name counts then.
	Refused string
}

// Providers holds every kind of importer. internal/providers fills it.
var Providers integration.Registry[Definition]

func Register(d Definition) {
	if d.Read == nil {
		panic("invalid importer: " + d.Kind + ": it needs Read")
	}
	if d.Has(File) == (len(d.Fields) > 0) {
		panic("invalid importer: " + d.Kind + `: it needs either fields or the capability "file"`)
	}
	Providers.Register(d.Info, d)
}

// Labels turns tags such as host=atlas into labels, like the source for Healthchecks does. All
// of them together are the label "tags".
func Labels(tags []string) map[string]string {
	if len(tags) == 0 {
		return nil
	}
	labels := map[string]string{"tags": strings.Join(tags, " ")}
	for _, tag := range tags {
		if name, value, ok := strings.Cut(tag, "="); ok && name != "" {
			labels[name] = value
		}
	}
	return labels
}
