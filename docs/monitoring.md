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

Each belongs to a component. That's how an outage gets onto the status page, and how several of them become one incident.

A request to a web address can have headers. Write `{{secret.name}}` for a password or a key and store that under **Settings > Secrets**, because everyone who can sign in can read the rest of a monitor.

**When something doesn't answer,** Firstline looks again sooner than usual: after a third of the interval, which is at least 10 seconds and at most a minute. After two failures in a row the check fires. An incident opens once it has been firing for a minute. So a restart that takes a few seconds goes by unnoticed. You can change both numbers for each monitor.

**Certificates** are checked along with every `https` address. 14 days before one runs out, or with a third of its time left if that's shorter, a check of its own warns you. That opens a minor incident that only you see, and never says that the service is down.

**Pings in a container** work with Docker's own settings. With the host's network, or in Kubernetes, the system may refuse them, and the monitor then says so. Set the sysctl `net.ipv4.ping_group_range` to `0 2147483647` for the container or the pod.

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
- A new heartbeat waits for its first report, and only then expects the next one.
- When the clocks go forward, a job due in the missing hour is expected right after the change. When they go back, one due in the repeated hour is expected once.
- After a restart, Firstline gives jobs up to five minutes, plus the time they may be late by, before it calls one missed. What they reported meanwhile may not have arrived.
- A heartbeat that's switched off still answers `OK`, so the job doesn't fail over it.

### Addresses

| Address | For |
| --- | --- |
| `/hb/{token}` | A heartbeat made in Firstline |
| `/ping/{uuid}` | The same as in Healthchecks. Jobs that came from there keep the end of their address |
| `/ping/{ping key}/{slug}` | Every heartbeat that has a slug. With `?create=1` the first report makes the heartbeat, which then expects one each day |

There's one ping key for all of them. Make it, or enter the one your jobs use already, with **Ping key** in the menu under **Signals > Monitors**. Firstline shows the key and the address of a heartbeat only once. If one is lost, make a new one.

`/hb/` takes any kind of request, and `/ping/` takes GET, HEAD and POST. The first 100 kB of the body are read, and the last 10 kB are kept, with anything that looks like a credential masked. Each heartbeat has room for its last 50 runs.

The answer is 200, or 201 when the report made the heartbeat. It's 404 for an address that Firstline doesn't know, so `curl -f` fails and you notice. One heartbeat can take 60 reports a minute, and one network can send 600. After that the answer is 429.

## From a runner

Some things can only be reached from their own network. Choose a [runner](runners.md) under **Check it from** and it does the checking: web addresses, ports, pings and DNS names.

The runner has to allow it. Put this into its own file, and list the hosts and ports:

```yaml
monitors: true
network: ["printer.home.example:80", "10.0.0.1:53"]
```

- A ping is allowed when its host is listed with any port.
- A DNS name needs the server to ask, and that has to be listed.
- Requests can only be GET or HEAD, without headers.

When the runner is away, or doesn't allow the address, the state is **unknown** and the page says why. That isn't an outage, so it opens no incident. What was already down stays down until it has been seen working again.

Each runner in use has a check of its own that fires when the runner has been away for a minute. Otherwise everything behind it would go quiet with nobody told.

## A site that's cut off

A job at another site can run perfectly while its report can't get out. Say which runner is at that site: set it on the job's component. While the runner is away, no job there is called missed. Its own check tells you about the connection. Once it's back, a job whose report was due in the meantime has until its next one, or seven days if that's sooner. Its page says so.

A job gets that once. If the next report doesn't come either, it's missed.

## What was

Each monitor has a page with its state in words, the share of time that it was up in the last day, month and year, how long answers took, and the incidents it was part of. Response times are kept as one figure for each hour, for a year. The time when Firstline couldn't tell doesn't count as up or down.

## Moving from another tool

Firstline can read the monitors of Uptime Kuma and Healthchecks. Choose **Move from another tool** in the menu under **Signals > Monitors**. It changes nothing in the other tool.

1. **Look.** You see what would come in, what will be different, and what can't come in and why. Nothing is added yet.
2. **Add.** The new monitors run beside the old ones. They're muted, so they open no incidents and aren't on the status page.
3. **Compare.** **Compare them** shows each one next to what the other tool says. For that, keep the other tool [connected as a source](getting-started.md#3-say-what-checks-it). Give it a week, so that weekly jobs have run too.
4. **Use them.** Choose the ones that you trust. From then on they count, and the old checks are muted. Any that can't change places yet stay as they are, with the reason.
5. **Stop the other tool** when nothing is left to compare.

If a source for the other tool is connected, the new monitors take over the component, the impact and the grace of its checks.

**From Uptime Kuma,** choose a copy of its `kuma.db`. Web addresses, keywords, ports, pings, DNS names and push monitors come in.

- Logins, and headers that could hold a key, stay behind. The list names them, and you add them as a stored secret.
- A push job needs its new address.
- Uptime Kuma 2 on MariaDB has no such file.

**From Healthchecks,** enter its address and an API key that can read and write. Every check of the project comes in with its UUID and its slug. A job's address stays the same apart from the host. If the old host name can point at Firstline, you don't have to touch the jobs at all.

- With a ping key and slugs, enter the same key in Firstline. There's only one, so the jobs of a second project need theirs changed.
- For an address nobody knows, Firstline answers 404. The hosted Healthchecks answers 200.
- Reports by email, and schedules for systemd (`OnCalendar`), don't come in.

## Who watches Firstline

Firstline can't tell you that it's down, or that its own checks have stopped. The [watchdog](getting-started.md#7-watch-the-watcher) on another machine can. It pages you when the checks run late, too.

## What it doesn't do

- It has no checks for game servers, databases, MQTT or Docker containers. Check a port or what the container serves, or have a small job look and report.
- It can't check that something *doesn't* answer, look for a value in JSON or send a body along with a request.
- It doesn't collect metrics such as disk space or temperature. Prometheus and Netdata do that well, and their alerts [can come in](getting-started.md#3-say-what-checks-it).
