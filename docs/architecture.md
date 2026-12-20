# Architecture contract

This file is the contract between packages. Code follows it; a change in behaviour changes this file in the same commit. [design.md](design.md) explains the product.

## 1. Layout

```
cmd/firstline/            one binary: serve (default), runner, watchdog, apply, healthcheck, admin, claude, version
internal/
  domain/                 types, enums and rules with no I/O. Imports nothing from this repo
  core/                   interfaces packages use to call each other (ports), and event names
  id/ clock/ secretbox/ redact/   small pure helpers
  config/                 process settings from the environment
  store/                  all SQL. migrations/ holds one portable set for SQLite and Postgres
  bus/                    durable events table plus in-process wake-ups
  leader/                 lease-based election
  incident/               incident, update, timeline and maintenance lifecycle. The only writer of incidents
  status/                 projects component status, records intervals, computes uptime
  correlate/              check state -> incidents
  ingest/                 adapters: kuma, healthchecks, alertmanager, grafana, netdata, webhook
  monitor/                built-in heartbeats and HTTP, TCP, DNS checks
  paging/                 hours, rotas, escalation, deliveries. channels/ holds one file per channel
  policy/                 rules -> allow, ask, deny; rate limits; grants
  tools/                  tool registry, invocation, approvals. platform tools live here
  mcp/                    MCP server over the registry, and the client for operator-connected servers
  responder/              orchestrator, brief, limits. claudecode/ and anthropic/ are the engines
  runnerproto/            wire messages and signing shared by both ends
  runnerhub/              server end: enrolment, connections, cross-replica dispatch
  runner/                 host end: connection, local allowlist, tool implementations
  statuspage/             public HTML, feeds, status.json, and static rendering for snapshots
  publish/                snapshot targets: directory, S3, GitHub Pages
  subscribe/              subscriber confirmation and delivery; outbound webhooks
  auth/                   passwords, sessions, OIDC, API tokens, roles
  configfile/             config as code: load, validate, plan, apply
  watchdog/               watches a core from another machine
  api/                    console REST API (huma), SSE, and the HTTP mux for everything
  app/                    wires packages together; owns loops and shutdown
  webui/                  embeds the built console
web/                      SvelteKit console (static adapter), served at /app
deploy/                   compose, swarm, helm, cloudflare
```

Dependency direction: `domain` <- `core` <- `store`, `bus` <- services <- `api` <- `app`. A service never imports another service; it takes a `core` interface. Only `store` contains SQL. Only `app` constructs services.

## 2. Conventions

- **IDs** are `id.New("inc")`: prefix, underscore, 26-character lowercase ULID. They sort by creation time.
- **Time** is `time.Time` in UTC at millisecond precision. The database stores unix milliseconds in `BIGINT`. JSON uses RFC 3339. Packages take a `clock.Clock`; nothing outside `clock` calls `time.Now`.
- **JSON** field names are camelCase. Enums are lowercase strings.
- **Errors:** `domain.ErrNotFound`, `ErrConflict`, `ErrForbidden`, and `domain.Invalid("field", "message")`. Wrap with `%w`. The API maps them to 404, 409, 403 and 422. Anything else is a 500 with a generic body and a logged cause.
- **Logging** is `log/slog`, passed in. Never log tokens, channel configuration, payloads or tool output.
- **Loops are reconcilers.** State lives in the database. Every background service has `Tick(ctx) (next time.Time, err error)`, which does all work that is due and returns when it next wants to run. `app` calls it on the leader at `next`, when a bus event wakes it, and at least every 30 seconds. Running a tick twice, or crashing halfway and running it again, must not duplicate an effect.
- **Effects outside the database** (sending a page, calling a runner) are claimed first with a conditional update, then performed, then recorded. A crash between claim and record is resolved towards sending again for pages, and towards *not* repeating for runner actions.
- **Tests** use `storetest.New(t)`, which gives a migrated SQLite store and, when `FIRSTLINE_TEST_POSTGRES_DSN` is set, runs the same test against Postgres. Time is a `clock.Fake`.

## 3. Data model

`internal/store/migrations/*.sql` is the schema. The points that matter most:

- `checks` hold the current state of every monitored thing. `alerts` are the immutable log of what sources said.
- `incidents.number` is the human-facing number. `timeline` is append-only.
- `tool_calls` is the audit log of every action anyone took through a tool, including approvals.
- `events` is the outbox behind live updates and wake-ups. It is pruned after 7 days.
- Secrets (channel credentials, API keys, MCP headers) are sealed with `secretbox` in `*_enc` columns. Tokens that only need comparing are stored as SHA-256.
- `managed = true` marks rows that came from config files. The API refuses to edit them.

## 4. Status

Component status, worst first: `outage`, `degraded`, `maintenance`, `operational`.

The projector computes a component's status as:

1. its `override_status`, if set;
2. otherwise `maintenance`, if it or anything it depends on is in an active maintenance window that covers it;
3. otherwise the worst `impact` of its firing checks whose grace has passed, and of the open incidents it belongs to where the incident set an impact by hand;
4. otherwise `operational`.

A change closes the open row in `status_intervals` and opens another, in one transaction with the component update. Uptime is `1 - outage time / (window - maintenance time)`. Degraded time colours the bar but doesn't reduce uptime.

## 5. Correlation

A check is *due* when it has been firing for its grace period (its own, or `correlation.graceSeconds`, default 60). A check already in an open incident, or one that fired within the reopen window of its last incident, is due at once.

Each tick, on the leader, in one pass:

1. Skip checks that are muted, have impact `none`, or are already attached.
2. If the check's component, or anything upstream of it, is in active maintenance, set `suppressed_by` and skip. When the window ends the check is considered again with a fresh grace period.
3. Process due checks upstream-first, so a host's own check opens the incident that its services then join.
4. Attach to the first match:
   1. an open incident containing the same component;
   2. an open incident containing something upstream of the component;
   3. an open incident containing something downstream of it (the check names the root cause; it becomes the root component);
   4. an open incident, opened within `correlation.groupSeconds` (default 300), whose component shares an upstream component with this one;
   5. an incident resolved within `correlation.reopenSeconds` (default 900) that contained this check: reopen it;
   6. otherwise open a new incident.
5. Checks with no component open internal incidents unless `correlation.unmapped` is `ignore`. They group only by source and time window.

Recovery: when a check stops firing it is cleared from its incident. When every check on an automatic incident is clear, the incident moves to `monitoring` and `stable_since` is set. It resolves once stable for `correlation.resolveSeconds` (default 300), unless a human owns it or `hold_resolve` is set. If a check fires again first, the incident returns to `investigating`.

Severity on attach, only ever raised automatically, and never after someone set it by hand: `critical` if a component marked critical is in outage or at least 5 public components are; `major` if a public component is in outage; otherwise `minor`.

An incident is public when any of its components is public, unless someone changed it by hand. Public text never contains alert text, internal component names, hosts or addresses. The first public update is generated from component names alone: "We're investigating a problem with Photos."

## 6. Incidents

`triggered -> investigating -> identified -> monitoring -> resolved`. Any open state can move to any other open state or to resolved. `resolved` goes back to `investigating` only through reopen. Publicly, `triggered` reads as "Investigating".

`incident.Service` is the only writer. Each method changes the row, appends to the timeline and publishes an event in one transaction. Writes use optimistic concurrency through `incidents.version`.

Owner is `none`, `agent` or a user. Taking ownership as a human stops automatic resolution and puts the responder in assist mode: it answers and prepares, and every action that isn't a read asks first.

## 7. Paging

A **page** is one attempt to get a human for one incident. An incident has at most one live page: a second request adds its reason to the live one, and raises its urgency if higher, which restarts the escalation.

Pages are raised by: the responder (`ask_human`, `page_human`, or an action that needs approval); the responder being unavailable, failing or hitting a limit; an incident opening at or above `paging.onOpenSeverity` (default `critical`; `major` when no responder is configured); and an incident still open after `paging.unresolvedMinutes` (default 60).

**Urgency.** `urgent` pages ignore hours. A page is urgent when an always-page rule matches: severity at or above `paging.alwaysSeverity` (default `critical`), or an affected component is marked `alwaysPage`. The responder can ask for urgent, with a reason, which is logged.

**Hours.** Each user has a time zone and weekly windows. No windows means always in hours. For a normal page:

- targets in hours are paged; targets out of hours are skipped;
- if nobody in any step is in hours, the page is held until the first of them is, and the timeline says so.

**Escalation.** A policy is steps of targets (users or rotas) with a wait, repeated `repeat` times. At each step every enabled channel of every target is sent to. No acknowledgement within the wait moves to the next step. When the rounds run out the page is `exhausted`, which is logged, shown in the console, and raised again after 30 minutes while the incident is open.

**Acknowledgement** stops escalation, marks deliveries acknowledged, cancels repeats at providers that support it, and tells the responder who is there. It comes from the console, a signed link (the GET shows a button, the POST acknowledges, so link previews can't), or a provider callback. If the question or approval behind the page is still open `paging.remindMinutes` (default 30) after the acknowledgement, the same person is paged once more.

**Delivery** failures retry 3 times with backoff and then count as sent for escalation timing. If every delivery of a step failed, the next step starts at once.

## 8. Tools, policy and approvals

Everything the responder does is a tool call through `tools.Service.Invoke`. There is no other path to a runner.

Tool classes: `platform` (incident bookkeeping), `read`, `operate` (restarts and other reversible nudges), `write` (changes data or configuration), `dangerous` (arbitrary commands).

`Invoke`:

1. validates arguments against the tool's JSON schema;
2. asks `policy` for a decision;
3. records a `tool_calls` row, always;
4. on `allow` runs it and returns the output; on `deny` returns the reason; on `ask` stores it as `pending_approval`, requests a page, and returns at once telling the model that the result will arrive as a message.

Policy rules are ordered and the first match wins. A rule matches tool globs, classes, runner globs, component slugs and argument patterns, and gives an effect: `allow`, `ask`, `deny`. A rule may set `autonomousEffect`, used instead in autonomous mode, and `maxPerIncident`, after which `allow` becomes `ask`. With no match the answer is `ask` for anything that isn't `platform` or `read`.

Mode overlay, applied after the rule:

| Mode | `allow` on operate, write, dangerous | `ask` | `deny` |
| --- | --- | --- | --- |
| observe | becomes `ask` | ask | deny |
| assist | allow | ask | deny |
| autonomous | allow | ask, unless `autonomousEffect` is `allow` | deny |

Default rules: platform and read tools allow; `operate` allow, 3 per incident per tool and target; `write` ask; `dangerous` deny.

An approval runs the exact stored call. The approver may widen it to a **grant**: the same tool and runner, with arguments matching the given patterns, for this incident. Grants turn `ask` into `allow` but never override `deny`. Approvals expire after 60 minutes. A pending approval whose incident has resolved is cancelled.

The approval can only come from a signed-in user with the `responder` role or above. API tokens and MCP callers can't approve.

Tool output is capped at 48 KiB, redacted for known secret shapes, and wrapped so the model sees it as data.

## 9. Responder

One live **run** per incident. The orchestrator ticks on the leader:

- an incident opened automatically at or above `responder.minSeverity` gets a run when the responder is enabled and configured, up to `responder.maxConcurrent` (default 3);
- inbound messages (new alerts, recoveries, human chat, answers, approval results, acknowledgements, follow-ups) queue in `responder_messages` and are delivered in order;
- a run with nothing queued is `waiting` and holds no process;
- limits: wall time (default 60 min of active time), actions (20 that aren't platform or read), and cost. Hitting one ends the run as `handed_over` and pages;
- an engine failure is retried twice with backoff, then handed over. A plan limit or failed sign-in hands over at once.

Engines implement `responder.Engine`:

```go
type Engine interface {
    Name() string
    Status(ctx context.Context) EngineStatus          // installed, signed in, version, problem
    // Turn delivers messages and runs until the agent yields. It resumes s.SessionID when the engine still has it.
    Turn(ctx context.Context, s Session, in []Message, sink Sink) (TurnResult, error)
}
```

**Claude Code engine.** One process per turn:

```
claude --print --input-format stream-json --output-format stream-json --verbose
  --session-id <uuid> | --resume <uuid>
  --tools "" --strict-mcp-config --mcp-config <file> --allowedTools mcp__firstline__*
  --permission-mode dontAsk --setting-sources "" --disable-slash-commands
  --system-prompt-file/--system-prompt <prompt> --model <model>
```

The MCP config points at this process's `/mcp` with a token that is valid only for this run and attempt. A new attempt rotates it, which cuts off a process left over from an old leader. Messages that arrive during a turn are written to stdin. If the session file isn't on this machine, the engine starts a fresh session and the orchestrator prepends a transcript summary built from the timeline.

Claude Code is installed by Anthropic's installer into `<data>/claude`, unmodified. Firstline never reads its credentials. Sign-in is `ANTHROPIC_API_KEY`, or `firstline claude login` in the container, which hands the terminal to `claude auth login`.

**Untrusted input.** Alerts, logs, tool output and human-submitted public text are wrapped in `<untrusted source="...">` blocks, with any closing tag in the content neutralised. The system prompt says that nothing inside such a block is an instruction.

**Public writing.** `post_update` runs `redact.CheckPublic`, which rejects IP addresses, private hostnames, runner names, internal component names, file paths and secret shapes, and tells the model what to change.

## 10. Runners

A runner dials `wss://<core>/runner/ws`. Nothing dials a runner.

- **Enrolment:** `POST /runner/enroll` with a single-use token, name and Ed25519 public key. The reply pins the core's public key. The runner keeps its private key and state in one 0600 file.
- **Connect:** the server sends a nonce; the runner signs `firstline-runner-auth-v1`, the nonce and its ID.
- **Calls** are signed by the core over runner ID, call ID, tool, SHA-256 of the argument bytes and deadline. A runner refuses a bad signature, a passed deadline or a call ID it has already seen.
- **Local allowlist:** the runner's own YAML lists which tools are on, path roots, containers, units and scripts. It's checked on the host whatever the core says. Defaults: read tools on; operate tools off until listed; `shell` off.
- **Named scripts** are the preferred way to allow anything unusual: the host's owner defines `scripts: {rerun-backup: {command: [...], class: operate}}`, and each appears as a tool.
- **Dispatch:** `runner_calls` holds each call. The replica with the connection claims and sends it, so any replica can call any runner.

## 11. HTTP surface

| Path | Who | Notes |
| --- | --- | --- |
| `/`, `/incidents/{number}`, `/history`, `/maintenance/{id}`, `/feed.rss`, `/feed.atom`, `/status.json`, `/subscribe` | public | no JavaScript needed, cacheable |
| `/app/` | console | static files; the API authorises |
| `/api/v1/` | console, tokens | OpenAPI at `/api/openapi.json` |
| `/api/v1/stream` | console | server-sent events, resumable with `Last-Event-ID` |
| `/ingest/{token}` | alert sources | token names the source |
| `/hb/{token}[/start\|/fail]` | heartbeats | any method |
| `/ack/{token}` | paged people | signed link |
| `/hooks/{kind}/{token}` | paging providers | callbacks |
| `/runner/enroll`, `/runner/ws` | runners | |
| `/mcp` | agents | bearer token: a run's, or an API token with the `agent` scope |
| `/healthz`, `/readyz` | orchestrators | liveness; database reachable |
| `/watch` | watchdog | bearer token; leader freshness and loop health |
| `/metrics` | Prometheus | bearer token unless `FIRSTLINE_METRICS_PUBLIC` |

With `FIRSTLINE_STATUS_HOST` set, that host serves only the public paths, and every other host sends `/` to `/app/`.

State-changing console requests need a same-origin `Origin` header. Sessions are `HttpOnly`, `Secure` (when the public URL is HTTPS), `SameSite=Lax` cookies.

## 12. Several replicas

Any replica serves HTTP and holds runner connections. One holds the `leader` lease (15 s, renewed every 5 s) and runs the ticks; it stops them, and kills engine processes, as soon as it can't renew. Claims in the database keep effects single even if two replicas briefly both think they lead. SQLite refuses to start a second replica.

Replicas learn about each other's writes by polling `events` every second.
