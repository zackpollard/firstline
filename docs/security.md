# Security

Firstline gives a language model tools on production machines while attackers can influence what it reads: log lines, alert text, container names. This page says what stands between the two, and what doesn't.

## What the agent can do

The agent has no shell, no files and no network of its own. Claude Code runs with its built-in tools switched off, so the only thing it can do is call Firstline's tools, and every call goes through one place that:

1. checks the arguments against the tool's schema;
2. asks the policy, which answers allow, ask or deny;
3. writes the call to the audit log before anything runs;
4. runs it on a runner, which checks its own allowlist on the host.

If the agent is tricked, the most it can do is what the policy already allows without asking. Choose those rules with that in mind. Out of the box it starts in **observe** mode: it can read what runners offer, and every action waits for a person.

- An approval runs exactly what you were shown. The text comes from the stored call, not from the model, whose own reason is shown apart and labelled.
- A standing approval covers one tool on one runner for one incident, and never overrides a deny.
- Only a person signed in to the console can approve. API tokens and other agents can't.
- The agent can't close an incident while its checks still fire, lower its severity below what the checks say, or publish a postmortem.

## What it reads

Everything from outside is marked as data before the model sees it, and the model is told that nothing in there is an instruction. That helps, but no model follows it perfectly, which is why the limits above don't depend on it.

Credentials are masked on the host before output leaves it, and again before it's stored. The masking knows common shapes (keys, tokens, `password=`, private keys). It can't recognise a secret that looks like ordinary text, so don't let runners read files that hold them.

What the agent reads is sent to Anthropic under your own account and terms.

### Memories

A log line can try to plant an instruction for a later incident. Firstline always wraps memories as untrusted data, including ones a person wrote or confirmed. Each shows its writer, time and confirmation state. Check the evidence before acting. Keep standing procedures in runbooks.

The responder can correct or retire unconfirmed responder notes. It can challenge a confirmed memory only by linking a separate note with `contradicts`. API tokens with the `agent` or `admin` scope can edit and retire any memory, and `admin` ones can delete it, but none can confirm. A tool that changes confirmed content clears confirmation. The audit log keeps the previous text. Firstline masks credentials in what `recall`, `remember`, `update_memory` and `record_change` are given before storing the call or what it writes. All change writers, including `POST /api/v1/changes`, mask credentials in the title, body, URL and author before saving. As with logs, keep secrets out in the first place.

## What the public sees

The status page is built from its own small set of fields. Internal names, hosts and alert text never reach it. Updates written by the agent are refused if they contain addresses, host names, file paths, internal component names or anything on your own list (**Settings > Status page**).

## Runners

See [runners](runners.md). Runners dial out, each has its own key, every call is signed by the server, and no call runs twice.

## Accounts and tokens

- Passwords are hashed with Argon2id. Sign-in slows down after failures. With several replicas, each counts on its own.
- Stored credentials are encrypted with `FIRSTLINE_SECRET_KEY`. Anyone with both the database and that key can read them, so keep them apart in backups if you can.
- Session, API, runner and link tokens are stored only as hashes.
- People who aren't admins can't point their paging channels at private addresses unless you list them in `FIRSTLINE_OUTBOUND_ALLOW`. Admins can: monitors and tool servers are often on private networks.

A token stops working if its creator is disabled, deleted or loses the admin role. The token list shows why. Restoring the account and its admin role restores an unexpired, unrevoked token.

### Monitor and tool server credentials

Every signed-in viewer can read monitor and tool server URLs and literal monitor headers. Keep credentials out of URLs, including query strings. For a monitor, store the credential as a secret and reference it in a header, for example `Authorization: Bearer {{secret.name}}`. Firstline substitutes the value when it runs the check.

Tool server headers work differently. Enter the credential in the server's header settings. Firstline encrypts those headers and omits them from API responses. It does not expand monitor secret references there.

## Watching the watcher

An incident tool that's down during an incident is worse than none. Run the [watchdog](../deploy/compose/watchdog.yaml) on another machine. It pages through its own channels when Firstline stops answering, stops working, or can't get its pages out.

## Reporting a problem

Report vulnerabilities through [GitHub's private reporting](https://github.com/zackpollard/firstline/security/advisories/new), not in a public issue.
