# Plugins

A plugin is one JSON file that teaches Firstline about an app. Somebody who knows the app writes it once, and everybody else picks what they need from it:

- **Named requests**: questions that the responder can ask the app, and actions it can ask for.
- **[App reports](#app-reports)** ask the app on a schedule and make a check for each problem it names.
- **Runbooks**: what to do when something about the app fails.
- **Check rules**: what a failing check of the app means.
- **Tool servers**: where the app's own MCP server is.

Everything that comes out of one is a copy that you can read and change. Most have no code, so they can't do more than their contents say.

A plugin can also bring code that adds a **secret store**: a place where you keep passwords and keys, which Firstline then reads like the ones that are built in. [What that code can and can't do](security.md#the-code-of-plugins) is on the security page.

## Where to get one

From whoever made it: a file such as `acme-1.0.0.json`, or its address. Firstline has no list of plugins and doesn't look for any.

Four come from Firstline itself. Download one from the folder [plugins](../plugins), or enter its address:

- [Scrutiny](../plugins/examples/scrutiny) watches drives. Download [scrutiny-1.0.0.json](../plugins/scrutiny-1.0.0.json) or use `https://raw.githubusercontent.com/zackpollard/firstline/main/plugins/scrutiny-1.0.0.json`.
- [Immich](../plugins/examples/immich): `https://raw.githubusercontent.com/zackpollard/firstline/main/plugins/immich-1.0.0.json`
- [Home Assistant](../plugins/examples/home-assistant): `https://raw.githubusercontent.com/zackpollard/firstline/main/plugins/home-assistant-1.0.0.json`
- [UniFi](../plugins/examples/unifi) watches the internet lines, switches and access points: `https://raw.githubusercontent.com/zackpollard/firstline/main/plugins/unifi-1.0.0.json`

## Adding one

An admin goes to **Settings > Plugins > Add a plugin** and chooses the file, or enters an address that starts with `https://`. Firstline then shows, before it stores anything:

- what you agree to, in Firstline's own words: where its requests go, what your login is used for, what it can't do
- everything that's in it, word for word
- where the file is from and its SHA-256, so you can compare it with what the author published

Tick what you want and enter what those things need, such as the app's address and a key. A field that nothing ticked needs isn't asked for. Under each field, Firstline says what becomes of what you enter. Go by that and not only by the label, because the label is the plugin's. You can add the rest later on the plugin's page. With several replicas, upgrade all of them before you add the first one.

Firstline can't check who wrote a file. The name in it is only what the file says. If an author publishes the SHA-256 somewhere you trust, compare the two.

What you pick starts weaker than what you'd write yourself:

|               | How it starts                                                                                          | Until                                                                                                                                                                                                                                                                                                                              |
| ------------- | ------------------------------------------------------------------------------------------------------ | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Named request | asks for approval every time                                                                           | an admin changes that at the request                                                                                                                                                                                                                                                                                               |
| App report    | turned off. Pick its request too unless you already have it from this plugin                           | an admin opens it under **Signals > Monitors**, tries it under **Edit** and turns it on. It then sends the request without asking                                                                                                                                                                                                  |
| Runbook       | a draft that the responder can't see                                                                   | somebody has read it and chooses **Take it over**                                                                                                                                                                                                                                                                                  |
| Check rule    | counts at once, after all the rules you have. The page says for which checks. It isn't ticked at first |                                                                                                                                                                                                                                                                                                                                    |
| Tool server   | switched off, without a login, and each of its tools counts as dangerous                               | an admin switches it on. If you tick **Let its tools do what the plugin suggests**, they start with that class instead. Your [policy](responder.md#policy) decides about dangerous tools, and the usual one refuses them. A rule goes by a tool's name, so the page says if you have one that already lets this server's tools run |

A key you enter is kept like any other stored secret, sealed and with the hosts it may go to. Its name starts with `plugin_` and the plugin's ID. You can choose another one instead that's under **Secret access** in **Settings > Secrets**, also one from a connected store. It keeps what it's allowed elsewhere. If it isn't allowed to go to the app's address, it's refused, and you decide there. An admin can also approve a script that gets such a key for one run, as with every stored secret. Use a key that can only do what the picked requests need.

## Living with one

**Changing things.** Change what came from a plugin where you'd change anything else, its name too. It still belongs to the plugin, and the plugin's page says which ones you changed. To have the plugin's own version again, delete yours and add it from the plugin's page.

**Updating.** Choose the newer file on the same page. Nothing updates by itself, and Firstline doesn't look for newer ones. You see what's new since your version and what differs for each thing: what it was, what it is now, and what you have if you changed it. For each one you choose to keep yours or to replace it. One you changed stays unless you say otherwise. So does a check rule, because it counts at once, and the page says for which checks. So does a request that an [app report](monitoring.md#what-an-app-says-about-itself) sends, because the monitor would send the new one without asking. The page names the monitor, and one that the monitor couldn't send isn't offered. One that's replaced starts weak again: a request asks, a runbook is a draft, and a tool server is off. If the server has moved to another address, also to another path on the same host, its login is gone and each of its tools counts as dangerous.

An app report that's on stays unticked. If you replace it, it asks by the new rules at once. The name in the file tells Firstline which report to update. A change here to its name, request, interval, timeout, status codes, reading rules or help counts as a change to your copy. Whether it's on, how many failures count and what you've set on each check stay as you chose them, even when you replace it.

An update goes by the ID in the file, and anybody can write that one. So the page says who made the one you have and where you got it. If the new file says something else about its name, author or page, is older, or is another file with the same version, you get a warning, nothing is ticked, and no login is chosen for what you tick. A [secret store](security.md#the-code-of-plugins) that's set up with the plugin's code is something else: if the name, author and page are the same, it goes on with the new file and the login it has. The page names each store that does.

**Going back.** The menu on its page goes back to the version before, once. What the update replaced is as it was, and what it added is gone. A monitor that sends a replaced request sends the earlier one again, and Firstline names that monitor before you go back. What somebody changed or added since the update stays. So does what the update added and somebody has set up by now: a request that may run without asking or goes through a runner, a request that an app report sends, a runbook that was taken over, a tool server that's on or has a login. If the update brought an app report that's on or has run before, both it and its request stay. A request whose secret is gone, or may not go there any more, stays as well. Whether a replaced request asks and what a tool server's tools may do go back to how they were. Firstline names what stayed.

**Switching off.** Its requests can't run, its runbooks and rules don't count, and its tool servers aren't asked. An app report that sends one of its requests becomes unknown, and its page says why. The report's own switch stays as you left it. Nothing is deleted, and switching it on again brings all of it back.

**Removing.** You choose whether what came from it goes too. If you delete the copies, an unchanged app report goes with all its problem checks, even when it's on. One that was part of an incident stays, turned off, and so does its request. What you changed stays, and so does any request that a remaining report sends. Things that stay are ordinary ones from then on, so they count again even if the plugin was off. Only a draft stays one until somebody takes it over. Policy rules that name a tool server's tools stay too, and would count for another server with the same short name. A key that you entered for it goes too, unless something else still uses it, such as a monitor.

Installing, updating, switching and removing need an admin who's signed in. An API token can't do it. Each one is in the audit log with the file's SHA-256.

If the file in the database is no longer the one that was installed, the plugin's page says so and nothing can be added from it. That also happens after a restore without the secret key. Choose the same file once more to go on. What came from it stays.

## One with code

You add it like any other. What you agree to says what its code is told, where it can send requests and what it gives back. There's nothing to pick. After that, its store is one more kind under **Settings > Secrets > Connect a store**, with "Plugin by" and its author beside it.

- **Its page** says who uses it. If the code stops with a mistake, or writes something down, you find the text there. Tell the author, because you can't repair it.
- **An update** is refused if it would take away something that you use. The page names it.
- **Your login belongs to the plugin that you entered it for.** If you put somebody else's file in its place, enter the login again.
- **Removing it** stops what uses it. What you entered stays, and only the very same file gets it again.
- **Switching it off** stops its code. A request that needs one of its secrets fails until it's on again.
- By default its code runs only if the server can lock it in, which takes Linux. If yours can't, read [what allowing it without the lock means](security.md#the-code-of-plugins) before you change that setting.

## From config files

```yaml
plugins:
  - from: plugins/acme-1.0.0.json
    sha256: 9f2c41d80a6be2f1c7d3954e8b0f6a2d41c97e35b8f0d6a19e2c74b5830fd16a
```

`from` is a path beside the config files, or an address that starts with `https://`. `firstline plugin show` prints the `sha256`, and the console shows it too. Capitals and spaces in it don't matter. If the file is a different one, all of the files are refused and nothing changes. So an update is a change of these two lines.

This only pins the file. What you want from it is either picked on its page, or written into the config files. To get it written for you:

```sh
firstline plugin show --content plugins/acme-1.0.0.json
```

That prints its requests, app reports, runbooks and rules in the form of the [config files](config-files.md). Replace `${…}` and `{{secret.…}}` yourself, and read the runbooks first, because there they aren't drafts. App reports have `enabled: false`. When the files take over a monitor by name, it stops belonging to the plugin. Tool servers have no section in the files.

## Writing one

You need the `firstline` binary and an editor. The image works too:

```sh
docker run --rm --user "$(id -u):$(id -g)" -v "$PWD:/plugin" -w /plugin \
  ghcr.io/zackpollard/firstline plugin new my-app
```

**1. Start.** `firstline plugin new my-app` makes a folder that works already:

```
my-app/
  plugin.yaml              what it is, what it asks for, requests, app reports, check rules and tool servers
  runbooks/my-app-down.md  one file for each runbook
  tests/status.yaml        one recorded answer for each test
  README.md
```

**2. Change it.** Write down a question that you'd ask the app when it's in trouble, and find out how its API answers it. Choose the few parts of the answer that matter. Then write what you'd tell somebody who has never seen the app fail.

**3. Test it.** `firstline plugin test my-app` checks everything that Firstline would check, and then tries each request or app report on the answer that you recorded. Nothing is sent. A mistake is named with its place:

```
firstline: this can't be installed yet
content.requests[0].url: a secret can't be part of an address. Put it in a header
```

**4. Look at it.** `firstline plugin show my-app` prints what somebody sees before they install it. With `--against my-app-0.1.0.json` it prints what's new since then.

**5. Share it.** `firstline plugin pack my-app` runs the tests and writes `my-app-0.1.0.json` and its SHA-256. Put the file wherever people can download it, and the SHA-256 beside its description. The same folder always makes the same file. For a change, raise `version` first.

For one with code, see [Writing a plugin with code](plugins-code.md).

You can read the full examples in [plugins/examples](../plugins/examples) for [Scrutiny](../plugins/examples/scrutiny), [Immich](../plugins/examples/immich), [Home Assistant](../plugins/examples/home-assistant) and [UniFi](../plugins/examples/unifi).

### What makes a good one

- A request's `description` is what the responder goes by. Say what it tells and when to ask it: "Look here first when uploads fail."
- Return a few fields, not the whole answer. An answer can have names, addresses or paths of the person who runs the app.
- Say in `help` which permissions the key needs, and let one that can only read do for the reads.
- A runbook is for somebody else's installation. Don't name your hosts, containers or paths. Say what must never be done.
- A check rule goes by names, and people name their checks differently. Use a pattern that only fits your app.

## The file

`plugin.yaml` holds this. `pack` writes the same as JSON, with the runbooks from the folder in it. A key that isn't listed here is an error, and so is one that's there twice.

| Key          |                                                                                                                                                                                    |
| ------------ | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `format`     | `1`                                                                                                                                                                                |
| `id`         | 2 to 32 lowercase letters, digits and dashes, with a letter first. An update goes by it, so it never changes. It can't be `firstline`, `add` or `look`, or start with `firstline-` |
| `name`       | up to 80 characters                                                                                                                                                                |
| `version`    | three numbers, such as `1.0.0`, optionally with something such as `-beta.1` after them                                                                                             |
| `by`, `home` | who made it, and an `https://` address where people find out more. Required with code, optional without it                                                                         |
| `needs`      | the oldest Firstline that it works with, in quotes, such as `"1.2"`. Optional                                                                                                      |
| `provides`   | what its code adds. See [Writing a plugin with code](plugins-code.md)                                                                                                              |
| `content`    | `fields`, `requests`, `monitors`, `runbooks`, `checkRules` and `toolServers`. Optional with code. Otherwise at least one thing to pick                                             |

A file can have up to 256 KB without code and 2 MB with code. It can be 32 levels deep, with 20 content fields and 50 of each other kind of content. An address and a header's value have up to 2,000 characters. Text has to be UTF-8 without characters that nobody can see. YAML anchors aren't read, and a text that looks like a number needs quotes.

### Fields

What only the person who installs it knows.

```yaml
fields:
  - {
      name: url,
      label: Address,
      type: url,
      required: true,
      help: "The one you open in a browser.",
    }
  - { name: token, label: API token, type: secret, required: true }
  - { name: room, label: Room, type: text, required: true }
```

| Type     | Used as            | Where                                                                                                            |
| -------- | ------------------ | ---------------------------------------------------------------------------------------------------------------- |
| `url`    | `${url}`           | at the start of an address, in headers, bodies, runbooks and the name and help of an app report                  |
| `text`   | `${room}`          | in the path or query of an address, in headers, bodies, runbooks and the name and help of an app report          |
| `secret` | `{{secret.token}}` | in headers and bodies only. Its value never gets into a request's settings, a runbook or what the responder sees |

An address and a secret need `required: true`, and so does a text that's part of a path. A field called `password`, `token` or `key` has to be a secret, because the others end up in what's added, for people and the responder to read. Each field has to be used. A value is filled in once and as plain text, so nothing in it can change the rest of a request.

### Requests

As in the [config files](config-files.md#named-requests), without `ask` and `runner`: the person who installs it decides those. Names have up to 56 lowercase letters, digits and dashes. Start them with the name of your app.

```yaml
requests:
  - name: acme-queue
    description: Says how many jobs wait in one queue. Look here when mail is late.
    class: read # or operate, or write, by what it does to the app
    method: GET
    url: "${url}/api/queues/{queue}"
    headers: { Authorization: "Bearer {{secret.token}}" }
    args: # what the responder fills in
      queue: { description: Which queue, values: [mail, images] } # or a pattern
    answer:
      fields: [{ name: Waiting, path: jobs.waiting }] # or text: true, or no answer for the status only
```

`url` starts with a `url` field, or with a public address such as `https://api.example.com/`. A field can't be a part of the host. A `body` is written as YAML, not as JSON inside a text.

A request has up to 20 headers and 10 `args`, and an `arg` has up to 100 `values`. Its name has up to 64 characters. Each `arg` has to be used in the address or in the body. A `pattern` has to fit the whole value. A very large one is refused, such as `[a-z]{1,1000}` a few times over. `answer` has up to 50 `fields`, and `limit` is how many items come back of a list: 20 without it, and 100 at most.

### App reports

Under `content.monitors`, give each report a different name of up to 100 characters. The name can have a field in it, as can `help`. Use `kind: app` and name a request from this file of class `read` or `operate` with no arguments. If somebody renamed that request here, the report uses its new name. If the name is taken, Firstline says so before you add it.

```yaml
monitors:
  - name: Drives in Scrutiny
    kind: app
    request: scrutiny-drives
    intervalSeconds: 1800
    timeoutSeconds: 20
    expectStatus: ["200-299"]
    read:
      list: data.summary
      only:
        device.device_status: ["1", "2", "3"]
        device.archived: ["false"]
      id: [device.serial_number]
      text: [device.device_name, device.model_name, device.serial_number]
    help: |
      Check the pool or array first. Find the drive by its serial number in ${url}.
```

The [reading rules](monitoring.md#what-an-app-says-about-itself) apply to the whole answer, before the request picks fields for the responder. Here each drive with a failure gets a check, unless it's archived. The serial number keeps it the same check when the drive letters move. Scrutiny sends a message when a drive fails and none when it's fine again. With Scrutiny 0.9.3 or later, Firstline clears the check when the next full report shows the drive is fine again.

Give the interval in seconds, from 300 to 2678400. The timeout defaults to 10 seconds and can be up to 300. Leave out `expectStatus` to accept any 2xx answer. The optional help can have up to 2000 characters. A file can offer up to 50 monitors. It needs Firstline 0.24 or later, and 0.27 if it uses `except`, `@name` or `@any`. Leave out `needs` in the folder and `firstline plugin pack` writes it for you. Write `needs: "0.27"` yourself if the path in `list` goes through another list and none of those three is in it, because an older Firstline can't follow it.

### Runbooks

Each file in `runbooks/` is one, in the form that config files have, but without `components`:

```markdown
---
slug: acme-mail-late
title: Mail goes out late
checks: ["Acme mail*"]
---

1. Ask for the queue with the request `acme-queue`.
2. If nothing is being sent, look at the log of the worker, not of the web server.
```

`checks` are patterns for the names of checks. A command in a runbook that has a variable of the shell in it needs `$NAME` instead of `${NAME}`.

### Check rules

```yaml
checkRules:
  - name: search # so that an update finds it again
    matchName: "Acme search*"
    impact: degraded # none, degraded or outage
    graceSeconds: 300
```

A rule has `matchName`, `matchLabels` or both, and `impact`, `graceSeconds` or both. It can't mute a check, and it can't be for all of them: `matchName` or a value in `matchLabels` needs three letters or digits in a row.

### Tool servers

```yaml
toolServers:
  - slug: acme
    name: Acme
    url: "${url}/mcp"
    class: write # what you'd suggest for its tools: read, operate, write or dangerous
    readTools: ["list_*", get_status] # those that only read
```

`class` and `readTools` are suggestions, and count only if somebody ticks them. If the server needs a login, say in the README which one. It's entered at the tool server.

### Tests

Each file in `tests/` tries one request or one monitor.

```yaml
request: acme-queue
settings: { url: https://acme.example.invalid }
args: { queue: mail }
answers:
  - request: GET https://acme.example.invalid/api/queues/mail
    status: 200
    json: { jobs: { waiting: 412 } } # or text: "…"
returns: { Waiting: 412 }
```

It fails if the request would go somewhere else, if a field isn't in the answer, or if the responder would see something other than `returns`. Take the answer from the real app and replace everything private in it. Leave out secrets: a test sends nothing, so it needs none.

For an app report, name the monitor as it's written in the file. Give it one `answer` and the problem texts you expect, in order. Use `problems: []` when all is well. A monitor compares and shows a number as the app wrote it. If the answer has one like `1.0`, give the whole answer as it came under `text`, because `json` would make it `1`. Without a test for a monitor, `firstline plugin test` leaves a note.

```yaml
monitor: Drives in Scrutiny
answer:
  status: 200
  json:
    data:
      summary:
        a:
          device:
            device_name: sdb
            model_name: Finch
            serial_number: FIN42
            device_status: 1
            archived: false
problems:
  - "sdb: Finch: FIN42"
```

## What stays the same

`format: 1` is a promise. A file that installs today installs in every later release. Later releases can add keys and allow more, but don't change what a key means. If something ever has to change, that's `format: 2` beside this one.

A file that needs a newer Firstline, because of its `format` or `needs`, is refused with that reason. Firstline takes JavaScript. You can't install a WebAssembly module yet.
