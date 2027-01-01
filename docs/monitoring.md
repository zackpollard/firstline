# Monitoring

Firstline checks what you run by itself. You don't need another monitoring tool beside it, and you can keep one if you like it: [alerts from other tools](getting-started.md#3-say-what-checks-it) end up in the same incidents.

Everything here is in the console under **Signals > Monitors**, and can be written in [config files](config-files.md) instead.

## What it checks

| Kind | It's fine when |
| --- | --- |
| Web address | It answers with a status from 200 to 299, or the ones you list. It can also look for a text in the answer |
| Port | Something accepts a TCP connection |
| Ping | The host answers one of three pings |
| DNS name | The name has an A, AAAA, CNAME, MX or TXT record, or the one you expect |
| Heartbeat | A job says in time that it has run |
| App report | The app answers, and none of the problems it lists count |

Each belongs to a component. That's how an outage gets onto the status page, and how several of them become one incident.

A request to a web address can have headers. Write `{{secret.name}}` for a password or a key and store that under **Settings > Secrets**, because everyone who can sign in can read the rest of a monitor.

Redirects are followed, unless the monitor says not to. One from `https` to `http` counts as a failure when the request has headers or a login, because others on the way could read them from there on. Without either, Firstline follows it like a browser does.

**When something doesn't answer,** Firstline looks again sooner than usual: after a third of the interval, which is at least 10 seconds and at most a minute. After two failures in a row the check fires. An incident opens once it has been firing for a minute. So a restart that takes a few seconds goes by unnoticed. You can change both numbers for each monitor. If you ask for more than two failures, only the first extra look comes sooner and the rest come at the usual interval. With five failures and a look every minute, it fires three minutes and 20 seconds after the first. After an action in the incident, such as a restart, it looks at once and often again, to see whether that helped.

**Certificates** are checked along with every `https` address. 14 days before one runs out, or with a quarter of its time left if that's shorter, a check of its own warns you. That opens a minor incident that only you see, and never says that the service is down. A certificate that's renewed when a third of its time is left, as most are, never warns. Muting a monitor mutes the check of its certificate too.

**Pings in a container** work with Docker's own settings. With the host's network, or in Kubernetes, the system may refuse them. That says nothing about the host, so the monitor is then [unknown](#when-nobody-can-look), not down. Set the sysctl `net.ipv4.ping_group_range` to `0 2147483647` for the container or the pod.

### When nobody can look

A monitor can end up unable to check: its [runner](#from-a-runner) is away or doesn't allow the address, or the system refuses pings. Its state is then **unknown** and its page says why. That isn't an outage, so the monitor itself opens no incident. What was already down stays down until it has been seen working again, but the time in between doesn't count against it.

You still hear about it. After five minutes, a check called **Monitors that can't be checked** fires and names the reason. It counts from when the monitor was last really checked, even if the runner or Firstline restarts in between, and stays until it's checked again. Only moving the monitor to another place starts the count again. When a runner is away, the check for its connection fires instead, after a minute, and the time from then on doesn't count. If you cut off or delete that runner, it does count, because nobody will check its monitors until you move them. Both open a minor incident that only you see.

## Jobs

A heartbeat waits for a job to report. If it doesn't, or if it says that it failed, the heartbeat fires.

Say when the job runs:

- **On a schedule,** with the five fields from its crontab and its time zone: `30 2 * * *` in `Europe/London`. Words such as `@daily` work too. `L`, `W`, `#`, seconds and `@reboot` don't.
- **At intervals,** for something that reports every so often.

Then say how late it may be. That's also how long a run may take from its start to its end.

The console shows an address, and what to add to a crontab or a script. In a crontab, one line after the command is enough:

```sh
30 2 * * * /usr/local/bin/backup; curl -fsS -m 10 --retry 5 -o /dev/null 'https://firstline.example.com/hb/TOKEN'/$?
```

In a script, say when it starts too, and send what it said:

```sh
url='https://firstline.example.com/hb/TOKEN'
curl -fsS -m 10 --retry 5 -o /dev/null "$url/start"
output=$(/usr/local/bin/backup 2>&1)
code=$?
printf '%s' "$output" | tail -c 10000 |
  curl -fsS -m 10 --retry 5 -o /dev/null --data-binary @- "$url/$code"
exit "$code"
```

The heartbeat's page then has each run with how long it took, how it ended and what it said. The responder reads the same when something is wrong, so put the reason for a failure into the output.

| After the address | Meaning |
| --- | --- |
| nothing | It has finished, and it worked |
| `/start` | It has started. If no end follows in time, the heartbeat fires |
| `/fail` | It failed |
| `/0` to `/255` | It ended with this exit code. Anything but 0 is a failure |
| `/log` | Only a note. Its text is kept, and nothing else changes |
| `?rid=<UUID>` | Tells runs apart that overlap. Send the same one with the start and the end |

Worth knowing:

- A start alone doesn't count as a report. A job that starts every night and never finishes is still missed.
- A heartbeat made with Firstline 0.10.0 or older doesn't fire for a run that never finishes, because a run may take longer than the heartbeat may be late by. Such a run only shows when the next report is missed. To change that, edit it and switch on **Fire when a run starts and doesn't finish in time** under **More options**. In a config file, write `ignoreUnfinished: false` under its `config`.
- A new heartbeat waits for its first report, and only then expects the next one.
- When the clocks go forward, a job due in the missing hour is expected right after the change. When they go back, one due in the repeated hour is expected once.
- After a restart, Firstline gives jobs up to five minutes, plus the time they may be late by, before it calls one missed. What they reported meanwhile may not have arrived.
- A heartbeat that's switched off still answers `OK`, so the job doesn't fail over it.

### Addresses

| Address | For |
| --- | --- |
| `/hb/{token}` | A heartbeat made in Firstline |
| `/ping/{uuid}` | The same as in Healthchecks. Jobs that came from there keep the end of their address |
| `/ping/{ping key}/{slug}` | Every heartbeat that has a slug. With `?create=1` the first report makes the heartbeat, which then expects one each day and has no other address |

There's one ping key for all of them. Make it, or enter the one your jobs use already, with **Ping key** in the menu under **Signals > Monitors**. Firstline shows the key and the address of a heartbeat only once. If one is lost, make a new one.

Whoever knows an address can report for its job. So Firstline keeps only a hash of it, and masks it in what a job sends, where a script that shows its commands would give it away.

`/hb/` takes any kind of request, and `/ping/` takes GET, HEAD and POST. The first 100 kB of the body are read, and the last 10 kB are kept, with anything that looks like a credential masked. Each heartbeat has room for its last 50 runs.

The answer is 200, or 201 when the report made the heartbeat. It's 404 for an address that Firstline doesn't know, so `curl -f` fails and you notice. One heartbeat can take 60 reports a minute, and one network can try 600 addresses that don't exist. After that the answer is 429. Reports to a heartbeat that exists never count towards the second limit, so a broken job can't silence the others.

## What an app says about itself

An app report asks an app what is wrong with itself, and turns every problem it names into a check of its own. A web check sees that a page answers. An app report hears that the app can't sign in to a service it needs, or that its storage is almost full. Two uses, one mechanism: **listing**, ask every few minutes what's wrong, and **testing**, ask once a day whether the app's own connections work.

A [plugin can bring the report and its request together](plugins.md#app-reports), ready to try before you turn it on.

First make a [named request](config-files.md#named-requests) for the app, class `read` or `operate`, without arguments. Then choose **App report** under **Signals > Monitors**, pick it under **Request to send**, and say what to read out of the answer. **Try it** sends the request once and shows the problems that would come out; it saves nothing. The app's address, any key, the runner and the limits stay in the named request, so a monitor never holds a credential.

| Field | What it says |
| --- | --- |
| Where the list is | Where the problems are in the answer. Empty when the answer itself is the list, or a path such as `data.issues`. If there's a list on the way, it looks in each of its entries and passes over those that don't have the next name |
| Only these entries | An entry counts only when every field named here has one of the values listed. `@any` is any value, so the field only has to be there and not be empty. Empty counts every entry |
| Except these entries | An entry doesn't count when one of the fields named here has one of the values listed, or is there at all with `@any`. It comes after **Only these entries** and is under **More options** |
| Text to show | The fields that say what's wrong, such as `message`. At least one is needed |
| What makes it the same problem | The fields that tell problems apart in the next answer, such as `id`. Empty goes by the text |
| Link | A field with an address to read more. Kept only when it's http or https |

**A table instead of a list** works too: `{"cellar": {"up": false}, "attic": {"up": true}}`. Each row is an entry, and `@name` stands for its name, here `cellar`. Use it under **Only these entries**, **Except these entries**, **Text to show** or **What makes it the same problem**, like a field. If the answer has several such tables, rows with the same name count as one problem when nothing else tells them apart.

**When something is missing** there's often no field that says so. Take a list of cameras in which each has the disks it records to: `{"name": "Gate", "disks": []}`. With `disks.id` and `@any` under **Except these entries**, every camera with a disk is passed over, and the ones without are left. A field that goes through a list has the values of all its entries. So if a disk says `"failed": true` or `false`, then `disks.failed` with `true` under **Only these entries** and with `false` under **Except these entries** leaves the cameras whose disks have all failed.

**When a problem counts.** With an interval under an hour, a problem has to be in two answers in a row before it counts. With an hour or more, one answer is enough. It's over when one good answer no longer has it. An answer that left entries out says nothing about the problems it didn't return, so they keep what they had.

**When the app doesn't answer,** or the answer isn't what the fields expect, the monitor's own check fires after two failures in a row, which is the default of **Failures before it fires**. Its problems keep the state they had: silence isn't a recovery. When nobody could look, such as a runner being away, the monitor is [unknown](#when-nobody-can-look), as for every monitor. Without a list under **Answers that can be read**, an answer from 200 to 299 is read. With one, only what it lists, so write 200-299 too if both can happen. Some apps answer 400 together with the list. The app has **Give up after** to answer, 300 seconds at most for this kind, because testing ten sign-ins takes a while. The interval is at least 5 minutes and at most 31 days. After a failure it waits its whole interval, and if nobody could ask, it tries again within two minutes. After an action in an incident it looks once, and not within 15 minutes of the last look. **Check now** works at any time.

**Muting** a problem's check is how somebody says "I know, leave it": it keeps being recorded, but opens no incident and stays off the status page. Muting the monitor mutes its problems as well, and unmuting it brings back those that nobody muted themselves. So to start quietly, mute the monitor, look at what it finds, choose the problems you know about under **Signals > Checks** and set **Muted** to yes, and then unmute the monitor. There is no second list of exceptions. A problem counts as degraded unless its check says otherwise, and an incident from one is minor and not public until a person says so. The component is for the monitor's own check. A problem has none until you give its check one, under **Signals > Checks**.

**Limits.** The first 500 entries of the list are looked at, and an answer over 1 MB is a failure. One answer keeps at most 50 problems, and a monitor has room for 200 problem checks; when it's full, the ones over the longest go first, but a muted problem or one in an incident's record isn't dropped, and if none is over, the new ones count as left out. What an answer leaves out gets a check of its own that says how many. A problem that's been over for 30 days, or a year when muted, is forgotten. A problem's text is at most 500 characters, on one line, with anything that looks like a credential masked. It is shown as text, never as markup, and reaches the responder inside the marks for outside data.

**What to do about it** is your own text, up to 2,000 characters, for what to do about a problem. It goes along with every problem of the monitor, once: on the check's page, in the page that goes out to a person, and to the responder, which trusts it like a runbook. A page and a chat message have its first 300 characters, so put the most important thing first.

**Listing.** The Library lists what's wrong with itself. This monitor asks every 10 minutes:

```yaml
monitors:
  - name: Library health
    kind: app
    intervalSeconds: 600
    config:
      request: library-health
      read:
        list: issues
        only: {severity: [warning, error]}
        id: [id]
        text: [message]
        link: wiki
      help: |
        Free up space on the storage host, or move the originals to the pool.
```

The app answers:

```json
{
  "issues": [
    {"id": "storage", "severity": "error", "message": "Storage for originals is almost full", "wiki": "https://library.example.org/wiki/storage"},
    {"id": "tiles", "severity": "warning", "message": "The map tiles can't be reached", "wiki": "https://library.example.org/wiki/tiles"},
    {"id": "import", "severity": "info", "message": "One import is waiting for a worker", "wiki": "https://library.example.org/wiki/import"}
  ]
}
```

Two problems come out of it: "Storage for originals is almost full" and "The map tiles can't be reached", each with its wiki page as the link to read more. The third entry says `info`, so it doesn't count. Ten minutes between asks, so each has to be in two answers in a row before it counts.

**Testing sign-ins once a day.** The Library can test its own connections when asked. This monitor asks once a day and gives the app up to 300 seconds:

```yaml
monitors:
  - name: Library sign-ins
    kind: app
    intervalSeconds: 86400
    timeoutSeconds: 300
    config:
      request: library-test-connections
      expectStatus: ["200-299", "400"]
      read:
        only: {isValid: ["false"]}
        id: [id]
        text: [validationFailures.errorMessage]
      help: |
        Sign in at the provider, make a new session and paste it into the app's settings.
```

The app answers 400 together with the list:

```json
[
  {"id": "mail", "isValid": false, "validationFailures": {"errorMessage": "Sign-in to the mail provider failed: the session expired"}},
  {"id": "storage", "isValid": true, "validationFailures": {}}
]
```

One problem comes out of it: "Sign-in to the mail provider failed: the session expired". The second entry is valid, so it doesn't count. A day between asks, so one answer is enough.

With several replicas, upgrade all of them before you add an app report.

## From a runner

Some things can only be reached from their own network. Choose a [runner](runners.md) under **Check it from** and it does the checking: web addresses, ports, pings and DNS names.

The runner has to allow it. Put this into its own file, and list the hosts and ports:

```yaml
monitors: true
network: ["printer.home.example:80", "10.0.0.1:53"]
```

- A ping is allowed when its host is listed with any port.
- A DNS name needs the server to ask, and that has to be listed.
- Requests can only be GET or HEAD, without headers and without a login in the address.

Each runner in use has a check of its own that fires when the runner has been away for a minute. Until it's back, everything behind it is [unknown](#when-nobody-can-look). Then all of it is checked right away, whatever the interval. Maintenance for every component that needs the runner covers this check as well.

## A site that's cut off

A job at another site can run perfectly while its report can't get out. Say which runner is at that site: set it on the job's component. While the runner is away, no job there is called missed. Its own check tells you about the connection. Once it's back, a job whose report was due in the meantime has until its next one, or seven days if that's sooner. Its page says so.

A job gets that once. If the next report doesn't come either, it's missed.

## What was

Each monitor has a page with its state in words, the share of time that it was up in the last day, month and year, how long answers took, and the incidents it was part of. Response times are kept as one figure for each hour, for a year. The time when Firstline couldn't tell doesn't count as up or down.

## Moving from another tool

Firstline can read the monitors of Uptime Kuma and Healthchecks. Choose **Move from another tool** in the menu under **Signals > Monitors**. It changes nothing in the other tool.

1. **Look.** You see what would come in, what will be different, and what can't come in and why. Monitors that are paused there are in a group of their own and stay out unless you choose them. Then they come in switched off. Nothing is added yet.
2. **Add.** The new monitors run beside the old ones. They're muted, so they open no incidents and aren't on the status page.
3. **Compare.** **Compare them** shows each one next to what the other tool says. The ones to look at first are those that differ, and those that are down here while the other tool has said nothing. For that, keep the other tool [connected as a source](getting-started.md#3-say-what-checks-it). Give it a week or two, so that weekly jobs have run too.
4. **Use them.** Choose the ones that you trust. From then on they count, and the old checks are muted. One without a component opens incidents but never shows on the status page, so say what it belongs to. Any that can't change places yet stay as they are, with the reason.
5. **Stop the other tool** when nothing is left to compare.

If a source for the other tool is connected, the new monitors take over the component, the impact and the grace of its checks.

**From Uptime Kuma,** Firstline reads its database file, `kuma.db`. Web addresses, keywords, ports, pings, DNS names and push monitors come in. The file can have gigabytes of history, so first make a small copy with only the monitors and their tags. Run this in the folder where Uptime Kuma is installed. In its container that's `/app`, and `docker exec -it -w /app uptime-kuma sh` opens a shell there:

```sh
node -e "new (require('@louislam/sqlite3').Database)('data/kuma.db').exec(\"ATTACH 'data/monitors.db' AS f; CREATE TABLE f.monitor AS SELECT * FROM monitor; CREATE TABLE f.tag AS SELECT * FROM tag; CREATE TABLE f.monitor_tag AS SELECT * FROM monitor_tag;\", e => console.log(e || 'Done.'))"
```

Uptime Kuma can go on running. The copy is `monitors.db` in its data folder, and `docker cp uptime-kuma:/app/data/monitors.db .` brings it out of the container. Choose it in Firstline. The logins of your monitors are still in it, so delete it in both places afterwards.

If you can't run the command, stop Uptime Kuma and choose `kuma.db` itself, which can be up to 4 GB. A copy made while it runs can lack the newest changes, and nothing would tell you: they're in a second file, `kuma.db-wal`, until Uptime Kuma moves them over. A reverse proxy in front of Firstline can have a lower limit for uploads.

- Logins, and headers that could hold a key, stay behind. The list names them, and you add them as a stored secret. A web address with a key in it doesn't come in at all, because everyone who can sign in could read it.
- Firstline has no setting for the time between retries. It picks the number of failures that comes closest to how long Uptime Kuma waits, and the list says so if that's a minute or more apart.
- A push job needs its new address.
- Uptime Kuma 2 on MariaDB has no such file.

**From Healthchecks,** enter its address and an API key that can read and write. Every check of the project comes in with its UUID and its slug. A job's address stays the same apart from the host. If the old host name can point at Firstline, you don't have to touch the jobs at all.

- From then on a job's UUID opens its address here. So Firstline shows it only to whoever brings the job in, and a check from Healthchecks goes by a hash of it. A job without a name is called something like *Job without a name (3f9c21ab)*. If a rule or runbook in your config files names one by its UUID, write that name instead. If it was a rule, also open the check of that name under **Signals > Checks** and choose **Let the rules decide again**. Until then, the check keeps the settings it had before the upgrade, whatever the rule says.
- With a ping key and slugs, enter the same key in Firstline. There's only one, so the jobs of a second project need theirs changed.
- For an address nobody knows, Firstline answers 404. The hosted Healthchecks answers 200.
- Reports by email, and schedules for systemd (`OnCalendar`), don't come in.

## Who watches Firstline

Firstline can't tell you that it's down, or that its own checks have stopped. The [watchdog](getting-started.md#7-watch-the-watcher) on another machine can. It pages you when the checks run late, too.

## What it doesn't do

- It has no checks for game servers, databases, MQTT or Docker containers. Check a port or what the container serves, or have a small job look and report.
- It can't check that something *doesn't* answer. Looking for a value in JSON and sending a body along with a request work in an [app report](#what-an-app-says-about-itself) and its named request, not in a web check.
- It doesn't collect metrics such as disk space or temperature. Prometheus and Netdata do that well, and their alerts [can come in](getting-started.md#3-say-what-checks-it).
