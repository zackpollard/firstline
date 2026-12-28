package slack_test

import (
	"encoding/json"
	"maps"
	"testing"

	"github.com/zackpollard/firstline/internal/chat/chattest"
	"github.com/zackpollard/firstline/internal/paging/channels/channelstest"
	"github.com/zackpollard/firstline/internal/paging/channels/slack"
)

var group = map[string]string{"appToken": appToken, "botToken": botToken, "channel": incidents, "approve": "true"}

func settings(change map[string]string) string {
	all := maps.Clone(group)
	maps.Copy(all, change)
	raw, _ := json.Marshal(all)
	return string(raw)
}

func TestContract(t *testing.T) {
	for _, problem := range channelstest.ChatProblems(t, slack.Definition(), settings(nil), func() channelstest.App { return newWorkspace() }) {
		t.Error(problem)
	}
}

func stubborn() channelstest.App {
	s := newWorkspace()
	s.stubborn = true
	return s
}

func TestIncident(t *testing.T) { chattest.Night(t, slack.Definition(), group, stubborn) }

func TestSuggestedRule(t *testing.T) { chattest.Rule(t, slack.Definition(), group, stubborn) }
