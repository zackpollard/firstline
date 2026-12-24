// Package ntfy publishes pages to a topic on an ntfy server.
package ntfy

import (
	"context"
	"net/http"
	"regexp"
	"strings"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

type Channel struct {
	Client                                   integration.HTTP
	Server, Topic, Token, Username, Password string
}

// loudest is the only priority that the apps can play in silent mode. 4 sounds like most other messages.
const loudest = "5"

func (n Channel) Send(ctx context.Context, m channels.Message) (channels.Result, error) {
	headers := map[string]string{"Title": channels.Headline(m.Title), "Priority": loudest}
	if m.CanWait {
		headers["Priority"] = "4"
		if m.Final {
			headers["Priority"] = "3"
		}
	}
	if m.URL != "" {
		headers["Click"] = m.URL
	}
	if m.AckURL != "" {
		// The phone sends it by itself, so one press is enough. The notification stays if that failed.
		headers["Actions"] = "http, Acknowledge, " + m.AckURL + ", method=POST, clear=true"
	}
	if n.Token != "" {
		headers["Authorization"] = "Bearer " + n.Token
	} else if n.Username != "" {
		headers["Authorization"] = channels.BasicAuth(n.Username, n.Password)
	}
	// ntfy turns a longer message into an attachment, which no phone shows.
	body := m.Fit(4096, channels.Octets, channels.Message.Details)
	return channels.Result{}, channels.Request(ctx, n.Client, http.MethodPost, strings.TrimRight(n.Server, "/")+"/"+n.Topic, "text/plain; charset=utf-8", []byte(body), headers, nil)
}

var topic = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func Definition() channels.Definition {
	server := integration.Optional("server", "Server", "url")
	server.Default = "https://ntfy.sh"
	return channels.Definition{
		Info: integration.Info{
			Kind: "ntfy", Name: "ntfy", Description: "Publish to a topic with a token or a username and password.", Docs: "docs/integrations.md#channels",
			Fields: []integration.Field{
				server,
				integration.Required("topic", "Topic", "text"),
				integration.Optional("token", "Access token", "secret"),
				integration.Optional("username", "Username", "text"),
				integration.Optional("password", "Password", "secret"),
			},
			Capabilities: []integration.Capability{{Name: "ack"}},
			Display: integration.Display{Icon: "bell", Guide: &integration.Guide{
				Steps: []integration.Step{
					{Say: "**On an iPhone**, turn on **Critical alerts for max priority** in the ntfy app's settings. Pages then sound in silent mode and through a Focus. It's off until you do that, and older versions than 1.9 don't have it."},
					{Say: "**On Android**, turn on **Keep alerting for highest priority** in the ntfy app's settings. A page then sounds until you look at it, at the volume of your alarms, which silent mode leaves alone."},
					{Say: "**On Android with ntfy.sh**, open the topic too and choose **Enable instant delivery** in its menu. Otherwise a page can wait until you pick the phone up. With a server of your own, and in the app from F-Droid, it's always on."},
				},
				Test: integration.Step{Say: "Switch the phone to silent, lock it and send a test. It has to sound."},
				Notes: []integration.Step{
					{Say: "On an iPhone, ntfy loses some messages at the moment (December 2026), mostly in the first 23 minutes of an hour. That goes for a server of your own too, because they all reach iPhones through ntfy.sh. Until [it's fixed](https://github.com/binwiederhier/ntfy/issues/2249), add a second channel such as Pushover."},
				},
			}},
		},
		Example: `{"topic":"pages","token":"private-value"}`,
		Build: func(s channels.Setup, cfg map[string]string) channels.Channel {
			return Channel{Client: s.HTTP(), Server: cfg["server"], Topic: cfg["topic"], Token: cfg["token"], Username: cfg["username"], Password: cfg["password"]}
		},
		Check: func(cfg map[string]string) error {
			if !topic.MatchString(cfg["topic"]) {
				return integration.Invalid("topic", "use letters, digits, underscores or hyphens")
			}
			if (cfg["username"] == "") != (cfg["password"] == "") || cfg["token"] != "" && cfg["username"] != "" {
				return integration.Invalid("config", "use a token or a username and password")
			}
			if strings.Contains(cfg["server"], "?") {
				return integration.Invalid("server", "remove the query string")
			}
			return nil
		},
		Longest: 4096,
		Watch: channels.Watchdog{
			Order: -1,
			Env: []channels.WatchEnv{
				{Name: "NTFY", Into: func(c *channels.WatchConfig) *string { return &c.URL }},
				{Name: "NTFY_TOKEN", Into: func(c *channels.WatchConfig) *string { return &c.Token }},
			},
			Check: channels.WatchURL, Send: watchSend,
		},
	}
}

func watchSend(ctx context.Context, ch channels.WatchMessage) (string, error) {
	headers := map[string]string{}
	if !ch.Recovered {
		headers["Priority"] = loudest
	}
	if ch.Token != "" {
		headers["Authorization"] = "Bearer " + ch.Token
	}
	return "", channels.Request(ctx, ch.HTTP(), "POST", ch.URL, "text/plain", []byte(ch.Text), headers, nil)
}
