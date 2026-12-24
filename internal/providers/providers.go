// Package providers lists everything that Firstline can work with. A new provider needs a
// package of its own and one line here. See docs/integrations.md.
//
// Import it for its effect. The order within a family is the one in the API's description,
// and Info.Order changes the one that people see.
package providers

import (
	"github.com/zackpollard/firstline/internal/codehost"
	codegithub "github.com/zackpollard/firstline/internal/codehost/github"
	"github.com/zackpollard/firstline/internal/ingest/sources"
	"github.com/zackpollard/firstline/internal/ingest/sources/alertmanager"
	"github.com/zackpollard/firstline/internal/ingest/sources/grafana"
	"github.com/zackpollard/firstline/internal/ingest/sources/healthchecks"
	"github.com/zackpollard/firstline/internal/ingest/sources/kuma"
	"github.com/zackpollard/firstline/internal/ingest/sources/netdata"
	sourcewebhook "github.com/zackpollard/firstline/internal/ingest/sources/webhook"
	"github.com/zackpollard/firstline/internal/monitor/importers"
	importhealthchecks "github.com/zackpollard/firstline/internal/monitor/importers/healthchecks"
	importkuma "github.com/zackpollard/firstline/internal/monitor/importers/kuma"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/paging/channels/discord"
	"github.com/zackpollard/firstline/internal/paging/channels/email"
	"github.com/zackpollard/firstline/internal/paging/channels/ntfy"
	"github.com/zackpollard/firstline/internal/paging/channels/pushover"
	"github.com/zackpollard/firstline/internal/paging/channels/slack"
	"github.com/zackpollard/firstline/internal/paging/channels/telegram"
	"github.com/zackpollard/firstline/internal/paging/channels/twilio"
	channelwebhook "github.com/zackpollard/firstline/internal/paging/channels/webhook"
	"github.com/zackpollard/firstline/internal/paging/channels/webpush"
	"github.com/zackpollard/firstline/internal/publish/targets"
	"github.com/zackpollard/firstline/internal/publish/targets/directory"
	targetgithub "github.com/zackpollard/firstline/internal/publish/targets/github"
	"github.com/zackpollard/firstline/internal/publish/targets/s3"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
	"github.com/zackpollard/firstline/internal/requests/secretstores/infisical"
	"github.com/zackpollard/firstline/internal/requests/secretstores/onepassword"
	"github.com/zackpollard/firstline/internal/responder/engines"
	"github.com/zackpollard/firstline/internal/responder/engines/anthropic"
	"github.com/zackpollard/firstline/internal/responder/engines/claudecode"
)

func init() {
	sources.Register(kuma.Definition())
	sources.Register(healthchecks.Definition())
	sources.Register(alertmanager.Definition())
	sources.Register(grafana.Definition())
	sources.Register(netdata.Definition())
	sources.Register(sourcewebhook.Definition())

	channels.Register(pushover.Definition())
	channels.Register(ntfy.Definition())
	channels.Register(telegram.Definition())
	channels.Register(email.Definition())
	channels.Register(webpush.Definition())
	channels.Register(twilio.SMS())
	channels.Register(twilio.Voice())
	channels.Register(discord.Definition())
	channels.Register(slack.Definition())
	channels.Register(channelwebhook.Definition())

	targets.Register(directory.Definition())
	targets.Register(s3.Definition())
	targets.Register(targetgithub.Definition())

	engines.Register(claudecode.Definition())
	engines.Register(anthropic.Definition())

	codehost.Register(codegithub.Definition())

	secretstores.Register(infisical.Definition())
	secretstores.Register(onepassword.Definition())

	importers.Register(importkuma.Definition())
	importers.Register(importhealthchecks.Definition())
}
