# Firstline

AI-first incident response you can host yourself.

Firstline watches what you run, by itself or through the monitoring you already have. When something breaks, it opens an incident, posts it on your public status page, and puts an AI agent on it. The agent looks around, says what it found, fixes what you've allowed it to fix, and pages you when it needs a decision. You can answer from your phone, join in, or take over at any time.

> **This is a first release.** It's young, so start with the responder in **observe**, where it asks before every action, and keep the alerts you have until you trust it.

![An incident in Firstline: what broke, what the agent found, the command it wants to run with Approve and Reject, and the story so far](docs/images/incident-room.png)

## What it does

- **Monitoring included.** Web addresses, ports, pings, DNS names, certificates, scheduled jobs and what an app says about itself, from the server or from another site. Bring your monitors over from Uptime Kuma and Healthchecks, or connect those and others such as Alertmanager and Grafana.
- **One incident, not forty alerts.** Tell it what depends on what. When a host dies, you get one incident that names the host.
- **Provider documentation.** The responder can [search the web and read public guides](docs/responder.md#reading-documentation) before proposing a fix.
- **An agent with limits.** Every action goes through your policy first: allowed, asked or refused. Each host has its own list of what's possible there, which the agent can't change. When it keeps having to ask for the same thing, it can suggest a rule, and you decide. Everything it does is in the incident's timeline.
- **A status page that keeps itself honest.** It opens, updates and closes with your checks. It never shows alert text, hostnames or addresses. A copy can be published elsewhere, so it stays up when you don't.
- **Paging that respects your evenings.** You set your hours and say what's worth waking up for. Phone calls and texts through Twilio, Pushover, ntfy, Telegram, Discord, Slack, email, web push and webhooks, with rotas and escalation.
- **A watchdog.** A second, tiny process on another machine pages you when Firstline itself goes quiet.

## Try it

```sh
docker run -d --name firstline -p 127.0.0.1:8080:8080 -v firstline:/data ghcr.io/zackpollard/firstline:0.21.0
docker logs -f firstline
```

When the setup message appears, press Ctrl+C to stop following the log. Open <http://localhost:8080/app/setup> and enter the separate `token` value from that message. [Getting started](docs/getting-started.md) goes on from there.

It's one container with SQLite. For more, there's [Compose](deploy/compose), [Docker Swarm](deploy/swarm) and [Kubernetes](deploy/helm/firstline), with Postgres when you want several replicas.

## The AI

The agent is [Claude Code](https://code.claude.com), with your own sign-in or an API key, or the Anthropic API directly. Firstline installs Claude Code with Anthropic's own installer and gives the incident session only Firstline's tools. Web searches run separately. What your hosts report is sent to Anthropic under your account, with anything that looks like a credential masked first. You can also run Firstline without an agent: incidents then go straight to people.

Firstline isn't made or endorsed by Anthropic.

## Documentation

- [Getting started](docs/getting-started.md)
- [Monitoring](docs/monitoring.md): what it checks, jobs that report, and moving from another tool
- [The responder](docs/responder.md): modes, policy, suggested rules, approvals, runbooks
- [A phone that wakes you](docs/phone.md): the settings that a page needs at night, and a test for them
- [The Android app](docs/android.md): a pager that sounds in silent mode, how to install it and how to pair your phone
- On call with [Telegram](docs/telegram.md), [Slack](docs/slack.md) or [Discord](docs/discord.md): pages, questions and approvals in a chat
- [Passkeys](docs/passkeys.md): signing in with one, and approving with it
- [Runners](docs/runners.md): letting it reach your hosts, and what it may do there
- [Configuration](docs/configuration.md) and [config files](docs/config-files.md)
- [Plugins](docs/plugins.md): requests, runbooks and check rules that somebody has written for an app already, and [code](docs/plugins-code.md) that adds a secret store
- [Security](docs/security.md): what's trusted, what isn't, and how to report a problem
- [What an app says to Firstline](docs/apps.md), for whoever builds one
- [Design](docs/design.md) and [architecture](docs/architecture.md), for working on it

## Working on it

You need Go, Node and Docker. With [mise](https://mise.jdx.dev):

```sh
mise run build      # the console, then the binary
mise run postgres   # a throwaway database for the tests
until docker exec firstline-test-pg pg_isready -U postgres -h 127.0.0.1; do sleep 1; done
FIRSTLINE_TEST_POSTGRES_DSN='postgres://postgres:test@127.0.0.1:55432/postgres?sslmode=disable' mise run test
```

`internal/e2e` plays out whole incidents against a real server with a stand-in for the model.

## Licence

[AGPL-3.0](LICENSE)
