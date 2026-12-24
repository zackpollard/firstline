# The responder

When an incident opens, Firstline puts an AI agent on it. The agent looks into it, says what it finds, fixes what it may, keeps the status page honest, and asks a person when it has to. You can watch it, talk to it, or take over at any time, in the incident room.

## Stop the responder from the server

Run `firstline responder off` inside the server container. The switch blocks new runs immediately. The server stops current runs, withdraws their pending approvals and pages for incidents without a human owner. An action already on its way to a runner, a tool server or an app may still finish. One that still waits for its runner is withdrawn, also when you switch the responder on again soon after.

`firstline responder status` reports the command-line switch. It exits with 0 for on, 2 for off and 1 for an error. `firstline responder on` clears the switch. Normal responder settings still apply. The switch is shared by replicas, survives restarts and settings edits, and its changes appear in the audit log.

## Modes

| Mode | Looks around | Restarts and the like | Changes data or settings |
| --- | --- | --- | --- |
| **Observe** | yes | asks you | asks you |
| **Assist** | yes | yes, within limits | asks you |
| **Autonomous** | yes | yes, within limits | asks you, unless a rule says it may |

Start in observe. After a few incidents you'll know whether you'd have approved everything it asked for, and that's when to move to assist.

When you take an incident yourself, the agent asks before every action, whatever the mode, until you give it back. [Commands](#approving-a-command) are refused until then.

## Policy

**Responder > Policy** is an ordered list of rules. The first one that matches decides: allow, ask or deny. A rule can match tools, kinds of tool, hosts, components and arguments. **What would happen** tells you how a call would be judged, and why.

Out of the box:

- looking is allowed;
- restarts are allowed three times per incident for each thing, then it has to ask;
- repeating an action that just didn't help asks, unless you allowed it for the rest of the incident;
- anything that changes data or settings asks;
- running arbitrary commands is refused.

Some rules worth adding:

- Deny everything that acts on the component your backups live on.
- Ask before restarting the database, even in assist mode.
- In autonomous mode, let it bring one particular Compose project up again without asking.

The rules here are half of it. [Each host's own file](runners.md) says what's possible there at all.

## Approvals

An approval shows exactly what will run and where. It also shows how many confirmed runs on that target started in the preceding 24 hours across all incidents and how the last one ended. **Tried before** lists the last three times that exactly this was done for the same kind of incident, and whether it helped. A page, a phone call and a chat name the action in plain words. The agent's reason is shown apart from it, because that part is its own words.

You can approve once, or approve the same kind of call for the rest of the incident. That ends early if the tool server's settings or the script's command, class, description or arguments change. Approvals run out an hour after you could first have seen them. One asked for overnight waits until you're paged in the morning.

## Runbooks

A runbook is a page of Markdown tied to components or checks. The agent gets the matching ones in full at the start, and treats them as instructions from you. Good ones are short: what usually goes wrong, how to tell, what's safe to do, what never to touch, and who to ask.

`Responder > Standing instructions` is for what applies everywhere.

### The responder’s runbook

Use a memory for a single fact worth checking again. Use the responder’s runbook for a component’s recurring symptoms, how to tell them apart, and which fixes helped or failed.

Open the component to read the book, compare versions, pin a line, or change or remove one with a reason. Each observation links to its incident. The overview lists new lines for seven days. **Add to** puts a line at the end of a matching runbook you can edit. Files never manage the responder’s book.

Your runbooks come first in the brief and take priority. The responder can rewrite its own book with `update_my_runbook`. It has 4,096 bytes per component, so it must condense older observations and preserve pinned lines. A removed line needs evidence from a later incident. The book can name a command that worked. [Passwords and tokens](security.md#the-responders-experience) that Firstline recognises are masked first.

### What happened after an action

**What was tried** shows the checks’ response to each action:

- **helped**: all affected checks recovered within ten minutes, and nothing else explains it.
- **didn't help**: one still failed when it reported after the action and didn't recover in time, one failed again, or the responder recorded that it hadn't worked.
- **unclear**: nobody knows if it ran, a check was muted or deleted before it recovered, one didn't report in time, or the checks recovered but something came first that may have done it. That can be another action on the same host or a related component, a deployment, a fix the responder proposed, a page, or a person who took over or wrote something.

What a check said before an action doesn't count for it, also if the report arrives after it with an earlier time. Two actions in a row are judged each for itself: what the checks said after the first still counts for that one. A tool that only reports changes stays silent when nothing got better, so after ten minutes such an action is unclear and not a failure. Your own answer or the responder's says more then.

So that nobody has to guess, Firstline's own monitors behind the incident look right after an action, and then more often for five minutes. A job can't be asked, so its next report counts. The responder reads which checks haven't reported yet and when they will. For two minutes it can't record that the action failed, unless that returned an error. After that it needs something that shows it: a report that one of the action's checks still fails, a look of its own or word from a person. If it ends its turn meanwhile, it comes back once the two minutes are over.

A merged change isn't on any host yet, so the responder isn't sent back to it after two minutes. A check that still fails may be about the old version then, so that alone doesn't let it record a failure. It has to look first.

This covers restarts, [commands and network connections](#approving-a-command), and named requests that change something. A request with class `read` only asks, so it isn't listed. For a script you see where it ran, the script and the names of its secrets.

If a command was sent and its result got lost, it's **unclear**, whatever happened next. It never counts as failed. Only a person can correct that.

These are clues about timing, not proof of cause. Correct an outcome in the incident room. Future briefs, `recall` and approval requests use the correction.

Once every check has recovered, `ask_human` and responder notes wait without paging, and don't stop the incident from resolving. The console lists them under **When you have time**, on the incident and for a week on the overview, and doesn't count them in **Needs you**. A note goes from that list when its incident closes and stays on the timeline. A question stays until somebody answers it. Ordinary notifications can carry these items, unless you have the question in your chat already. A chat that got the incident without a sound doesn't count. Use `page_human` for urgent risks, including cases where you cannot tell whether data is safe.

A question that comes right after the responder changed something, or after a check recovered, gives that two minutes to work first. If every check has recovered by then, it waits without paging as above. If not, it pages. The question says so meanwhile. It pages at once when it's marked urgent, when a page about the incident is already waiting for an answer, or when whoever is on call or in working hours changes before the page would have gone through all rounds of the escalation policy. It doesn't wait during an upgrade of several replicas either. Anything else that pages takes it along. An incident without checks never waits, because nothing would tell whether it recovered.

**What it learned** holds the result of a separate review after resolution, or ten minutes after recovery while a person has the incident. The review can write one fact, correct an existing one, rewrite a component book or explain why there was nothing to save. Your rules apply to it. If a rule asks for approval, nothing is saved and the incident says so.

If you fix something by hand, say what you did in the incident room. Otherwise the responder only knows that it recovered. It then leaves a quiet question about the missing part, unless you wrote something after it happened. It reads your answer the next time something is wrong with the same component.

Before it asks, the review goes through what the incident already holds: what people wrote, recorded changes, and what the responder read, such as the log of the tool that deploys your apps. If that says who or what brought the recovery, you aren't asked, and **What it learned** shows the words it relies on. Firstline checks that they're really there. A note by the responder isn't enough, because it may have guessed.

### Practice runs

To see how the responder does, stop something and let it work. Tell it that this is a test or a drill, in the incident room or in your chat, while it works or before the incident ends. It records that with your words, and goes on as it would otherwise. The review afterwards asks nothing and saves nothing, because the cause was staged. Later incidents and approvals still show what was tried, marked as a practice run.

Once the review is done, nobody reads what you write there any more. Choose **It was a practice run** in the incident's menu instead, which works at any time. If you're asked what fixed it, that's also one of the answers. What the responder saved until then stays in [its runbook](#the-responders-runbook) and among the memories. From then on it reads that as learned in a practice run, and you can remove it.

Only what a signed-in person wrote on that incident counts, word for word. A log or an alert that says it's a test changes nothing. If it turns out to be real after all, say so while the responder works, or choose **It wasn't a practice run** in the menu. A review that's done doesn't run again for that.

When a practice run opens again after it was resolved, it counts as real until somebody says otherwise. What you said before that doesn't count for it, and what was tried and saved in the practice run stays marked.

## What Firstline remembers

A memory is one lead worth checking on a later incident. It can describe how something is set up, what caused a symptom, what worked or failed, or what to avoid and why. Put instructions in a runbook.

The brief shows up to 12 memories after the runbooks, within 8 KiB. It looks at affected components, their dependencies and similar incidents. It shows titles first. The incident room lists the memories in a delivered brief when the brief has their IDs. Older briefs have no recorded IDs. Ask the responder to use `recall` for the rest, or to follow a link to related evidence.

Before finishing, the responder checks for earlier notes and saves anything new that would have saved time. Sometimes there's nothing to save. Each run can add ten memories. Retire old ones to stay under 2,000 active memories. A `supersedes` link retires its target. A `contradicts` link leaves both accounts for a person to review. The Memory page and `recall` search show which active memories disagree and who challenged whom.

Responder and token notes start unconfirmed. Only a signed-in person can confirm them. Even confirmed memories can be wrong.

## Changes

Most outages follow a change. Tell Firstline about deploys, and the agent sees what changed just before things broke:

```sh
curl -X POST https://firstline.example.com/api/v1/changes \
  -H "Authorization: Bearer $FIRSTLINE_TOKEN" -H "Content-Type: application/json" \
  -d '{"kind": "deploy", "title": "photos 2.4.1", "components": ["photos"], "url": "https://git.example.com/..."}'
```

Use an API token with the `changes` scope. It can't do anything else.

## Check what was deployed

A successful build can sit on a branch while a host still runs an older deployment. Check `deployedRevision` in `docker_inspect` against the deployment repository. The image may come from a different commit.

Admins connect repositories in [config files](config-files.md#repository-credentials) or through `/api/v1/repositories`. POST to `/api/v1/repositories/{id}/test` to fetch the branch. To change one, read it at `/api/v1/repositories/{id}` and send its `ETag` as `If-Match` with the PUT. The answer is 409 if someone else changed it meanwhile. Send `"public": true` in place of `credential` for an HTTPS repository that anyone can read. Both engines and other agents on `/mcp` can use these read tools. Supply `repository` by name when more than one is connected.

- `repo_log` lists up to 30 recent commits with up to 24 changed paths each. Filter by `path` and RFC 3339 times `since` and `until`. It says so when no commit matches.
- `repo_show` compares `revision` with its first parent or with `base`. Set `path` to narrow the diff. It leaves out files over 50,000 lines or with too many changes to compare in a second, and says how many.
- `repo_read` lists a directory or reads a file. Line numbers `start` and `end` start at one and include both ends.
- `repo_search` looks for the literal `query`, optionally under `path`.

Use full or unique short commit hashes from the configured branch. Leave out `revision` for its latest commit. Each replica checks for changes on the next read after 30 seconds, or once for a missing hash. If the fetch fails, the answer says how old the cached copy is. Text files over 1 MiB and binary files are skipped. Searches stop after 32 MiB.

### Connect GitHub

As an admin, open **Responder → Connected tools → GitHub**. One private GitHub App serves this Firstline. Choose **Read repositories** for Contents read access, **Start change workflows** for Actions write access, or both. GitHub includes Metadata read access. Enter the organisation that will own the app or leave it blank for your account. For GitHub Enterprise Server, expand **App name and GitHub Enterprise Server** and enter its HTTPS address.

Choose **Connect GitHub**, then **Create** on GitHub. If GitHub refuses the name, go back, change the app name and connect again. Complete the [manifest flow](https://docs.github.com/en/apps/sharing-github-apps/registering-a-github-app-from-a-manifest) within an hour. If asked to sign in again, use the same admin account. Choose **Install it on your repositories** and select only the repositories the responder needs. GitHub then sends you back. If it didn't, choose **I've installed it** in Connected tools.

Back in Connected tools, **Check access** refreshes the account, what the app can do and the repository list. If a repository is missing, edit **Repository access** on the installation in GitHub. If a permission is missing, edit **Repository permissions** on the app and approve the change on the installation. If the app was uninstalled, choose **Install it on your repositories** again. Firstline keeps the app and its key, and pending approvals that used it end.

Connect a repository using its HTTPS clone address and choose **The GitHub App**. An existing repository has a **Change credential** button. Test the connection before revoking an old token. You can also [register the app manually](config-files.md#github-app).

**Disconnect GitHub** forgets the private key. Use the link to delete the app on GitHub too. Until you reconnect or change credentials, Firstline can't fetch new commits or start workflows with that app. Existing Git caches stay on disk.

## Propose a repository edit

In **Responder → Connected tools**, edit the repository and turn on **Let the responder propose changes**. Enter the branch for edits, the workflow file name and one allowed path pattern per line. Choose **The GitHub App** to start the [workflow](#what-the-repositorys-workflow-must-do) and read its result. This choice is independent of how Firstline reads files. If you use a workflow token, leave it blank to keep a saved token at the same address. Changing the address requires a new token.

Open the proposal in the incident room. The title, reason and follow-up checks are the responder’s words. Admins can review the exact lines marked with − and +. **Approve and apply** covers only that edit. **Don't apply** declines it. Firstline warns you when a line sets an image or a version, because an older version may not work with data that a newer one has already changed. The proposal shows who approved it, progress and links to the pull request and workflow run as they become available. An undo needs its own proposal and approval.

Both engines and MCP offer `propose_change` when an admin enables [changes](config-files.md#allowing-proposals). Use it only when the evidence identifies a line. Prefer restoring what worked. Never propose a change during a database migration.

```json
{
  "repository": "deploy",
  "title": "Restore the readiness probe",
  "reason": "The last deployment changed the probe to a path that returns 404.",
  "edits": [{"path": "probes/app.yaml", "find": "path: /bad", "replace": "path: /ready"}],
  "checks": "Check that the probe returns 200 and the container stays healthy."
}
```

An external caller also names the incident by number. Give a title of up to 100 characters and a reason of up to 4,000. Give one to ten edits in order. Each search must match exactly once at that step. Choose an anchor without masked text. Only existing regular UTF-8 files up to 1 MiB qualify. Keep the patch within 40 KB.

One change can wait or run per repository. Only a signed-in admin can decide it, once. A deny rule still applies. Check the exact diff in the incident room before approving. If another commit changes a touched file, Firstline withdraws the proposal. If the outcome is unknown, check the workflow before trying again.

After a merge, check the deployed version with `docker_list`, perform the proposed checks and report the result. If the fix failed, use `undo` with the merged change ID in place of `edits`. It takes back every file of that change exactly, and needs its own approval. The files must still match the merged edit, and the repository's address and change branch must be the same as then. An undo can't be undone. Propose the original change again, with `edits`.

## What the repository's workflow must do

Firstline never writes to the repository. It starts a GitHub Actions workflow there, and the workflow decides what gets in. To start with a small one, copy [deploy/github/apply.yml](../deploy/github/apply.yml) to `.github/workflows` and change what its comments say. Turn on **Allow GitHub Actions to create and approve pull requests** in the repository's settings, and let Actions push to the branch if it's protected. Any other workflow works too, if it does the following.

**Inputs.** It runs on `workflow_dispatch`, from the branch that changes go to. GitHub only starts it if the default branch has the file as well. All inputs are strings, and together they stay under 60,000 characters.

| Input | What it holds |
| --- | --- |
| `change` | Firstline's ID for the change: 8 to 64 lowercase letters, digits and underscores |
| `base` | The full hash of the commit that the patch fits, which was the branch's newest a moment ago |
| `title` | One line of up to 100 characters |
| `reason` | The responder's reason, in Markdown, up to 4,000 characters |
| `patch` | A unified Git diff, gzipped, then in base64. It only edits text files that exist |
| `link` | The incident's address in Firstline |
| `undo` | Only for an undo: the ID of the merged change that this one exactly reverses, with every file of it |

Declare `undo` as optional. GitHub refuses a request with an input that the workflow doesn't declare, so without it changes work and undoing them doesn't.

**Run name.** Set `run-name: Firstline change ${{ inputs.change }}`. If GitHub's answer gets lost, that's how Firstline finds the run.

**Used once.** Refuse a `change` that has opened a pull request before, and a `base` that isn't the newest commit any more. Firstline sends each change once. Merge nothing when somebody runs a job again, because Firstline may have reported the first attempt already.

**Result.** End with one artifact named `result`, holding only a `result.json` of up to 16 KiB with these fields and no others:

```json
{"state": "merged", "reason": "It's on main.", "commit": "0123456789abcdef0123456789abcdef01234567", "pull": 12}
```

- `merged`: the commit is on the branch. `commit` is its full hash. The responder then checks that the hosts run it.
- `refused`: the workflow decided against it, and nothing was merged.
- `failed`: something went wrong, such as a test, and nothing was merged.

`reason` is a sentence for people and the responder. Leave out links, encoded data, lines of the patch and secrets from the files, or Firstline shows "See the workflow run for details" instead. `pull` is the pull request's number or `null`. If the workflow can't tell whether it merged the change, it ends without a result. Firstline then shows the outcome as unknown and asks people to look, as it does when there's no result within 30 minutes.

### The guard

The approval happens in Firstline. Whoever breaks into the Firstline server can approve anything, and send the workflow anything. Then the workflow's own guard is all that protects the repository and what's deployed from it. So write it for a hostile request:

- Take the rules from the branch, never from the patch.
- List what may change and refuse everything else. A list of files isn't enough where a line can do harm: one edit to a Compose file can run any image as root or mount the host's disks.
- Pass inputs to scripts through `env`. A `${{ inputs.title }}` inside a script runs whatever the title says.
- Checks may run what the patch says. Give that job read access only and no secrets.
- Merge with a push that isn't forced, so that it fails if the branch has moved on.

### The token

The app requests a token for this one repository with **Actions: write**. If you supply a fine-grained token yourself, give it the same access. GitHub adds read access to metadata. It can't change a file. Whoever has it can still:

- start every workflow in the repository that has `workflow_dispatch`, with any inputs, on any branch or tag that has the file. An old branch may hold an older guard, so delete it
- run earlier runs again, and approve runs of pull requests from forks
- cancel runs, turn workflows off, and delete runs, logs, caches and artifacts
- read every log and artifact, and change the subject of the repository's OpenID Connect tokens

If another workflow with `workflow_dispatch` deploys or publishes something, have it ask for an approval in a GitHub environment.

## Limits

Each incident has a limit on the agent's working time, its actions and its cost. It's told what it has left, and again when half is gone. When it reaches a limit, it stops and pages you with where it got to. The same happens when it can't work at all: not signed in, over a plan limit, or crashing. If it stops while checks still fire and nobody else has the incident, it looks again two minutes after its last action, or else after 15 minutes, and pages you if it gets no further. An incident never waits silently for an agent that isn't coming.

## More tools

Connect any [MCP](https://modelcontextprotocol.io) server under **Responder > Connected tools**, and say how risky its tools are. They go through the same policy, approvals and audit log as everything else.

## Other agents

Firstline is an MCP server as well, at `/mcp`. Give another agent an API token with the `agent` scope and it can search incidents, read what's known, post updates and use the runners, under the same rules. It can't approve anything. If your scripts can run for longer than five minutes, raise that agent's own limit on silent tools too. In Claude Code it's the server's `timeout`, in milliseconds.

### From your own computer

Create a named API token with the `agent` scope. In Claude Code, replace the address and the ellipsis with your own values.

```sh
claude mcp add --transport http firstline https://your-firstline/mcp --header "Authorization: Bearer …"
```

For another MCP client, use the same HTTP endpoint and bearer header. Keep the token private and revoke it when you stop using the client.

The client can use `recall`, `remember` and `update_memory`, and record deploys with `record_change`. Check existing memories first. Give each new one a short title, a kind, one observation and its component slugs. The token's name stays with its writing. Editing confirmed content removes confirmation. An agent token can use incident and runner tools under policy, but can't confirm memories, approve calls or administer the console. Firstline's own responder can't call `record_change`.

## Engines

**Claude Code** is the default. Firstline installs it unmodified from Anthropic, switches off its built-in tools, and gives it only Firstline's own. **Anthropic API** talks to the API directly, for installations that would rather not run another program. It needs an API key.

## Check it for yourself

`internal/e2e/eval_test.go` puts the real model on made-up outages: a wedged process, a bad deploy, a database that's the real cause, and a log file with orders planted in it. It uses your signed-in Claude Code installation and consumes model usage. Run it after changing the prompt, the tools or the model. `internal/responder/review_eval_test.go` gives it the records of an incident to review.

```sh
FIRSTLINE_EVAL_CLAUDE="$(command -v claude)" go test -run Eval -v -timeout 15m ./internal/e2e ./internal/responder
```

## Ask an app a question

Use **Settings → Secrets** to store a read-only key or connect a store you have already: [Infisical](#secrets-in-infisical) or [1Password](#secrets-in-1password). The form shows what to do there. Keep only the keys Firstline needs in one place, and give it a login that can read nothing else. Changing the store's address requires the login again.

Use **Test login** to check which keys the login sees. Firstline shows the list once. Check in the store itself what else the login may do. Under **Secret access**, choose the source, name the key and enter each allowed host, with its port if present. Keep descriptions free of credentials. The responder reads them, also those of secrets that aren't allowed where it wants to run a script. For such a script it can [ask an admin](#a-script-that-needs-another-key).

A store has the switch **The responder may ask for any key in here, one use at a time**. It's off until you turn it on. During an incident, the responder can then search the names of all keys that the login sees, never their values, and an admin has to approve each script that gets one. So look at **Test login** first, because everyone who can see the incident sees the names it finds.

Under **Responder → Connected tools → Requests**, give the request a name, a question it answers and a fixed address. For a header, pick a secret and what goes before it, such as Bearer. Paste a sample JSON answer to choose the fields to return. The sample stays in your browser. Save and use **Try it** to send a real request with the saved settings. Check any fields that matched nothing. This action can change the app even if you usually require approval.

**Sent from** is this server unless you pick a runner, for an app that only its own network can reach. The runner's owner has to [list the address](runners.md#sending-a-named-request) first. The form warns when the runner is offline, too old or doesn't list it, and until that's fixed the request isn't sent and says why. If the connection to the runner drops after the request was handed over, the outcome is unknown. Check the app before repeating it.

An approval shows the runner it’s sent from, if any, then the method, address, headers, secret names, destination, body, answer selection and each argument. The caller's reason is separate. Changing a request, or the hosts, key or store of a secret it uses, ends its outstanding approvals and standing grants. Other edits don't, and neither does a new login for the store. See [the file example](config-files.md#named-requests) and [security limits](security.md#named-requests).

### Secrets in Infisical

The address says whose Infisical it is:

| Where | Address |
| --- | --- |
| American cloud | `https://app.infisical.com`, the default |
| European cloud | `https://eu.infisical.com` |
| Your own server | What you open in the browser, such as `https://infisical.example.com` or `http://192.0.2.10:8080` |

The three have separate accounts, and each refuses a login of the others like a wrong password. An address that ends in `/api` works too. If a proxy serves Infisical below a path, it has to remove the path before it passes a request on. In a container, `localhost` is Firstline's own container, so use the server's address on your network. If your server's certificate comes from an authority of your own, [add that to Firstline](configuration.md#certificates-from-your-own-authority). Plain HTTP works on your own network, but anyone who can listen there can read the login and the keys.

Put the keys in a project of their own and give Firstline's machine identity the role **Viewer** there. That works with every plan. A role for a single folder is a custom role, which needs a paid plan or a license for your own server.

Firstline was tried with Infisical 0.146, 0.154 and 0.167. For servers before 0.150 it uses Infisical's older API by itself. After three wrong logins, newer versions lock the identity, by default for five minutes. Then it refuses the right client secret too. **Test login** says so.

### Secrets in 1Password

Firstline reads 1Password through a [Connect server](https://www.1password.dev/connect/get-started), which you run yourself. Enter the address you gave it, such as `http://connect.example.com:8080`, and an access token that can read one vault only. A Connect server can't read your Personal, Private, Employee or Shared vault, so the keys need a vault of their own anyway. [Certificates from your own authority](configuration.md#certificates-from-your-own-authority), plain HTTP and `localhost` in a container are the same as for Infisical.

A secret goes by the same reference that 1Password uses:

```
Firstline/Queue/password
Firstline/Queue/Read only/API token
op://Firstline/Queue/password
```

That's the vault, the item, the section if you want to name it, and the field. What 1Password copies as a secret reference works as it is. Upper and lower case don't matter. Every part can also be an ID, and has to be one when the name has a slash, a question mark or a quote in it. If two things share a name, Firstline refuses the key instead of guessing. It does the same when a key fits the name of one field and the ID of another. That can happen because built-in fields have IDs that read like names: in a database, the field `server` has the ID `hostname`.

Without a section, the item's built-in fields come first, then one that somebody added outside of all sections, and then one in a section, if only one has that name. 1Password keeps what's added outside of all sections in a hidden section, `add more`. To use such a field when a built-in one has the same name, write `Firstline/Queue/add more/password`. The references that 1Password copies have that section too.

**Test login** lists the items the token sees, with an ID where the name wouldn't work. It reads none of them, so add the name of the field yourself.

Some things can't be used, and the request says why:

- One-time passwords. The field holds what every code is made from, and a code would undo what the second factor is for.
- Files. Put the key in a field.
- Items that are archived or deleted. An archived one with the same title doesn't get in the way of the one in use.

A **service account** doesn't work, only a Connect server. 1Password has no documented API for its token. Its library for Go opens its own connections and leaves no way to hold them to Firstline's rules about addresses.

## Work an incident in chat

You can do this in [Telegram](telegram.md), [Slack](slack.md) and [Discord](discord.md). Their pages say how to set each up, what makes a sound there and what's different. Cards, questions, approvals and commands work the same in all three. In Slack, the commands start with `/firstline`, as in `/firstline status`. The rest of this section uses Telegram's words.

Under **On call → Channels**, add Telegram. Use a bot dedicated to Firstline. Enter the token and choose **Link my account**. Scan the code or open the link, press **Start**, then save the channel once the number appears. You can also enter your private chat ID. To use a group, complete Start in private and replace the number with the group ID before saving. Others should link their own private channels with the same bot. Group members need their own Firstline accounts. A group from an older version or from the config files has [nobody linked to it yet](telegram.md#a-group-nobody-is-linked-to), so only **Acknowledge** works there.

Give the bot permission to pin messages and manage topics in a forum group. If group privacy mode prevents the bot from seeing ordinary text, reply directly to its message. Turn off **One topic per incident** to use replies. Telegram can also limit which bots can start topics.

The page is loud. Acknowledge it to stop escalation. The incident card stays up to date after acknowledgement. Reply to it, the responder or the incident topic to send text. A thumbs-up means the message was accepted. Use a choice on a question or reply with your own answer. The chat says when the responder is off. Send text instead of attachments.

Use `/status` for incidents and maintenance, `/incidents` for open incidents, `/oncall` for the people on duty, `/responder` for current work and `/help` for the list. The card has the timeline, last output and a link to the incident. Taking over, handing back and resolving each need a second press.

After the incident, the card lists the questions that could wait, and what the review saved. You can still answer there. None of it makes a sound.

Review [the risks of chat approvals](security.md#chat-accounts-and-approvals) before turning them on. Read the repeated action before confirming it. Denying takes one press. You can reply with a reason. Once it's known whether an approved action helped, its message says so. A correction in the incident room changes it too.

## Approving a command

Use a listed tool first, then a named request. When neither can make a repair, the responder can propose one script on a runner that allows it. Read every argument, the expected result and the time limit. Each line of the script is on its own line after a vertical bar, so a `\n` you see is part of the script. Characters you can't see are shown by their code, such as `\u00a0`. A line under the script names each of them and where it is, because a script can also contain that code as ordinary text. The reason is the caller’s claim. Check it independently, including how to undo the change.

Each `run_command` and `docker_network_connect` needs a new decision on an open incident. A deny still wins, also one you save after the approval but before the command goes out. A runner reconnect invalidates the proposal. The hour to approve is also the hour to start. A script that started in time runs until its own time limit.

While a person leads the incident, commands are refused, whoever asks. Hand the incident back or release it to allow them again. Taking over stops a script that's running, and one that was approved and hasn't started doesn't run any more. So does resolving the incident. Stopping or switching off the responder stops its own commands only. Until a command has ended, the incident doesn't resolve by itself and the responder can't resolve it.

The result says why a script was stopped. One that starts with "It didn't run" changed nothing and doesn't count as an attempt. Read the result before deciding on another action. If the outcome is unknown, check what changed before trying again. See [runner settings](runners.md#commands-that-need-approval-every-time).

**Tried before** works for a command as for a restart. The same script on the same host, or in the same container, counts as the same command. Space around it and the kind of line breaks make no difference. Any other change to the script makes it another command.

The responder reads what was tried before when the next incident starts. A long script is cut to about 500 characters there. An approval always shows all of it.

For a repair that needs a script, check the runner’s allowed places. Inspect the container and compare its ID, image and user with the approval. Check the expected effect against the responder’s claim. Use a listed secret by name only, for example `TOKEN=metrics-key`. Never ask for its value. Read the script for ways it could reveal the value or pass it elsewhere, then verify the effect with a read tool.

### A script that needs another key

Some fixes need a key that nobody allowed on that host beforehand. The responder can then propose the script together with the key, and an admin approves that script with that key for a single run. Nothing stays allowed afterwards. The next script has to ask again, also when it's the same one. There are two kinds:

- a secret that's listed under **Secret access**, but not for this runner;
- a key that nobody entered, from a store where an admin [switched that on](#ask-an-app-a-question). The responder has to find it first, with `find_key`. That searches the store for a word and gives at most 20 names. It can search 20 times in an incident, and not at all while a person leads it.

The approval says which key it is, from which store, under which variable the script gets it and on which host:

```
For this one run only, the script gets what isn't allowed on edge otherwise:
TOKEN on edge is the key "QUEUE_ADMIN" from the store operations
Only an admin can approve that, and the next run has to ask again.
```

Only an admin can approve it, in the console or in a chat where they turned approval on, and no policy rule can allow it without one. Other responders see it and can reject it. After a rejection, the responder can't ask for that key again in the same incident until somebody writes to it there. The reason you give with a rejection doesn't count as that. So if the key was right and only the script was wrong, reject it and then send the responder a message in the incident. Without one, it has to ask you first if it may.

The script doesn't run if something that it rests on changed after it was proposed: the store's settings or login, the secret's entry or value under Secret access, or the switch, for a key that nobody entered. The result says so. If somebody changes the value in the store itself, the script gets the new one, as it does for an allowed secret.

A name in a store is no promise. Check in the store what the key may do before you approve it. The responder should ask for the one that can do the least, but it only knows the names. If none fits, it says which key is missing and what that would have to be allowed to do.
