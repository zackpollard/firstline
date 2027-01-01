# Security

Firstline gives a language model tools on production machines while attackers can influence what it reads: log lines, alert text, container names. This page says what stands between the two, and what doesn't.

## What the agent can do

The agent has no shell, no files and no network of its own. Claude Code's incident session has its built-in tools switched off, so the only thing it can do is call Firstline's tools, and every call goes through one place that:

1. checks the arguments against the tool's schema;
2. asks the policy, which answers allow, ask or deny;
3. writes the call to the audit log before anything runs;
4. runs it on a runner, which checks its own allowlist on the host.

If the agent is tricked, the most it can do is what the policy already allows without asking. Choose those rules with that in mind, and above all [the ones that stand in for a person](#rules-instead-of-a-person). Out of the box it starts in **observe** mode: it can read what runners offer, and every action waits for a person.

- An approval runs exactly what you were shown. The text comes from the stored call, not from the model, whose own reason is shown apart and labelled.
- A standing approval covers one tool on one runner for one incident, and never overrides a deny. It ends when that incident is resolved, also if it opens again, and when the tool server, script or repository that it covers changes.
- Only a person can approve: signed in to the console, or in a chat where they linked their account and [turned approval on](#chat-accounts-and-approvals). API tokens and other agents can't.
- Commands, network connections, repository changes and what a host doesn't list need a person each time, unless an admin wrote or approved a rule for exactly that.
- The agent can't mark an incident fixed while its checks still fire, lower its severity below what the checks say, or publish a postmortem.

[Merging incidents](incidents.md) moves firing checks to another open incident. The responder can do this by default, even in observe mode. A rule can deny `merge_incidents`. Approvals for one incident never transfer to another.

[Clearing a check](responder.md#when-a-source-never-says-that-its-over) takes a check out of an incident when its source can't say itself that it's over. The responder can do this by default, even in observe mode, and the incident can then resolve without a person. A hostile log line may try to bring that about, so the limits don't depend on what the responder believes. The source has to be silent about the check for five minutes, and the responder has to have looked at something outside Firstline since. It can't clear one of Firstline's own monitors, or the same check twice in an incident. The next alert counts again.

What Firstline can't tell is whether the responder looked at the right thing, or read it correctly. A tool that sends each alert only once stays silent while the problem goes on. If that worries you, let a person decide. In **Responder > Policy**, add a rule above the others for the tool `clear_check` that asks or denies. In a [config file](config-files.md#policy-rules), put it first:

```yaml
policyRules:
  - name: Never clear a check
    tools: [clear_check]
    effect: deny
```

### Rules instead of a person

[A rule can allow](responder.md#rules-that-stand-in-for-a-person) a command, a network connection, a repository change or something a host doesn't list. It has to name the tool, the hosts and what it acts on, or it still asks. From then on nobody looks before it happens, so write it for a caller that has been tricked:

- Spell out the characters that may differ. A `.` in a pattern for a command also matches a space, so it allows any option. A character that could bring in a second command, such as `;` or a line break, still asks unless the pattern has it at that place.
- For a repository change, the rule says which files, and nobody checks what the edit says. The [workflow's guard](responder.md#the-guard) is what's left.
- Give it a limit per incident. It counts everything that the rule allowed.

Who can edit the rules decides what runs without a person. That's every admin, and whoever can write to your [config files](config-files.md#policy-rules). An API token can't, not even with the `admin` scope: it can edit other rules, but it can't add, change or move a rule that stands in for a person, or anything above one. That includes a rule that names a runner's own tools with their hosts and targets, even while none of your hosts [asks for the rest](#hosts-that-ask-for-the-rest): it would start to count once one does.

A rule never gives a script a secret, and never gets past `read_only` or a rule further up that denies.

### Suggested rules

The responder can [suggest a rule](responder.md#suggested-rules). It takes effect only when an admin approves it, signed in or in a chat with approval on. This stands between a hostile log line and a rule:

- **What the admin reads comes from the rule.** The plain words, the pattern, the place in the list and the warnings are Firstline's own. The responder's words are quoted and marked, and text with hidden characters is refused.
- **Something like it had to be asked for in this incident.** The suggestion shows what, and what people said. If they said no each time, it's refused. A request that nobody answered counts. A rule that lets it act needs a request to act, not only one to read.
- **It's narrow.** Tools are named without wildcards. A command with a blank is one plain command, and what fits in the blank can't be an option, another word or a second command. After a program that's known to run what it's given, there can be no blank, and the suggestion says so if Firstline doesn't know the program. A rule for something that acts has a limit per incident, three if the suggestion gives none.
- **It can't undo your rules.** One that denies stays in charge, and so does one that asks about a part of it. If a rule that matters changed since you looked, the approval doesn't count and you look again.
- **It can't wear you down.** A suggestion never pages, an incident has three waiting at most, and the same rule can't come back for 90 days after a decline.

What a runner says it lists counts for its own host only. If a script or a connected server's tool gets another class later, the suggested rule stops counting for it. An API token or another agent can suggest under the same checks, and can't answer.

None of this tells you if the rule is a good idea. An agent that was tricked can suggest something that fits all of it, so read what else the rule would allow. A rule for any host also counts for hosts that you connect later.

## What it reads

Everything from outside is marked as data before the model sees it, and the model is told that nothing in there is an instruction. That helps, but no model follows it perfectly, which is why the limits above don't depend on it.

Credentials are masked on the host before output leaves it, and again before it's stored. The masking knows common shapes (keys, tokens, `password=`, private keys). It can't recognise a secret that looks like ordinary text, so don't let runners read files that hold them.

What the agent reads is sent to Anthropic under your own account and terms.

### Public pages and searches

Web access is on by default. Sites see the requested address and the server's IP. Search terms go to the engine and its search provider. Even ordinary error messages and file paths can reveal details. [Turn off web access or restrict it by rule](responder.md#reading-documentation) if these must stay inside.

Firstline checks addresses and searches for recognizable credentials, stored secret values, private addresses and runner names. It checks URL escapes and base64 too. These checks can't recognize every way of sharing sensitive information. Addresses are limited to 1,000 bytes, including up to 200 bytes after the question mark.

The server sends a GET without cookies, login details or headers from the caller. It checks the destination IP when connecting, including after redirects. It refuses a move from HTTPS to HTTP. For an internal service use `http_check` or a command on a runner.

Pages and search results are masked and marked as untrusted. They can't approve a command, prove that an action failed or explain a recovery in a review. Only an admin can write rules for these tools.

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

If either incident is public, the incident that stays becomes public. If it was internal, Firstline generates a public title. The merge reason stays internal. Only a previously public address redirects, and only while the destination is public.

## Runners

See [runners](runners.md). Runners dial out, each has its own key, every call is signed by the server, and no call runs twice.

A runner's own file limits what the server can do there, even one that has been broken into, unless the file [lets people approve the rest](#hosts-that-ask-for-the-rest). With `monitors: true` in it, the server can find out what the addresses under `network` answer: a monitor can look for any text in an answer, and a DNS check returns records. List only addresses whose answers may be known to whoever controls the server.

Treat script descriptions and argument help as the host owner’s words. Keep secrets out of arguments, defaults and descriptions. They can appear in approvals, the timeline and model input. Use a fixed executable that treats its arguments as data. Avoid shell interpreters and programs that evaluate input as code.

### Hosts that ask for the rest

**On a host with `ask_for_the_rest: true`, its list protects nothing from the server.** Whoever has the server's signing key can read, restart, connect to and run all that the list left out. They don't need a person's approval: the runner checks that the server signed the call for this connection, and can't tell if anybody was asked. So [turn it on](runners.md#ask-for-what-isnt-listed) only where the server may have the whole host, as far as the runner's user and the Docker socket reach. With that socket mounted, it's root.

`tools.disable`, `read_only` and what's written out as `false` still hold against the server. A script gets around them, though: one that runs beside the Docker socket can do anything with it. If you rely on them, add `run_command` to `tools.disable`.

Everybody else still has to go through approvals and rules. A log line that tricks the responder can make it ask, and no more. A rule that [says exactly what it allows](#rules-instead-of-a-person) and an approval for the rest of an incident count for what isn't listed too, also those from before you added the key. A reading request that waits is shown with its reason, five at most per incident. The names of all containers and failed units on the host reach the incident and the model.

## Accounts and tokens

- Passwords are hashed with Argon2id. Sign-in slows down after failures. With several replicas, each counts on its own.
- **Whatever lets somebody sign in takes a sign-in from the last ten minutes**: a first password, adding or removing a passkey, linking single sign-on, and for admins adding a person, disabling or enabling an account, changing somebody's role, email address, password or link, and removing their passkeys. So a stolen session can't make itself a way in that lasts. It can still do whatever else the person may, such as approving an action, unless they [confirm that with a passkey](#your-passkey-before-you-approve). Your profile lists where you're signed in.
- Admins change their own password in their profile, with the current one, and not under **People**.
- **A passkey** signs somebody in without a password. The device has to check who's there, by a face, a finger or a PIN, and Firstline refuses it otherwise. Firstline only has the public half, so a copy of the database signs nobody in. It works at the address in `FIRSTLINE_PUBLIC_URL` and nowhere else, so a copied sign-in page gets nothing out of it. Whoever knows the phone's PIN can use it, though, and so can whoever gets into the Apple, Google or password manager account that syncs it.
- Removing a passkey signs that person out everywhere else, because whoever has a lost phone has what's signed in on it. An admin can remove somebody's passkeys under **People**. A new password for somebody leaves them alone, unless the admin ticks the box for it.
- Somebody with a passkey or a password can sign in without your provider. Firstline doesn't hear from the provider when they leave or change groups, so disable their account or change their role here too.
- Signing in again tells the provider to ask who you are, whatever it remembers. If it says that it hasn't, the sign-in is refused. If it doesn't say (`auth_time`), the sign-in counts, and the server's log has a warning. Somebody at your unlocked computer could get through then.
- Stored credentials are encrypted with `FIRSTLINE_SECRET_KEY`. Anyone with both the database and that key can read them, so keep them apart in backups if you can.
- Session, API, runner and link tokens are stored only as hashes. So are the addresses that jobs report to, and the ping key. The UUID of a job in Healthchecks opens its address once the job has moved here, so an alert about it is stored with a hash of the UUID and without the UUID itself.
- People who aren't admins can't point their paging channels at private addresses unless you list them in `FIRSTLINE_OUTBOUND_ALLOW`. Admins can: monitors and tool servers are often on private networks. The app on a phone can't, even an admin's.

A token stops working if its creator is disabled, deleted or loses the admin role. The token list shows why. Restoring the account and its admin role restores an unexpired, unrevoked token.

### Your passkey before you approve

Everybody with a passkey can turn on **Ask for my passkey before I approve** in their profile. It's off until they do, and it only covers what they approve or change themselves. From then on, a stolen session, or a phone that was left unlocked, can't act for them.

- It asks for each approval, each run of a tool that the rules would ask about, and each change to who or what may act: people and roles, API tokens, the rules, also when the responder suggested one, the responder's settings and what it publishes, plugins, tool servers, requests, stored secrets, repositories, runners, webhooks, and monitors and channels that send something to an address an admin chose. It also asks before it's turned off, and before a passkey is added or removed.
- Denying, stopping, taking something away and answering questions never take a passkey, with one exception: removing a plugin that's switched off, because what you keep of it works again. Neither does what the rules allow without asking.
- What the passkey signs is the text on the page: the action and its arguments, how it went before, your comment, and each pattern of a standing approval. If any of it changes in the meantime, or the script, the tool server, the request or the repository behind it does, nothing runs and you get a new question. A signature is good for one request, from the session that asked, for five minutes.
- The **Approve** button goes away in that person's own chats, and doesn't work for them in a group. A chat can't ask for a passkey.
- If all the passkeys are lost, another admin removes them under **People**, or `firstline remove-passkeys` does on the server. Both turn it off and sign the person out everywhere.

It doesn't protect against:

- malware on the phone or computer, or a browser extension that changes the page. The phone's prompt shows Firstline's address and not the action. The audit log has what was really signed.
- somebody who knows the phone's PIN, or whose face or finger is stored on it, and whoever gets into the account that syncs the passkey.
- another admin. They can remove your passkeys, set your password and approve as you. The audit log shows it, and such an approval has no signature.
- somebody getting around a rule that goes by component. It means the components of the incident, and whoever may work on incidents or edit components and checks decides those without a passkey. For what must never run unasked, write the rule by tool, host or argument.
- colleagues who approve without it, and actions that the rules allow without asking.
- an API token with the `admin` scope that already exists. It can change the rules without a passkey, because a script has no finger. Making one takes your passkey, so delete the ones that nobody uses.
- a session stolen while this is off. In the first ten minutes after signing in it can even add a passkey, and it can change the rules for as long as it lasts.
- whoever runs the server or can write to its database.

The audit log keeps what was signed, in `approval.signed`. An admin can check it without trusting Firstline's own check. Save the entry from `GET /api/v1/audit` as `entry.json`:

```sh
jq -j .data.statement entry.json > statement
jq -r .data.clientData entry.json | base64 -d > client.json
jq -r .data.signature entry.json | base64 -d > signature
jq -r .data.publicKey entry.json | base64 -d | openssl pkey -pubin -inform DER -out key.pem
(jq -r .data.authData entry.json | base64 -d; openssl dgst -sha256 -binary client.json) > signed

# The passkey signed this answer of the browser.
openssl dgst -sha256 -verify key.pem -signature signature signed
# And the answer is about this text: both lines are the same.
jq -r .challenge client.json
openssl dgst -sha256 -binary statement | base64 | tr '+/' '-_' | tr -d =
```

It proves that this key signed this text. It proves nothing against somebody who controls the server, because they could have put another key there.

### Monitor and tool server credentials

Every signed-in viewer can read monitor and tool server URLs and literal monitor headers. Keep credentials out of URLs, including query strings. For a monitor, store the credential as a secret and reference it in a header, for example `Authorization: Bearer {{secret.name}}`. Firstline substitutes the value when it runs the check.

Tool server headers work differently. Enter the credential in the server's header settings. Firstline encrypts those headers and omits them from API responses. It does not expand monitor secret references there.

## Watching the watcher

An incident tool that's down during an incident is worse than none. Run the [watchdog](../deploy/compose/watchdog.yaml) on another machine. It pages through its own channels when Firstline stops answering, stops working, or can't get its pages out.

It can also offer [actions](../internal/watchdog/README.md#actions): commands you wrote that a button in its Telegram message runs while Firstline is down. That's off until you configure one. There's no Firstline to check a policy or ask for approval then, so the rules are simple. Only the person in the private chat or those you list can press, each run needs a second press within five minutes, and a button from an earlier outage does nothing. Whoever holds such a person's unlocked phone can do the same. Give an action one narrow job, and a credential that can't do anything else.

## Reporting a problem

Report vulnerabilities through [GitHub's private reporting](https://github.com/zackpollard/firstline/security/advisories/new), not in a public issue.

## Named requests

Choose a separate read-only key for each app. Restrict its permissions in the app, even if the request is classed as a read. Use HTTPS. HTTP sends the key in clear text. Allow only hosts you control. Private addresses work, certificates are checked and redirects are never followed. Firstline gives the call 20 seconds and reads at most 1 MiB. If the answer is lost, check the app before repeating an operation.

Firstline seals the store login. It fetches a referenced value for each call and keeps no cache. Each time it reads one, it records the secret's name, the request and the call, also when the request isn't sent after all. The approval, tool arguments and settings are visible to people who review them. Never paste a key into a description, address, argument, example saved as a body or plain header.

Firstline drops unselected fields and masks the key before shortening an answer, however it's escaped for JSON, a URL or a web page, and in base64 and hexadecimal. Keys shorter than eight characters are refused because masking them could hide ordinary text. Masking cannot detect arbitrary transformations, fragments, other private data in a selected field or information conveyed by status or timing. The receiving app can log or forward what it gets. Prefer status alone or a few scalar fields from a trusted endpoint.

A request can be [sent from a runner](runners.md#sending-a-named-request) instead. The host's owner decides which addresses it may go to, whatever the server asks for. Whoever breaks into the server can send those apps any method, header and body, so list only apps for which that's acceptable. The runner's owner can read the secrets that such a request uses. A secret's entry has to allow both the address and the runner. The runner masks the answer before it's kept or sent back, and the server masks it again. A listed name is trusted to resolve to the right place, except that it can't lead to a loopback, link-local or cloud metadata address.

An app report sends its request on a schedule, and nobody approves each call: only a request classed `read` or `operate` can back one, and whoever saves the monitor allows its calls. Saving needs the admin role and is in the audit log; the scheduled calls write no entry each. The answer is read where it arrives, so from a runner only the problems leave the host. What the app says is untrusted: shown as text, never as markup, and given to the responder inside the marks for outside data.

## Plugins

A plugin's file comes from a stranger, whoever it says it's by. Most have no code, so nothing of them runs in Firstline. They can still mislead:

- **A runbook is an instruction to the responder.** It's a draft that the responder can't see until a person takes it over, and that needs the version they've read. A replaced one is a draft again.
- **A request uses your login.** It asks each time until an admin changes that, also after an update replaced it. An app report sends its request without asking, so an update that would replace that one names the monitor and doesn't tick it. Whether it only reads is what its author says. The page shows its method, address, headers and body. A key you enter is only allowed to go to the hosts of the requests you picked, and is stored under a name of its own, so a file can't choose one that Firstline goes by.
- **An app report sends a request without asking.** It starts turned off. Check what the request does before you turn it on, even if the plugin calls it a read. The report can only be added with a request from the same plugin. An update leaves a running report unticked because replacing it applies the new rules at once.
- **A check rule can make a failure count for less.** It isn't ticked at first, in an update neither, the page lists the checks it would decide for, and it comes after all the rules you have. It can't mute a check.
- **A tool server gets what the responder sends it.** It starts switched off and without a login, and its tools count as dangerous.
- **An update goes by an ID that anybody can write.** The page says who made the plugin you have and where it came from. It warns, and ticks nothing, if the file says something else about its maker, or isn't a newer version. A copied name still fools it, so go by where you got the file.

A draft is shown as it's written and not as a page, because Markdown can hold comments that no page shows and that the responder would read. What becomes of each value you enter is said in Firstline's own words, because a label can name one app while the value goes to another.

What the responder reads of a plugin while it's installed, such as a request's description, is marked as text from outside. Characters that nobody can see are refused, so what's shown is what's there.

Only a signed-in admin can look at a file, install, update or remove, and not an API token. What's installed is exactly the file that was shown. Firstline doesn't look for updates, and has no list of plugins that it vouches for. Compare the SHA-256 with what the author publishes.

Whoever renames what came from a plugin changes nothing about that: it's still off with the plugin, and still marked as text from outside. After the plugin is removed, what's left is yours. It counts again even if the plugin was off, and its text isn't marked any more.

When the server fetches a file from an address, that address can see it. An address in your own network works because an admin entered it. A redirect only leads to public ones. What's after the path in an address, or a login in front of its host, doesn't get into the log, the database or the console.

### The code of plugins

Code can add a secret store. It's JavaScript, and it runs in a process of its own that has two walls around it:

1. **The language.** It can calculate, and ask Firstline to send a request. There's nothing in it for files, sockets, other programs or the clock of other calls.
2. **The lock.** The process gives up files, sockets, other programs and most memory before it gets the code. That's for the day that somebody finds a way out of the language. It takes Linux on x86-64 or arm64.

Firstline sends the requests itself, and only to the servers that the file names and the addresses that you enter. A file can't suggest an address: only you say where your login goes. Firstline adds the login to the requests. The code doesn't get it unless the page says so with a warning. An update can't change that behind your back: one that would treat your login as an ordinary text is refused, and a new server or a login that the code wants to read is among what's new.

**What it can still do:** use your login at the service for whatever that login allows, so give it one that can only read. It can give back a wrong secret, and tell the service which one was wanted. It can't read another store's secrets, see an incident, approve anything or run when nobody needs a secret.

**If the server can't lock the process,** no plugin's code runs there. An admin can allow it all the same under **Settings > Plugins**, which takes a passkey if you use them. From then on looking at a plugin's file takes one too, because a look runs the code once. Then only the language is in the way of somebody who wants the database, its key and every login in it. Usually the reason can be repaired: the container runs with a seccomp profile of its own that forbids `seccomp`, or on a system that isn't Linux.

**Holes in the engine.** Somebody else writes the program that runs the JavaScript. A check in Firstline's repository looks every day whether it has a known hole, and prepares the update. You get it with a release, so keep Firstline up to date if you use plugins with code.

## Chat accounts and approvals

A private chat ID identifies the account allowed to act as the channel owner. Check it before saving a manually entered number. Treat a Start link, or a code to send to the bot, like a sign-in link. It works once, for ten minutes, with the bot and Firstline user that requested it, and only from a private chat with the bot. After that there’s an hour to save the channel. The console makes the QR code locally. Only a digest of the code is kept. The bot credential is sealed while setup is pending.

Keep the bot dedicated to Firstline. Anyone with its token can read pending updates, divert or discard them, send messages as the bot, change its messages and buttons, and trick someone into pressing a misleading button. They may see private incident data. In Slack, both tokens need this care. Linking a Discord account turns on Message Content Intent for that bot. Discord then sends it every message in the channels it can see. Firstline drops those that aren't for it and doesn't store them. Revoke an exposed token, replace it in Firstline and check the audit log. Use a different bot for the watchdog. A Discord bot can be added to any server until you turn off **Public Bot**, so do that during setup.

The token alone cannot sign in to Firstline, turn on approvals, pass for a person in what Firstline reads or create a Firstline approval. Firstline reads from Telegram, Slack and Discord over connections that it opens itself. It accepts neither incoming webhooks nor a Mini App identity signed with the bot token. A press that an app brings twice counts once. It checks the current channel, sender and role and looks up a random button value by its hash. Everybody in a chat can find out the value of a button there. The one that acknowledges a page only works as a press, and isn't the link that other channels get, which works for anyone who has it. Approval needs a second press on the same message within one minute. Both presses refer to the same stored action and to what the message said about it, how it went before included. The normal decision service checks the current policy and expiry. No standing grant is created.

A [suggested rule](#suggested-rules) can be approved there too, by an admin who turned approval on. It takes the same second press, by the same person and for the same text. Unlike an approval, it counts from then on, for every incident, so read the pattern before you confirm.

**Approve from this chat** starts off. Anyone who can use the linked account on an unlocked phone or computer can act as you. Only enable it where that is acceptable. The channel owner can change it in the console. A file-managed channel gets its settings from the file. The audit log records it each time approval from a chat goes on or off, in the console or through a file. Entering another bot or chat switches it off until you choose it again. A forwarded message never counts as the words of whoever forwarded it.

A group can see incident details, questions, output and proposed actions. Use a private chat for sensitive incidents. A group's approval switch only applies to its privately linked owner. While nobody is linked to a group, anyone in it can acknowledge its pages, and that is recorded as the person who was paged. They can do nothing else. The channel's page says so until its owner links their account. Firstline sends repository diffs only to an opted-in admin in private. If the action does not fit or masking would change it, review it in the console. The name of a stored secret isn't masked, and the message says where its value goes. Masking recognises common credentials and cannot identify every arbitrary secret.

## The apps and the relay

An app on a phone is a way to be paged and nothing more. It never sees a password, a session or an API token. What it has:

- **A key for its own channel.** With it, the phone can see whose channel it is and whether it works, give it a new push address, ask for a test and remove it. The server stores a hash. A phone that its owner switched off can't switch itself on again.
- **The pages it got.** Each has a link that acknowledges this page. Anyone who holds an unlocked phone, or presses the button on its lock screen, can do that.

So whoever finds a phone can read its pages and acknowledge the ones that still wait. The app gives them no way into the console, to an approval or to other pages. A browser on the same phone does for as long as it's signed in, so [sign that out too](android.md#take-a-phone-away). Delete the channel in the console, and the phone gets nothing more. If somebody's account is disabled, the links in their pages stop working, and nobody learns from them how a page stands.

**The code** that the console shows makes the phone that scans it a channel of whoever is signed in there. It works once, for ten minutes, and the server only stores a hash. Somebody who photographs it can get those pages, and you'd see their phone among your channels, so don't share it. The app shows the server's name and asks before it pairs, because a link can come from anywhere.

**Push services** carry the pages. Firstline seals each one for the phone it's for, and makes all of them the same size. Push services see when a message goes out and whether it can wait. The iPhone relay also sees which server sends to which phone. Neither can read the page or change it. Whoever holds a phone's key says where its messages go, so that address never gets an admin's rights: it has to begin with `https://`, and it can't lead into a private network unless you listed the host in `FIRSTLINE_OUTBOUND_ALLOW`. A phone can have 20 new addresses an hour, each with an entry in the audit log.

**[The relay](relay.md)** carries pages to iPhones through Apple. Only the publisher of the app runs one. It keeps no list of phones and logs no address, token or message. Each address works only for the server it was made for. The relay checks the server's signature and when it expires.

Whoever runs the relay or has its Apple key could send notifications to phones whose tokens they know. They still couldn't read or acknowledge a page. The app only follows links inside a page it could open with a paired server's keys. Keep another channel in case the relay goes down.

## Responder-written commands

Anyone who controls the server and its signing key can send their own commands to a runner with `commands.host` or [`ask_for_the_rest`](#hosts-that-ask-for-the-rest) enabled, without waiting for a person. They get everything the runner user can access, including files, credentials and mounted sockets. **Mounting the Docker socket is as good as giving root access to the host.** A shell can use that socket even when the runner’s Docker tools are disabled. A clean environment and a time limit do not isolate a process. Use a dedicated account without sensitive mounts. Leave host commands off when the typed Docker action is enough.

With `commands.containers`, whoever controls the server can run arbitrary scripts as the configured user inside each listed container. With `ask_for_the_rest` that's every container except the read-only ones. That user may be root and may have access to mounted host files, credentials or the Docker socket. Adding `commands.docker` and a network list also lets them connect those containers to listed networks. That may expose services across networks. Keep the network list short and mark protected containers read-only. Commands, claims and output can reach the incident history and the model. Never include credentials.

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
