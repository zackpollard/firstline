package paging

import (
	"encoding/json"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

func (c *Channels) Kinds() []core.ChannelKindInfo {
	var kinds []core.ChannelKindInfo
	for _, e := range channels.Providers.List() {
		k := core.ChannelKindInfo{Kind: domain.ChannelKind(e.Kind), Name: e.Name, Description: e.Description, CanAck: e.Has("ack"), Available: true, Fields: []core.ChannelField{}}
		for _, f := range e.Fields {
			k.Fields = append(k.Fields, core.ChannelField(f))
		}
		for _, capability := range e.Capabilities {
			if capability.Name == "smtp" && (c.s.d.Mailer == nil || !c.s.d.Mailer.Enabled()) {
				k.Available = false
				k.Unavailable = capability.Condition
			}
		}
		kinds = append(kinds, k)
	}
	return kinds
}

func (c *Channels) validate(kind domain.ChannelKind, raw json.RawMessage) (string, error) {
	e, ok := channels.Providers.Lookup(string(kind))
	if !ok {
		return "", &domain.UnknownKindError{Field: "kind", What: "paging channel", Kind: string(kind)}
	}
	return e.Name, e.Provider.Validate(raw)
}
