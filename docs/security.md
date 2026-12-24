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
- A standing approval covers one tool on one runner for one incident, and never overrides a deny. It ends when the tool server, script or repository that it covers changes.
- Only a person can approve: signed in to the console, or in a chat where they linked their account and [turned approval on](#chat-accounts-and-approvals). API tokens and other agents can't.
- The agent can't close an incident while its checks still fire, lower its severity below what the checks say, or publish a postmortem.

## What it reads

Everything from outside is marked as data before the model sees it, and the model is told that nothing in there is an instruction. That helps, but no model follows it perfectly, which is why the limits above don't depend on it.

Credentials are masked on the host before output leaves it, and again before it's stored. The masking knows common shapes (keys, tokens, `password=`, private keys). It can't recognise a secret that looks like ordinary text, so don't let runners read files that hold them.

What the agent reads is sent to Anthropic under your own account and terms.

### Repositories

Only admins can connect or test a repository. Choose the GitHub App, a separate read-only token or a deploy key. Verify the SSH host keys before adding them. Firstline refuses unknown keys and HTTPS redirects. The API never returns credentials and requires them again when the URL changes, unless the edit says that the repository is public. A public HTTPS repository gets no credential.

A connected branch and its history are available to the responder and agents using `/mcp`. Commits, filenames and file contents, including instructions in AGENTS.md, are untrusted data. Only the admin’s description is guidance. The same masking limits apply as for logs.

Firstline hides `.env`, `.env.*`, `*.pem`, `*.key` and `id_*` in every directory. Add `hidden` patterns for anything else that might contain secrets. Patterns match a name or repository-relative path, ignoring case. A star can cross directories. Hiding a directory hides everything below it. Diffs report how many hidden files changed without listing them. Check older names too. A visible file or commit message can repeat private information.

Hiding a file does not keep it out of Git history on disk. Protect each replica’s `repositories/` folder under its data directory like the repository itself. You can remove a cache, including after disconnecting a repository. Firstline fetches it again on demand while connected.

Firstline seals the GitHub App private key and discards the webhook and client secrets. Protect the key like access to every repository in the installation. Only install the app where it is needed. Git and Actions use separate installation tokens scoped to one repository. Listing repositories uses a separate metadata-only token. Tokens stay in memory. Disconnecting forgets the key locally. Delete the app on GitHub to revoke access there too.

An optional workflow token is separate from Git access. Restrict it to Actions on this repository. [What it can still do](responder.md#the-token). Keep write access to contents inside the trusted workflow. The workflow must independently check the base, paths and patch, enforce its own guard and run tests before merging. Treat all inputs as data. Avoid substituting them into shell commands and printing them in logs.

An exact patch can include private lines next to an edit. Firstline seals the patch and file contents. Only a signed-in admin can retrieve the diff, even when an API token has admin scope. GitHub receives the exact compressed patch as a workflow input. Restrict access to workflow inputs and logs accordingly. Keep file contents and command output out of the reason that the workflow returns, because everyone who can see the incident reads it. The approval page includes the title, files and incident link. Never put secrets in titles, reasons or checks.

### The responder’s experience

Firstline separates the responder’s observations from instructions people wrote. It masks credentials, rejects common forms of orders and supplies experience as untrusted data. Every new line points to the current incident and is visible on the overview for a week. This filter cannot prove that a claim is true. Check the evidence before copying a line into a trusted runbook.

Scripts that ran are part of that experience. A stored secret only appears by its name. A password or token written into a script is masked when Firstline recognises it, as in `DB_PASSWORD=…`, `--token …` or an address with a password. It misses others, such as `curl -u name:password`. Don't approve a script with a password in it. Use a [stored secret](runners.md#secrets-for-scripts).

A review receives recorded outcomes, changes, incident notes, the time containers last started, and excerpts of what the responder read, masked and marked as untrusted. The responder read the same text with more rights. A line planted in a log can at most keep the review from asking a question that could wait, and the incident shows the line. The review cannot page, approve or operate systems. It can only write about components of the incident it looks at, and policy applies to what it saves. Only a signed-in person with responder access can correct outcomes, pin lines or promote observations. A record of each version remains after an edit.

### Memories

A log line can try to plant an instruction for a later incident. Firstline always wraps memories as untrusted data, including ones a person wrote or confirmed. Each shows its writer, time and confirmation state. Check the evidence before acting. Keep standing procedures in runbooks.

The responder can correct or retire unconfirmed responder notes. It can challenge a confirmed memory only by linking a separate note with `contradicts`. API tokens with the `agent` or `admin` scope can edit and retire any memory, and `admin` ones can delete it, but none can confirm. A tool that changes confirmed content clears confirmation. The audit log keeps the previous text. Firstline masks credentials in what `recall`, `remember`, `update_memory` and `record_change` are given before storing the call or what it writes. All change writers, including `POST /api/v1/changes`, mask credentials in the title, body, URL and author before saving. As with logs, keep secrets out in the first place.

## What the public sees

The status page is built from its own small set of fields. Internal names, hosts and alert text never reach it. Updates written by the agent are refused if they contain addresses, host names, file paths, internal component names or anything on your own list (**Settings > Status page**).

## Runners

Treat script descriptions and argument help as the host owner’s words. Keep secrets out of arguments, defaults and descriptions. They can appear in approvals, the timeline and model input. Use a fixed executable that treats its arguments as data. Avoid shell interpreters and programs that evaluate input as code.

See [runners](runners.md). Runners dial out, each has its own key, every call is signed by the server, and no call runs twice.

A runner's own file limits what the server can do there, even one that has been broken into. With `monitors: true` in it, the server can find out what the addresses under `network` answer: a monitor can look for any text in an answer, and a DNS check returns records. List only addresses whose answers may be known to whoever controls the server.

## Accounts and tokens

- Passwords are hashed with Argon2id. Sign-in slows down after failures. With several replicas, each counts on its own.
- Stored credentials are encrypted with `FIRSTLINE_SECRET_KEY`. Anyone with both the database and that key can read them, so keep them apart in backups if you can.
- Session, API, runner and link tokens are stored only as hashes. So are the addresses that jobs report to, and the ping key. The UUID of a job in Healthchecks opens its address once the job has moved here, so an alert about it is stored with a hash of the UUID and without the UUID itself.
- People who aren't admins can't point their paging channels at private addresses unless you list them in `FIRSTLINE_OUTBOUND_ALLOW`. Admins can: monitors and tool servers are often on private networks.

A token stops working if its creator is disabled, deleted or loses the admin role. The token list shows why. Restoring the account and its admin role restores an unexpired, unrevoked token.

### Monitor and tool server credentials

Every signed-in viewer can read monitor and tool server URLs and literal monitor headers. Keep credentials out of URLs, including query strings. For a monitor, store the credential as a secret and reference it in a header, for example `Authorization: Bearer {{secret.name}}`. Firstline substitutes the value when it runs the check.

Tool server headers work differently. Enter the credential in the server's header settings. Firstline encrypts those headers and omits them from API responses. It does not expand monitor secret references there.

## Watching the watcher

An incident tool that's down during an incident is worse than none. Run the [watchdog](../deploy/compose/watchdog.yaml) on another machine. It pages through its own channels when Firstline stops answering, stops working, or can't get its pages out.

## Reporting a problem

Report vulnerabilities through [GitHub's private reporting](https://github.com/zackpollard/firstline/security/advisories/new), not in a public issue.

## Named requests

Choose a separate read-only key for each app. Restrict its permissions in the app, even if the request is classed as a read. Use HTTPS. HTTP sends the key in clear text. Allow only hosts you control. Private addresses work, certificates are checked and redirects are never followed. Firstline gives the call 20 seconds and reads at most 1 MiB. If the answer is lost, check the app before repeating an operation.

Firstline seals the store login. It fetches a referenced value for each call and keeps no cache. Each time it reads one, it records the secret's name, the request and the call, also when the request isn't sent after all. The approval, tool arguments and settings are visible to people who review them. Never paste a key into a description, address, argument, example saved as a body or plain header.

Firstline drops unselected fields and masks the key before shortening an answer, however it's escaped for JSON, a URL or a web page, and in base64 and hexadecimal. Keys shorter than eight characters are refused because masking them could hide ordinary text. Masking cannot detect arbitrary transformations, fragments, other private data in a selected field or information conveyed by status or timing. The receiving app can log or forward what it gets. Prefer status alone or a few scalar fields from a trusted endpoint.

A request can be [sent from a runner](runners.md#sending-a-named-request) instead. The host's owner decides which addresses it may go to, whatever the server asks for. Whoever breaks into the server can send those apps any method, header and body, so list only apps for which that's acceptable. The runner's owner can read the secrets that such a request uses. A secret's entry has to allow both the address and the runner. The runner masks the answer before it's kept or sent back, and the server masks it again. A listed name is trusted to resolve to the right place, except that it can't lead to a loopback, link-local or cloud metadata address.

## Plugins

A plugin's file comes from a stranger, whoever it says it's by. There's no code in it, so nothing of it runs in Firstline. It can still mislead:

- **A runbook is an instruction to the responder.** It's a draft that the responder can't see until a person takes it over, and that needs the version they've read. A replaced one is a draft again.
- **A request uses your login.** It asks each time until an admin changes that, also after an update replaced it. Whether it only reads is what its author says. The page shows its method, address, headers and body. A key you enter is only allowed to go to the hosts of the requests you picked, and is stored under a name of its own, so a file can't choose one that Firstline goes by.
- **A check rule can make a failure count for less.** It isn't ticked at first, in an update neither, the page lists the checks it would decide for, and it comes after all the rules you have. It can't mute a check.
- **A tool server gets what the responder sends it.** It starts switched off and without a login, and its tools count as dangerous.
- **An update goes by an ID that anybody can write.** The page says who made the plugin you have and where it came from. It warns, and ticks nothing, if the file says something else about its maker, or isn't a newer version. A copied name still fools it, so go by where you got the file.

What the responder reads of a plugin while it's installed, such as a request's description, is marked as text from outside. Characters that nobody can see are refused, so what's shown is what's there.

Only a signed-in admin can look at a file, install, update or remove, and not an API token. What's installed is exactly the file that was shown. Firstline doesn't look for updates, and has no list of plugins that it vouches for. Compare the SHA-256 with what the author publishes.

Whoever renames what came from a plugin changes nothing about that: it's still off with the plugin, and still marked as text from outside. After the plugin is removed, what's left is yours. It counts again even if the plugin was off, and its text isn't marked any more.

When the server fetches a file from an address, that address can see it. An address in your own network works because an admin entered it. A redirect only leads to public ones. What's after the path in an address, or a login in front of its host, doesn't get into the log, the database or the console.

## Chat accounts and approvals

A private chat ID identifies the account allowed to act as the channel owner. Check it before saving a manually entered number. Treat a Start link, or a code to send to the bot, like a sign-in link. It works once, for ten minutes, with the bot and Firstline user that requested it, and only from a private chat with the bot. After that there’s an hour to save the channel. The console makes the QR code locally. Only a digest of the code is kept. The bot credential is sealed while setup is pending.

Keep the bot dedicated to Firstline. Anyone with its token can read pending updates, divert or discard them, send messages as the bot, change its messages and buttons, and trick someone into pressing a misleading button. They may see private incident data. In Slack, both tokens need this care. Linking a Discord account turns on Message Content Intent for that bot. Discord then sends it every message in the channels it can see. Firstline drops those that aren't for it and doesn't store them. Revoke an exposed token, replace it in Firstline and check the audit log. Use a different bot for the watchdog. A Discord bot can be added to any server until you turn off **Public Bot**, so do that during setup.

The token alone cannot sign in to Firstline, turn on approvals, pass for a person in what Firstline reads or create a Firstline approval. Firstline reads from Telegram, Slack and Discord over connections that it opens itself. It accepts neither incoming webhooks nor a Mini App identity signed with the bot token. A press that an app brings twice counts once. It checks the current channel, sender and role and looks up a random button value by its hash. Everybody in a chat can find out the value of a button there. The one that acknowledges a page only works as a press, and isn't the link that other channels get, which works for anyone who has it. Approval needs a second press on the same message within one minute. Both presses refer to the same stored action and to what the message said about it, how it went before included. The normal decision service checks the current policy and expiry. No standing grant is created.

**Approve from this chat** starts off. Anyone who can use the linked account on an unlocked phone or computer can act as you. Only enable it where that is acceptable. The channel owner can change it in the console. A file-managed channel gets its settings from the file. The audit log records it each time approval from a chat goes on or off, in the console or through a file. Entering another bot or chat switches it off until you choose it again. A forwarded message never counts as the words of whoever forwarded it.

A group can see incident details, questions, output and proposed actions. Use a private chat for sensitive incidents. A group's approval switch only applies to its privately linked owner. While nobody is linked to a group, anyone in it can acknowledge its pages, and that is recorded as the person who was paged. They can do nothing else. The channel's page says so until its owner links their account. Firstline sends repository diffs only to an opted-in admin in private. If the action does not fit or masking would change it, review it in the console. The name of a stored secret isn't masked, and the message says where its value goes. Masking recognises common credentials and cannot identify every arbitrary secret.

## Responder-written commands

Anyone who controls the server and its signing key can send their own commands to a runner with `commands.host` enabled, without waiting for a person. They get everything the runner user can access, including files, credentials and mounted sockets. **Mounting the Docker socket is as good as giving root access to the host.** A shell can use that socket even when the runner’s Docker tools are disabled. A clean environment and a time limit do not isolate a process. Use a dedicated account without sensitive mounts. Leave host commands off when the typed Docker action is enough.

With `commands.containers`, whoever controls the server can run arbitrary scripts as the configured user inside each listed container. That user may be root and may have access to mounted host files, credentials or the Docker socket. Adding `commands.docker` and a network list also lets them connect those containers to listed networks. That may expose services across networks. Keep the network list short and mark protected containers read-only. Commands, claims and output can reach the incident history and the model. Never include credentials.


A server operator can read secrets available to the server and change which runners receive them. A person controlling a runner or its target container can read a delivered value. Processes with permission to inspect that environment can too. Use dedicated, limited credentials. Approval cannot prevent an approved command from sending a secret away, writing it to disk, or printing it in a form masking misses. Never enable Docker request-body logging for a runner handling secrets.

### A key for a single run

The responder can ask for a secret that isn't allowed on a host, for [one run of one script](responder.md#a-script-that-needs-another-key). What it takes:

- An admin has to approve it. That's checked when they decide, and again right before the value is read. An API token can't, and no policy rule or standing approval can take the place of an admin.
- The approval covers the script, the key, the store, the variable and the host, and it's used up by that run. Firstline refuses to run it when what it rests on changed since: the store's settings, login or switch, or the secret's entry.
- The value is read when the script goes out, and masked in its output like any other. The audit log has the search, the admin who approved, the script, the key and the single use.

What it can't do for you:

- **The switch on a store shows names.** The responder, its model's provider and everyone who can see the incident can read the names that a search finds. Leave it off when the names themselves say too much, or give Firstline a login that sees fewer keys. A policy rule that denies `find_key` stops every search.
- **Whoever can write to the store chooses the names,** and can put another value behind a name after you approved it. Firstline shows a name in quotes, on one line, and never as an instruction to the responder. It leaves out keys it can't show in full, and says how many.
- **An approved script can send the key away.** Everything above about approved commands holds here too. Replace a key that you gave to a script you no longer trust.
