# Architecture contract

This file is the contract between packages. Code follows it; a change in behaviour changes this file in the same commit. [design.md](design.md) explains the product.

## 1. Layout

```
cmd/firstline/            one binary: serve (default), runner, watchdog, relay, apply, plugin, healthcheck, reset-password, remove-passkeys, claude, version
internal/
  domain/                 types, enums and rules with no I/O. Imports nothing from this repo
  core/                   interfaces packages use to call each other (ports), and event names
  id/ clock/ secretbox/ redact/ limit/   small pure helpers
  version/                build version shared by the server, runner and watchdog
  outbound/               HTTP clients and dialers for configured addresses
  mail/                   SMTP sending, shared by paging and subscribe
  vault/                  settings with defaults, operator secrets, generated secrets
  loop/                   drives the tickers
  config/                 process settings from the environment
  store/                  all SQL. migrations/ holds one portable set for SQLite and Postgres
  bus/                    durable events table plus in-process wake-ups
  leader/                 lease-based election
  incident/               incident, update, timeline and maintenance lifecycle. The only writer of incidents
  status/                 projects component status, records intervals, computes uptime
  correlate/              check state -> incidents
  integration/            what every provider shares: its description, checks, registry and runtime
  providers/              the one list of all providers. examples/ has one of each family for a copy
  ingest/                 receives alerts. sources/ holds one package per kind of source
  monitor/                heartbeats, probes and comparing. importers/ holds one package per tool people come from
  probe/                  HTTP, TCP, DNS and ping, shared by the server and runners
  paging/                 hours, rotas, escalation, deliveries. channels/ holds one package per kind
  policy/                 rules -> allow, ask, deny; rate limits; grants
  words/                  what people read for a tool or a state, copied from the console's words.ts
  tools/                  tool registry, invocation, approvals. platform tools live here
  codehost/               starts and follows approved changes. One package per code host
  repository/             Git reads, exact edits and each replica’s bare cache
  plugin/                 other people's code. api/ is what it's given and returns, script/ runs JavaScript, module/ runs WebAssembly, cage/ locks its process, run/ starts that and answers it, fit/ makes providers out of a file with code
  mcp/                    MCP server over the registry, and the client for operator-connected servers
  responder/              orchestrator, brief, limits. engines/ holds one package per engine
  runnerproto/            wire messages and signing shared by both ends
  runnerhub/              server end: enrolment, connections, cross-replica dispatch
  runner/                 host end: connection, local allowlist, tool implementations
  plugin/                 files that people share. file/ reads one, content/ makes items of it, service/ installs, author/ is the command
  statuspage/             public HTML, feeds, status.json, and static rendering for snapshots
  publish/                keeps copies of the status page. targets/ holds one package per kind of place
  subscribe/              subscriber confirmation and delivery; outbound webhooks
  auth/                   passwords, passkeys, sessions, OIDC, API tokens, roles
  passkey/                checks what a browser answers when it's asked for a passkey
  configfile/             config as code: load, validate, plan, apply
  relay/                  brings pages to iPhones through Apple. appletest/ stands in for Apple
  watchdog/               watches a core from another machine
  api/                    console REST API (huma), SSE, and the HTTP mux for everything
  app/                    wires packages together; owns loops and shutdown
  webui/                  embeds the built console
  advisories/             not in the binary. What the workflow "Advisories" runs
kit/                      what authors of plugins build with, in go/ and rust/. Neither is part of the binary
plugins/                  plugins for people to install. examples/ has the folders that they're packed from, which CI tests
web/                      SvelteKit console (static adapter), served at /app
apps/                     the apps. contract/ holds the examples that they and the server test against
deploy/                   compose, swarm, helm, cloudflare
```

Dependency direction: `domain` <- `core` <- `store`, `bus` <- services <- `api` <- `app`. A service never imports another service; it takes a `core` interface. Only `store` contains SQL. Only `app` constructs services. A provider imports its family's interface package and `integration`, and `providers` registers them all. [integrations.md](integrations.md) says how to add one.

## 2. Conventions

- **IDs** are `id.New("inc")`: prefix, underscore, 26-character lowercase ULID. They sort by creation time.
- **Time** is `time.Time` in UTC at millisecond precision. The database stores unix milliseconds in `BIGINT`. JSON uses RFC 3339. Packages take a `clock.Clock`; nothing outside `clock` calls `time.Now` to decide anything that's stored or tested.
- **JSON** field names are camelCase. Enums are lowercase strings.
- **Errors:** `domain.ErrNotFound`, `ErrConflict`, `ErrForbidden`, and `domain.Invalid("field", "message")`. Wrap with `%w`. The API maps them to 404, 409, 403 and 422. `domain.Conflict("message")` is an `ErrConflict` whose message the API shows; use it whenever there is something to tell the person. Anything else is a 500 with a generic body and a logged cause.
- **Logging** is `log/slog`, passed in. Never log tokens, channel configuration, payloads or tool output. The one exception is the setup token (section 13).
- **Tests** use `storetest.Each`, which runs the same test on SQLite and, when `FIRSTLINE_TEST_POSTGRES_DSN` is set, on Postgres. Time is a `clock.Fake`.

**Loops are reconcilers.** State lives in the database. Every background service has `Tick(ctx) (next time.Time, err error)`, which does all work that is due, judged from state and not from the event that woke it, and returns when it next wants to run. `loop` calls it on the leader at `next`, when a bus event wakes it, and at least every 30 seconds. Running a tick twice, or crashing halfway and running it again, must not duplicate an effect or lose one. Each ticker has its own goroutine. The context given to `Tick` lasts as long as this replica leads. Work longer than a few seconds, such as an engine turn, runs in goroutines bound to that context, and `Tick` returns without waiting for it.

**Hand-offs commit together.** When a change obliges another service to act, the caller makes both inside one `store.Tx`: ending a run as `handed_over` and its page; a question or pending approval and its page; an answer, acknowledgement or approval result and the message to the responder. Methods of `Incidents`, `Pager`, `Conversation` and `Projector` only write to the database, and join the transaction in `ctx`. Nothing inside a `Tx` touches the network, an engine or `Runners.Call`; ticks do that after commit. Inside a shared `Tx`, never insert and then handle the unique violation, because it aborts the whole transaction on Postgres. Use `ON CONFLICT DO NOTHING` and check the row count.

**Retries.** Signal intake (including HTTP), platform tools, config-file apply and console API edits to checks, rules, components, groups, runbooks, settings and policy, and those that disable or delete an account, use `Store.RetryTx`. Those edits, and edits to rotas and escalation policies, hold the same lock as an apply, so that files can't take something over between the check that it isn't managed and the write, and nothing starts to use what's being deleted. On Postgres the outermost transaction can retry up to three times after a deadlock (`40P01`) or serialization failure (`40001`), with a short jittered pause. Nested calls join their caller. Each attempt starts afresh and only a committed attempt publishes its queued events and runs its after-commit hooks. The callback must have no effects outside the database.

**Writers on SQLite** queue inside the process and go in the order they came. SQLite itself lets whoever asks at the right moment go next, so in a burst on a slow disk one writer could lose until it gave up.

**Lock order.** On Postgres, transactions take their locks in one order, each leaving out what it doesn't need. Otherwise two of them can deadlock. Where there are several rows of a kind, they're taken in ID order. SQLite has one writer at a time.

1. the lock for edits (`LockConfigApply`), which a config-file apply and the console edits above hold;
2. monitors, then sources;
3. the incident's tool-call lock (`LockToolCalls`), for recording, deciding on and refusing tool calls, and for anything that stops a run's token from working;
4. the rows of a tool call that ends: `runner_calls`, then `tool_calls`;
5. checks;
6. the lock for openings (`LockOpenings`), which opening and reopening an incident take, and every edit;
7. the incident, or the maintenance window;
8. its run, then the run's questions, messages and record of what it was told;
9. its page, then deliveries;
10. the projector's lock (`LockProjector`);
11. components, and new rows that refer to them;
12. accounts, then channels;
13. the memory edit lock, then memories in ID order for usage updates (edits serialize with one another);
14. the lock that keeps `events` in order, taken by the store just before commit.

`suggest_rule` takes a lock of its own (`LockSuggestions`) after its incident, and nothing else takes that one.

Incidents are locked with `FOR NO KEY UPDATE`, so adding a row that only refers to one doesn't wait. A platform tool records its own result last, while it holds the incident. Nobody else touches that `tool_calls` row before the call's deadline, and the tool's transaction is cut off before then.

**Ticks never overwrite people.** Rows that both ticks and people change (`pages`, `maintenances`, `responder_runs`, `tool_calls`, `questions`) change state only through `UPDATE ... WHERE id = ? AND status = ?`, and for pages also `step` and `round`. Zero rows means someone else moved it: read it again, never write over it.

**Effects outside the database** (sending a page, calling a runner) are claimed first with a conditional update, then performed, then recorded. A crash between claim and record is resolved towards sending again for pages and notifications, and towards *not* repeating for runner actions. Claiming a `page_deliveries` or `notifications` row sets `sending` and `next_attempt_at = now + 2 minutes`, longer than any send timeout. A row still `sending` after that is due again.

**Outbound connections** to configured addresses (monitors, channels, webhooks, MCP servers, Git repositories, publish targets) are made only through `outbound`.

- Redirects are followed only to the same scheme, host and port. HTTP monitors may follow others, without the configured headers once the host changes. A redirect from https to http is refused, except for a monitor that sends neither headers nor a login.
- A channel owned by someone who isn't an admin, and one that belongs to an app, whoever owns it, can't reach loopback, link-local, private, unspecified or multicast addresses unless the host is listed in `FIRSTLINE_OUTBOUND_ALLOW`. The check is on the resolved IP at the moment of dialling.
- For channels with a server address the user typed, `last_error` and test results hold a status code or transport error, never response content.

## 3. Data model

`internal/store/migrations/*.sql` is the schema. What SQL can't do on both databases is a step in Go that runs after the file, in the same transaction. Migration 0009 has one that hashes the IDs of jobs in Healthchecks. The points that matter most:

- `checks` hold the current state of every monitored thing. `alerts` are the log of what sources said. Only `received_at` changes, when a source sends the same one again. Each keeps up to 64 KiB of the request it came in, or only its own entry when the request carried several. `check_rules` map new checks to components before anything breaks.
- `incidents.number` is the human-facing number. `active_since` is when it opened or last reopened. `timeline` is append-only.
- `audit.object_name` is what people called the object when it happened, so an entry still makes sense after a rename or deletion. It's empty for what has no name.
- `tool_calls` is the audit log of every action anyone took through a tool, including approvals. A [suggested rule](#suggested-rules) is one of its rows too.
- `events` is the outbox behind live updates and wake-ups. It is pruned after 7 days. Inside a transaction events are queued and inserted just before commit, so their order is the commit order. `cursors` remember how far each durable reader got.
- `devices` says about a channel of the kind `webpush` what's at its end: when something last arrived there, for an app its key as a hash, its platform and its version, and whether it was Firstline that switched the channel off (`expired`), because only then may a new address switch it on again. The row goes when the channel gets another address by hand, because that's another device. `pairings` holds the hashes of codes that are shown now.
- Secrets (channel credentials, API keys, repository credentials, MCP headers) are sealed with `secretbox` in `*_enc` columns, with the row's own ID as context. Tokens that only need comparing are stored as SHA-256.
- Generated secrets are made with `Secrets.Ensure`, never with a plain write, so every replica gets the same value: `runner_signing_key` (Ed25519, the key runners pin), `vapid_private_key`, `setup_token` and `passkey_key`. The secrets API doesn't list, change or delete them.
- `managed = true` marks rows that came from config files. The API refuses edits except for the account fields described in section 13. Files that define nothing or take away the last admin who can sign in are refused. Sources and monitors that were part of an incident are disabled when they leave the files, never deleted.

**Memories.** Migration 0002 adds `memories` and directed `memory_links`. One target column references a memory, incident or runbook. Deletion removes the corresponding links. Component slugs work as they do for runbooks. The source incident is separate from explicit links. A version covers edits and outgoing links. Usage changes only the count and last use time.

`Store.WriteMemory` joins the caller's transaction. A Postgres advisory lock serializes admissions and edits. A partial unique index covers active titles with case and whitespace normalized. A run gets ten creations, counted from audit entries even after deletion. The 2,000 active limit applies after any superseded memories retire, to everyone but signed-in people. A `supersedes` link takes the target's version, as retiring it does; only a signed-in person may leave that out. A memory names at most 50 components, so one always fits in what `recall` can return. Each change commits with its audit entry and a `memory.changed` event. The entry holds the memory before and after, and the links that came or went with it.

Viewers read `/api/v1/memories`. Responders create with POST, edit with PUT, and POST to `/{id}/confirm` or `/{id}/retire`. Existing objects require the version in the body or, for DELETE, the query. Only signed-in people confirm. List filters are `status`, `component`, `kind` and `words`. Use the last ID as `before` with the same filters and `limit`. That memory may have been confirmed or retired since. If it was deleted, or no longer matches the words, the answer is 409 and the caller starts again. By default retired entries are hidden. Detail includes incoming and outgoing links. The list and `recall` search fetch contradictions in one query per page. Each entry in `contradictions` gives the other active memory's ID and title, even outside the filters. When `incoming` is true, that memory contradicts this one. Confirmed ones come first. An empty list may be omitted.

When a `recall` answer would exceed the tool's size limit, it sets `more` and leaves out what runs wrote before anything a person confirmed: first the unconfirmed memories with their links, then the ends of long lists of contradictions, down to five for each memory, then the rest of the unconfirmed contradictions. Only then does a confirmed memory go, and the ones that stay show contradictions in the room that leaves, confirmed ones first. So an answer that fits doesn't lose anything confirmed when notes that disagree are added. Every link in the answer has its target's record, or its title in `targets`. An unconfirmed neighbour is there as a whole, with its label, or not at all.

**Plugins.** `plugins` has the file as it came, its digest and a sealed grant: the digest again, the lines that were agreed to, by whom and when, and which stored secret and value each field has. The digest of the file is compared with the grant's whenever the file is used, so somebody who can write to the database without the key can't swap both. `before_file` and `before_grant_enc` are for going back once.

`plugin_items` links each copy to what it was made from. A copy is an ordinary request, monitor, runbook, check rule or tool server, and its own table doesn't know the plugin. The API adds `plugin`, and `paused` while the plugin is off. Two digests tell what happened since: `sha256` of the copy as it was made, so a change here is seen, and `source_sha256` of the item in the file, so a change by an update is seen. `previous` is about going back. After an update every row has one, with both digests as they were, what was replaced, or that the update brought it. One that's added later has none, so going back leaves it. What the installer decides, such as `ask`, a runner, a component or a class, isn't a change. A row goes when its copy is deleted, and when config files take the copy over. Requests go by their name, and a saved list of them has no other ID. So one that stands at the same place under a new name, in a list of the same length, counts as renamed, and its row follows.

What's paused doesn't count anywhere: rules are passed over (`CheckRule.Matches`), runbooks and tool servers say so with `Counts`, and a request isn't offered and isn't sent, even if its call was approved before the plugin was switched off. An app report whose request is paused goes unknown on its next run. Its own switch stays as it was. A runbook with `draft` doesn't count either, and no line from the experience can go into it until somebody takes it over.

`plugin/file` holds the types that authors write, apart from Firstline's own, because the file is a public format. `testdata/1` has files that every later release has to take, and those with code are in `testdata/1/code`. Add one for each new part of the format, and never change one.

**Previewing configuration.** `firstline apply --dry-run` writes nothing. It refuses a database whose schema is behind or ahead of this binary, and creates neither a database nor a key. All changes in the preview roll back. It doesn't try the login of a secret store, and says so when it would add or change one.

**Source limits.** Under the source lock, intake admits up to 5,000 distinct checks per external source. Existing keys keep working. Dropped keys set a persistent source warning, logged once until a check is deleted or a new key is admitted without drops. A dropped request still counts as hearing from the source. HTTP returns 422 only if the limit dropped every alert.

**Watching configuration.** The server reads the directory at startup and every second after that. An edit must survive two consecutive reads. Every 30 seconds the watcher also checks for database changes behind the files and retries refused files, since a missing runner may have enrolled. Only a difference in managed values or ownership causes writes, events or an apply log. A failed apply leaves the last good configuration in place. Each distinct current problem is logged once and shown to admins in `getOverview.configProblem`. The field is empty for everyone else and clears on success. When the problem admins see in `configProblem` appears, changes or clears, `settings.changed` is published as well, without saying why, so open consoles look again.

## 4. Status

Component status, worst first: `outage`, `degraded`, `maintenance`, `operational`.

The projector computes a component's status as:

1. its `override_status`, if set;
2. otherwise `maintenance`, if it or anything it depends on is in an active maintenance window that covers it;
3. otherwise the worst of its due checks (section 5) and the impacts set by hand on it in open incidents;
4. otherwise `operational`.

A change closes the open row in `status_intervals` and opens another, in one transaction with the component update. Uptime is `1 - outage time / (window - maintenance time)`. Degraded time colours the bar but doesn't reduce uptime.

**Starting maintenance by hand.** `POST /maintenance/{id}/start` moves a scheduled window to now and keeps its planned duration. An optional `endsAt` in the request body sets a different end time, which must be in the future. The new times, active status and projection commit together. The automatic start keeps the scheduled end.

## 5. Correlation

**First contact.** The first accepted message from a source sets `last_seen_at` and publishes `settings.changed` with the source ID in the same transaction. This includes a test message with no alert. Later receipts do not publish that event.

**Mapping.** When a check is first seen, in the same transaction as its signal, the first row of `check_rules` whose source, name glob and label globs all match sets its component, impact, grace and mute. Empty matchers match anything. Changing the rules applies them again to every check that isn't `configured` or `managed`. Editing a check by hand sets `configured`. Until then a check takes its source's current name. A check's effective impact is its own `impact`, else `reported_impact`, which every firing signal updates.

Rules from config files run first. `PUT /check-rules` replaces only console rules in the order supplied, ignores entries with managed IDs and returns the whole ordered list. Check rules and runbooks use `domain.Glob` on check names, ignoring case and letting `*` match across slashes.

**Incident impact.** `incident_components.impact` is the worst impact of the attached checks that count on that component, or `none` if none count. A person or the responder can also set a floor in `manual_impact`. Setting it to `none` removes it (null). Checks never change it. `IncidentComponent.EffectiveImpact()` takes the worse of the two. This is the impact used for status and uptime, grouping, severity, names, titles and public text. Incident JSON exposes it as `impact`, with the two inputs in `checkImpact` and `manualImpact`. A component that has recovered counts by `worst_impact` instead in the responder's view of the incident, and for subscribers to that component, who hear how the incident ends.

**Counting.** A check *counts* while it is `firing`, isn't muted and its effective impact isn't `none`. Only checks that count affect component status, incidents or severity. Disabling a source or monitor sets its checks to `unknown`, which isn't firing.

**Due.** `Check.DueAt` is the one definition, used by the projector and the correlator. `bad_since` is when the current bad spell began: when a check starts firing it's set to the signal's time, unless the `ok` spell that just ended was shorter than the check's grace, in which case the old value stays, so a flapping check still comes due.

- A check that doesn't count, or is suppressed, is never due.
- A check attached to an incident, or that started firing within `correlation.reopenSeconds` (default 900) of its last incident resolving, is due at `state_since`.
- Otherwise it's due at the later of `bad_since` and `suppressed_until`, plus its own grace or `correlation.graceSeconds` (default 60).

**Repeats.** A signal whose idempotency key is already logged adds no alert. If that alert is still the newest one for its check, its state is applied to the check again. Otherwise only its `received_at` is noted, so a late duplicate can't undo a recovery. A check that someone cleared while its source said that it fires is different: any alert that says so again brings it back, however old. So a source that repeats itself brings back a check someone cleared too early. Built-in monitors call `Record` with their current state on every run, using one idempotency key per run of the same state. An untimed signal counts as newer than anything logged. It reuses the last key for the same state and gets a fresh key on each transition. Alertmanager and Grafana use this rule for both firing and resolved alerts. They can fire again with the original `startsAt` after a disconnect. The summary keeps that start time for readers. Healthchecks uses `now`, Kuma the heartbeat time and Netdata the alarm event time. Map a generic webhook's `time` to a distinct event time or leave it empty for untimed transitions. `check.changed` is published only when something about the check changed, so repeats wake nobody.

**Locks.** Section 2 gives the order. Intake, incidents and the correlator all meet at the checks. An edit, from the console or from files, writes its own rows before it refreshes incidents. So it starts by taking everything it can reach (`Store.LockForEdit`): monitors, sources, checks, openings, open incidents and the projector's lock. Otherwise someone working on an incident could lose a deadlock to it, and only the edit would be retried. The lock for openings keeps out incidents that the edit would find later and hasn't taken. Planning maintenance takes the projector's lock before it writes rows that refer to components.

Each tick, on the leader, in one pass:

1. Reconcile checks already attached to open incidents before grouping new ones. A cleared check that counts again goes back to its own incident through `AttachChecks`, which clears `stable_since` and moves `monitoring` to `investigating`. Recompute the check impact when a check moves, starts or stops counting, or changes impact in either direction. Skip checks that don't count and those already attached when forming new groups.
2. If the check's component, or anything upstream of it, is in active maintenance, set `suppressed_by` and skip. When the window ends, lift it and set `suppressed_until`.
3. Process due checks upstream-first, so a host's own check opens the incident that its services then join.
4. Attach to the first match. Rules 1 to 3 ignore incident components whose `recovered_at` is more than `correlation.reopenSeconds` ago. An outage counts here until `correlation.reopenSeconds` after it ended (`outage_ended_at`), whether the component recovered or is still degraded, and whichever check or person said so. Where a version before it, or a leader of one during an upgrade, left that empty, the outage ended when the component recovered or, if it hasn't, when it joined. A host that reboots often comes back degraded, and what fails on it then belongs to the same incident. Only matching goes by this: impacts, severity, the public page and resolution go by what's true now.
   1. an open incident containing the same component;
   2. an open incident containing something upstream of the component, if that upstream component is in an outage there, or was within `correlation.reopenSeconds`, or the incident opened within `correlation.groupSeconds` (default 300);
   3. an open incident containing something downstream of it, under the same condition (the check names the root cause; it becomes the root component);
   4. an open incident, opened within `correlation.groupSeconds`, whose component shares an upstream component with this one;
   5. an incident resolved within `correlation.reopenSeconds` that contained this check: reopen it;
   6. otherwise open a new incident.
5. Checks with no component open internal incidents unless `correlation.unmapped` is `ignore`. They group only by source and time window. Those that Firstline makes by itself ([Monitors](#monitors)) group only with the same kind, so a certificate never joins an incident about a runner. The overview counts unmapped checks that could open such incidents if they fired, excluding muted checks and those with effective impact `none`. The count is zero when unmapped checks are ignored.

**Recovery.** Each tick works from the current state of every open incident. Checks stay attached until resolution. `incident_checks.cleared_at` is set while a check doesn't count and cleared when it counts again. Deleting or moving a check removes its contribution to the old component. The component recovers (`recovered_at`) only when its effective impact reaches `none`. If a worse check clears, the hand-set floor still applies.

When an automatic incident has no uncleared checks, `ClearChecks` sets `stable_since` and moves it to `monitoring`. It resolves after `correlation.resolveSeconds` (default 300) unless a human owns it, `hold_resolve` is set, its run is `working`, it has an open question or pending approval, or any component still has a hand-set impact. When that impact alone prevents resolution, the timeline explains why once per stable period. Clearing the last floor lets the original stability timer stand.

**Edits during an incident.** Config-file apply and API edits refresh affected open incidents and project status in the editing transaction. Moving a check to another component corrects the incident. If no other check that has counted in this incident, before a reopening included, and no hand-set floor supports the old component, remove it, record why, and transfer its place as likely cause, marked or not, and its status history to the new component. Subscribers to the old component still hear how the incident ends. Otherwise the old component keeps its history and any floor. A rules reset through `PATCH /checks` returns the checks after the rules have run. The console can delete a component and its history, which unmaps its checks, unless another component depends on it or maintenance is planned or under way for it. Config files instead release a component with history to the console. If its escalation policy leaves the files in the same apply, the component goes back to the default. Re-evaluate automatic visibility and severity against the remaining components. Render current public names and generated titles from the current definitions. Earlier updates keep their original wording.

**Severity.** `domain.SeverityFor` uses effective impact. An outage of a critical component or at least five public components is `critical`. Any other public outage is `major`. Otherwise severity is `minor`. Automatic changes only raise severity and respect `severity_locked`.

**Title.** `domain.AutomaticTitle` names an automatic incident after its likely cause and what that takes down: "Atlas is down, affecting Photos, Mail and 5 others". It's rendered again as components join, the cause changes or a component is renamed, until someone names the incident, which sets `title_locked`. Sending the title it already has locks that one.

**Public face.** An incident is public when any of its components is public, unless someone changed it by hand. Public text never contains alert text, internal component names, hosts or addresses. When an automatic incident becomes public and has no public update yet, `incident.Service` posts the first one in the same transaction, whether it became public on opening or because a public component joined. The text comes from its status and the names of its public components alone: "We're investigating a problem with Photos." `public_title` is stored only when a person or the responder sets it. Empty means it's rendered by `domain.PublicTitle`, from the components affected now ("Photos is unavailable") or, once none is, from `worst_impact`, which remembers the worst each one got ("Photos was unavailable"), which every public surface uses; none of them ever falls back to `title`.

The status page says how long an incident lasted without the time it spent resolved before a reopening. An open incident that has recovered, with no component affected and no impact set by hand, shows as working, like the front page, and isn't used to explain a later outage of the same component. The history lists maintenance by when the work began, not when it was due.

## 6. Incidents

`triggered -> investigating -> identified -> monitoring -> resolved`. Any open state can move to any other open state or to resolved. `resolved` goes back to `investigating` only through reopen. Publicly, `triggered` reads as "Investigating".

`incident.Service` is the only writer. Each method changes the row, appends to the timeline and publishes an event in one transaction. It holds the row while it decides, so changes queue and never clash. A caller that decided on an earlier version passes it and gets `ErrConflict` if the incident moved on; automatic `resolved` changes do. Section 2 gives the order of its locks.

**Merging.** `POST /api/v1/incidents/{id}/merge` takes `into` (an incident number) and `reason`. One retrying transaction locks both incidents in ID order, moves the checks, combines component history and hands over the work. For a tool call, both incidents must have been open since the request. The source keeps its history with status `resolved` and a `merged_into` link. It emits `incident.merged` instead of `incident.resolved`. Links follow the chain to the last incident.

Pages stay on their incident. The pager cancels the source's unanswered page before the source closes. After both incidents are saved, it asks again for outstanding requests under the remaining incident's policy, still in the same transaction. A failure rolls back the merge. A live page with deliveries or a different policy ends as exhausted, also when the next tick finds a severity that the merge brought. The new page takes over its reasons and urgency and starts at the first step. An unsent page on the same policy can take the new request directly.

`POST /api/v1/incidents/{id}/separate` takes a reason and uses `incident_checks.merged_from` to return the checks still held by the direct destination. Their clear times restore the component history. The remaining incident keeps a resolution hold if its own settings or another merged incident still require one.

**Resolving.** Explicit resolution clears all hand-set impacts. The resolution entry records the floors it cleared. Resolution ends all remaining impacts. Reopening restores just those floors, unless it was checks that reopened it. In the same transaction it detaches every check. On each check, `checks.incident_id` becomes null and `incident_checks.cleared_at` is set. Only a signed-in user can mark firing checks as incorrect by listing their IDs in `clearChecks` on the status request. If any attached check counts and is missing from that list, resolution returns `ErrConflict` naming the remaining checks and changes nothing. The responder, tokens and the system cannot override any check here. On success the listed attached checks that still count become `unknown` with `state_since` set to now, and the timeline records who cleared them. Only a new firing signal opens or reopens an incident after that.

**Clearing.** `ForgetCheck` does the same to one check of an open incident, for a source that can't say that its alarm is over. The check becomes `unknown` and its place in the incident is cleared, and then the rest of `ClearChecks` runs in the same transaction: impacts, `stable_since` and `monitoring`. The entry has the kind `recovery`, the responder as its actor, the evidence as its body, and `from` and `to` in its data, like that of a check marked as incorrect. `TimelineEntry.Dismissed` tells both from a recovery.

Only the `clear_check` tool calls it. The tool holds the checks and the incident first, as everything that changes them does, so an alert either comes before its limits are checked or counts afterwards. It takes the checks once more after the incident, because one can have joined in between. The source's last report is `last_seen_at` or, if that's later, the last `received_at` of its firing alerts, because a message can be held up on the way or repeat an older one. Pruning keeps that alert for as long as the check fires. The look has to end after that and before the call was made. An approved call is held to the time it was asked for, so an alert since then ends it. Whether the responder has cleared the check before comes from the timeline: of this incident and those merged into it, and of all others since this one opened, because it can have been part of one of them until a person separated the two. When policy asks a person, the limits are checked before anybody is paged, and again when the call runs.

Firstline itself only speaks of a recovery when a source reported one. While an attached check stopped counting in a state other than `ok`, because it was cleared or muted or nobody watches it any more, the timeline says that its component is no longer affected, and the automatic public update that the problem isn't seen any more. `unproven` on a component says the same to whoever reads the incident later. It's worked out from the last state in `incident_check_states`, which stays as it was when the check moves on to another incident.

Resolving ends whatever was waiting on the incident. Each owner closes its own rows on its next tick, from state, so a missed event does no harm:

- paging cancels live pages and raises nothing more for the incident, reminders included;
- the responder withdraws open questions asked before the resolution, even if the incident has reopened by then, and ends the run as `done`. Quiet questions stay, but not notes, whose only answer is `Noted`;
- tools cancels pending approvals. The `resolve_incident` tool checks first under `LockToolCalls`, locking pending calls in ID order before the checks and incident. It refuses while any wait unless `withdraw_requests` is true, in which case their withdrawal commits with resolution.

**What only people can do.** A user setting severity, including on opening, locks it. Only a user may change it after that, except that a merge raises it to at least the higher severity and keeps the lock. Other actors receive `ErrConflict` naming the user who locked it and asking them to contact that user. Without a lock, non-users can change severity down to the current `domain.SeverityFor` floor and never set the lock. The responder's `set_component_status` tool calls `SetComponentImpact` and never writes `components.override_status`.

Only a user can publish a postmortem or edit a public one. Publishing requires a public incident and otherwise returns `ErrConflict` with a reason. Making an incident internal also makes its postmortem internal in the same transaction. Publishing the incident again leaves the postmortem internal.

**Updates are public text.** `PostUpdate` on an incident that isn't public returns `ErrConflict`, and a `PublicBody` given while it isn't public is written to the timeline as a note instead. Nothing written while an incident was internal is published when it becomes public. What Firstline posts by itself has to be true when it's posted: it doesn't announce a recovery while any component, including an internal one, still has an impact set by hand, and when a check takes an incident back out of `monitoring`, and that's the last thing the public read, it says so. It announces a recovery only once per opening, so a flapping check doesn't post again and again.

**Owner** is `none`, `agent` or a user. Taking ownership as a human stops automatic resolution and puts the responder and tokens in observe mode. Actions then need approval unless already granted, and a denial still stands (section 8). Disabling or deleting the account releases its open incidents and records the reason on each timeline in the same transaction.

## 7. Paging

A **page** is one attempt to get a human for one incident. An incident has at most one live page: a second request adds its reason to the live one, and raises its urgency if higher. The live page is always the newest, so a page's time is read under the incident's lock and is never before `active_since` or the page before it.

Pages are raised by:

- the responder (`ask_human`, `page_human`, or an action that needs approval);
- the responder being unavailable, failing or hitting a limit;
- an incident whose severity is at or above `paging.onOpenSeverity`, whether it opened, reopened or rose to that level. The default, `auto`, means `critical` when this opening has a live run or qualifies for a run on the next responder tick, and `major` otherwise. A run still queued for its first turn counts for five minutes. After that people are paged, and the run keeps its place. Explicit `minor`, `major`, `critical` and `never` choices apply regardless of readiness;
- an incident still open `paging.unresolvedMinutes` (default 60, 0 turns it off) after `active_since`, or after a user last did something about it.

The paging tick decides the last two from state, looking only at page reasons with `at >= active_since`: a `severity` page is due when none of them is a `severity` reason for the current severity or a higher one, and an `unresolved` page is due when none of them is `unresolved`.

**Urgency.** `urgent` pages ignore hours. A page is urgent when an always-page rule matches: severity at or above `paging.alwaysSeverity` (default `critical`), or an affected component is marked `alwaysPage`. The responder can ask for urgent, with a reason, which is logged. Each tick works urgency out again for every live page, held or active, from the incident's current severity and components. It only goes up.

**Hours.** Each user has a time zone and weekly windows. No windows means always in hours. For a normal page:

- targets in hours are paged; targets out of hours are skipped;
- if nobody in any step is in hours, the page is held until the first of them is, and the timeline says so. For a rota that means whoever is on call by then.
- a page held partway through a round carries on from that step. If only people from earlier steps are in hours by then, the round starts again as `round + 1`, without spending one.

**Escalation.** A policy is steps of targets (users or rotas) with a wait, repeated `repeat` times. Rotas are resolved when a step starts. At each step every enabled channel of every target is sent to. No acknowledgement within the wait moves to the next step. Every channel gets at least one try, but a delivery still being retried doesn't hold the next step back: it's dropped when the next message is queued. While nobody else is left to tell, because the page would end or be held, the retries go on.

- `round` only ever grows, so a delivery key is never reused. A page starts with `rounds_left = repeat`. Finishing a round takes one off and, unless that was the last, starts again at the first step with `round + 1`.
- Raising urgency drops unsent deliveries, makes the page `active`, sets `rounds_left` back to `repeat`, and starts at the first step with `round + 1` straight away.
- When the rounds run out the page is `exhausted`, which is logged and shown in the console. If it's still the incident's newest page 30 minutes after it ended, and the incident is open, the tick raises a new page. Whatever raises the next page, before or after that, it takes over the exhausted page's reasons and at least its urgency, because nobody has answered them.
- A new page takes the escalation policy of the incident's likely cause, else the default. The cause is the component marked `root`, or the first one when none is, as in the title. A held or active page keeps its policy whatever happens to the cause, the urgency or the default. The next page chooses again. A policy that a component or a live page uses can't be deleted, and neither can a rota that a policy uses.
- `GET /oncall` gives two counts for each person: `channels` for what an ordinary page can use, and `urgentChannels` for all that are enabled.
- With no component policy and no default policy, the policy is one step: every enabled admin, 5 minutes, 2 rounds.

- A page after an acknowledged one starts with whoever acknowledged, as step -1. The policy's own steps don't tell them again in that round, unless something was added since.

**Asked in the chat first.** Whoever has just dealt with an incident doesn't need a page to acknowledge for each thing the responder asks next. A new page for only questions and approvals holds back if somebody can hear them in a chat (`attended.go`):

- They did something about the incident within the last hour of this opening: a timeline entry by that user.
- They may answer it, and for a call that only an admin can approve they're an admin. Unless it's urgent, they're in hours.
- One of their chats has the incident's card. In a group they have linked their account.
- All replicas run the same version, because an older one would post without a sound.
- It doesn't take over anything from an exhausted page.

The page is then `active` in round 0 with `next_at` set and no deliveries, which no other page is, and that person is its lead. The first of their chats posts the request with `Loud`, so that post makes the sound, and mentions them in a group. The row `heard:<request>` in `chat_posts` says that it did. The page goes out at `next_at`, to them first: after `paging.remindMinutes`, or the first step's wait if it's urgent, but never after more than 30 minutes, because an approval expires after an hour. It goes out at once if:

- the chat didn't ask aloud for something open within two minutes. A post that was already on its way when the page began makes no sound;
- the lead can't answer any more: another role, out of hours, or no chat;
- anything else than a question or an approval comes up, or the page becomes urgent.

Once all is answered it's cancelled like any other page.

A question that waits for an action to settle isn't in the chat until that's over, because a post can only make its sound when it's new.

**Levels.** Every page goes out at a provider's loudest level, except one that isn't urgent and reaches somebody within their hours. Those have to leave some time of the week free: without hours, or with some that cover everything, it can be that person's night. Then it's as loud as an urgent page. The provider sees `CanWait` only when a lower level is right, so an adapter that ignores it is loud.

**Notices** (`paging.Notices`) are messages about a person's own phone. They have a loop beside the paging tick, so they can't hold up a page, and no page, delivery or timeline.

- `POST /channels/{id}/night-test` sets `channels.night_test_at` two hours ahead. The leader sends the test when it's due, tries again for five minutes unless the provider refuses, and clears the time once it's over. It goes out at least once: a change of leader in the middle can send it twice.
- A sign-in on a phone or tablet that ends within 7 days, and again within 2, is announced to its owner through every enabled channel that isn't for urgent pages only, a phone call or a group. That's in their hours, or between 9:00 and 21:00 without any. `sessions.warned_at` is set before anything is sent, so it goes out at most once. Nobody hears of a sign-in when the same kind of browser has a newer one.

**Timeline.** Record the request before any hold. An approval request gets one entry naming the action and runner, linked to both the call and the page. A hold gives the next local time and time zone. Group successful deliveries by person and channel name in one entry per page, round and step. Acknowledgement says who saw the page and how they responded. It doesn't change the owner. Exhaustion says nobody answered.

`GET /waiting` and the overview include held and active pages and the newest exhausted page until another page takes over. Each page carries its status and the deliveries of its current round. Only pages from the current opening of an open incident appear.

**Acknowledgement** stops escalation, marks deliveries acknowledged and tells the responder who is there. It comes from the console, a signed link (the GET shows a button, the POST acknowledges, so link previews can't), or the provider. ntfy and the console's service worker send that POST themselves. Any website may read the answer, so that ntfy's web app can say whether it worked: the link is the credential, and no cookie counts there.

Firstline polls Pushover receipts while the newest page is waiting. The paging tick asks at least every ten seconds, with at least five seconds between requests for a receipt. Only Twilio uses callbacks. Its messages also carry the signed link.

**Incident chats.** The leader runs `internal/chat` alongside paging. A saved, enabled chat or a pending link keeps one connection per bot active, always an outgoing one: a long poll, or a WebSocket that the app holds open. The readers sleep until the bus says that a channel or a link changed, and look by themselves once a minute. An acknowledgement can end paging while the incident stays open. The reader claims each update in the transaction that applies the action. For an app with a queue, such as Telegram, that advances the bot's cursor, and a stale cursor is ignored after a day. For an app that brings events with IDs it adds a row to `chat_seen`, which keeps them for two days. Rejected updates are consumed without keeping partial domain writes. Network calls happen outside this transaction, and what has to be said about a press is sent beside the reader, so a slow reply doesn't keep the next press waiting. A press belongs to the room its message was posted for, which in a shared group can be another person's channel. A press on a page needs only its button, because it can arrive before the page's delivery is recorded. In a group that nobody has linked, it counts as the person who was paged there.

An app that holds a connection keeps nothing for later, so more is needed there. What comes in waits in memory for its turn, so the connection is always being read. The app has a deadline for hearing that a press arrived. Firstline confirms it once its effects are stored, or shortly before that deadline if something else takes long. If they can't be stored it doesn't confirm, and the person hears that it didn't work. After a drop the reader connects again at once, or after two seconds to a minute when the last connection didn't last. If somebody had to change something in the app before it let the bot in, the channel's page stops saying so then. A row in `cursors` that starts with `heard:` says when somebody last listened. The next connection, perhaps from another replica, gets that time and up to twenty places where people could have written since: the chats and the threads of the newest incidents. The adapter looks those up and passes on what it finds with the same IDs, so whatever also came in by itself counts once. Presses aren't looked up, because the app told whoever pressed that it failed. The buttons still work. Cards need nothing after a gap, because each pass compares them with the database. When the leader's term ends, the reader stops, confirms what it has, hangs up within a second and only then lets go.

A successful delivery records which destination should follow the incident. Changing just the switches keeps that association. A new token or address cannot inherit it. A channel with `Preferences().EveryIncident` on follows the others too: `chat_follows` holds since when, and it gets what's open or was resolved after that. Turning it off stops new ones, and a card that's there is still kept in step. What waits for somebody is posted first, then what somebody was paged for or has, each newest first. Whatever needs nobody takes turns after that, also when the app refuses it, and isn't pinned. Opening its topic takes a turn like a message. So it can't hold up an approval, and while nothing waits for an answer it still gets one post in six. The chat loop gathers bus events for a second, compares the room with stored fingerprints and sends up to six changed items per pass. Each chat is brought up to date beside the others, so a slow one holds up nobody. It goes on until nothing is new, and takes up its present settings at least every fifteen seconds. When it posted nothing in that time, it waits for the next pass. No chat is worked on twice at the same time. Messages of old pages come last. People who share a group have one topic and one card for an incident there, which the channel that posted first keeps. That's the one paged first, or one with every incident on. The returned message and thread IDs are stored. A periodic pass refreshes drafts and restores expired confirmations. Each bot has an independent reader. Changing its channels cancels the outstanding poll before the replacement starts. Card edits can skip intermediate states. An app without editing gets a new message when something important changes. The bot API cannot atomically commit a send with a database write. A crash in between can leave an extra outbound message. Its unknown buttons cannot authorise an action.

Every send reads the channel once more first, so nothing goes to a room after it was switched off, replaced or linked to another account. A refresh leaves an approval alone while it asks for confirmation. A confirmation to take over or resolve only counts while the incident has the same owner and is the same outage. A draft only shows work in progress. Nothing waits for it, and its errors are ignored. A post that's being sent is seen through when Firstline stops, so it isn't sent twice. A failure that can pass by itself shows on the channel's page after a minute, and goes away when the chat works again. One post that the app refuses doesn't hold up the others. One that can't be edited any more is sent again only if it's the card of an open incident or has buttons to press. When a topic is gone, the adapter returns `channels.ErrNoThread` and the incident gets a new topic and card. In some apps a thread hangs from the card instead. Then only what was in the thread is posted again, in a new thread, or as replies to the card if the app refuses one. If the card itself is gone, everything starts over with a new one.

Chats follow an incident for a day after it resolves, for 30 days while a quiet question is open, and for as long as a [suggested rule](#suggested-rules) waits, up to its 14 days and a day more to say what came of it. Its card then gets those questions, their answers and what the review saved. Outcomes and corrections go to the message of the approved action. These are all edits. A card that would be too long drops its folded parts first, so the questions stay whole. A page doesn't mention a question that its reader already has in a chat, which `chat_posts` tells. That only counts if a page led there, because a question is easy to miss where everything came without a sound. It also leaves out a question of its own incident if the same page goes to one of their chats, because the chat asks it.

A suggested rule is an item of its own, `rule:<call>`, posted without a sound after everything else. Its buttons have verbs of their own, because those of an approval are for a call that waits. Approving takes a second press by the same person within a minute, for a digest of all that's shown and of the suggestion's version. The press that answers takes the lock for edits, which comes before any other, so the reader looks up what a button stands for before it starts the transaction. In a chat with `Features().Rings` each message makes a sound, so there the rule goes on the card, with a link to the console.

`channels.Pacer` keeps the limits that the adapter gives it, for each chat and for the bot. For Telegram that's one message a second in a private chat or every three in a group, and just under thirty a second across all. Pages go first, then answers to a press, then refreshes. After a 429 nothing is sent to that chat until its `Retry-After` is over, except pages and an answer to a press. A page only waits when it was a page that got the 429. An app can also limit changes by themselves, as Slack does, or those to one old message, as Discord does. So a message that can't change yet holds up nothing else in its room, and a later pass tries it again.

The paging tick cancels repeats at providers that support it, for every delivery that has a `provider_ref` and is `acked` or belongs to a page that's acked, cancelled, or exhausted and replaced by a newer one, then clears `provider_ref`. It also clears it once the repeats have run out (an hour), after a last look if the page is still waiting, and when Pushover refuses a poll or a cancellation, because Pushover blocks callers that repeat what it refused. A sender always records `provider_ref`, and records the delivery as `acked` if the page was acknowledged while it was sending.

A channel used by a held or active page, or the newest exhausted page still waiting for an answer, cannot be deleted or have its credentials replaced. This also applies to file changes and deletion of the owner. The conflict asks the person to acknowledge the page first. A Pushover receipt keeps its cancellation token sealed against the delivery ID until the receipt is cleared, so removing the channel after acknowledgement cannot strand a repeat. Deleting the owner waits for the receipt to clear because that deletion removes the delivery.

An acknowledgement buys `paging.remindMinutes` (default 30, 0 turns this off), counted from the later of the acknowledgement and the last timeline entry by a user. After that the tick sets `reminded_at` on the acknowledged page, even if there's a newer one, and raises a new page if either is true:

- the page was urgent, and the incident is open and not `monitoring` (reason `unresolved`; the new page can be acknowledged and lapse in the same way);
- a question or approval it carried is still open (same reason and `refId`, once per question or approval).

`withdraw_question` closes an open question or quiet note of the responder on this incident, including one from a previous run. It competes with an answer on the same row and publishes the same question event. Paging checks `PageRequestsSettled` for either outcome.

**Questions in the middle of a fix.** `ask_human` passes `NotBefore`, two minutes after the last action ended or check recovered in the incident, unless the question is urgent or the incident has no checks. `Page` then only writes that time to `questions.page_at`. There's no page yet, so hours, leads, reminders and escalation apply as if the question were asked when the time comes. At that point the tick looks at the checks. If all of them have recovered, the question becomes quiet. Otherwise it pages, and what recovers later doesn't take that back. Every question has its own time, but anything that pages for the incident takes all of them along, and they don't wait any longer once the incident is urgent.

A question loses nothing by waiting. It pages at once if the incident has a live or exhausted page, which it joins or takes over from, or if `onCall` gives another answer than now for any minute from the end of the wait until ten minutes after the last step of the last round, a day at most. Otherwise the wait could push somebody's turn past the end of their hours. Reminders after an acknowledgement aren't part of that, because somebody has it by then. The ten minutes are for a look that comes late, such as after a restart. It doesn't wait either while live replicas run different versions, because the one that leads may not know about `page_at`.

When the incident's newest page with `created_at >= active_since` was acknowledged, the next page has a *lead*: the person who acknowledged it. It goes to them alone first, as step -1 with the first step's wait, then through the policy from step 0. Hours apply to the lead as to anyone. On a page with a lead, "the first step" is -1.

**Delivery.** A provider refusal fails the delivery immediately, just as if all retries had failed. This includes HTTP 4xx except 408, 425 and 429, an invalid token, an expired push subscription and a permanent SMTP refusal. Network failures, HTTP 5xx and the three temporary 4xx codes retry after 5, 10 and 20 seconds. On 429 a longer `Retry-After` (seconds or an HTTP date) extends that delay, but never past the step's wait, counted from when the step began, so the next person isn't kept waiting for longer. If every delivery of a step failed, the next step starts at once. A step with nobody to send to (no enabled channel, an empty rota) counts as failed. If nothing in a whole round was sent, nobody was told: `rounds_left` stays as it is, the timeline says so once per page, and the next round starts after 2 minutes.

**It arrived.** A browser or an app says that it has shown a message, with `POST /ack/{token}/arrived`. That sets `arrived_at` on the delivery and on the channel's device. A page to a phone that has reported before gets `arrive_by`, a minute after it was sent. A computer doesn't get one: it's off at night, so its silence is no news. `devices.phone` says which it is, from pairing or from the browser's name in a report. When that has passed for every delivery of the current step that has one, none of the step's deliveries has a report and none is still being sent or tried again, the next step starts then instead of at the end of the wait. The timeline says who the page may not have reached. That only happens when a later step of the round has somebody to page. A repeat never comes early, because the rounds would be used up sooner: after a step that came early, the last one waits until the round would have ended without that. So reports can't make anything later than without them, and a property test compares the two. Only the first report of a delivery counts. It clears `next_at`, and the tick works it out again.

**Apps.** [apps.md](apps.md) is the contract with both apps, the service worker and [the relay](relay.md). An app is a channel of the kind `webpush` whose device has a key. The key only works for that channel. An app may give its channel a new address at any time, also while a page waits, unlike people in the console: the app can only be at one address, so the page would otherwise go nowhere.

A message is cut to what its provider accepts, because a longer one is refused and nobody is told. Only the body is cut, so the links survive.

## 8. Tools, policy and approvals

Everything the responder does is a tool call through `tools.Service.Invoke`. There is no other path to a runner.

Tool classes: `platform` (bookkeeping inside Firstline), `read`, `operate` (restarts and other reversible nudges), `write` (changes data or configuration), `dangerous` (arbitrary commands).

`read_web_page` and `search_web` are server-side reads through `Invoke`, outside a database transaction. `settings.responder.web` defaults to true when absent. The registry checks the run's engine for `engines.Searcher`. It checks the address or query before recording it and again before sending it. The normalized `url` or trimmed `query` is the target for policy and limits. Redirects must pass policy too. Neither tool counts as a look at the system or evidence for review, and `suggest_rule` excludes both.

`internal/web` uses `outbound.Client` with `PublicOnly`. It converts HTML to text, masks it before selecting passages and reports byte offsets. Search uses a separate Claude Code process with only WebSearch, no MCP and no saved session, or Anthropic's server-side search in a Messages request. The search uses Haiku first and can fall back to the run's model. Only tool results supply links. The server adds search usage to the run even when the search fails.

The registry offers `repo_log`, `repo_show`, `repo_read` and `repo_search` as reads while any repository is connected. They run outside the transaction on both engines and over MCP. While only one is connected a caller can leave out `repository`. `Invoke` then fills in its name before validation and policy, so rules, the stored call and grants always see which one is read. The brief trusts the admin’s repository description like a runbook. Every tool result is plain text, masked before shortening and wrapped as untrusted data.

Each replica serializes access to each bare cache. Fetch only the configured branch with go-git upload-pack, with 20 seconds for the transfer and the work on it, and a 128 MiB pack limit. Add a pack only once it's complete, ends with its checksum and leaves room for its index within that limit. A file named after the settings records the commit and time of the last fetch. It's replaced in one step at the very end, so a fetch that fails or stops halfway changes nothing. When a cache reaches 20 packs or passes 128 MiB, fetch a fresh copy beside it and swap the two. The next call finishes a swap that was interrupted. No checkout, hooks, filters, LFS or submodule fetches. Use outbound HTTP without redirects or an outbound SSH connection with pinned host keys. Never reuse a cache for a different URL, branch or credential. Check hashes by walking the branch, including after a force push. A failed refresh leaves the last successful copy available with its age. A first fetch that fails leaves no copy. When a download is too large, the replica remembers the branch's newest commit and asks only for that until it changes, the settings point elsewhere or an hour has passed. Answers say why the copy is old.

The platform tools `recall`, `remember` and `update_memory` share the console store. Only API tokens can see or call `record_change`, which accepts the fields of `POST /changes`. Both `agent` and `admin` scopes work on `/mcp`.

**Names and addressing.**

- A runner tool is listed once under its bare name, such as `docker_restart`, however many runners offer it. A script is `script_<name>`. A tool of a connected MCP server is `<slug>__<tool>`.
- The registry requires `runner` for runner tools and lists the connected runners that offer each one. Actions require a `reason`. A run always uses its own incident. Other callers see an `incident` number, required for actions and tools that work on a particular incident such as `get_checks`. `get_checks` returns up to 50 checks, firing first and newest joins first within each group. For Firstline's own monitors it adds uptime, response time and a heartbeat's last five runs, with up to 1,500 characters of what each said. It applies an optional `state` filter before the zero-based `offset`. Other lookups, including `search_incidents` and read tools on runners or tool servers, can omit it. If a tool already has an argument with that name, the added one is prefixed `firstline_`.
- `Invoke` takes these out of the arguments and stores them in `runner_id`, `reason` and `incident_id`. `tool_calls.args`, policy patterns and grants see only the tool's own arguments.
- A connected server's tool has to list every argument in its schema's own `properties`. One that names more behind a top-level `$ref`, `allOf`, `anyOf` or `oneOf` is left out, because the model wouldn't see them.
- For a script offered by several runners, policy uses the class reported by the chosen runner. The listing shows the strictest. When their descriptions or arguments differ, it gives each runner's own in the description, with a schema that fits them all, and `Invoke` validates against the chosen runner's.
- `PolicyRequest.Target` is the value of the spec's `targetArg`, or empty when it has none. `maxPerIncident` counts per tool, runner and target, except for a rule that [stands in for a person](#rules-that-stand-in-for-a-person). The registry trims surrounding space from container and unit names, removes a leading slash from a container name, adds `.service` to a unit name without a unit type, such as `nginx` or `php8.2-fpm`, and cleans the path given to `read_file` and `list_dir`, before validation, policy, storage and dispatch. So every spelling the host reads as one target meets the same rule. The runner completes unit names again before it checks its own lists. A rule's `unit` pattern for a built-in runner tool and the runner's `units` may use either name. An argument called `unit` of a script or a connected server's tool is matched as it is. Kubernetes targets also distinguish namespace and kind. Only for the `kube_delete_pod` limit, strip the generated pod suffix so replacements count against the same workload, and name that workload when the limit asks. Patterns, the stored arguments and the call use the full pod name. The target of `run_command` is its script and its container. Space around the script and the kind of line breaks don't count.

**Invocation.** `Invoke` validates the arguments against the tool schema. A connected server's schema that uses references is the exception: only the names of its arguments are checked, because such a schema can take for ever to evaluate. In one transaction under the incident's tool-call lock it refuses a call from a run that has ended or from an earlier attempt, checks the run's action limit, asks policy and records the decision. On `allow` it runs the call after commit. On `deny` it returns the reason. On `ask` it stores the call as `pending_approval`, requests a page in the same transaction and tells the model to expect the result in a message. An error from `Invoke` means nothing ran. If the result of a call that did run can't be saved, the caller gets its ID and hears that it may have run, and the tick settles it.

A platform tool that only makes sense on an open incident holds the incident's checks and then the incident while it runs, so nobody can resolve it halfway.

`responder.maxActions` applies across the run, including calls in the same turn. Each approved, running, successful or failed action takes one place. Pending requests take none until `Decide` checks the same limit and approves them. A grant cannot override the limit. An excess action is recorded as denied. The caller hears that a person has been asked to take over if that many actions have finished, and otherwise to wait for the ones that are approved or running, because one of those may still be dropped. At zero the run can investigate until it asks to act. The orchestrator counts finished actions for handover and paging, so reaching the limit does not interrupt the last action.

**Rules** are ordered and the first match wins. A rule matches tool globs, classes, runner globs, component slugs and argument patterns, and gives an effect: `allow`, `ask`, `deny`. An empty argument pattern matches an argument that isn't given or is empty. With no match the answer is `allow` for `platform` and `read`, and `ask` for everything else. Default rules: platform and read tools allow; `operate` allow, 3 per incident per tool, runner and target; `write` ask; `dangerous` deny.

**Effective mode.** `Invoke` works it out for each call: `observe` while a user owns the incident, otherwise `settings.responder.mode` as it is now, for runs and API tokens alike. `responder_runs.mode` only records the mode at the start. `ToolCaller.Mode` is read by `Preview` and `List` and ignored by `Invoke`.

**Order.**

1. The rule's effect, or its `autonomousEffect` in autonomous mode.
2. For a call that takes a person (`PolicyRequest.MustAsk`), `allow` becomes `ask`, unless the rule pins it.
3. `maxPerIncident` turns `allow` into `ask`.
4. `observe` turns `allow` into `ask` for `operate`, `write` and `dangerous`.
5. An action that just ran and didn't help asks.
6. A matching grant turns `ask` into `allow`. Not for commands and repository changes.
7. For a signed-in user, `ask` becomes `allow`, because they would be approving themselves. Not for commands and repository changes. `ByRunning` marks that, and it takes [their passkey](#13-accounts) if they turned that on.

`deny` is final at every step. An `operate`, `write` or `dangerous` call by a run or token without an open incident is denied, because there is nothing to count, page or grant against.

**Approvals.** `domain.ToolCall` has the exact text of an approval. `ApprovalAction` renders the stored tool, class, runner name and every argument. `ApprovalClaim` labels the caller's `reason` separately as an unchecked claim by the responder or API client. Both escape control and bidirectional characters. Tools and the timeline use that same text. `words.Of` names the action in plain words for pages, phone calls, chats and the console, and a tool without words keeps its name. `store.Tried` is the one list of how exactly this call went before, in this incident and similar ones: at most three, newest first. Pages, chats and the console all show it. The console displays `approvalAction` and `approvalClaim` on pending calls. The approver and the responder also read how often the action ran on its target in the last day, in any incident. API clients don't. An approval runs the exact stored call.

- `Decide` records the answer and returns at once. It checks for expiry, resolution, reopening and a stopped run. Before approving, it checks policy, the action limit, the runner and the tool server or repository again. A stale decision returns `domain.Conflict` with a sentence the console can show, naming who already decided and how, or explaining what changed, including a revoked runner, an edited server or repository, or a tool whose class is no longer the recorded one, stricter or not.
- The approver may widen it to a **grant**: the same tool and runner, for this incident. `Decide` stores a pattern for every argument of the approved call. Arguments the approver gave no pattern get one that matches exactly the approved value. A call matches when it has the same set of arguments and each value matches its whole pattern, with non-strings compared as canonical JSON. A null `runner_id` matches only tools that have no runner. Grants never override `deny`.
- An approval expires 60 minutes after someone could first have seen it. `expires_at` stays null while the incident has a `held` page. The tools tick, which wakes on `page.changed`, sets it to now + 60 minutes once the incident has no held page. Asking again for the same tool, runner and arguments while a call is pending returns the pending call instead of creating another. If the tool has changed so that nobody can approve the pending call any more, it's cancelled, the responder is told and the new request takes its place.
- Pending approvals are cancelled when the incident resolves and when a person stops the run. The tools tick withdraws requests for changed or removed tools and repositories and for revoked runners, tells the run why and cancels a page with no other outstanding reason. Paging does the same when requests are settled in other ways: once every reason on a page is an approval or a question that has been decided, the page ends, with a timeline entry. Any other reason, such as severity, keeps it.
- A grant ends when its server is deleted or its URL, headers or tool classes change, or when the runner changes the script's command, description, arguments or class. One for a repository ends when a repository that it covers is connected, disconnected or replaced, or gets another name, URL, branch, credential or list of hidden files. Editing the description changes nothing. Policy checks before use and the tools tick records the withdrawal on the timeline of an open incident. Each repository call that a person allowed carries the version of the settings they allowed, and is refused if the settings it's about to read with are others.
- Only a signed-in user with the `responder` role or above can approve. API tokens and MCP callers can't. `ToolCall.NeedsAdmin` says which calls only an admin can approve: a proposed change, and a script that [gets a key for a single run](#a-key-for-a-single-run). `adminOnly` tells clients. A responder can still reject the script, but not decide on the change.

**Running.** `tools.Service` is also a Ticker. It claims `approved` calls with a conditional update to `running`, and runs each in its own goroutine on the leader's context. Every call that enters `running`, from `Invoke` too, sets `started_at` and `deadline_at` (start plus the tool's timeout). The last 10 seconds of that aren't the tool's: a runner has to stop it before then, and the hub waits the rest of the time for what it reports, in case the runner is reconnecting. The result of an approved call and the message telling the responder are written in one transaction that isn't cancelled with the caller. A `running` call past `deadline_at` is settled, never repeated: with the output of the `runner_calls` row of the same ID if that is `done`, otherwise as `failed` with "Firstline lost track of this call. It may have run, so check before repeating it." If it was an approved call, the responder is told either way.

**Switching off.** `firstline responder off` records the time in the `responder_command` setting, with every run that is live or has a call pending, approved or running, and every review in progress. Those stay stopped after `responder on`. `Store.HoldResponderSwitch` reads the switch and holds it until the transaction ends. Everything that starts something for a run calls it: starting the run, `Invoke`, `Decide`, a platform tool, the claim of a runner call, a call to a tool server once it's connected, and a named request once its secrets are read. On Postgres it's a shared advisory lock, and `responder off` and `on` take it exclusively, so nothing commits on an old reading.

`tool_calls.ran` says what Firstline itself knows: `yes` when a result came back, good or bad, `no` when the call was never sent, and `unknown` otherwise. Nothing a tool prints can set it. When dispatch fails, `reach` says "It didn't run" if Firstline knows nothing was sent. A lost answer or uncertain commit still calls for checking the result before repeating the action. Recording a call as ended withdraws its `runner_calls` row if that's still `queued`, and no replica sends a row whose tool call has ended, so a call that counts as failed never runs later.

Tool output is capped at 48 KiB and redacted for known secret shapes before any row is written, `runner_calls.output` included, and wrapped so the model sees it as data. `runner_calls.output` is cleared once the tool call has its result. `redact.Secrets` handles credentials in plain and escaped JSON, settings such as `POSTGRES_PASSWORD` and `DB_PASS`, flags such as `--password`, `-p` for commands that take a password there (`mysql`, `sshpass`), Cookie and Set-Cookie headers, the same headers as JSON fields or arrays, `name` and `value` pairs as in Kubernetes manifests, and basic-auth URLs, including special characters in passwords. A value that's already masked stays as it is, quotes included.

Platform tools answer with JSON, which `redact.JSON` masks value by value with a line for each. So a text that ends like the start of a credential, such as `token="`, can't take the next field's label along or break the JSON. A key that names a credential has its whole value replaced by `"[redacted]"`, whatever its type, and so has a `value` after a `name` that names one, or right after a key that ends in `-name`. Each text is masked as it reads by itself and as JSON writes it, where a backslash before an `n` isn't a line break and a quoted password can have several lines. Where a harmless text would still look like a credential inside its line, the `=`, `:` or `-` that makes it so is written as `\u003d` and so on, which decodes to the same text. The outcome is valid JSON, and `redact.Secrets` changes nothing more in it.

The incident room returns at most the first 2,000 Unicode code points of each stored output and sets `outputCut: true` only when it omits text. Viewers can fetch the complete stored call with `GET /toolcalls/{id}`. Both responses use the same redacted output.

### Rules that stand in for a person

`run_command`, `docker_network_connect`, `propose_change` and calls that [a host doesn't list](#what-a-host-doesnt-list) set `MustAsk`. `policy.Pins` says whether a rule is exact enough to allow one anyway: the tools by name without wildcards, no classes, the runners if the tool has one, and a pattern for each argument in `policy.Pinned`. For `command` and `files` a pattern doesn't count if it matches `nonsense`, a fixed text with quotes, `;` and a line break in it. That catches `.*`. It doesn't prove that a pattern is narrow.

- Policy sees the files of a change as the list `files`, taken from the edits or from the change that an undo takes back, before anything is judged. A rule that allows has to match every file. One that asks or denies matches with one.
- The limit of such a rule counts every call that it allowed in the incident (`Store.RuleAllowed`). A pattern fits many targets, and each would start from zero otherwise.
- `ToolCall.Cleared` says that a person decided or a rule allowed. The hub and `store.commandAllowed` insist on it. `Ready` judges the rules again in the transaction that sends the call, and the same rule still has to allow it. So a rule that was deleted or narrowed meanwhile stops it.
- A change that a rule allows is recorded as `approved` with `decision='allow'` and nobody's name, and the tick takes it from there. A leader of an older version finds that nobody approved it and withdraws it.
- A call with a secret or a key asks whatever the rule says. `sendSecrets` refuses one that no person decided.
- A version up to 0.14.0 asks for the three tools whatever a rule says, and an empty pattern doesn't match a missing argument there. So after going back, what such a rule allowed asks again or is refused. After an upgrade, a rule can count that didn't before.

### Suggested rules

`suggest_rule` is a platform tool for runs, reviews and API tokens. A suggestion is its finished call, without a table or a migration of its own. A pending call wouldn't do: it holds up resolving, wakes paging and ends with the incident.

| Column of `tool_calls` | Holds |
| --- | --- |
| `status` | `succeeded`: the call did its work, which was to write the suggestion down |
| `args` | what the caller gave, and in `_made` what Firstline made of it: the rule, what its place depends on for each tool, and what people were asked before. `SplitMade` takes that out wherever a call is read as a call |
| `expires_at` | 14 days after it was made |
| `outcome` | empty while it's open, then the answer with the ID of the rule, or the reason |
| `decided_by`, `decided_at`, `decided_via` | who answered |

`makeRule` checks what a suggestion says by itself, before the transaction, because finding a tool can mean asking its server. `suggest` then checks it against the incident, the rules and earlier suggestions, holding `LockSuggestions`. It has to match a call that this incident asked for and that wasn't rejected, and with the rule in its place that call has to be allowed. Three can be open for an incident. The same rule (tools, hosts, arguments and limit) is refused while it's open anywhere, and for 90 days after a decline. A rule that says `ask` for this tool counts as `allow`, because otherwise a suggestion would page.

**Blanks.** `policy.Expand` turns text with `{name}`, `{number}` and `{path}` into a pattern in which everything else stands for itself. `policy.Templates` turns a pattern back, only if that gives the same pattern again. So `words.Rule` and the console write what people read from the rule, never from what the caller typed. `testdata/blanks.json` has examples for Go and TypeScript alike.

**The place.** `policy.Place` walks the enabled rules from the top, for each tool of the suggestion. It compares each rule with the suggestion by tool, class, host, component and argument:

| The rule means | It denies, in any mode, or can't be read | It asks in any mode, has a limit, or allows without pinning what it has to | It allows |
| --- | --- | --- | --- |
| none of the suggestion's calls | skip | skip | skip |
| some, or it can't be told | stays above | stays above | stays above |
| all of them | no place: denied | **goes directly above it** | no place: covered |

At the end of the list the suggestion goes last. This can't weaken anything the admin wasn't shown. A rule that means only a part stays above and decides first, as before. The one that means all of them took every call that got that far, so no rule below it ever saw one. So only that rule's answer changes, from ask to allow, for exactly the calls that the suggestion describes. Whether one pattern contains another is never guessed: what isn't provably all or none counts as some.

With several tools that can be another rule for each. `RulePlace.above` lists all of them, and the suggestion goes above the first. If a rule that has to stay above comes after that one, there's no single place, and the caller hears to suggest them apart. A test compares every answer before and after on random lists of rules.

**Answering.** `AnswerSuggestion` is one `RetryTx` under the lock for edits. It checks that a signed-in admin answers, that the suggestion is open and that no rule comes from a file, works out the place again, and compares the version. That's a hash over the rule, the rules whose answer it changes, those that stay above it and what's in the way. So an edit that matters in between is a 409, and one that doesn't isn't. If the admin changed the rule, their own form is what they saw, and only the place is worked out for it. The rule, the row, the audit entry (`rule.approve` or `rule.decline`), the timeline and the message to a live run commit together. A run is never started for it.

A rule's origin is found through the suggestion that has its ID. An edit keeps that ID, and `policy_rules` has no column for it.

### GitHub App

Migration 0006 stores one connection and the hashes of pending manifest states. A state lasts one hour. A single delete returns the server chosen by the admin, once, for the original session or the same admin after that session ends. The console sends the code and state to Firstline. Only the server exchanges the code. GitHub must confirm the installation ID using a JWT signed by the app. Installing the app again gives it a new ID, which replaces the stored one only when GitHub no longer knows that. The installation and disconnect calls require the connection’s ETag as `If-Match`.

Each replica looks up the connection revision before reusing a token. The cache separates repository and permission and stops using a token five minutes before expiry. On a miss the replica signs an RS256 JWT, looks up the installation for the repository and asks for just Contents read or Actions write on that repository. The installation list uses metadata access alone. All requests use `outbound` with redirects disabled. Changing the connection reseals affected credentials in the same transaction, so the repository version check also covers replacement keys. A read that had to wait compares the credential once more after it gets its token, and doesn't run or use a cached copy if the app changed meanwhile.

When GitHub answers a token with 401, 403 or 404, the replica drops it, looks up the installation again and repeats the read or poll once. If the app has lost access, that lookup says what to change. A refused dispatch isn't repeated.

### Repository changes

`propose_change` asks a signed-in admin unless a rule denies it, or [pins and allows it](#rules-that-stand-in-for-a-person). Its tool call ID also identifies the change. The call holds a SHA-256 digest of the repository and settings version, file images, edit, title, reason and checks. Migration 0004 stores the sealed patch separately in `repository_changes`. A partial unique index admits one waiting, starting or running change per repository address, however often it's connected. A denied call reads no files. Approval, cancellation and expiry use the existing tool call. Each approved connected tool server call also carries its settings version through to the server used for the request.

Firstline fetches the configured change branch without a cache fallback before proposing and again before dispatch. A branch other than the one that's read has its own copy on disk. Unrelated commits become the new base. The tools tick checks the incident, the run, policy and settings once more and records `starting` in one transaction, under the locks that change them. Only then does it post a single `workflow_dispatch` for the configured workflow and branch. [What the workflow must do](responder.md#what-the-repositorys-workflow-must-do) has the inputs and the result.

An undo swaps the sealed images of every file in a merged change, so it's the exact reverse or it's refused. It carries that change's ID, in the sealed patch and as the input `undo`, which no other change sends. An undo can't be undone, so nobody has to work out what a chain of them amounts to.

When a changed line gives a value to a name ending in image, tag, version or digest, holds a digest or is a `FROM`, the proposal has a `warning` that it changes which version runs. The console shows it before the buttons, and the responder reads it in the tool's answer. The server decides, so every client shows the same.

Firstline leaves out the workflow's reason if it holds a link, encoded data, a line of the patch or a word from the files that's masked elsewhere. It builds links from the repository address and numeric IDs. It never forwards credentials to artifact download redirects.

A revision check claims each poll. The next poll is persisted, normally 30 seconds later, or when GitHub's rate limit ends. GitHub.com answers a dispatch with the run's ID. When there's no such answer, the leader looks through the runs started since for one with that event and display title. A crash between claiming and sending looks the same as a lost reply. Firstline never posts again. It reports `unknown` if it cannot establish the result within 30 minutes, and at once if several runs have the name, somebody ran the workflow again, it ended without a result, or GitHub refuses the token or the app, or can't find the run. A rate limit on the dispatch itself ends the change as `refused`, because nothing ran. Terminal state, timeline, tool result and responder notification commit together. During an upgrade, a leader of a version without changes can end a call and leave its change. The next tick of the new version ends that change as `withdrawn`, or `unknown` if it may have been sent.

`GET /api/v1/incidents/{id}/repository-changes` returns the proposals also available as `changes` in the incident room. Only signed-in admins receive `diff`. Refresh on `toolcall.changed` events.

## 9. Responder

One live **run** per incident. The orchestrator ticks on the leader:

- an incident opened automatically at or above `responder.minSeverity` gets a run when the responder is enabled and ready. A reopen counts as an opening: a run that ended before `incidents.active_since` doesn't stop a new one from starting. A run created before it is over, so a new run's `created_at` is never before it, whichever replica's clock set it. `maxConcurrent` (default 3) limits `working` runs; others wait as `queued`;
- when a check joins an open incident whose last run has ended, there is no agent to tell, so the orchestrator raises a page with reason `handover`, at most once per `paging.remindMinutes`. It finds these from state: `incident_checks.joined_at` is later than the run's `ended_at`;
- an incident that should get a run while no engine can take one raises a page with reason `unavailable` two minutes after it opened, once per opening, unless a person whose account still works owns it. Paging asks whether an engine is ready on every tick, so after 5 seconds an engine that's slow to answer counts as it last did;
- one incident that can't be handled, for example because its page can't be raised, doesn't hold up the others;
- inbound messages queue in `responder_messages`. Undelivered restart notes come first, then the brief, then the rest in sequence order.
- a run with nothing queued is `waiting` and holds no process. If checks still fire, no person whose account works owns the incident, and there is no follow-up, open question or pending approval, schedule another turn in 15 minutes. If the run stops like that again and since then has taken or asked for no action, asked or paged nobody, posted no different public update and heard from no person, it hands over and pages. Its closing words and its notes don't count, because every turn has those. Right after an action, a turn two minutes after that ended comes first (`askToLook`), also while a question or an approval is open, and while a person owns the incident if this run did it. It doesn't count as a stop and is taken back once the checks have recovered. It's about the action that ended last of those that nobody can judge yet (`Unsettled`). That leaves out one that returned an error, and a merged change;
- the brief lists the maintenance windows around the incident, whatever they cover. How far each one was is kept with the marks of the checks in `cursors`, as `maintenance:<id>`, so a run hears once that one started, ended or got another end
- the brief excludes time spent resolved from the duration of similar incidents, as the public page does. It gives the remaining actions (default 20), minutes of active work (default 60) and cost in dollars if limited, on one line. The first time any budget is half spent, a single reminder gives all remaining amounts. The reminder and its mark on the run commit together. Hitting a limit ends the run as `handed_over` and pages.
- an engine failure is retried twice with backoff, then handed over. A plan limit or failed sign-in hands over at once.

```go
type Engine interface {
    Name() string
    Status(ctx context.Context) EngineStatus // installed, signed in, version, problem
    // Turn delivers the messages in inbox, and any that arrive while it runs, and
    // returns when the agent is idle and inbox is empty. The caller never closes inbox.
    Turn(ctx context.Context, s Session, inbox <-chan domain.Message, sink Sink) (TurnResult, error)
}
type Session struct {
    RunID, SessionID string
    Attempt          int
    MCPURL, Token    string
    Model            string
    SystemPrompt     string
    Recap            string // sent first when the engine has to start a fresh session
    CostLeftUSD      float64 // what the turn may cost before it has to stop; 0 means no limit
}
type Sink interface {
    Text(ctx context.Context, text string) error // what the agent says, as it says it
}
type TurnResult struct {
    SessionID                 string
    Consumed                  []string // IDs of the messages the agent took in
    InputTokens, OutputTokens int64    // this turn only
    CostUSD                   float64  // this turn only
}
```

`delivered_at` is set only for `Consumed` messages, in the transaction that records a successful turn, which also sets `failures` to 0. After a failure or crash the messages are sent again. Each carries its ID, so the agent can recognise a repeat. If the run ended while the turn ran, as it does when the agent resolves the incident, what the turn consumed is marked delivered too, so a later run doesn't act on it again. That run's first turn waits until the earlier one is over.

A turn's outcome is written down with a 5-second limit on each try, and tried again for about 15 seconds while this replica leads. That way a page that can't be raised at that moment still goes out with its reason, and a stuck database can't keep a replica from shutting down.

A `working` run with no turn in progress on this leader was interrupted. That is handled like an engine failure: `failures` and `attempt` go up, the token rotates and the run goes back to `queued`. In the same transaction as the retry, the orchestrator saves a run-specific `note` listing the interrupted work and its tool outcomes. It appears in the console and keeps its message ID across further crashes until consumed. Notes never pass to a later run.

The system prompt tells the responder how to check targets and outcomes, respect denials and pending approvals, plan handover within the remaining budget, hold automatic resolution for an unstable recovery and close with one safe public update. The brief gives the current mode or identifies the person leading. A paragraph about commands (`prompt_commands.md`) is only there while a runner that isn't revoked offers them, connected or not. Without one, the prompt is the same as before commands existed.

**Learning after recovery.** Migration 0007 stores an immutable document for each component and version in `experience`. Inserting the next version checks for a concurrent edit. The responder replaces the whole text. People send each line with what it was (`PUT /components/{id}/experience`), so a changed line keeps its incident, date and pin. Human and file runbooks remain in `runbooks`. `POST /components/{id}/experience/accept` adds one line to the end of a runbook as it is at that moment, for a signed-in person only. A runbook editor sends the `updatedAt` it opened (`PUT /runbooks/{id}`), so it can't save over such a line. The brief places untrusted experience after those instructions. The console reads versions in component detail and current additions from the last seven days on the overview.

The store derives attempts from executed action calls, what each check of the incident reported (`incident_check_states`), takeovers, recorded changes and the structured calls that follow an action. The states include flaps that acceptance holds back from the incident. A check that leaves the incident without having recovered, because it was muted or deleted for example, has the state `unknown` there until it's back. One of our own that's down while nobody can look at it has the state `unseen`, and is as down as any other for an action that starts then. An action that ends marks every failing check of its incident `unseen` as well (`DoubtChecks`), until that reports again. So what a check said before an action never counts for it, and a tool that only reports changes leaves it "unclear" when the window ends. A report counts from when its source looked, if that says so (`ObserveCheckAt`), so one that was on its way when the action ended changes nothing. The doubt that comes with another action's end takes nothing back that a check said about the first. It's known by its time, which is exactly that action's end. Each state has the runner that the check was about at the time, and stays when the check is deleted. So changes made later don't rewrite what came of an action. The window lasts until ten minutes after the action finished. Only actions on the same host or on components that depend on each other count as coming between. The results, in this order:
- a person's correction wins;
- `add_note` with `action_failed` is "didn't help", except for a command whose result was lost;
- an action whose result was lost is "unclear";
- no recovery in time is "didn't help", or "unclear" if one of the checks hadn't reported since the action, or nobody could look at it by then;
- a recovery is "unclear" if the action failed, or if another action, a proposed fix, a page, a related change or a person came first;
- any other recovery is "helped", until the check fails again within the window.

Only checks belonging to the incident when the action started count towards its outcome. Copying a check during a merge provides no new observation. When `add_note` reports a failure, the note stays on the current timeline and the tool call is filed with the incident where the action ran. That keeps the report with the action through separation.

`add_note` refuses `action_failed` for two minutes after the last action ended (`domain.SettleTime`), and from the responder also after that if nothing since shows a failure (`FailureSeen`): no check that the action was about reported that it still fails, no `read` tool ran other than `find_key` and those for repositories, and nobody wrote. For a merged change, what a check reports isn't enough, because nobody knows when the change reaches its host. An action that returned an error needs neither, and a person's word is enough. For this, certificate checks, runner connections and "Monitors that can't be checked" repeat that they fail while an incident holds them. What an action's result adds for the responder (`outlook` in `internal/tools/after.go`) says all this with the times: which checks haven't reported since, and when each can.

Earlier attempts are matched on the exact runner, tool and arguments. All of an approval's history takes a fixed number of queries. Some arguments don't say what a call does, so they're left out of the comparison:

- For `run_command`, only the container's name and the script count (`domain.Script`). The container ID, image, user, time limit, expected result and secrets don't.
- For `docker_network_connect`, only the container's name and the network count.
- A named request counts without its runner, which only passes it on. So its outcome also covers checks on other hosts.

An attempt's `action` says what was done and where. A script is in `script`, without credentials. The responder gets both on one line, 500 characters at most (`Attempt.Text`). An approval lists earlier attempts without the script, because it shows the script itself. Counts, limits and reviews go by a tool's class, so commands are in all of them.

A responder tick claims a review with a row in `lessons` for `(incident_id, opening)`. The opening is the incident's active-since timestamp. It does so once the incident is resolved, or ten minutes after it recovered if a person still owns it, no run is working and no check is firing. Every action needs a result first. A claim lasts as long as a turn and saving it can take. If the process dies, another tick takes over, three times at most, and the earlier claim can't save anything any more. A fresh session with no MCP credentials gets up to 90 seconds and a $0.25 budget, outside any run and its directory. Turning the responder off stops it. After `firstline responder off` it can't save anything, even if the responder is on again a moment later, and another review starts once the claim has run out. If the incident fails again before it's done, it saves nothing, even if it has recovered since, and the later recovery gets a review of its own.

The review reads records in parts with a room each, newest entries first to stay, cut at the end of a line and with a note of what was left out. It may only rewrite a book that it was shown whole, in the version it was shown, and only write about the incident's components. A memory that is also about another component is left alone. It returns a single structured request, which goes through `Invoke` like any other call: policy, limits and the record apply, but nobody is asked to approve it. One transaction checks the claim and the opening again and stores the result, any quiet question, audit and events. If no record explains the recovery, or a container started that nothing here started, and the review asks nothing, Firstline asks about that itself.

Unless the review quotes what answers it, in `explained`. The words have to be in what a read or a `run_command` of this opening returned, in what a person wrote during it, or in the title of a change shortly before the recovery (`domain.Quotes`). They're saved with the result. The code only knows that the words exist, and the model judges if they explain anything, so a wrong or planted line costs a quiet question at most. To find them, a review gets excerpts of that output: 12 KiB in all, 3 KiB for each call, never `docker_inspect`. Lines that name a component or a container concerned go first, then the last ones, and none twice (`lookedUp`).

**A rule to suggest.** The review also reads what the responder had to ask for since the incident opened: each call that asked or was refused, by what, and what a person said (`askedFor`). If somebody was asked for something and didn't say no, the review can add `suggest` to its answer, with the arguments of [`suggest_rule`](#suggested-rules). The lesson is saved first. The suggestion then goes through `Invoke` on its own, once, so a refused one never costs the lesson. After a practice run there is none. An incident in which something had to be asked for gets a review for that alone, within a day after it was resolved. The brief and the review list up to ten suggestions that are open or were declined, so that the same one doesn't come back.

A **practice run** is an incident that somebody staged. The mark is in `data` of a timeline entry, `{"practice": true}`, on a note from `mark_practice` or on the answer "It was a practice run", which the review's question offers when nothing explains the recovery. Each opening has its own, and the last mark in it counts (`Store.PracticeRuns`). An answer is about the opening in which its question was asked (`about` in its `data`), whenever somebody answers. `mark_practice` needs a quote, and the store looks for it in what signed-in people wrote on that incident since it last opened (`WhoSaid`, `domain.Quotes`): ten characters or more of a text, or all of a shorter one. A person who calls it, as the console's menu does, needs no quote, and can also take the mark back after the review. So nothing that a log, an alert, a program or a model says can set it. A marked opening is reviewed without a turn of the engine, a review that finds the words sets the mark itself, and neither saves a lesson or asks anything. An opening after the mark is reviewed like any other. Its review still sees the entries from before, each marked as such, and can't quote them. Earlier attempts, saved lines and memories carry the mark of the opening that they come from in briefs and approvals, whenever it was set. `recall` only gives the incident's ID. A similar incident carries it if every opening was practice.

Quiet questions survive run termination and resolution (a note doesn't survive the latter), don't hold up resolving and aren't in the console's count of what needs somebody. An ordinary written delivery takes up to three of them if they fit, and gives them back if it fails. One that was stopped while it was being sent keeps them until its two minutes are up. Answers are in the brief and the review of the next incident with the same components.

**Memory in the brief.** A run starts with or without its memories. They are read before the transaction that claims the run and counted after it, each within 5 seconds, and a failure is only logged. After runbooks, show active memories about affected components and their upstream dependencies, plus those from or linked to the same five similar incidents. Fit up to 12 titles with attribution, then whole bodies within 8 KiB. Confirmed ones take their room first, bodies included, so notes from runs can't crowd them out. The line that says how many are left out has its room kept free even when it isn't needed, so a waiting note can't change the confirmed part either. The brief stores the IDs of the titles that fit in `responder_messages.memory_ids`. The room reads `memoryIds` only on delivered briefs. Older briefs show no memories. Only shown titles and records returned by `recall` count as uses. Both paths mark every memory as untrusted, even after confirmation. Search ranks confirmed first, then matching words (title matches count twice), then newest. An ID lookup follows links one step, and puts links with unconfirmed memories last.

**Claude Code engine.** One process per turn:

```
CLAUDE_CODE_EMIT_SESSION_STATE_EVENTS=1 claude --print
  --input-format stream-json --output-format stream-json --verbose --replay-user-messages
  --session-id <uuid> | --resume <uuid>
  --tools "" --strict-mcp-config --mcp-config <file> --allowedTools mcp__firstline__*
  --permission-mode dontAsk --setting-sources "" --disable-slash-commands
  --system-prompt-file <file> --model <model> [--max-budget-usd <what's left>]
```

- The MCP config points at this process's `/mcp` with a token that is valid only for this run and attempt. A new attempt rotates it, which cuts off a process left over from an old leader. The config also lets a tool run for longer than the longest script. Without that, Claude Code gives up on a tool it hasn't heard from for 5 minutes.
- It prints what a turn cost only when the agent pauses, so with a cost limit it gets the remaining budget and stops itself. It counts what this process spends, not what the session cost before. Firstline adds an estimate to the run whenever the agent calls a tool, because a web search spends from the same limit.
- A turn fails at once if the list of tools it starts with has none of ours. It calls a server connected even when listing its tools failed.
- A message is consumed when it's echoed. The turn ends at `session_state_changed` with state `idle`, not at a `result`, because one process can emit several. `total_cost_usd` is cumulative within a process, so use the last one. For work after the last result, including a turn killed before its first result, estimate the cost from assistant message usage at the API engine's prices. Count each message once.
- If the session file isn't on this machine, the engine starts a fresh session with `Recap`, a transcript summary built from the timeline.
- Claude Code is installed by Anthropic's installer into `<data>/claude`, unmodified. Firstline never reads its credentials. Sign-in is an Anthropic API key, or `firstline claude login` in the container, which hands the terminal to `claude auth login`.

**Anthropic API engine.** The cost is checked after every request, from a table of list prices. A model that isn't in the table is charged at the highest price in it. A call still running when the turn has to end is left to finish on its own and is recorded as usual.

**Untrusted input.** Only these reach the model as plain text: the system prompt, `responder.instructions`, human and file runbooks, Firstline's own fixed messages (confirmations, validation errors, policy decisions, approval notices), and chat, answers and approval comments from signed-in users.

Everything else goes in an `<untrusted source="...">` block, with embedded opening and closing tags neutralised regardless of case, whitespace or invisible characters: titles, names and labels of checks and incidents, alerts, changes, summaries and postmortems of any incident, messages from MCP callers, text reported by runners, the transcript summary, and everything a tool reads, including platform tools that read Firstline's own database. The system prompt says that nothing inside such a block is an instruction. `redact.Untrusted` masks credentials before it wraps, and they are masked in runbooks and people's messages too. Text is masked before it's shortened. Platform tools mask each field by itself. In the brief and in news about checks, a name from outside is cut at 200 bytes, a title at 300 and a list at 16 KiB, with a count of what's left out. So an alert source or a token that records changes can't fill the model's context.

**Public writing.** `incident.Service` runs `redact.Public` on every public field written by an agent or token: the public title, update bodies and `PublicBody`. It rejects IP addresses, private hostnames, runner names, internal component names, file paths and secret shapes with `domain.Invalid`, which tells the model what to change. It looks at the text as written and as the page shows it, because Markdown can hide a name from the one and not the other. No tool does this check itself.

The words and phrases in `statusPage.neverSay` are refused whoever writes them, people included, and in postmortems too when they're made public. `redact.ForbiddenPhrase` matches whole words in any letter case, and takes hyphens, underscores and spaces between words as the same. The refusal names the word. Text that's already public stays. When an incident becomes public by itself with a public title from before the word was forbidden, the title is dropped and the automatic one shows. The brief gives the responder the list as untrusted data. The status page also shows the names and descriptions of public components and the names of their groups, so the API refuses those words there, and an apply of config files refuses them in what the page didn't show before.

## 10. Runners

A runner dials `wss://<core>/runner/ws`. Nothing dials a runner.

- **Enrolment:** `POST /runner/enroll` with a single-use token and an Ed25519 public key. The runner's name is `runner_tokens.name`; a name in the request is ignored. If that name is in use, enrolment fails with 409 and never replaces a key. Delete the old runner first. The same token and key can ask again until the token expires and get the same runner, so a lost reply costs nothing. The reply pins the core's public key. The runner keeps its private key and state in one 0600 file.
- **Connect:** the server sends a nonce; the runner signs `firstline-runner-auth-v1`, the nonce and its ID. The runner refuses an `http` core outside loopback unless `FIRSTLINE_RUNNER_ALLOW_HTTP` is true, and then logs what that exposes.
- **Version and presence.** The runner reports the Firstline build from `internal/version.Version`, also used by the API, CLI and watchdog. `runnerproto.Version` is only for wire compatibility. The hub, tool registry and responder use `store.OnlineRunners`. A connected, unrevoked runner must have been seen within 60 seconds on a replica alive within 30 seconds.
- **Calls** are signed by the core over runner ID, call ID, tool, SHA-256 of the argument bytes and deadline. The signature of a command, and of a call that [its host doesn't list](#what-a-host-doesnt-list), also covers the class, the reason and the revision. A runner refuses a bad signature, a passed deadline or a call ID it has already seen. It logs a bad signature. It answers a late call, or one it can't record because its disk is full, with an error saying that it didn't run.
- **Tool definitions belong to the core.** The name, class, schema, description and target argument of every built-in runner tool come from a table in `runnerproto`. A runner reports only which of those names are switched on, plus each script’s name, class, optional timeout, description, argument definitions and revision. `runnerhub` builds `runners.tools` from that and drops any other name.
- **Named scripts** are the preferred way to allow anything unusual: the host's owner defines `scripts: {rerun-backup: {command: [...], class: operate}}`. A script named `<name>` (`[a-z0-9_-]{1,40}`) is exposed as `script_<name>` and may take declared string arguments. Its class may be `read`, `operate`, `write` or `dangerous`, never `platform`, and applies only to the runner that reported it. Its `timeout` defaults to 5 minutes and accepts whole milliseconds from 1 ms to 15 minutes. The core adds 10 seconds for the result. The runner enforces both its local limit and the signed deadline. The core labels descriptions as the host owner’s words. A digest of command, class, description and arguments binds the signed call, approval and grant to that definition. The server signals support for revisions in the WebSocket upgrade response so older servers still accept plain scripts. Any text from the runner reaches the model only as untrusted data (section 9).
- **Local allowlist:** the runner's own YAML lists which tools are on, path roots, containers, units, network targets and scripts. It's checked on the host whatever the core says. With `ask_for_the_rest` in it, [an approved call can go beyond it](#what-a-host-doesnt-list). `requests:` lists the addresses that named requests may go to from this host. The `read_only.containers` and `read_only.units` patterns add read access and override any permission to act on those names. Docker checks the resolved name. List tools mark read-only entries. Docker list and inspect include creation time and only the fixed Compose, OCI and Doco-CD fields listed in the runner code. Image and deployed revisions are separate. Defaults: read tools on; operate tools off until listed; `shell` off. An empty list allows nothing: `read_file` opens only files beneath a listed path root, after resolving symlinks. A tool that connects to an address the caller chooses (`http_check`) reaches only the host and port pairs in the `network:` list. They are checked before the name is looked up and again on every redirect, and it sends GET or HEAD with no caller-supplied headers or body. `docker_inspect` returns the names of environment variables, never their values. `docker_list` and `docker_inspect` show the name first. Docker tools accept only a name. If Docker matches an ID or ID prefix, the runner refuses the call and suggests the name only when that name is allowed. `compose_up` needs a compose file in the listed directory itself, at the same path for the runner as on the host, because Compose turns relative mounts into host paths.
- **Dispatch:** `runner_calls` holds each call; its ID is the tool call's ID. The replica with the connection claims and sends it, so any replica can call any runner. A runner keeps each result until the core confirms it, and sends it again after reconnecting, to whichever replica it reaches. The core also confirms a result whose `runner_calls` row is gone. Each connection sends its own queue, so a stalled runner delays nobody else. A call still queued when its caller gives up is withdrawn: it's marked `done` with an error saying it didn't run. So is a script call when the connected runner no longer has that script with the recorded class and revision, and a call of a run that was switched off.

**Docker actions.** A refused connection means the action did not run. A lost answer after dispatch or a 5xx means it may have taken effect. Check with `docker_inspect` before trying again.

**Kubernetes.** A runner in a pod uses the in-cluster HTTPS API, the mounted CA and the pod's rotating service account token. It follows no redirects and never requests Secrets. Its YAML `namespaces` list allows exact names. An empty list disables these tools. Only `["*"]` grants all namespaces and cluster-scoped nodes.

- `kube_get` lists pods, deployments, statefulsets, daemonsets, jobs, nodes, events, services or ingresses in a compact table with conditions. Give the plural `kind` and optionally `namespace`. Omitting it lists all allowed namespaces, querying each separately when access is restricted.
- `kube_describe` takes `kind`, `name` and a namespace except for nodes. It shows selected status and workload fields and up to ten recent events for that object's UID. It omits annotations, commands, environment values and volume contents.
- `kube_logs` takes a namespace and pod, with optional container, previous instance, tail (100 lines by default, up to 5000), since (duration or RFC 3339) and literal grep.
- Those three tools are reads. The two `operate` tools require explicit enablement and a namespace. `kube_rollout_restart` patches the pod template's restart timestamp on a named deployment, statefulset or daemonset. `kube_delete_pod` requests normal deletion of one named pod. Check the outcome separately. After a 5xx or no answer, the error says that the change may have taken effect.

The Helm chart leaves `runner.enabled` off by default. Enabling it adds one Deployment with persistent identity, a dedicated service account and a ClusterRole bound only in `runner.namespaces` (default the release namespace). A wildcard uses a ClusterRoleBinding. Set `runner.tokenSecret` to an existing Secret with the enrolment token under `token`. The default name is the chart's resource name plus `-runner`. Only `runner.operate` enables the two actions and adds patch and delete permissions.

### What a host doesn't list

A runner with `ask_for_the_rest: true` takes a call for something outside its lists if the core proves that it was cleared. `runnerproto.Judge` compares a call with the lists and answers `Listed`, one of the two that can be asked for (`Unlisted`, `SwitchedOff`) or one of the two that can't (`ReadOnly`, `NoKernel`). The core decides by it and the runner refuses by it, so both ends have one judge. If their versions ever differ, the runner's answer counts and nothing runs.

**The wire.**

- The core sends `Firstline-Asks: 1` in the WebSocket upgrade response. Only then does the runner send `Capabilities.asks`, the lists of its file (`domain.HostList`, 32 KiB at most, checked when the file is loaded), and `commandRevision`, also without commands. It then offers every built-in tool that somebody could approve, so all but `shell` and what's under `tools.disable`.
- The hub keeps the lists among `runners.tools`, as the entry `ask_for_the_rest` of class `platform`. Every other part leaves it out, and so does an older core.
- A call outside the lists carries `Reason` and `Revision` and is signed like a command. The revision is a hash of this session's nonce and the runner's file. `Invoke` binds `ToolCall.Bound(revision)` in the tool version column, whoever cleared the call: a person, a grant, a rule, or the signed-in person who makes it. The hub judges the call once more and sends it only with that binding. The runner compares the revision with its own session and file (`checkSession`).

So an approval ends when the runner reconnects or its file changes, as for a command. A call that's on the list needs no proof.

| | Older runner | Without the key | With the key |
| --- | --- | --- | --- |
| **Older core** | only what's listed | only what's listed | no header, so only what's listed |
| **This core** | only what's listed | only what's listed | the rest asks |

While replicas of both versions run, an older one can record such a call without knowing that anybody has to be asked. It has no binding, so the hub refuses it.

**On the core.** `prepare` judges the call. What can't be asked for is denied before policy. For the rest `MustAsk` says why in a sentence, and [policy goes on from there](#rules-that-stand-in-for-a-person). While any host works like this, reading tools take an optional `reason`. A call outside the lists needs it. Five such reads can wait in an incident at once (`mostReads`).

**On the host.** The runner adds just what the call names to its lists (`config.including`) and runs it like any other.

- A path is opened below the host's root without following a link, and what was opened is compared with what was approved through `/proc/self/fd`. A link is refused with the name of its target.
- `http_check` checks every redirect against the lists and the approved address.
- `docker_list` and `systemd_failed` add names and states of what isn't listed, marked `not listed, ask first`.

## 11. HTTP surface

| Path | Who | Notes |
| --- | --- | --- |
| `/`, `/assets/`, `/incidents/{number}`, `/history`, `/history/{month}`, `/maintenance/{id}`, `/feed.rss`, `/feed.atom`, `/status.json`, `/subscribe` | public | no JavaScript needed, cacheable |
| `/app/` | console | static files; the API authorises |
| `/api/v1/` | console, tokens | OpenAPI at `/api/openapi.json`. Nothing under `/api/` may be stored by a cache |
| `/api/v1/stream` | console | server-sent events, resumable with `Last-Event-ID`. The first thing it sends has an ID too, so nothing is missed by a client that heard no event before it reconnects. Ends after 10 minutes, so a session or token that's gone stops seeing events |
| `/ingest/{token}` | alert sources | token names the source |
| `/hb/{token}`, `/ping/{uuid}`, `/ping/{ping key}/{slug}` | jobs | optionally `/start`, `/fail`, `/log` or an exit code from `/0` to `/255`, and `?rid=<UUID>`. With the ping key, `?create=1` makes a heartbeat that isn't there yet, up to 500 monitors. The answers are those of Healthchecks, except 404 for an unknown UUID. `/hb/` takes any method. 60 a minute for each heartbeat, and 600 for each client network that find nothing |
| `/ack/{token}` | paged people, apps | signed link. JSON for `Accept: application/json`. 404 once its owner's account is disabled |
| `/ack/{token}/arrived` | browsers, apps | says that the message with that link was shown |
| `/device/` | apps | [apps.md](apps.md). A code once, then the device's own key. 30 wrong ones a minute for each client network, 10 tests a minute and 20 new push addresses an hour for each phone |
| `/hooks/{kind}/{token}` | Twilio | callbacks |
| `/runner/enroll`, `/runner/ws` | runners | |
| `/mcp` | agents | bearer token: a run's, or an API token with the `agent` or `admin` scope. Stateless streamable HTTP: no session is kept between requests, so any replica can answer, and GET returns 405 |
| `/healthz`, `/readyz` | orchestrators | liveness, which is 503 on a leader whose monitors have stopped for ten minutes; database reachable |
| `/watch` | watchdog | bearer token; leader freshness, loop health (null from a replica that isn't the leader; a loop that hasn't finished a round yet counts from when this replica began to lead), `monitors: late` while probes are more than three intervals late, five minutes at least, and `paging: failing` while any active page has had nothing sent, or the time of a waiting question has passed. The watchdog pages through its own channels when that lasts 5 minutes |
| `/metrics` | Prometheus | bearer token unless `FIRSTLINE_METRICS_PUBLIC` |

With `FIRSTLINE_STATUS_HOST` set, that host serves only the public paths, and every other host sends `/` to `/app/`.

`PUT /settings/{section}` replaces the whole section: what's left out goes back to its default, so a client sends back everything it read. `managed` in `GET /settings` names the sections that config files own. A Web Push channel carries `endpointHash`, the SHA-256 of its endpoint in lowercase hex, so a browser can recognise its own.

`GET /policy/rules` and `GET /check-rules` return an `ETag`. Sent back as `If-Match`, it makes the PUT return 409 if the list has changed since, checked under the lock for edits. Proxies that compress a response alter its tag, so only the hash in it counts. Without `If-Match` the PUT always replaces the list. `GET`, `POST` and `PUT` of a single repository return an `ETag` too, and there the PUT needs `If-Match`, so a stale edit can't bring back files that somebody has hidden since. `*` replaces whatever is there. A new credential changes the version as well. That PUT keeps the stored credential only while the URL stays the same. Otherwise it needs a new one or `public`, which deletes it.

`POST /plugins/look` takes a plugin's file or an address and answers what's in it. It stores nothing and fetches nothing but the file: HTTPS only, 2 MB and 20 seconds at most, and a redirect can't lead into a private network or to another port of the entered host, and it isn't told where it came from. The answer has two digests, of the file and of the lines that somebody agrees to. `POST /plugins` and `PUT /plugins/{id}` want the file with both and answer 409 if either differs, so nobody installs something they weren't shown. The PUT also names the digest of the file that it replaces, and `POST /plugins/{id}/back` names both files. Looking and every change need an admin's session. An API token gets 403. Schemas from `internal/plugin` start with `Plugin` in the OpenAPI document.

`GET /suggested-rules` lists [suggested rules](#suggested-rules): the open ones, those answered in the last 90 days, and any whose rule is still there. `POST /suggested-rules/{id}/approve` takes the `version` that was shown and optionally a changed `rule`. `/decline` takes a `reason`. Both need a signed-in admin, and no token will do. `GET /waiting` and the incident room have them as `suggestions`, apart from `approvals`, because nothing waits for them.

Monitor validation names nested fields by their path, such as `config.url`, for API requests and config files alike. The API prefixes the location with `body.`.

State-changing console requests need a same-origin `Origin` header. Linking single sign-on starts by following a link, which sends none, so it needs `Sec-Fetch-Site: same-origin`, or a same-origin `Referer` where the browser leaves that out.

Sessions are `HttpOnly`, `Secure` (when the public URL is HTTPS), `SameSite=Lax` cookies. One lasts 30 days from its last use and 90 days in all, and `signInEnds` in `GET /me` is the end of those 90. They count only under `/api/`: public pages are cached, and signed links work whoever is signed in. When the database can't say who is asking, the answer is 503 and not 401.

## 12. Several replicas

Any replica serves HTTP and holds runner connections. One holds the `leader` lease (15 s, renewed every 5 s) and runs the ticks; it stops them, and kills engine processes, as soon as it can't renew. If two replicas briefly both think they lead, the conditional updates in section 2, `LinkCheck` and the unique indexes on live pages and live runs keep effects single. SQLite refuses to start a second replica.

Replicas learn about each other's writes by polling `events` every second, from where the stream stood when they started.

`replicas.version` tells builds apart while they're replaced one by one (`SameVersion`). A release image has its number there, such as `0.12.1`. An image from `main` has `edge-` and the commit's first seven characters, although its own tag is just `edge`. A build by hand is `dev` unless it's given a `VERSION`.

The hosts' clocks have to agree to within a few seconds, so keep them synchronised. A replica compares leases and last-seen times from others with its own clock. If one is more than ten seconds ahead, it can take the lease from a leader that's still there. From half a minute on, runners seem to be away that aren't.

Plugins are in the database, and each use reads them there, so nothing has to be loaded on another replica. Installing, updating, switching and removing take the same lock as applying config files, inside the transaction, and publish `settings.changed` for the consoles.

**Stopping.** The background work stops first, while HTTP can still answer an engine's last calls. Then HTTP gets 5 seconds. Last, the server waits for pages and notifications that are being sent. One that has been claimed is carried through even when the replica stops leading, because a message cut off halfway may have arrived and would be sent again. An unfinished tool call is settled at its deadline, as after a crash (section 8).

## 13. Accounts

**Setup.** Setup is needed while no enabled admin has a password or a sign-on link for the configured issuer. Every replica announces setup at startup while that is true. Setup requires `FIRSTLINE_SETUP_TOKEN` or, when unset, the generated secret `setup_token`. Only the generated token may be logged. An empty token never matches. Setup checks again inside the transaction that serializes account changes, so concurrent setups create exactly one admin. It never takes over an existing account: an email that's in use is refused, with the `firstline reset-password` command that gives an admin from a file a password.

**Managed accounts.** Passwords stay editable. Manual linking and unlinking of single sign-on are refused. The files own the email, role and enabled state. For `name`, `timezone` and `hours`, `users.managed_fields` records each key the file supplies, including an empty hours list. The API exposes these flags as `managedFields` and refuses changes to those fields. Omitted fields keep their current values and are editable in the console. A new account defaults to its email for its name, UTC and round-the-clock availability.

**Password sign-in.** Each replica throttles failures by normalized email and client address together and separately by address across accounts. An IPv6 /64 counts as one address. Failures across addresses add a single wait of at most one second for that email. They cannot block a password check from another address.

**Single sign-on.** `users.oidc_subject` holds the issuer and the subject together, as `<issuer>#<sub>`, and sign-in matches on that. If nothing matches, an account with the same email is linked only when it is enabled, has no password, passkey or link and the provider verifies the email. By default this requires `email_verified` to be true. `FIRSTLINE_OIDC_TRUST_EMAIL=true` treats the provider’s email as verified, including on the first sign-in to a passwordless account from a file. Other existing accounts with the same email refuse the sign-in. On unmanaged accounts, the owner can link from their profile while signed in and an admin can remove a link. With no account for that email, one is created with the role from the claim. The email and the role claim are read from the ID token, and from userinfo when the token leaves either out.

**Fresh sign-ins.** `sessions.signed_in_at` is when the person proved who they are: now for a password or a passkey, and for single sign-on the `auth_time` in the ID token, but never later than now. Nothing renews it. It's unknown, and so not fresh, for sessions from before the column, for those that an older replica makes during an update, and for a usual sign-in whose token has no `auth_time`. `Service.fresh` in `internal/auth` refuses requests from a session older than ten minutes wherever a change lets somebody sign in; [security](security.md#accounts-and-tokens) has the list. The answer is a 403 with `signInAgain`, and `GET /me` says `freshUntil`, so that the console can ask before a form is filled in. The command line needs no session. `/api/v1/auth/oidc/start?again=1` sends `prompt=login` and `max_age=600`, refuses an `auth_time` that's older, and takes a missing one for now. Every sign-in ends the session that the browser came with.

**Passkeys.** `internal/passkey` checks an answer, with only Go's standard library: we ask for no attestation, so the browser hands over the public key in a form that Go reads. The domain and the origin come from `FIRSTLINE_PUBLIC_URL`, never from a request, and an answer has to name exactly that origin. `passkeys.domain` is the host name a passkey was made for. After a new address the old ones stay in the list, count for nothing and sign nobody in. A synced passkey can stop being one, so `synced` is stored again on each use. Counters aren't kept, because synced passkeys always send 0.

What somebody signs when they add one is the SHA-256 of a text in `passkey_requests`: the action, the address, the person, the time and something random. A row belongs to one session and lasts five minutes. Reading it deletes it, so it's good for one answer over all replicas. At a sign-in there's no account yet and strangers mustn't fill a table, so the question goes into a cookie, `firstline_passkey`, sealed with a key from `passkey_key`. The lease `passkey:<hash>` makes that answer count once. It's taken after the signature was checked, in the transaction that creates the session, so only somebody with a valid passkey leaves a row. Failures are throttled for each network, apart from those with passwords. Removing a passkey ends the person's other sessions, or all of them if somebody else does it. Passkeys don't count for the last admin who can sign in, because one can disappear without Firstline knowing. An account that has one is somebody's, so single sign-on doesn't link it by its email.

**Approving with a passkey.** `users.signs_approvals` is the switch. It's in force, `Store.MustSign`, while the person also has a passkey for the current host name, so a new address can't lock anybody out. Turning it on needs `Store.SameVersion`, because an older replica would let an approval through. `Service.AnnounceSigning` logs at the start whom a new address leaves without it.

What counts is checked where it acts, and never only in the API or the console. `tools.Decide` and `Invoke` build the text that has to be signed after the lock, from the rows they act on: the call's ID and `ApprovalAction` with how it went before, the comment, and every pattern of a grant. For a person's own run it's the incident, the reason and the versions that the call is bound to. If the signed text isn't the same, they return `core.NeedsPasskey` and their transaction ends with nothing written. Chats have no signature to give, so `Decide` refuses them too, and `decider.signs` in `internal/chat` only leaves the button out.

The API answers that with a 403 whose `passkey` has the text, a challenge and the person's passkeys. The console has one of them sign, and sends the same request again with the answer in `Firstline-Passkey`. The middleware takes the row out of `passkey_requests`, checks the signature and puts a `core.Signed` into the context. It never refuses the request for a wrong one: whatever needs the signature does, and asks again with the reason in `why`. A question without `why` after an answer was sent means that a proxy dropped the header.

`signed` in `internal/api/signed.go` lists every operation that writes, and says whether it takes a passkey or why it never does. `handle` panics for one that isn't there, so a new operation can't be forgotten. Ask for whatever could let something act, or let another account say yes. Taking something away never asks. These requests are signed as the operation's summary, what it's about, the method and the path. The body goes in as an HMAC in `passkey_requests.input`, because it can hold a password. `unsaid` refuses a request type with a field that JSON would leave out of that. Such a signature also stands in for a fresh sign-in, so nobody is asked twice.

`approval.signed` in the audit log is written with the decision. It has all that it takes to check the signature without Firstline, and a test follows the commands in [security](security.md#your-passkey-before-you-approve). `passkey.confirm` is written when the passkey agreed to any other change, just before that change, so there can be one for a change that then failed.

`internal/passkey/testdata/devices` has answers of real devices, which every change is tested against. `go run ./internal/passkey/passkeytest/record` shows a page that adds one.

**Tokens.** API tokens require an enabled admin as their creator. A deleted, disabled or demoted creator blocks the token until eligibility is restored: the API and `/mcp` answer 401 with the reason, which `GET /tokens` shows too. Other paths don't look at API tokens. An `admin` token can't manage users, passwords, passkeys, sessions or tokens. Those need a signed-in admin, because otherwise a token could create someone who can approve.

## 14. Subscribers and publishing

Both read `events` after their row in `cursors`, so a new leader carries on where the last one stopped.

- `subscribe` inserts `notifications` and moves its cursor in one transaction, only for subscriptions with `confirmed_at <= event.created_at`. With no cursor it starts at the newest event. Operator webhooks marked internal get every event. Only internal webhooks get `incident.updated` and `incident.merged`. The latter includes the destination's ID and number in `mergedInto`. Emails also leave out edits, and a change that has its own update: people get one email for each piece of news.
- `publish` has one cursor per target, `publish:<target id>`. It reads the newest sequence number, renders, uploads, then stores that number. A target is due at least every 15 minutes, and sooner when its cursor is missing or behind the newest `incident.*`, `update.posted`, `component.status`, `components.changed`, `maintenance.changed`, `settings.changed` or `publish.requested` event. A failed upload leaves `seq` alone, records `attempted_at` and `last_error`, and is retried after a minute. A directory is updated file by file and never swapped for another, because a web server's container may have it mounted.
- `statuspage` reads everything for a page, or for a whole static copy, through `Store.View`: one unchanging view of the database. Otherwise a change made between two queries could publish the new internal name of something that was public a moment earlier.
- The front page, feeds and `status.json` get the time of each refresh. Other HTML pages keep their stamp while their rendered content is unchanged. `statuspage` remembers each path's digest and stamp in `static_page_stamps` across restarts. Each target's manifest limits uploads to changed files. Detail and history pages check `status.json` for the age of the whole copy so an unchanged page alone never triggers the 30-minute warning.

**Signing up.** Email confirmations name all selected public components or say that the subscription covers everything. Signing up again with another selection sends a link of its own, and changes nothing until that link is confirmed: a subscription keeps its selection, and links sent earlier go on working. Confirming one replaces the selection. For all mail, SMTP acceptance of the message completes delivery even if QUIT fails.

**A published copy.** `FIRSTLINE_STATUS_URL` is the address of the published copy that visitors use, if there is one. Links to pages lead there from the console, feeds, `status.json`, emails and webhooks. Links to confirm a subscription or end it always lead to Firstline itself, because a copy can't answer them.

## Monitors

**Who runs what.** The leader's tick runs the server's probes, late heartbeats and unfinished runs. Every replica probes through the runners connected to it. `ClaimMonitor` moves `next_run_at` only while it's still what the caller read, and a result is stored only while the claim stands. So two replicas never both store one, and a connection that breaks during a probe gives the claim back. A claim lasts only as long as the probe can take. If a restart or an edit loses the result, the probe is repeated then, not after the interval.

**Deadlines.** `Monitor.DueAfter` is the only place that works one out: the first scheduled time later than one minute after the last report, or an interval after it, plus the grace. `domain/cron.go` has the schedules and their rules for clock changes. A start never moves a deadline, except the very first. After a leader takes over, a late heartbeat waits up to five minutes plus its grace.

**Runs.** `monitor_runs` keeps the newest 50 of each heartbeat. An end closes the open run with the same `rid`, or without one the newest that's open. A run that's still open a grace after its start, or an interval if there's no grace, becomes `unfinished`, and the check fires. That uses up the deadline that waited for the run (`WaitsFor`), so it counts once and the next one that doesn't come counts too. The output is masked before it's stored.

**Unknown.** A probe that couldn't be done, because of its runner or because the system refuses pings, makes its check `unknown`, with the reason. `unchecked_since` says since when, and only a real look clears it, or a move to another place: reconnects and restarts don't start the count again. A monitor that's marked because its runner is away becomes due, so it's looked at once the runner is back. A check that was firing stays that way, because clearing it would announce a recovery that nobody saw. An `unknown` row in `alerts` still marks the time for the uptime. `last_seen_at` decides whether a runner is away. While a runner that was there after a job's last report hasn't been seen since the next was due, the late heartbeat waits. That holds however far apart the clocks of two replicas are, because a runner that's there is soon seen again. When one was away while a report was due, the heartbeat gets until its next deadline, at most seven days, once for each report (`cut_off_at`).

**Derived checks.** A certificate and the connection to a runner have checks of their own in the built-in source, with the key `<monitor id>:certificate` or `<runner id>:connection`. A third, `monitors:unchecked`, fires for what nobody has been able to check for five minutes. The time that a runner is away is left out of the five minutes, apart from the first minute of each absence, which the check for its connection needs to fire. `ConnectRunner` adds it up in `away_ms`. A leader that isn't settled leaves it as it is. They have no component, open internal incidents and aren't affected by check rules. A certificate's check is muted and unmuted with its monitor's. A runner's is suppressed while every component with an unmuted monitor that needs it is in a maintenance window. If all of those monitors are muted, it's their components that count.

**Looking again.** After its first failure a probe looks again after a third of its interval, at least 10 seconds and at most a minute. Any more looks that it needs before it fires come at the interval, so asking for more failures still buys the time that it says. When an action in an incident ends, the monitors behind its failing checks are due at once (`LookAgain`) and go on as they do after they first fired. A probe that's under way then is discarded, because it began before the action ended.

**Comparing.** An imported monitor has a muted check and `compared_with`, which names it in the tool it came from. The old check is looked up when it's needed, because it may only turn up with its first alert. Unmuting ends the comparison, however it's done.

**History.** `monitor_hours` has one row an hour for a year, with the number of probes, the failures and the lowest, highest and total time of those that answered. Uptime comes from `alerts`, which are kept for 400 days for the built-in source. The time a check was `unknown` is left out.

## Named requests

The admin API reads and replaces a single catalog at `/api/v1/requests`. PUT needs the ETag in If-Match. The catalog occupies one settings row on both databases. Store logins are sealed separately against the store name and omitted from the API. File ownership is per entry. A request's body is JSON text, so that no client rounds its numbers when it sends the catalog back.

Saving the catalog gives each request a version: a hash of its settings, the hosts and reference of each secret it uses, and the settings of the store that a reference points at, followed by an ID that's new whenever the hash is. Pending calls and grants are bound to that version, so putting settings back doesn't bring them back. Editing anything else, or replacing a store's login, leaves them alone.

A kind of secret store is a provider, and [integrations.md](integrations.md#secret-stores) says how to add one. The defaults of its settings are stored with the rest, so that a version with other defaults doesn't send the login anywhere else.

Each request contributes a tool to the shared registry. The checked arguments, a preview and the version travel together in the stored call. Policy sees only the arguments. At execution, outside the transaction, Firstline checks the version, records each secret and reads it. Because a store can take seconds, it then checks the version, the incident, the run, the responder's switch and policy once more, and sends one request. A call that nobody approved isn't sent if it needs an approval by then. Admin trials use the same execution path. Status text, response headers and transport errors stay out of the result.

**Sent from a runner.** `internal/requests/exchange` fills in a request, sends it, selects the answer and masks it. The server and the runner both use it, and it imports nothing of the store. A request with a `runner` goes through `http_request`, which every other part leaves out: the runner reports it with class `platform` and the addresses it lists, only to a server that said in the handshake that it knows it, and nothing with that class is offered or can be called by name.

- `requests.Reach` finds the runner and says whether it's missing, offline, too old, doesn't list the address or can't be given secrets. It's asked before the call is queued and again before it's sent.
- The row in `runner_calls` holds an order: the request's name, version, arguments and who asked. The replica with the connection turns it into the request and reads the secrets. In the transaction that claims the row it checks the version, and for a responder's call the incident, the run and policy too. Neither the settings nor the values are in the row.
- The signature covers the arguments and the hash of the values, as for commands. The runner checks it, fills in the values and compares the address with its own list. It refuses a listed name that resolves to a loopback, link-local or metadata address when it connects.
- An output that starts with `HTTP ` is an answer. One that starts with `It didn't run` means that nothing was sent. Anything else, or no output before the deadline, leaves the outcome unknown.
- The tool call has the runner's ID, so policy rules for a runner apply and a grant covers that runner only. The runner's name is part of the version, but only when there is one, so requests without one keep the version they had. The version of a request with a runner is saved under a key of its own. A server from before that, such as the other replica during an upgrade, finds none and refuses the request instead of sending it itself.

## One approval per command

The server advertises command support in the WebSocket handshake. The runner advertises only enabled actions, with a revision derived from a fresh session nonce and the configuration file. The server binds the call, caller, reason, arguments, incident, run and runner to that revision in the existing tool version column. Approval, execution and dispatch compare the binding. The replica with the socket checks the incident, the approval and policy in the transaction that claims the call, and the responder's switch if a run asked for it. In place of an approval, [a rule can allow the command](#rules-that-stand-in-for-a-person). Only one replica can claim it. An approval ends an hour after it could first be seen, or when a person takes over after giving it. A command that a rule allowed ends when a person takes over after it was asked for. It counts if the call started within the hour, so a running script isn't cut short by it.

The signature includes the reason as well as the usual arguments, class, revision, deadline, runner and call ID. The runner checks the session against freshly loaded settings. A command belongs to that connection and is cancelled on disconnect. The runner records the call ID before execution as for other actions. A lost answer does not authorize another execution.

When its settings or tools change, the runner normally connects again to say so. It puts that off while a command runs that the new settings still allow, and stops one that they don't. With `ask_for_the_rest` they allow every command that they don't rule out.

An error that starts with `It didn't run` means that the command had no effect. One that starts with `The outcome is unknown` or `The command may still be running` leaves `ran` at `unknown`. After anything else it ran. The runner puts its own words before the script's output, so a script can't write them.


For a container script the signed arguments include the full container ID, image ID and inspected user. The runner checks them against the named container. A stop, takeover, resolution or switch-off can still race a command that was already sent. The connection owner checks once a second and requests cancellation. This cannot undo earlier effects. An approved or running command keeps the correlator and `resolve_incident` from resolving the incident. A person still can.

The server advertises secret support in the handshake. A runner opts in only for HTTPS or loopback. Tool arguments and the queue contain references and an access version. The version changes with the access entry or its store, even after an edit is reversed. The connection owner checks the approval, records each secret read, fetches outside the sender loop and rechecks the version in the claim transaction. A new signature version binds a hash of the environment values to the call. Only the WebSocket message carries those values.

The runner masks combined output before shortening it or recording the pending result. If the full output exceeds the capture budget it withholds it. The sending replica masks again before storage while it holds the spellings, until the answer or deadline. Another replica receiving a pending result after reconnect has no such copy and does not fetch the secret again. Dropping references does not wipe Go memory.

### A key for a single run

A script can also ask for a secret that isn't allowed on its runner. `requests.CommandAccess` sorts a script's secrets into the allowed ones and those for one run, and gives the access version that covers both. `Invoke` stores the second kind in the call as `_oneTimeKeys`, which no caller can send. Everything else follows from that argument: `NeedsAdmin`, the lines of the approval, its plain words and the audit entry `secret.once`.

- `secrets` names an entry under Secret access. `keys` holds objects with a variable, a store and a key, because a store can call a key anything: a path, a reference with spaces and commas, or the name of somebody else's entry. `runnerproto.ForRunner` turns both into bare variables before anything is signed, so a runner never learns where a value comes from, and one from before `keys` works too.
- `find_key` is a `read` tool that exists only while a store has `askForKeys` and a connected runner takes secrets. It calls `List` of the store on the replica that runs the tool, and gives up to 20 matches for the words asked for, as JSON through `redact.JSON`. A key that masking would change, or that doesn't fit on a visible line, is only counted. The search looks at no more names once it has 20 to show, or 100 that it can't show, and gives the number of the rest. It takes an open incident that no person leads, and 20 calls per incident are the limit, counted in `tool_calls`. A signed-in person isn't offered it, because an admin sees every name with **Test login**.
- A key from a store can only be proposed once a search in the same incident showed it, made with the settings the store has now. So nobody is asked about a key that the model made up, and what the store calls it comes from the store. A `StoreKey` that is only a beginning, such as an item in 1Password, has to be completed. Whether the rest exists shows when the value is read, because a proposal makes no request to the store.
- Each store and each entry under Secret access has its own version in the catalog, `store:<name>` and `secret:<name>`, renewed when its settings, its login, its switch or its reference change. A secret that Firstline holds itself also binds the sealed value. Dispatch compares all of it, and `CommandValues` looks up once more that an admin decided.
- A rejected key is refused to runs and tokens for the rest of the incident, until a person writes to the responder or answers a question after that. Why somebody rejected something never counts, in the console or in chat. A key is the same one in another spelling that the store takes for it (`Definition.Plain`). An ID instead of a name isn't recognised, nor a section that could be left out, because only the store knows what they stand for.
- The binding of such a call to its runner has one more element than that of other commands. A version from before 0.14 computes another one, so it withdraws the call instead of letting any responder approve it. It also drops `askForKeys` when it saves the catalog, which leaves the switch off.

## Plugins

Admins can install JavaScript plugins. `plugin/fit` makes secret stores out of them. A WebAssembly module can't be installed yet. The engine runs JavaScript and WebAssembly that Firstline didn't write, so the server treats a plugin's process like a stranger on the network. What's below is true for both, unless it names one.

**The process.** Each plugin has one per replica. It's this same binary, started as `plugin-child <role>` before anything else is read. It ends after a minute without a call. It gets no environment and no open files besides the two pipes. First it locks itself (`plugin/cage`), then it says whether that worked, and only then it gets the code. The server calls `Host.AllowUnlocked` when an admin [allows code to run without the lock](security.md#the-code-of-plugins) in Settings. Turning that off stops any unlocked processes at once. The author's tools allow code to run without the lock in a folder of their own. After one that couldn't lock itself none starts for a minute. macOS, Windows, other processors and builds with cgo or `-race` have no lock and say so.

**The lock** is for good and needs no rights: no files, sockets, programs or shared memory, 192 MB for data and not more than 64 MB in one go (the kernel's own limit lets a single large piece through), no `mprotect` (which gets around that limit), no memory that runs as code, and a seccomp filter with the calls that Go's runtime makes. Nothing limits the threads of a process whose code got out of the language. Each takes some 24 KB from the kernel, and if a container runs out of memory by that, the kernel ends this process, and on Kubernetes the whole container. A Go release can need another call. Then the job "plugins" in CI fails. It runs the attacks on real computers with either processor, in 512 MB. Scripts alone need about 170 of that, and compiling AWS's library while pages go out about 330.

**The server's secrets.** The server isn't dumpable, so another process of its user can't read its memory or environment. In the image tini has that environment too. Its file can be run and not read, which closes it in the same way, and `env` starts it because Docker's own rights would undo that. The workflow "Image" checks it.

**The pipe** (`plugin/run/frame.go`) changes with any release, because both ends are the same binary. After a call or an answer one frame of that call is due, and one more after the word to stop, which can cross a question on its way. Any other one ends the process, and sizes are checked before anything is read. The server reads what's due whether or not somebody waits for it. No write, start or call waits without a limit.

**Two seconds of calculating** are seconds of a processor on Linux, so a busy computer isn't held against the code. Elsewhere they're by the clock. Either way the call's own time ends it. A script stops when it's told to and a module doesn't, so that ends the module's process, and the calls beside it with it. The seconds belong to the process, not to a call. So if a module's call had company, it's blamed only after it ran once more alone, or if it had changed something before.

**The scope.** What a call may ask for is in a `run.Scope` that's made for that call alone: addresses, the logins that Firstline adds there, and the limits. Its transport has to come from `internal/outbound`, which limits an answer's headers while they arrive. Its `Report` says what the server saw itself, whatever the code claims. For a page that's one of four: nothing left, nobody knows, the service said no, or it said yes. Whoever sends pages goes by that, and sends the plain form only after "nothing left", with `Scope.Send`, which doesn't count what the code used up. If the code runs a second time in one attempt, both runs get the same `Call.Until`, or the second would take the time for the plain form. A call whose process ended runs once more by itself, unless it had sent a page or something other than a GET.

**How many.** One process is awake at once below 1 GB of memory, two from 1 GB and four from 2 GB, and one more that only channels get. The one that has been idle longest makes room. Otherwise calls wait in order, channels first, on their own time. After five crashes in ten minutes a plugin starts at most every 5 seconds, except for channels. `Host.Close` ends all of it and comes back when nothing is left.

**Words.** `api.Problem` and `api.Crash` hold what the code said. Their `Error()` doesn't, so nothing of it gets into a log by accident. The engine takes a login out of the answers that the code gets, and not out of what the code says: it doesn't know which settings are secret and may be read. So whoever shows a problem, a crash or `Session.Said` masks those first.

**A host starts the program that it's in,** as `plugin-child <role>`, so that program has to call `run.Child` first. In a package whose tests have a host, `TestMain` does it, as in `plugin/kits`. With `-race` there's no lock, so those tests need `AllowUnlocked(true)`, and a module in Go takes ten times as long to compile.

**From a file to a provider.** `plugin/file` reads `provides` and the code, and checks both against each other as far as it can without running anything. `plugin/fit` makes the `Definition` of the family out of that, so the rest of Firstline doesn't know who wrote a store. `fit.Plugin` is one version: `Check` before somebody installs it, `Provide` to put it into the registries, and `Close` once the next version is there. The comment of the package has the order. A few rules are its own:

- What the code keeps in `state` is in the server's memory, for one version of a plugin and one set of settings, until an hour after the last call that worked. If a call fails and the last answer was a 401 or 403, that's dropped. If there was something, the call runs once more without it, unless it had changed something.
- `check` counts only if Firstline saw a 2xx itself.
- An `invalid` problem has to name a field from the file. Anything else is a mistake in the code.
- Every error is in words that begin with the plugin's name, without the secrets that somebody entered or that this request got before. What it wraps has none either.
- What the code says about a good answer that it doesn't take a secret from only goes to the plugin's page, because the secret can be in it.
- `Options.Ran` hears of each run. `plugin/service` keeps the last 20 that crashed or wrote something down, until the plugin is removed. An update doesn't clear them, so each says whether it was another file.

**What can't change.** `plugin/api` is what authors write against. `testdata/1/api.json` holds all of it, and a test fails when something in there changes. Limits can go up and never down. `since` in `api.go` names the release that first takes code, so look at it before that one.

**The engines.** The one for JavaScript is pinned to a commit, because it has no releases. wazero, the one for WebAssembly, has some. `.github/scripts/plugins.sh` runs the attacks against the released binary in a small container.

### When an engine has a hole

No scanner reports the advisories of either engine, so the workflow "Advisories" asks both projects every day whether there's one that our version might not have the fix for. `go run ./internal/advisories check` asks the same by hand. If there is one, a pull request brings the update, and a person merges and releases it. Three jobs do that with `internal/advisories`, and none of them runs the updated engine:

| Job | May | Does |
| --- | --- | --- |
| `look` | read | Finds the smallest update that has the fixes, and makes the new `go.mod` and `go.sum` |
| `try` | push, start workflows, set a commit's status | Checks that the two files differ from ours in versions only, commits them and the next version to `fix/plugin-engines`, starts "CI" on that branch and waits for it |
| `tell` | write issues and pull requests | Opens or changes the pull request |

- **Which update.** The smallest version that the advisories name. If one names none, it's the newest commit, and the pull request says that somebody has to read whether the fix is in there. An update that needs a newer Go, or changes more than versions, is left to a person.
- **The tests** are the whole workflow "CI", with a token that can only read. It builds and starts the image too when it's started like this. GitHub doesn't show the checks of a run that was started by a dispatch on a pull request, and holds back the runs for a pull request that a workflow opened until somebody approves them. So `try` puts the result on the commit as a status. It only counts for a run of that very commit.
- **Said once.** There's one pull request at a time, and it's changed in place. If one is closed without merging, nobody asks again about its advisories. The comment `<!-- engines: … -->` at the end of its text remembers which those were. Once somebody else commits to its branch, the branch is left alone.
- **An issue instead** if there's no update, or if `main` has the fix and the last release doesn't. It works in the same way.
- **What an advisory says** is a stranger's text. `engines.go` lets the ID, one of four words for how bad it is and a title without special characters through, and nothing else.
- An advisory that doesn't concern us goes into `seen` in `engines.go`, with the reason.

The repository needs **Allow GitHub Actions to create and approve pull requests**, under Settings > Actions > General. Without it the job `tell` fails and says so. A job that fails, also because GitHub didn't answer, is a mail from GitHub to whoever last changed the schedule in the workflow.

GitHub stops the schedule in a public repository after 60 days without activity, and nothing in the repository can notice that. For that there's the last job: if the secret `ADVISORIES_HEARTBEAT` has an address, it's called after each run in which everything worked. A [heartbeat](monitoring.md) in a Firstline that expects one each day then says when it stops. "Enable workflow" on the workflow's page starts it again.

**Releasing** is a version in eleven files, a tag and notes. `.github/scripts/version.sh 1.2.3` writes the version, and the pull request for an engine has that already. A tag `v1.2.3` starts the workflow "Image". It has to come from a person, because a tag that a workflow makes with GitHub's own token starts nothing. The form for a new release on GitHub makes one too.

### WebAssembly

`Host.Script` adds a script, and `Host.Module` a module. Only a module needs `Plugin.Compile` and `Plugin.Ready`, because it takes seconds until it can run. `Compile` also finds a mistake in a script. Everything after that, from `Plugin.Open` on, is the same for both. `testdata/1/module.json` in `plugin/api` holds how a module talks, for whoever writes a kit.

**Compiling** has a process of its own, which makes machine code, runs none of it and ends. One module is compiled at a time, for all plugins together. That takes one of the ordinary places, never the one that only channels get, and whoever waits for a place gets a turn between two modules. The quick ones go first, and one that's new goes last. `Compile` says how long it took, which is what `Host.Module` wants to know after a restart. 0 stands for an install, which has the tighter limits.

| Process | Data | In one go | Of a processor |
| --- | --- | --- | --- |
| Runs a script | 192 MB | 64 MB | 2 s between two requests |
| Runs a module | 272 MB, and up to 64 MB for each call | 96 MB, and 64 MB after the second lock | 2 s between two requests |
| Compiles a new one | 352 MB | 96 MB | 20 s |
| Compiles one that was let in | 384 MB | 96 MB | 40 s |

- AWS's library makes a module of 14 MB and takes 3 to 5 s and 240 MB. The limit counts more than what's in use, some 340 MB there. Just below what a module needs it sometimes gets through, so the limits have room above that.
- **Modules need 1 GB for the container.** In 512 MB two of them that take all they may are more than there is, and so is one beside another that's compiled. The kernel then ends a plugin's process before the server, but on Kubernetes the whole container. Scripts are fine there.
- Whoever has waited for a place for more than a second gets the next one: until then, no other plugin's process takes new calls, only pages. Otherwise a plugin whose calls overlap would keep its place for ever.
- A refusal is remembered until the plugin is closed: it isn't a module, needs more than its limit, or doesn't start. If something else ended the process, usually a computer without memory or threads, it's tried again, each time after twice the wait. So is one that isn't done after 5 minutes by the clock. A call that waited in vain gets `ErrCompiling`.
- **Machine code is in the server's memory and nowhere else**, so nobody who can write to a disk or to the database can plant any. Each replica makes its own, again after each restart. wazero wants a folder for that. `plugin/module/kept.go` fills a private field of it instead, and a test fails when an update moves that field. If a process can't load machine code that worked before, it's made again. If it never worked, the module is refused.

**The lock has two steps.** Machine code has to get into memory that can run, which is what the lock is there to refuse. So a module's process may do that until `cage.Seal` puts the filter for scripts on top of its own, and it does so before the first instruction of the module. The server believes nothing before the process said that this worked too. A process that compiles never gets such memory. wazero asks for it when it's done, and the filter answers that it worked and does nothing.

**What a module has.** Its memory is made for one call and gone after it, so two calls never see each other, and only `state` stays. It has WASI's clock, random numbers and output, and no files, arguments or environment. All the calls of a process share what its limit leaves, counted by `module.Program.Share`. So too much memory ends a call with a message, and not the process with the plugin's other calls. If others had the rest, the call runs once more alone. Two things aren't counted, because wazero has no limit for them: the stack of a function that calls itself without end, and a table with millions of entries. They end the process, and each call in it that hasn't sent anything runs again in the next one.

**The digest** of a module comes from the process that unpacked it. The server only looks whether it can be one, because it never unpacks a module itself. What an admin agrees to is the digest of the whole file, which the server makes.

**Why it crashed** is what the language printed, with the engine's reason below it. If the engine ended the module, for example at a place outside of its memory, that comes first and the author's own lines are below.

**Collecting garbage** has to wait for a module that calculates, and everybody else waits for that. So a module's process does it only while nobody calculates, or once it runs out of memory. A call beside one that calculates without end can still wait for it, up to its 2 seconds.

**Updating wazero** can move the field, name machine code in another way, or need another call of the kernel, more memory or more time. The tests of `plugin/module` and the job "plugins" show each of these. The job also prints what compiling AWS's library took.

**The kits.** `kit/go` (Go and TinyGo) and `kit/rust` make WebAssembly modules, and authors take them from here. A module keeps the kit that it was built with for years, so a kit says only what every Firstline since the first with modules understands. A new field in `plugin/api` also belongs into both kits, and their tests fail until it's there. `.github/scripts/kits.sh oldest` runs all of it with the oldest versions that the kits name, as CI does, and `newest` with the newest there are, which the workflow "Kits" does every week. It builds modules in all three languages and runs them in the tests of `plugin/kits`, through `plugin/run` and in a locked process. By hand that's `CGO_ENABLED=0 FIRSTLINE_TEST_KITS=<folder> go test ./internal/plugin/kits`, and without the variable those tests are skipped.
