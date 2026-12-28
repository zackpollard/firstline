package chat_test

import (
	"testing"

	"github.com/zackpollard/firstline/internal/chat/chattest"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/paging/channels/channelstest"
	"github.com/zackpollard/firstline/internal/providers/examples/intercom"
	"github.com/zackpollard/firstline/internal/providers/examples/intercom/house"
)

var group = map[string]string{"key": house.Key, "room": "hall", "approve": "true"}

func TestNight(t *testing.T) {
	chattest.Night(t, intercom.Definition(), group, func() channelstest.App { return house.New() })
}

func TestAsked(t *testing.T) {
	chattest.Asked(t, intercom.Definition(), group, func() channelstest.App { return house.New() })
}

// plain is the intercom without some of what it can do.
type plain struct{ bothWays }

func (p plain) Features() channels.Features {
	f := p.bothWays.Features()
	f.Threads, f.Forms, f.Pins = false, false, false
	return f
}

// Some apps have no threads in a private chat, or no window to ask in. Everything replies to the card
// then, and people reply to what asks.
func TestNightWithoutThreads(t *testing.T) {
	d := intercom.Definition()
	d.Kind = "plain"
	build := d.Build
	d.Build = func(s channels.Setup, cfg map[string]string) channels.Channel { return plain{build(s, cfg).(bothWays)} }
	d.Fields = d.Fields[:len(d.Fields)-1]
	d.Display.Ways, d.Others = nil, nil
	chattest.Night(t, d, group, func() channelstest.App { return house.New() })
}
