package slack

import (
	"bytes"
	"encoding/json"
	"net/url"
	"strings"
)

// manifest is the app that people make in Slack. It asks for what the bot uses and nothing else. The
// app-level token can't come from here.
const manifest = `{
  "display_information": {"name": "Firstline", "description": "Pages, incidents and approvals"},
  "features": {
    "app_home": {"home_tab_enabled": false, "messages_tab_enabled": true, "messages_tab_read_only_enabled": false},
    "bot_user": {"display_name": "Firstline", "always_online": true},
    "slash_commands": [
      {"command": "/firstline", "description": "Shows how things are", "usage_hint": "status, incidents, oncall, responder or help"}
    ]
  },
  "oauth_config": {
    "scopes": {
      "bot": [
        "channels:history", "channels:read", "chat:write", "commands",
        "groups:history", "groups:read", "im:history", "im:write", "reactions:write"
      ]
    }
  },
  "settings": {
    "event_subscriptions": {"bot_events": ["message.channels", "message.groups", "message.im"]},
    "interactivity": {"is_enabled": true},
    "org_deploy_enabled": false,
    "socket_mode_enabled": true,
    "token_rotation_enabled": false
  }
}`

// command is the one that Slack gets. What people want to know comes after it.
const command = "/firstline"

// newApp opens Slack's form for a new app with the manifest in it. A plus only means a space to some.
func newApp() string {
	var short bytes.Buffer
	if err := json.Compact(&short, []byte(manifest)); err != nil {
		panic(err)
	}
	return "https://api.slack.com/apps?new_app=1&manifest_json=" + strings.ReplaceAll(url.QueryEscape(short.String()), "+", "%20")
}
