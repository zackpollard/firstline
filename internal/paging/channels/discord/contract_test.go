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

var approving = map[string]string{"botToken": token, "channel": room, "topics": "true", "everyIncident": "true", "approve": "true"}

func TestIncident(t *testing.T) { chattest.Night(t, discord.Definition(), approving, faults(t)) }

func TestSuggestedRule(t *testing.T) { chattest.Rule(t, discord.Definition(), approving, faults(t)) }
