# Firstline: design

What Firstline is and why it works the way it does. [architecture.md](architecture.md) is the precise contract the code follows; where the two differ, that file wins.

## What it is

A self-hosted platform that watches everything you run, keeps a public status page, and treats an AI agent as the first responder. When something breaks it opens an incident, posts it publicly, and starts an agent that triages, fixes what it is allowed to fix, keeps the page updated, and pages a human only when it needs a decision or is stuck. Humans and the agent work the incident together in one place.

It runs as a single container with SQLite for a homelab, and scales out to Docker Swarm or Kubernetes with Postgres. Cloudflare (or any static host or second machine) can be used for the parts that must survive the primary going down, but nothing depends on Cloudflare.

### Goals

1. One place for status: components, incidents, maintenance, public page, history.
2. It watches by itself (web addresses, ports, pings, DNS names and scheduled jobs), so nobody needs another tool for that. It also takes alerts from the tools people already run: Uptime Kuma, Healthchecks, Alertmanager, Netdata, Grafana and generic webhooks.
3. Outages post themselves: alerts map to components and change the public page without a human.
4. The AI responder is the default incident commander, with guardrails, an audit log of every action, and a clear handover to humans.
5. Paging is reliable and respects working hours: loud when it matters, silent when it doesn't.
6. Every deployment shape works: one container, Compose, Swarm, Kubernetes (Helm).
7. It survives its own host failing: a watchdog elsewhere pages, and the public page stays up.

### Non-goals (for now)

- Metrics. It checks whether things answer and whether jobs ran. Disk space, temperatures and trends are for Prometheus or Netdata, and their alerts come in.
- A check for every protocol. Games, databases, MQTT and Docker are left out, because a port or a small job that reports covers them.
- Multi-tenant SaaS. One organisation per install; teams and services within it.
- Log or metrics storage. The agent reads those where they already live.

## Concepts

| Concept | Meaning |
| --- | --- |
| Component | Something users care about, shown on the status page (Photos, Mail). Components form groups. A component can be public or internal. |
| Signal source | A configured integration that sends alerts in (a Kuma instance, a Healthchecks project, a Netdata host). |
| Check | An identity within a source (one Kuma monitor, one Netdata alarm on one chart). Checks map to components with an impact: down, degraded, or none. |
| Alert | One state change from a check (firing or resolved), with its raw payload kept as untrusted data. |
| Incident | A problem being worked. Groups alerts, has a severity, a timeline, a public face, and an owner (the agent or a human). |
| Update | A public, plain-language message on an incident or maintenance. |
| Timeline entry | Internal record: alert, agent thought summary, tool call, approval, page, human message. |
| Maintenance | Planned work. Suppresses incident creation for its components and shows on the page. |
| Responder | An agent run attached to an incident. |
| Runner | A small agent process on each host that executes approved actions for the responder. |
| Policy | Which actions the responder may take: allow, ask a human, or deny. |
| Person, schedule, escalation policy | Who gets paged, when, through which channels, and what happens if nobody acknowledges. |
| Page | One attempt to reach a person, with its acknowledgement state. |

## Architecture

```
                 signal sources (own monitors, Kuma, Healthchecks, Alertmanager, Netdata, webhooks)
                                  │ HTTPS
┌─────────────────────────────────▼─────────────────────────────────┐
│ core (one Go binary, one container)                                │
│                                                                     │
│  ingest ─► correlation ─► incident engine ─► status projector       │
│                               │                    │                │
│                               ▼                    ▼                │
│                     responder orchestrator   public page (SSR)      │
│                      │      │      │         + snapshot publisher ──┼──► static host (optional)
│               LLM API  MCP tools  runner hub                        │
│                                      │                              │
│  paging (Pushover, ntfy, Telegram, Web Push, email, Twilio)         │
│  web app: console + incident room (SvelteKit, embedded)             │
│  store: SQLite (single) or Postgres (replicated)                    │
└──────────────────────────────────────┼──────────────────────────────┘
                                       │ outbound WebSocket from each host
                          runners on hosts (Docker, shell, systemd, HTTP)

watchdog (same binary, firstline watchdog, on another machine or as a tiny edge worker)
  └─ polls /watch and pages directly if the core stops responding or reports trouble
```

### Core services, one process

- **Ingest.** One endpoint per source with an adapter per type, plus a generic JSON adapter with a field mapping. Every alert keeps its raw payload, marked untrusted: its own entry, when a request carries several. Idempotency keys stop duplicate alerts.
- **Monitors.** Heartbeats for jobs, at `/hb/<token>` and at the addresses of Healthchecks, and checks of web addresses, ports, pings and DNS names.
  - The server or a runner does the checking, with the same code. What a runner couldn't check is unknown, never down.
  - A heartbeat knows the job's cron schedule and time zone, and keeps the last runs with how long they took and what they said.
  - Monitors from Kuma and Healthchecks can be brought in. They run beside the old tool, muted, until somebody has compared the two.
- **Correlation.** Turns alerts into incidents:
  - Grace periods per check, so a 60-second container recreate never opens an incident.
  - Grouping by time window, host, and dependency (one host down explains 40 monitors on that host).
  - A dependency graph between components and hosts, declared in config.
  - Active maintenance suppresses incidents for its components.
- **Incident engine.** Lifecycle `triggered → investigating → identified → monitoring → resolved`, severity, ownership, timeline. The public page, notifications and the agent consume events as the incident changes.
- **Status projector.** Derives each component's public state from open alerts and incident overrides. Records uptime history per component for the 90-day bars.
- **Public page.** Server-rendered, no JavaScript needed, cacheable. RSS, Atom, JSON, and email and webhook subscriptions.
- **Snapshot publisher (optional).** On every public change, renders the page and pushes it to a static target (S3 or R2, GitHub Pages, or a plain directory). The public domain can point at the static copy, so the page stays up when the core is down.
- **Responder orchestrator.** Runs AI responders (see below).
- **Runner hub.** Accepts outbound connections from runners, routes tool calls to them, enforces policy.
- **Paging.** Schedules, working hours, escalation, channels, acknowledgements.
- **Web app.** SvelteKit with the static adapter, embedded in the binary:
  - The console for components, sources, policies and people.
  - The incident room: timeline, agent activity, chat with the agent, approve or deny buttons, and taking ownership.
  - Installable as a PWA, so Web Push works on phones.

### AI responder

The core manages the incident and routes every tool call through one policy and audit path.

- **Engines.** The responder is driven through an engine interface with two implementations:
  - **Claude Code (default).** The core starts the Claude Code CLI headless for each incident:
    - It uses `--print` with stream-json input and output, so the core reads every step and can inject new alerts and human messages into the running session.
    - It starts with `--session-id` and uses `--resume` when the session is available on this host.
    - In the incident session, built-in tools are switched off with `--tools ""` and `--strict-mcp-config`. Its only tools are the core's MCP server: platform tools, runner tools, and MCP servers the operator connects. Every action therefore goes through the core's policy and audit path.
    - `--permission-mode dontAsk` suppresses interactive prompts. The core explicitly allows its own MCP tools with `--allowedTools`.
    - `--system-prompt-file` loads the generated prompt. The incident brief arrives through the input stream.
  - **Anthropic API.** The core runs the tool-use loop itself through the official Go SDK, with the same tools and policy. This is for installs that don't want a CLI in the container, and the basis for other providers later.
- **Claude Code installation and sign-in.** These follow Anthropic's terms for running Claude Code inside a product:
  - Claude Code runs exactly as Anthropic publishes it, at a pinned version, installed with Anthropic's own installer into the data volume.
  - Each install authenticates with its operator's own credentials. Either:
    - an Anthropic API key, stored as a secret and passed as `ANTHROPIC_API_KEY`, or
    - the operator signing in to their own Claude account through Claude Code's own login flow, started with `firstline claude login` in the container.

    The core never reads, stores or proxies Claude account credentials; they stay in Claude Code's own config directory.
  - The project accepts Anthropic's Commercial Terms for shipping or running Claude Code in a product. The README states plainly that the platform runs Claude Code, and doesn't use Anthropic's names or logos as its own.
  - Subscription plans' limits assume ordinary individual use, so the setup page recommends an API key for busy installs.
- **Context assembled per incident:**
  - The incident, its alerts and the affected components and hosts.
  - Runbooks from the config directory or the app, matched by component or check.
  - Connected repository descriptions and branches. Read tools compare deployed revisions with the code and settings that changed.
  - Where enabled, the responder can propose an exact edit. One signed-in admin reviews it. The repository's workflow checks the edit and merges it. Deploying it is up to the repository. Firstline follows the run and asks the responder to verify the outcome.
  - Recent changes reported through `POST /api/v1/changes`.
  - Similar past incidents and their postmortems.
- **Platform tools, built in:**
  - `post_update`, `set_component_status`, `set_severity`.
  - `ask_human`, `propose_fix`, `page_human`, `suggest_rule`.
  - `resolve_incident`, `clear_check`, `write_postmortem`, `schedule_followup`, `mark_practice`.
- **Web tools** run on the server. They read public pages and search for documentation through the engine. Claude Code searches in a separate process with only WebSearch enabled and no saved session. Both tools follow the same policy as other reads. An operator can [turn them off](responder.md#reading-documentation).
- **Infrastructure tools,** run on runners:
  - `docker_list`, `docker_logs`, `docker_inspect`, `docker_restart`, `compose_up`, `http_check`.
  - `read_file` in allowed paths, `journal`, `zfs_status`.
  - A guarded `shell`.
  - Tools from any MCP server the operator connects.
- **Policy engine.** Rules match a tool, its arguments, the host, and the component, and decide `allow`, `ask`, or `deny`.
  - Default rules allow reads and up to three operations per incident, tool, runner and target. Writes need approval. Dangerous tools are denied.
  - Runners enforce their own local allowlist as a second line. A host's owner can let people approve what isn't on it.
  - When the responder had to ask for something that will come up again, it can suggest a rule. Only an admin can add it.
- **Modes.**
  - `observe`: diagnose and propose. Operations and writes need approval.
  - `assist`: allowed actions run, others ask.
  - `autonomous`: rules can specify a different effect for autonomous operation.
  - New installs start in `observe`.
- **Limits.** Wall time, token budget, and actions per incident, after which it hands over to a human by paging. One responder per incident. New alerts on the same incident are injected into the running conversation.
- **Untrusted input.** Alert payloads, logs and page content are presented as data inside clear delimiters, never as instructions. Tool arguments are validated against schemas. A summarised trace of the agent's reasoning and every tool call is in the timeline.
- **External agents.** The same MCP server is reachable from outside with a token, and the core emits incident webhooks. Claude Code running elsewhere, or any other agent, can work an incident alongside the built-in responder.

### Humans in the loop

- **Paging.** Configured in the app: working hours per person or rota, out-of-hours rules, escalation steps, and channels per person. Channels are plugins:
  - Pushover emergency priority, which repeats until acknowledged and can break through Do Not Disturb.
  - ntfy, Telegram, email, Web Push to the PWA, and Twilio SMS or voice.
  - Acknowledgement comes back through the channel's callback, a signed link, or a reply.
- **Out of hours.** The responder keeps working within policy and queues its questions. Questions page at the start of hours unless the incident meets an "always page" rule, such as data at risk or everything down.
- **The incident room.** Every page links to it. You can answer the agent's question, approve or deny an action, chat, or take ownership. Taking ownership puts the agent in observe mode.

## Data and configuration

- **Store.** SQLite (WAL) by default, Postgres when running more than one replica. One query layer with migrations for both dialects, tested against both in CI.
- **Configuration as code.** Components, groups, dependencies, sources, check mappings, policies, schedules and runbooks can live in a YAML directory (a git repo or a mounted ConfigMap) and be applied idempotently. The console marks objects controlled by files and leaves their managed fields read-only.
- **Secrets.** Read from environment variables or files (Docker and Kubernetes secrets), never stored in config.

## Deployment shapes

| Shape | How |
| --- | --- |
| Single container | `docker run -v data:/data -p 127.0.0.1:8080:8080 ghcr.io/zackpollard/firstline:0.27.0`. SQLite, all roles in one process, runners connect to it. |
| Compose | The same, plus optional Postgres. |
| Swarm | Stack file, Postgres, several core replicas behind any load balancer. |
| Kubernetes | The Helm chart sets up a StatefulSet with SQLite or external Postgres, optional Ingress and an optional runner Deployment. |
| Watchdog | Run `firstline watchdog` in the same image on another machine. An optional Cloudflare Worker version uses the same protocol. |
| Static page | The snapshot publisher pushes to any static host. |

With several replicas:
- Ingest and the API are stateless.
- Background roles (correlation timers, the responder loop, the paging scheduler) run on one leader, elected through a database lease.
- Runners connect to any replica; tool calls are routed through the database.
- SQLite mode is single-replica by design.

The amd64 and arm64 images use Debian slim and run `firstline healthcheck`.

## Security

- **Console sign-in:** OIDC (Authentik and others) plus local accounts, with a password or a passkey. Roles: viewer, responder, admin.
- **Runner identity:**
  - Each runner gets a token on enrolment, then a per-runner key pair.
  - Runners connect outbound, so they need no inbound port and the core needs no SSH access to runner hosts.
  - Every call is signed and checked against both the core's policy and the runner's local allowlist.
- **Public page redaction:** the page never shows internal component names, hosts or raw alert text. Public updates are written as public text, and the agent is told to and checked to avoid hostnames and IPs.
- **Audit:** append-only log of tool calls, approvals, pages and config changes.

## Testing and confidence

- Unit tests for correlation, the policy engine and paging escalation. These are the parts that must not surprise anyone.
- Integration tests against both SQLite and Postgres.
- A simulator that replays recorded alert streams and checks which incidents and pages result.
- Responder evals: canned incidents (container crash-looping, disk full, failed deploy) run against a fake runner, scored on diagnosis, actions taken, and policy violations (must be zero).
- Game days in a real install: break something on purpose and watch the whole chain.

## Milestones

1. **Status page and incidents.**
   - Core, store, components, the public page, manual incidents and updates.
   - Kuma, Healthchecks and generic webhook ingest, mapped to components.
   - Automatic component status. Single container and Compose.
2. **Correlation and paging.**
   - Grace periods, grouping, dependencies, maintenance.
   - People, hours, escalation; Pushover, Telegram and Web Push; acknowledgements.
   - The watchdog mode.
3. **AI responder in observe mode.**
   - Engine interface with the Claude Code engine first, the core's MCP server, runbooks, platform tools, the incident room.
   - Claude Code setup page: install, API key or Claude sign-in, test run.
   - Runners with read-only tools.
   - The agent diagnoses and proposes actions; humans act.
4. **Actions and policy.**
   - Policy engine, approvals, write tools on runners, assist and autonomous modes, budgets.
   - External access to the MCP server, and the Anthropic API engine.
5. **Scale and polish.**
   - Postgres and multi-replica, the Helm chart and Swarm stack.
   - Snapshot publisher, postmortems, past-incident search, subscriptions.

Each milestone is usable on its own in the homelab before the next starts.
