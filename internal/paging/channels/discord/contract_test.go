package discord_test

import (
	"testing"

	"github.com/zackpollard/firstline/internal/chat/chattest"
	"github.com/zackpollard/firstline/internal/paging/channels/channelstest"
	"github.com/zackpollard/firstline/internal/paging/channels/discord"
)

const group = `{"botToken":"` + token + `","channel":"` + room + `","topics":"true","everyIncident":"true","approve":"true"}`

func TestContract(t *testing.T) {
	for _, problem := range channelstest.ChatProblems(t, discord.Definition(), group, faults(t)) {
		t.Error(problem)
	}
}

func TestIncident(t *testing.T) {
	chattest.Night(t, discord.Definition(), map[string]string{"botToken": token, "channel": room, "topics": "true", "everyIncident": "true", "approve": "true"}, faults(t))
}
